package graph

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/cloudwego/eino/compose"

	"atoms-full/internal/htmlex"
	"atoms-full/internal/llm"
	"atoms-full/internal/model"
	"atoms-full/internal/planner"
	"atoms-full/internal/shim"
	"atoms-full/internal/store"
	"atoms-full/internal/validate"
)

type ctxKey string

const (
	runIDKey ctxKey = "atoms.runID"
	emitKey  ctxKey = "atoms.emit"
)

type EmitFunc func(event string, payload any)

func WithRun(ctx context.Context, runID string, emit EmitFunc) context.Context {
	ctx = context.WithValue(ctx, runIDKey, runID)
	return context.WithValue(ctx, emitKey, emit)
}

func runID(ctx context.Context) string {
	v, _ := ctx.Value(runIDKey).(string)
	return v
}

func emit(ctx context.Context, event string, payload any) {
	if fn, ok := ctx.Value(emitKey).(EmitFunc); ok && fn != nil {
		fn(event, payload)
	}
}

// recordStep 把进度步骤同时落库（runs.steps 追加）并推给 SSE，刷新页面后可恢复步骤流。
// chars/lines 为可选产出进度，0 表示暂无。
func (s *Service) recordStep(ctx context.Context, stage, label string, chars, lines int) {
	if rid := runID(ctx); rid != "" {
		_ = s.Store.AppendRunStep(ctx, rid, stage, label, chars, lines)
	}
	payload := map[string]any{"stage": stage, "label": label}
	if chars > 0 {
		payload["chars"] = chars
	}
	if lines > 0 {
		payload["lines"] = lines
	}
	emit(ctx, "step", payload)
}

// recordWriting 流式写作进度：同 stage 原地更新最后一条 writing 步骤（落库 + SSE），
// 高频进度不刷爆步骤流。进度口径以行数为主，chars 保留供前端兜底。
func (s *Service) recordWriting(ctx context.Context, chars, lines int) {
	label := fmt.Sprintf("正在写代码 · 已生成 %d 行", lines)
	if rid := runID(ctx); rid != "" {
		_ = s.Store.UpsertRunStep(ctx, rid, "writing", label, chars, lines)
	}
	// lines 必须无条件带上：早期实现只在 lines>0 时才塞字段，导致第一帧
	// （0 行）被前端当成普通步骤另起一行，于是步骤流里出现"正在写代码"和
	// "正在写代码 · 已生成 0 行"两条，之后才在同一行跳动。
	payload := map[string]any{"stage": "writing", "label": label, "lines": lines}
	if chars > 0 {
		payload["chars"] = chars
	}
	emit(ctx, "step", payload)
}

type Service struct {
	Store *store.Store
	LLM   *llm.Client
	run   compose.Runnable[string, *model.Result]
}

func New(ctx context.Context, st *store.Store, client *llm.Client) (*Service, error) {
	s := &Service{Store: st, LLM: client}
	g := compose.NewGraph[string, *model.Result]()

	if err := g.AddLambdaNode("plan", compose.InvokableLambda(s.planNode)); err != nil {
		return nil, err
	}
	if err := g.AddLambdaNode("generate", compose.InvokableLambda(s.generateNode)); err != nil {
		return nil, err
	}
	if err := g.AddLambdaNode("validate", compose.InvokableLambda(s.validateNode)); err != nil {
		return nil, err
	}
	if err := g.AddEdge(compose.START, "plan"); err != nil {
		return nil, err
	}
	if err := g.AddEdge("plan", "generate"); err != nil {
		return nil, err
	}
	if err := g.AddEdge("generate", "validate"); err != nil {
		return nil, err
	}
	if err := g.AddEdge("validate", compose.END); err != nil {
		return nil, err
	}
	r, err := g.Compile(ctx,
		compose.WithCheckPointStore(st),
		compose.WithInterruptBeforeNodes([]string{"generate"}),
		compose.WithGraphName("atoms_generate"),
	)
	if err != nil {
		return nil, err
	}
	s.run = r
	return s, nil
}

func (s *Service) planNode(ctx context.Context, requirement string) (*model.Plan, error) {
	rid := runID(ctx)
	run, err := s.Store.GetRun(ctx, rid)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, fmt.Errorf("run not found")
	}
	s.recordStep(ctx, "plan", "正在拆解需求，生成方案", 0, 0)
	plan := planner.BuildWithSkill(requirement)
	if prev := s.currentPlan(ctx, run.ProjectID); prev != nil {
		plan = *prev
		plan.Summary = requirement
		if len([]rune(plan.Summary)) > 80 {
			plan.Summary = string([]rune(plan.Summary)[:80]) + "…"
		}
	}
	if err := s.Store.SetRunPlan(ctx, rid, plan, "planning"); err != nil {
		return nil, err
	}
	_ = s.Store.UpdateProjectTitle(ctx, run.ProjectID, plan.Title)
	_, _ = s.Store.AppendMessage(ctx, run.ProjectID, "assistant", "plan", plan)
	emit(ctx, "plan", map[string]any{"runId": rid, "plan": plan})
	return &plan, nil
}

func (s *Service) generateNode(ctx context.Context, plan *model.Plan) (*model.Draft, error) {
	rid := runID(ctx)
	run, err := s.Store.GetRun(ctx, rid)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, fmt.Errorf("run not found")
	}
	if run.Plan != nil {
		plan = run.Plan
	}
	if plan == nil {
		return nil, fmt.Errorf("缺少已确认方案")
	}

	previousHTML := ""
	if project, err := s.Store.GetProjectByID(ctx, run.ProjectID); err == nil && project != nil && project.CurrentVersionID != "" {
		if version, err := s.Store.GetVersion(ctx, run.ProjectID, project.CurrentVersionID); err == nil && version != nil {
			previousHTML = version.HTML
		}
	}
	s.recordStep(ctx, "code", "正在写代码", 0, 0)
	gctx, cancelGen := context.WithTimeout(ctx, callBudget)
	raw, meta, err := s.LLM.Generate(gctx, run.Requirement, *plan, previousHTML, func(chars, lines int) { s.recordWriting(ctx, chars, lines) })
	cancelGen()
	if err != nil {
		return nil, err
	}
	html, note, err := htmlex.Extract(raw)
	if err != nil {
		return nil, err
	}
	html = htmlex.StripGatewayShim(html)
	if note != "" {
		meta.Note = note
	}
	draft := &model.Draft{Plan: *plan, HTML: html, Raw: raw, Meta: meta}
	check := validate.Validate(html, *plan)

	for attempts := 1; attempts <= 2 && !check.OK; attempts++ {
		log.Printf("生成校验未通过（第 %d 轮）：%s", attempts, strings.Join(check.Errors, "；"))
		s.recordStep(ctx, "review", fmt.Sprintf("校验未通过，正在修复（第 %d 轮）", attempts), 0, 0)
		// 产物被截断（没有 </html>）时不要整份重写：重写等于再花一次完整生成的时间，
		// 预算根本不够。改成让模型从断点续写，把成本压到剩余的那一小段。
		if !completeHTML(html) {
			cctx, cancelCont := context.WithTimeout(ctx, callBudget)
			cont, cmeta, cerr := s.LLM.Continue(cctx, *plan, tailOf(html, 6000), strings.Join(check.Errors, "；"))
			cancelCont()
			if cerr == nil {
				if merged, ok := joinContinuation(html, cont); ok {
					html = merged
					draft.HTML = html
					draft.Meta = cmeta
					draft.Attempts = attempts
					check = validate.Validate(html, *plan)
					continue
				}
			}
			log.Printf("续写兜底失败（第 %d 轮）：%v", attempts, cerr)
		}
		fixReq := "修复以下校验问题，保持其余功能不变：\n- " + strings.Join(check.Errors, "\n- ")
		rctx, cancelFix := context.WithTimeout(ctx, callBudget)
		raw, meta, err = s.LLM.Generate(rctx, fixReq, *plan, html, nil)
		cancelFix()
		if err != nil {
			return nil, err
		}
		next, _, err := htmlex.Extract(raw)
		if err != nil {
			continue
		}
		html = htmlex.StripGatewayShim(next)
		draft.HTML = html
		draft.Raw = raw
		draft.Meta = meta
		draft.Attempts = attempts
		check = validate.Validate(html, *plan)
	}
	if !check.OK {
		return nil, fmt.Errorf("生成物未通过校验：%s", strings.Join(check.Errors, "；"))
	}
	draft.Meta.Chars = len(html)
	return draft, nil
}

func (s *Service) validateNode(ctx context.Context, draft *model.Draft) (*model.Result, error) {
	rid := runID(ctx)
	run, err := s.Store.GetRun(ctx, rid)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, fmt.Errorf("run not found")
	}
	check := validate.Validate(draft.HTML, draft.Plan)
	if !check.OK {
		return nil, fmt.Errorf("最终校验未通过：%s", strings.Join(check.Errors, "；"))
	}
	s.recordStep(ctx, "review", "正在保存版本", draft.Meta.Chars, 0)
	version, err := s.Store.CreateVersion(ctx, run.ProjectID, draft.Plan, draft.HTML, "生成 v", s.LLM.ModelName())
	if err != nil {
		return nil, err
	}
	_ = s.Store.SetRunStatus(ctx, rid, "done", "")
	_ = s.Store.Delete(ctx, rid)
	_, _ = s.Store.AppendMessage(ctx, run.ProjectID, "assistant", "artifact", map[string]any{
		"versionId": version.ID,
		"seq":       version.Seq,
		"chars":     version.Chars,
		"lines":     store.Lines(draft.HTML),
	})
	result := &model.Result{VersionID: version.ID, HTML: draft.HTML, Meta: draft.Meta}
	emit(ctx, "artifact", map[string]any{
		"runId":       rid,
		"versionId":   version.ID,
		"seq":         version.Seq,
		"html":        draft.HTML,
		"previewHtml": shim.Preview(draft.HTML, run.ProjectID),
		"meta": map[string]any{
			"chars":    draft.Meta.Chars,
			"ms":       draft.Meta.MS,
			"model":    draft.Meta.Model,
			"note":     draft.Meta.Note,
			"attempts": draft.Attempts,
		},
	})
	return result, nil
}

func (s *Service) currentPlan(ctx context.Context, projectID string) *model.Plan {
	project, err := s.Store.GetProjectByID(ctx, projectID)
	if err != nil || project == nil || project.CurrentVersionID == "" {
		return nil
	}
	version, err := s.Store.GetVersion(ctx, projectID, project.CurrentVersionID)
	if err != nil || version == nil {
		return nil
	}
	plan := version.Plan
	if title := strings.TrimSpace(project.Title); title != "" {
		plan.Title = title
	}
	return &plan
}

func (s *Service) Invoke(ctx context.Context, runIDValue string, emitFn EmitFunc, requirement string) error {
	ctx = WithRun(ctx, runIDValue, emitFn)
	_, err := s.run.Invoke(ctx, requirement, compose.WithCheckPointID(runIDValue))
	return err
}

func (s *Service) Resume(ctx context.Context, runIDValue string, emitFn EmitFunc, requirement string) error {
	ctx = WithRun(ctx, runIDValue, emitFn)
	_, err := s.run.Invoke(compose.Resume(ctx), requirement, compose.WithCheckPointID(runIDValue))
	return err
}
