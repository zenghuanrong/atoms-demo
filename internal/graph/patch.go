package graph

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/compose"

	"atoms-full/internal/htmlex"
	"atoms-full/internal/llm"
	"atoms-full/internal/model"
	"atoms-full/internal/patch"
	"atoms-full/internal/shim"
	"atoms-full/internal/store"
	"atoms-full/internal/validate"
)

// PatchService 负责增量修改：模型只输出 SEARCH/REPLACE 补丁块，
// 后端把它应用到上一版 HTML，先给出 diff 让用户确认，再落版本。
type PatchService struct {
	Store *store.Store
	LLM   *llm.Client
	run   compose.Runnable[string, *model.Result]
}

// recordStep 把进度步骤同时落库（runs.steps 追加）并推给 SSE。chars/lines 为可选产出进度。
func (s *PatchService) recordStep(ctx context.Context, stage, label string, chars, lines int) {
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

// recordWriting 修改期的行数进度：和生成期同样只占一行，数字原地跳动。
func (s *PatchService) recordWriting(ctx context.Context, chars, lines int) {
	label := fmt.Sprintf("正在改代码 · 已生成 %d 行", lines)
	if rid := runID(ctx); rid != "" {
		_ = s.Store.UpsertRunStep(ctx, rid, "writing", label, chars, lines)
	}
	emit(ctx, "step", map[string]any{"stage": "writing", "label": label, "lines": lines, "chars": chars})
}

func NewPatch(ctx context.Context, st *store.Store, client *llm.Client) (*PatchService, error) {
	s := &PatchService{Store: st, LLM: client}
	g := compose.NewGraph[string, *model.Result]()
	if err := g.AddLambdaNode("patch", compose.InvokableLambda(s.patchNode)); err != nil {
		return nil, err
	}
	if err := g.AddLambdaNode("apply", compose.InvokableLambda(s.applyNode)); err != nil {
		return nil, err
	}
	if err := g.AddEdge(compose.START, "patch"); err != nil {
		return nil, err
	}
	if err := g.AddEdge("patch", "apply"); err != nil {
		return nil, err
	}
	if err := g.AddEdge("apply", compose.END); err != nil {
		return nil, err
	}
	r, err := g.Compile(ctx,
		compose.WithCheckPointStore(st),
		compose.WithInterruptBeforeNodes([]string{"apply"}),
		compose.WithGraphName("atoms_patch"),
	)
	if err != nil {
		return nil, err
	}
	s.run = r
	return s, nil
}

func (s *PatchService) patchNode(ctx context.Context, requirement string) (string, error) {
	rid := runID(ctx)
	run, err := s.Store.GetRun(ctx, rid)
	if err != nil {
		return "", err
	}
	if run == nil {
		return "", fmt.Errorf("run not found")
	}
	plan := run.Plan
	if plan == nil {
		return "", fmt.Errorf("缺少已确认方案")
	}
	project, err := s.Store.GetProjectByID(ctx, run.ProjectID)
	if err != nil || project == nil || project.CurrentVersionID == "" {
		return "", fmt.Errorf("项目还没有可修改的版本")
	}
	previous, err := s.Store.GetVersion(ctx, run.ProjectID, project.CurrentVersionID)
	if err != nil || previous == nil {
		return "", fmt.Errorf("上一版内容读取失败")
	}
	prevHTML := previous.HTML

	// 草稿续改：模型补丁的基准是上一轮草稿 candidate（在草稿上继续改）；
	// 而展示用的 diff 始终相对已应用版本 prevHTML（草稿 vs 线上版本的完整差异）。
	existingCandidate, _, _, _, _ := s.Store.GetRunCandidate(ctx, rid)
	baseHTML := draftBaseHTML(run.Status, existingCandidate, prevHTML)

	s.recordStep(ctx, "apply", "正在定位要改的代码", 0, 0)
	candidate, strategy, note := "", "patch", ""
	if s.LLM.CanPatch() {
		out, perr := s.tryPatch(ctx, requirement, *plan, baseHTML)
		if perr != nil {
			note = "补丁没能落到原文（" + perr.Error() + "），已改用整份重写"
		} else if check := validate.Validate(out, *plan); !check.OK {
			note = "补丁结果没通过校验：" + validate.ErrorText(check)
		} else {
			candidate = out
		}
	} else {
		note = "当前模型通道只能整份返回，这次按整份重写生成候选，下面是差异"
	}

	if candidate == "" {
		strategy = "rewrite"
		s.recordStep(ctx, "review", "改为整体重写（保留校验）", 0, 0)
		raw, _, gerr := s.LLM.Generate(ctx, requirement, *plan, baseHTML, func(chars, lines int) {
			s.recordWriting(ctx, chars, lines)
		})
		if gerr != nil {
			return "", gerr
		}
		html, _, xerr := htmlex.Extract(raw)
		if xerr != nil {
			return "", xerr
		}
		html = htmlex.StripGatewayShim(html)
		check := validate.Validate(html, *plan)
		if !check.OK {
			return "", fmt.Errorf("生成物未通过校验：%s", validate.ErrorText(check))
		}
		candidate = html

	}

	hunks := patch.Diff(prevHTML, candidate, 3)
	if err := s.Store.SetRunCandidate(ctx, rid, candidate, strategy, note, hunks); err != nil {
		return "", err
	}
	_ = s.Store.SetRunPlan(ctx, rid, *plan, "awaiting_apply")
	s.recordStep(ctx, "review", "修改方案已生成，等待确认", len(candidate), 0)
	emit(ctx, "diff", map[string]any{
		"runId":       rid,
		"mode":        strategy,
		"note":        note,
		"hunks":       hunks,
		"chars":       len(candidate),
		"prevChars":   len(prevHTML),
		"previewHtml": shim.Preview(candidate, run.ProjectID),
	})
	return candidate, nil
}

func (s *PatchService) tryPatch(ctx context.Context, requirement string, plan model.Plan, prevHTML string) (string, error) {
	raw, meta, err := s.LLM.Patch(ctx, requirement, plan, prevHTML, func(chars, lines int) {
		s.recordWriting(ctx, chars, lines)
	})
	if err != nil {
		return "", err
	}
	blocks, err := patch.Parse(raw)
	if err != nil {
		return "", err
	}
	out, err := patch.Apply(prevHTML, blocks)
	if err != nil {
		return "", err
	}
	s.recordStep(ctx, "apply", fmt.Sprintf("模型只改了 %d 处，补丁文本 %d 字符", len(blocks), meta.Chars), 0, 0)
	return out, nil
}

func (s *PatchService) applyNode(ctx context.Context, candidate string) (*model.Result, error) {
	rid := runID(ctx)
	run, err := s.Store.GetRun(ctx, rid)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, fmt.Errorf("run not found")
	}
	plan := run.Plan
	if plan == nil {
		return nil, fmt.Errorf("缺少方案")
	}
	stored, strategy, _, _, gerr := s.Store.GetRunCandidate(ctx, rid)
	if gerr != nil {
		return nil, gerr
	}
	if strings.TrimSpace(candidate) == "" {
		if stored == "" {
			return nil, fmt.Errorf("没有可应用的候选版本")
		}
		candidate = stored
	}
	check := validate.Validate(candidate, *plan)
	if !check.OK {
		return nil, fmt.Errorf("最终校验未通过：%s", validate.ErrorText(check))
	}
	s.recordStep(ctx, "review", "正在保存为新版本", len(candidate), 0)
	version, err := s.Store.CreateVersion(ctx, run.ProjectID, *plan, candidate, "增量修改 v", s.LLM.ModelName())
	if err != nil {
		return nil, err
	}
	_ = s.Store.SetRunStatus(ctx, rid, "done", "")
	_ = s.Store.Delete(ctx, rid)
	_, _ = s.Store.AppendMessage(ctx, run.ProjectID, "assistant", "artifact", map[string]any{
		"versionId": version.ID,
		"seq":       version.Seq,
		"chars":     version.Chars,
		"lines":     store.Lines(candidate),
	})
	result := &model.Result{VersionID: version.ID, HTML: candidate, Meta: model.Meta{Chars: len(candidate), Model: s.LLM.ModelName()}}
	emit(ctx, "artifact", map[string]any{
		"runId":       rid,
		"versionId":   version.ID,
		"seq":         version.Seq,
		"html":        candidate,
		"previewHtml": shim.Preview(candidate, run.ProjectID),
		"meta": map[string]any{
			"chars": len(candidate),
			"mode":  strategy,
			"model": s.LLM.ModelName(),
		},
	})
	return result, nil
}

func (s *PatchService) Invoke(ctx context.Context, runIDValue string, emitFn EmitFunc, requirement string) error {
	ctx = WithRun(ctx, runIDValue, emitFn)
	_, err := s.run.Invoke(ctx, requirement, compose.WithCheckPointID(runIDValue))
	return err
}

func (s *PatchService) Resume(ctx context.Context, runIDValue string, emitFn EmitFunc, requirement string) error {
	ctx = WithRun(ctx, runIDValue, emitFn)
	_, err := s.run.Invoke(compose.Resume(ctx), requirement, compose.WithCheckPointID(runIDValue))
	return err
}

// draftBaseHTML 决定续改时模型补丁的基准 HTML：待应用草稿且已有候选时在上一轮草稿上继续改；
// 否则基准是已应用版本。展示 diff 始终相对已应用版本 prevHTML，不受这里影响。
func draftBaseHTML(status, existing, prevHTML string) string {
	if status == "awaiting_apply" && strings.TrimSpace(existing) != "" {
		return existing
	}
	return prevHTML
}
