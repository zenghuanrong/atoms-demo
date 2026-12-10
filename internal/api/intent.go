package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"atoms-full/internal/intent"
	"atoms-full/internal/model"
	"atoms-full/internal/skillpack"
	"atoms-full/internal/toolkit"
)

func (s *Server) listSkills(w http.ResponseWriter, r *http.Request) {
	packs := skillpack.All()
	writeJSON(w, 200, map[string]any{"ok": true, "skills": packs})
}

func (s *Server) listTools(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true, "tools": toolkit.All()})
}

// intentPreview 只做意图判断，不动数据库、不排队，前端拿它来决定走新建还是修改。
func (s *Server) intentPreview(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text      string `json:"text"`
		ProjectID string `json:"projectId"`
	}
	if err := decode(r, &body); err != nil {
		fail(w, 400, "请求体不是合法 JSON")
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		fail(w, 400, "内容不能为空")
		return
	}
	hasVersion := false
	if body.ProjectID != "" {
		if p, err := s.Store.GetProject(r.Context(), body.ProjectID, session(r)); err == nil && p != nil && p.CurrentVersionID != "" {
			hasVersion = true
		}
	}
	result := s.resolveIntentWith(r, body.ProjectID, hasVersion, text)
	writeJSON(w, 200, map[string]any{"ok": true, "intent": result})
}

// resolveIntent 是两级意图判定：先跑本地规则（零延迟、可解释），
// 本地判成"改/建/调工具"就直接用；本地拿不准（clarify）时才让模型复核一次，
// 免得用户一句「这玩意不行啊」被引导卡劝回去重说。
func (s *Server) resolveIntent(r *http.Request, p *model.Project, req string) intent.Result {
	return s.resolveIntentWith(r, p.ID, p.CurrentVersionID != "", req)
}

// resolveIntentWith 是 resolveIntent 的可复用版本（意图预览接口没有完整 Project）。
func (s *Server) resolveIntentWith(r *http.Request, projectID string, hasVersion bool, req string) intent.Result {
	in := intent.Classify(req, hasVersion)
	if in.Kind == intent.KindModify && in.Skill == "" {
		in = withProjectSkill(r, s, projectID, in)
	}
	if in.Action != intent.ActionClarify || s.LLM == nil {
		return in
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	verdict, reason, err := s.LLM.JudgeRepair(ctx, req, hasVersion)
	if err != nil {
		// 模型不可用就保留本地结论（引导用户重说），不能把请求挂在这里。
		return in
	}
	out := intent.ApplyVerdict(in, verdict, reason)
	if out.Kind == intent.KindModify && !hasVersion {
		// 没有版本时没东西可修，按新建处理。
		out.Kind = intent.KindNewApp
		out.Action = intent.ActionGenerate
		out.Label = "新建应用"
		out.Reason = "本地未命中，模型判定为新建（项目还没有版本）"
	}
	if out.Kind == intent.KindModify && out.Skill == "" {
		out = withProjectSkill(r, s, projectID, out)
	}
	return out
}

// clarifyIntent 是意图闸门的出口：不建 run、不生成应用，只把这句话和引导语记进对话，
// 返回 422 让前端保留输入并展示示例，用户改一句再发。
func clarifyIntent(w http.ResponseWriter, r *http.Request, s *Server, projectID, req string, in intent.Result) {
	text := strings.TrimSpace(in.Hint)
	if len(in.Examples) > 0 {
		text += "\n" + strings.Join(in.Examples, "\n")
	}
	if projectID != "" {
		_, _ = s.Store.AppendMessage(r.Context(), projectID, "user", "text", map[string]any{"text": req})
		_, _ = s.Store.AppendMessage(r.Context(), projectID, "assistant", "text", map[string]any{"text": text})
	}
	writeJSON(w, 422, map[string]any{
		"ok":       false,
		"error":    in.Hint,
		"hint":     in.Hint,
		"examples": in.Examples,
		"intent":   in,
	})
}

// withProjectSkill 用现有方案补上技能包，避免"改一下"这类短句识别不到技能。
func withProjectSkill(r *http.Request, s *Server, projectID string, result intent.Result) intent.Result {
	if projectID == "" {
		return result
	}
	p, err := s.Store.GetProject(r.Context(), projectID, session(r))
	if err != nil || p == nil || p.CurrentVersionID == "" {
		return result
	}
	v, err := s.Store.GetVersion(r.Context(), projectID, p.CurrentVersionID)
	if err != nil || v == nil {
		return result
	}
	if pack := skillpack.Match(v.Plan.Title + " " + strings.Join(v.Plan.Views, " ")); pack != nil {
		result.Skill = pack.ID
		result.SkillName = pack.Name
	}
	return result
}

// publicTool 给"还没有项目就想调工具"的场景用，例如在工作台直接问现在几点。
func (s *Server) publicTool(w http.ResponseWriter, r *http.Request) {
	s.executeTool(w, r, "")
}

func (s *Server) projectTool(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireProject(w, r)
	if !ok {
		return
	}
	s.executeTool(w, r, p.ID)
}

func (s *Server) appTool(w http.ResponseWriter, r *http.Request) {
	p, err := s.Store.GetProjectBySlug(r.Context(), chi.URLParam(r, "slug"))
	if err != nil || p == nil {
		fail(w, 404, "应用不存在")
		return
	}
	s.executeTool(w, r, p.ID)
}

type toolBody struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
}

func (s *Server) executeTool(w http.ResponseWriter, r *http.Request, projectID string) {
	var body toolBody
	if err := decode(r, &body); err != nil {
		fail(w, 400, "请求体不是合法 JSON")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		fail(w, 400, "缺少工具名")
		return
	}
	if !toolkit.Exists(name) {
		fail(w, 404, "工具不存在："+name)
		return
	}
	start := time.Now()
	data, err := toolkit.Call(r.Context(), name, body.Args)
	ms := int(time.Since(start).Milliseconds())
	if err != nil {
		payload, _ := json.Marshal(body.Args)
		s.Store.LogToolCall(r.Context(), projectID, name, string(payload), err.Error(), false, ms)
		fail(w, 400, "工具执行失败："+err.Error())
		return
	}
	result, _ := json.Marshal(data)
	s.Store.LogToolCall(r.Context(), projectID, name, string(result), "", true, ms)
	writeJSON(w, 200, map[string]any{"ok": true, "tool": name, "ms": ms, "data": data})
}

// runToolIntent 处理"这句话其实是在调工具"的情况：执行工具并给出可读回答，不建应用。
func (s *Server) runToolIntent(r *http.Request, stream *sseStream, projectID string, in intent.Result) bool {
	if in.Kind != intent.KindTool || len(in.Tools) == 0 {
		return false
	}
	name := in.Tools[0]
	args := map[string]any{}
	for k, v := range in.Slots {
		args[k] = v
	}
	start := time.Now()
	data, err := toolkit.Call(r.Context(), name, args)
	ms := int(time.Since(start).Milliseconds())
	if err != nil {
		s.Store.LogToolCall(r.Context(), projectID, name, fmt.Sprint(args), err.Error(), false, ms)
		stream.emit("tool", map[string]any{"name": name, "args": args, "ok": false, "error": err.Error(), "ms": ms})
		stream.emit("answer", map[string]any{"text": "工具调用失败：" + err.Error()})
		return true
	}
	result, _ := json.Marshal(data)
	s.Store.LogToolCall(r.Context(), projectID, name, string(result), "", true, ms)
	stream.emit("tool", map[string]any{"name": name, "args": args, "ok": true, "data": data, "ms": ms})
	answer := describeTool(name, data)
	stream.emit("answer", map[string]any{"text": answer})
	return true
}

func describeTool(name string, data any) string {
	switch name {
	case "now":
		if m, ok := data.(map[string]any); ok {
			return fmt.Sprintf("现在是 %v（%v，%v）。", m["human"], m["weekday"], m["timezone"])
		}
	case "calc":
		if m, ok := data.(map[string]any); ok {
			return fmt.Sprintf("%v = %v", m["expression"], formatNumber(m["value"]))
		}
	case "uuid":
		if m, ok := data.(map[string]any); ok {
			return "生成的 id：" + fmt.Sprint(m["id"])
		}
	case "rand_int":
		if m, ok := data.(map[string]any); ok {
			return "随机数：" + fmt.Sprint(m["value"])
		}
	case "text_stats":
		if m, ok := data.(map[string]any); ok {
			return fmt.Sprintf("字符 %v 个，去空白 %v 个，行 %v，词 %v。", m["chars"], m["noSpace"], m["lines"], m["words"])
		}
	}
	b, _ := json.Marshal(data)
	return "工具返回：" + string(b)
}

func formatNumber(v any) string {
	if f, ok := v.(float64); ok {
		if f == float64(int64(f)) {
			return fmt.Sprintf("%d", int64(f))
		}
		return fmt.Sprintf("%.6f", f)
	}
	return fmt.Sprint(v)
}
