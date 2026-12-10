package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino/compose"
	"github.com/go-chi/chi/v5"

	"atoms-full/internal/graph"
	"atoms-full/internal/intent"
	"atoms-full/internal/llm"
	"atoms-full/internal/model"
	"atoms-full/internal/shim"
	"atoms-full/internal/store"
)

type Server struct {
	Store         *store.Store
	Graph         *graph.Service
	PatchGraph    *graph.PatchService
	LLM           *llm.Client
	WebRoot       string
	PublicBaseURL string

	mu       sync.Mutex
	projects map[string]bool // 正在跑任务的项目，保证同一项目串行
	sem      chan struct{}   // 全局并发上限，防止一次打爆内存与模型配额
}

var (
	// 并发名额满时请求先排队，最多等这么久；超时才回"并发满"。
	queueWait      = 4 * time.Minute
	errProjectBusy = errors.New("这个项目已经有任务在跑了，等它结束再发，或者刷新页面看进度")
	errServerBusy  = errors.New("服务器当前并发生成已满，稍等一下再试")
)

func New(st *store.Store, g *graph.Service, pg *graph.PatchService, client *llm.Client, webRoot, publicBaseURL string) *Server {
	limit := 2
	if raw := strings.TrimSpace(os.Getenv("MAX_CONCURRENT_GENERATIONS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 8 {
			limit = n
		}
	}
	return &Server{
		Store: st, Graph: g, PatchGraph: pg, LLM: client,
		WebRoot: webRoot, PublicBaseURL: strings.TrimRight(publicBaseURL, "/"),
		projects: map[string]bool{},
		sem:      make(chan struct{}, limit),
	}
}

func (s *Server) Routes() http.Handler {
	r := chi.NewRouter()
	r.Get("/health", s.health)
	r.Route("/api", func(r chi.Router) {
		r.Get("/projects", s.listProjects)
		r.Post("/projects", s.createProject)
		r.Get("/projects/{id}", s.getProject)
		r.Delete("/projects/{id}", s.deleteProject)
		r.Get("/skills", s.listSkills)
		r.Get("/tools", s.listTools)
		r.Post("/intent", s.intentPreview)
		r.Post("/tools/run", s.publicTool)
		r.Post("/projects/{id}/generate", s.generate)
		r.Post("/projects/{id}/revise", s.revise)
		r.Post("/projects/{id}/discard", s.discard)
		r.Get("/projects/{id}/pending", s.pending)
		r.Post("/projects/{id}/resume", s.resume)
		r.Post("/projects/{id}/restore", s.restoreProject)
		r.Post("/projects/{id}/versions/restore", s.restoreVersion)
		r.Post("/projects/{id}/purge", s.purgeProject)
		r.Post("/projects/{id}/publish", s.publish)
		r.Post("/projects/{id}/records", s.projectRecords)
		r.Post("/projects/{id}/tools", s.projectTool)
		r.Post("/apps/{slug}/records", s.appRecords)
		r.Post("/apps/{slug}/tools", s.appTool)
	})
	r.Get("/p/{slug}", s.published)
	r.Get("/", s.static)
	r.Get("/_next/*", s.static)
	r.Get("/favicon.ico", s.static)
	r.NotFound(s.static)
	return r
}

// begin 取两层锁：全局并发信号量 + 单项目互斥。
// 不同项目可以并行，同一项目仍然串行，避免版本互相覆盖。
func (s *Server) begin(ctx context.Context, projectID string) error {
	// 先判项目重复，再抢全局名额：同项目重复点击应该得到"项目忙"，
	// 而不是含糊的"服务器并发满"。
	s.mu.Lock()
	if s.projects[projectID] {
		s.mu.Unlock()
		return errProjectBusy
	}
	s.projects[projectID] = true
	s.mu.Unlock()
	// 名额满时排队等，而不是立刻把用户打回去：多人同时用的时候第三个请求
	// 值得等一会儿，直接报错等于功能不可用。最多等 queueWait。
	timer := time.NewTimer(queueWait)
	defer timer.Stop()
	select {
	case s.sem <- struct{}{}:
		return nil
	case <-timer.C:
	case <-ctx.Done():
	}
	s.mu.Lock()
	delete(s.projects, projectID)
	s.mu.Unlock()
	return errServerBusy
}

func (s *Server) end(projectID string) {
	s.mu.Lock()
	delete(s.projects, projectID)
	s.mu.Unlock()
	<-s.sem
}

// finalizeRun 终态兜底：请求 / 协程异常退出时，若 run 仍在进行中，标成 error 并附可重试提示。
// 写库用独立短超时 ctx，避免客户端断开后父 ctx 已取消、写不进去。
func (s *Server) finalizeRun(runID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	active, err := s.Store.IsRunActive(ctx, runID)
	if err != nil || !active {
		return
	}
	_ = s.Store.MarkRunError(ctx, runID, "生成中断：任务异常退出。点重试即可")
}

// workerCtx 把任务从请求生命周期上摘下来：用户刷新或断网不该把生成掐死。
// withStoreCtx 专门给收尾写库用：客户端一刷新 r.Context() 就取消了，
// 用它写库才不会把 run 永久留在进行中（真实错误文案也会一起丢掉）。
func (s *Server) withStoreCtx(r *http.Request, fn func(ctx context.Context)) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 8*time.Second)
	defer cancel()
	fn(ctx)
}

func workerCtx(r *http.Request, budget time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), budget)
}

// reusableDraft 判断 run 是否属于当前项目且处于待应用草稿态，可被续改复用；
// 进行中 / 已完成 / 已放弃的 run 都不能被当成草稿复用。
func reusableDraft(run *model.Run, projectID string) bool {
	return run != nil && run.ProjectID == projectID && run.Status == "awaiting_apply"
}

// accumulateRequirement 在草稿续改时累积完整意图链：prev 为空时直接用 addition，
// 否则保留首轮要求，新一轮以「追加修改：」追加。
func accumulateRequirement(prev, addition string) string {
	if strings.TrimSpace(prev) == "" {
		return addition
	}
	return strings.TrimSpace(prev) + "\n追加修改：" + addition
}

func session(r *http.Request) string {
	v := r.Header.Get("X-Atoms-Session")
	if v == "" {
		v = r.URL.Query().Get("session")
	}
	return strings.TrimSpace(v)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": message})
}

func decode(r *http.Request, v any) error {
	defer r.Body.Close()
	return json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(v)
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true, "service": "atoms-full"})
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	sid := session(r)
	if sid == "" {
		fail(w, 400, "缺少匿名会话")
		return
	}
	var projects []model.Project
	var err error
	if r.URL.Query().Get("trash") == "1" {
		projects, err = s.Store.ListTrashProjects(r.Context(), sid)
	} else {
		projects, err = s.Store.ListProjects(r.Context(), sid)
	}
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "projects": projects})
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SessionID string `json:"sessionId"`
		Title     string `json:"title"`
	}
	_ = decode(r, &body)
	sid := body.SessionID
	if sid == "" {
		sid = session(r)
	}
	if sid == "" {
		fail(w, 400, "缺少匿名会话")
		return
	}
	p, err := s.Store.CreateProject(r.Context(), sid, body.Title)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "project": p})
}

func (s *Server) requireProject(w http.ResponseWriter, r *http.Request) (*model.Project, bool) {
	sid := session(r)
	if sid == "" {
		fail(w, 401, "缺少匿名会话")
		return nil, false
	}
	p, err := s.Store.GetProject(r.Context(), chi.URLParam(r, "id"), sid)
	if err != nil {
		fail(w, 500, err.Error())
		return nil, false
	}
	if p == nil {
		fail(w, 404, "项目不存在或无权访问")
		return nil, false
	}
	return p, true
}

func (s *Server) getProject(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireProject(w, r)
	if !ok {
		return
	}
	ws, err := s.Store.GetWorkspace(r.Context(), p.ID, session(r))
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "workspace": ws})
}

func writeSSE(w http.ResponseWriter, event string, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func sseHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
}

type sseStream struct {
	mu sync.Mutex
	w  http.ResponseWriter
}

func newSSEStream(w http.ResponseWriter) *sseStream {
	return &sseStream{w: w}
}

func (s *sseStream) emit(event string, payload any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	writeSSE(s.w, event, payload)
}

func (s *sseStream) ping() {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = fmt.Fprintf(s.w, ": ping\n\n")
	if f, ok := s.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *sseStream) heartbeat(stop <-chan struct{}) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			s.ping()
		}
	}
}

func (s *Server) generate(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireProject(w, r)
	if !ok {
		return
	}
	var body struct {
		Requirement string `json:"requirement"`
	}
	if err := decode(r, &body); err != nil {
		fail(w, 400, "请求体不是合法 JSON")
		return
	}
	req := strings.TrimSpace(body.Requirement)
	if req == "" {
		fail(w, 400, "需求不能为空")
		return
	}
	if len([]rune(req)) > 2000 {
		fail(w, 400, "需求过长，控制在 2000 字以内")
		return
	}
	// 意图闸门：没识别到新建/修改就返回引导，不建 run、不生成应用。
	in := s.resolveIntent(r, p, req)
	if in.Action == intent.ActionClarify {
		clarifyIntent(w, r, s, p.ID, req, in)
		return
	}

	sseHeaders(w)
	stream := newSSEStream(w)
	stopHeartbeat := make(chan struct{})
	defer close(stopHeartbeat)
	go stream.heartbeat(stopHeartbeat)
	stream.emit("intent", in)

	// 这句话其实是在调工具：直接执行并把结果当作回答，不生成应用，也不抢生成锁。
	if in.Action == intent.ActionTool {
		_, _ = s.Store.AppendMessage(r.Context(), p.ID, "user", "text", map[string]any{"text": req})
		if s.runToolIntent(r, stream, p.ID, in) {
			stream.emit("done", map[string]any{"ok": true, "intent": in.Kind})
			return
		}
	}

	if err := s.begin(r.Context(), p.ID); err != nil {
		stream.emit("error", map[string]any{"message": err.Error()})
		stream.emit("done", map[string]any{"ok": false})
		return
	}
	defer s.end(p.ID)

	run, err := s.Store.CreateRun(r.Context(), p.ID, req)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	defer s.finalizeRun(run.ID)
	defer s.keepRunAlive(run.ID)()
	_ = s.Store.SetRunIntent(r.Context(), run.ID, in, in.Skill)
	_ = s.Store.AppendRunStep(r.Context(), run.ID, "plan", "已识别意图："+in.Label, 0, 0)
	_, _ = s.Store.AppendMessage(r.Context(), p.ID, "user", "text", map[string]any{"text": req})
	emitter := stream.emit

	worker, cancel := workerCtx(r, 20*time.Minute)
	defer cancel()
	err = s.Graph.Invoke(worker, run.ID, emitter, req)
	if info, interrupted := compose.ExtractInterruptInfo(err); interrupted {
		interruptID := ""
		if len(info.InterruptContexts) > 0 {
			interruptID = info.InterruptContexts[0].ID
		}
		var plan any
		s.withStoreCtx(r, func(ctx context.Context) {
			_ = s.Store.SetRunInterrupt(ctx, run.ID, interruptID)
			_ = s.Store.SetRunStatus(ctx, run.ID, "awaiting_confirm", "")
			// 方案也要从库里读回来：客户端断开时内存里的 plan 不可靠。
			if latest, _ := s.Store.GetRun(ctx, run.ID); latest != nil && latest.Plan != nil {
				plan = latest.Plan
			}
		})
		stream.emit("awaiting_confirm", map[string]any{"runId": run.ID, "plan": plan})
		stream.emit("done", map[string]any{"ok": true, "awaiting": true, "stage": "plan"})
		return
	}
	if err != nil {
		s.withStoreCtx(r, func(ctx context.Context) {
			_ = s.Store.AppendRunStep(ctx, run.ID, "error", err.Error(), 0, 0)
			_ = s.Store.SetRunStatus(ctx, run.ID, "error", err.Error())
			_, _ = s.Store.AppendMessage(ctx, p.ID, "assistant", "error", map[string]any{"message": err.Error()})
		})
		stream.emit("error", map[string]any{"message": err.Error()})
		stream.emit("done", map[string]any{"ok": false})
		return
	}
	stream.emit("done", map[string]any{"ok": true})
}

func (s *Server) revise(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireProject(w, r)
	if !ok {
		return
	}
	var body struct {
		Requirement string `json:"requirement"`
		RunID       string `json:"runId"`
	}
	if err := decode(r, &body); err != nil {
		fail(w, 400, "请求体不是合法 JSON")
		return
	}
	req := strings.TrimSpace(body.Requirement)
	if req == "" {
		fail(w, 400, "修改要求不能为空")
		return
	}
	if len([]rune(req)) > 2000 {
		fail(w, 400, "修改要求过长，控制在 2000 字以内")
		return
	}
	if p.CurrentVersionID == "" {
		fail(w, 409, "这个项目还没有版本，请先用生成接口创建第一版")
		return
	}
	prev, err := s.Store.GetVersion(r.Context(), p.ID, p.CurrentVersionID)
	if err != nil || prev == nil {
		fail(w, 500, "读取上一版失败")
		return
	}
	// 意图闸门：一句话既不是在改、也不是在建，就别把上一版改坏，先让用户说清楚。
	in := s.resolveIntent(r, p, req)
	if in.Action == intent.ActionClarify {
		clarifyIntent(w, r, s, p.ID, req, in)
		return
	}
	if in.Action != intent.ActionRevise {
		// 修改接口只做修改：模型说这不是在改，就引导用户重说，不要顺手新建一版。
		in.Action = intent.ActionClarify
		clarifyIntent(w, r, s, p.ID, req, in)
		return
	}

	// 草稿复用：显式传 runId 指向待应用草稿，或项目里已有 awaiting_apply 草稿时自动续上。
	// 复用不新建 run、不换版本；补丁在上一轮草稿 candidate 上继续改，diff 仍相对线上版本。
	var draftRun *model.Run
	if body.RunID != "" {
		if candidate, gerr := s.Store.GetRun(r.Context(), body.RunID); gerr == nil && reusableDraft(candidate, p.ID) {
			draftRun = candidate
		}
	}
	if draftRun == nil {
		if latest, lerr := s.Store.LatestPendingRun(r.Context(), p.ID); lerr == nil && reusableDraft(latest, p.ID) {
			draftRun = latest
		}
	}
	reusedDraft := draftRun != nil

	sseHeaders(w)
	stream := newSSEStream(w)
	stopHeartbeat := make(chan struct{})
	defer close(stopHeartbeat)
	go stream.heartbeat(stopHeartbeat)
	stream.emit("intent", in)

	// 只问一句算数/时间时不改版本，也不占生成锁。
	if in.Action == intent.ActionTool {
		_, _ = s.Store.AppendMessage(r.Context(), p.ID, "user", "text", map[string]any{"text": req})
		if s.runToolIntent(r, stream, p.ID, in) {
			stream.emit("done", map[string]any{"ok": true, "intent": in.Kind})
			return
		}
	}

	if err := s.begin(r.Context(), p.ID); err != nil {
		stream.emit("error", map[string]any{"message": err.Error()})
		stream.emit("done", map[string]any{"ok": false})
		return
	}
	defer s.end(p.ID)

	var run *model.Run
	requirementChain := req
	if reusedDraft {
		// 复用草稿：累积完整意图链，保留首轮要求，新一轮以「追加修改：」追加。
		run = draftRun
		requirementChain = accumulateRequirement(run.Requirement, req)
		_ = s.Store.SetRunRequirement(r.Context(), run.ID, requirementChain)
		_ = s.Store.SetRunIntent(r.Context(), run.ID, in, in.Skill)
		_ = s.Store.AppendRunStep(r.Context(), run.ID, "apply", "继续修改草稿："+in.Label, 0, 0)
		_, _ = s.Store.AppendMessage(r.Context(), p.ID, "user", "text", map[string]any{"text": req})
	} else {
		plan := prev.Plan
		plan.Summary = truncateRunes(req, 80)
		if plan.Skill == "" {
			plan.Skill = in.Skill
		}
		run, err = s.Store.CreateRunMode(r.Context(), p.ID, req, "patch")
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		_ = s.Store.SetRunPlan(r.Context(), run.ID, plan, "patching")
		_ = s.Store.SetRunIntent(r.Context(), run.ID, in, in.Skill)
		_ = s.Store.AppendRunStep(r.Context(), run.ID, "apply", "已识别修改意图："+in.Label, 0, 0)
		_, _ = s.Store.AppendMessage(r.Context(), p.ID, "user", "text", map[string]any{"text": req})
	}
	defer s.finalizeRun(run.ID)
	defer s.keepRunAlive(run.ID)()

	// 补丁链路要和生成一样扛住客户端断开：刷新页面不该把正在跑的修改杀掉。
	worker, cancel := workerCtx(r, 20*time.Minute)
	defer cancel()
	err = s.PatchGraph.Invoke(worker, run.ID, stream.emit, requirementChain)
	if info, interrupted := compose.ExtractInterruptInfo(err); interrupted {
		id := ""
		if len(info.InterruptContexts) > 0 {
			id = info.InterruptContexts[0].ID
		}
		s.withStoreCtx(r, func(ctx context.Context) {
			_ = s.Store.SetRunStatus(ctx, run.ID, "awaiting_apply", "")
			emitRunDiff(ctx, s.Store, run.ID, id, stream.emit)
		})
		stream.emit("done", map[string]any{"ok": true, "awaiting": true, "stage": "diff"})
		return
	}
	if err != nil {
		s.withStoreCtx(r, func(ctx context.Context) {
			_ = s.Store.AppendRunStep(ctx, run.ID, "error", err.Error(), 0, 0)
			_ = s.Store.SetRunStatus(ctx, run.ID, "error", err.Error())
			_, _ = s.Store.AppendMessage(ctx, p.ID, "assistant", "error", map[string]any{"message": err.Error()})
		})
		stream.emit("error", map[string]any{"message": err.Error()})
		stream.emit("done", map[string]any{"ok": false})
		return
	}
	stream.emit("done", map[string]any{"ok": true})
}

func emitRunDiff(ctx context.Context, st *store.Store, runIDValue, interruptID string, emit func(string, any)) {
	html, strategy, note, diffRaw, err := st.GetRunCandidate(ctx, runIDValue)
	if err != nil {
		emit("error", map[string]any{"message": "读取候选版本失败：" + err.Error()})
		return
	}
	var hunks any = []any{}
	if len(diffRaw) > 0 {
		var parsed any
		if err := json.Unmarshal(diffRaw, &parsed); err == nil && parsed != nil {
			hunks = parsed
		}
	}
	projectID := ""
	rounds := 1
	if run, err := st.GetRun(ctx, runIDValue); err == nil && run != nil {
		projectID = run.ProjectID
		// 草稿轮次：首轮 1，每追加一轮「追加修改：」加 1。
		rounds = strings.Count(run.Requirement, "追加修改：") + 1
	}
	payload := map[string]any{
		"runId":     runIDValue,
		"mode":      strategy,
		"note":      note,
		"hunks":     hunks,
		"chars":     len(html),
		"interrupt": interruptID,
		"rounds":    rounds,
	}
	if html != "" && projectID != "" {
		payload["previewHtml"] = shim.Preview(html, projectID)
	}
	emit("diff", payload)
	emit("awaiting_apply", payload)
}

// pending 返回项目里还没确认的补丁或方案，供前端刷新后恢复。
func (s *Server) pending(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireProject(w, r)
	if !ok {
		return
	}
	// 卡在进行中超过 15 分钟的 run 就地兜底成 error，避免前端无限等待；
	// 标记后同一次响应就会带出 error 字段。写库用独立短超时 ctx。
	if latest, _ := s.Store.LatestRun(r.Context(), p.ID); latest != nil {
		if active, _ := s.Store.IsRunActive(r.Context(), latest.ID); active && time.Since(latest.UpdatedAt) > 15*time.Minute {
			bgCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = s.Store.MarkRunError(bgCtx, latest.ID, "生成中断：上游模型长时间没有返回内容。点重试即可")
			cancel()
		}
	}
	run, err := s.Store.LatestPendingRun(r.Context(), p.ID)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if run == nil {
		writeJSON(w, 200, map[string]any{"ok": true, "run": nil})
		return
	}
	payload := map[string]any{
		"runId":       run.ID,
		"status":      run.Status,
		"mode":        run.Mode,
		"strategy":    "",
		"note":        "",
		"plan":        run.Plan,
		"hunks":       []any{},
		"intent":      run.Intent,
		"steps":       run.Steps,
		"error":       run.Error,
		"requirement": run.Requirement,
		"rounds":      1,
	}
	if run.Status == "awaiting_apply" {
		html, strategy, note, diffRaw, gerr := s.Store.GetRunCandidate(r.Context(), run.ID)
		if gerr != nil {
			fail(w, 500, gerr.Error())
			return
		}
		payload["strategy"] = strategy
		payload["note"] = note
		payload["rounds"] = strings.Count(run.Requirement, "追加修改：") + 1
		delete(payload, "mode")
		payload["mode"] = strategy
		if len(diffRaw) > 0 {
			var hunks any
			if err := json.Unmarshal(diffRaw, &hunks); err == nil && hunks != nil {
				payload["hunks"] = hunks
			}
		}
		if html != "" {
			payload["previewHtml"] = shim.Preview(html, p.ID)
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true, "run": payload})
}

func (s *Server) discard(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireProject(w, r)
	if !ok {
		return
	}
	var body struct {
		RunID string `json:"runId"`
	}
	_ = decode(r, &body)
	run, err := s.Store.GetRun(r.Context(), body.RunID)
	if err != nil || run == nil || run.ProjectID != p.ID {
		fail(w, 404, "任务不存在")
		return
	}
	if run.Status == "done" {
		fail(w, 409, "该任务已完成，无需放弃")
		return
	}
	// 只有真正待确认的方案 / 待应用的补丁才允许放弃；进行中、已完成、已放弃的 run 一律拒绝，
	// 避免误触、重复请求或竞态把正在跑的任务清掉。
	if run.Status != "awaiting_apply" && run.Status != "awaiting_confirm" {
		fail(w, 409, "当前状态不允许放弃这个修改")
		return
	}
	// 收尾写库走独立 ctx：客户端一刷新 / 断连 r.Context() 就取消，
	// 用它写库会把「已放弃」状态和消息一起丢掉，run 永久挂在待确认态。
	s.withStoreCtx(r, func(ctx context.Context) {
		_ = s.Store.SetRunStatus(ctx, run.ID, "discarded", "")
		_ = s.Store.Delete(ctx, run.ID)
		_, _ = s.Store.AppendMessage(ctx, p.ID, "assistant", "text", map[string]any{"text": "已放弃这次修改，版本没有变化。"})
	})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func truncateRunes(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit]) + "…"
}

// keepRunAlive 在生成/修改的整个生命周期里每 45 秒刷新一次 run 的 updated_at。
// 上游模型可能几分钟不吐一个字，没有这个心跳，pending 会以为任务不存在。
func (s *Server) keepRunAlive(runID string) func() {
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(45 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = s.Store.TouchRun(ctx, runID)
				cancel()
			}
		}
	}()
	return func() { close(done) }
}

func (s *Server) resume(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireProject(w, r)
	if !ok {
		return
	}
	var body struct {
		RunID string      `json:"runId"`
		Plan  *model.Plan `json:"plan"`
	}
	if err := decode(r, &body); err != nil {
		fail(w, 400, "请求体不是合法 JSON")
		return
	}
	run, err := s.Store.GetRun(r.Context(), body.RunID)
	if err != nil || run == nil || run.ProjectID != p.ID {
		fail(w, 404, "生成任务不存在")
		return
	}
	if run.Status == "done" {
		fail(w, 409, "该任务已完成")
		return
	}
	if run.Status == "discarded" {
		fail(w, 409, "该修改已放弃")
		return
	}
	defer s.finalizeRun(run.ID)
	defer s.keepRunAlive(run.ID)()
	if run.Mode == "patch" {
		s.resumePatch(w, r, p, run)
		return
	}
	if err := s.begin(r.Context(), p.ID); err != nil {
		fail(w, 429, err.Error())
		return
	}
	defer s.end(p.ID)

	plan := run.Plan
	if body.Plan != nil {
		plan = body.Plan
		if plan.Title == "" {
			plan.Title = "未命名应用"
		}
		_ = s.Store.SetRunPlan(r.Context(), run.ID, *plan, "generating")
		_ = s.Store.UpdateProjectTitle(r.Context(), p.ID, plan.Title)
	} else if plan != nil {
		_ = s.Store.SetRunPlan(r.Context(), run.ID, *plan, "generating")
	} else {
		fail(w, 400, "缺少方案")
		return
	}
	sseHeaders(w)
	stream := newSSEStream(w)
	stopHeartbeat := make(chan struct{})
	defer close(stopHeartbeat)
	go stream.heartbeat(stopHeartbeat)
	emitter := stream.emit
	worker, cancel := workerCtx(r, 20*time.Minute)
	defer cancel()
	err = s.Graph.Resume(worker, run.ID, emitter, run.Requirement)
	if err != nil {
		if info, interrupted := compose.ExtractInterruptInfo(err); interrupted {
			id := ""
			if len(info.InterruptContexts) > 0 {
				id = info.InterruptContexts[0].ID
			}
			s.withStoreCtx(r, func(ctx context.Context) {
				_ = s.Store.SetRunInterrupt(ctx, run.ID, id)
				_ = s.Store.SetRunStatus(ctx, run.ID, "awaiting_confirm", "")
			})
			stream.emit("awaiting_confirm", map[string]any{"runId": run.ID, "plan": run.Plan})
			stream.emit("done", map[string]any{"ok": true, "awaiting": true, "stage": "plan"})
			return
		}
		s.withStoreCtx(r, func(ctx context.Context) {
			_ = s.Store.AppendRunStep(ctx, run.ID, "error", err.Error(), 0, 0)
			_ = s.Store.SetRunStatus(ctx, run.ID, "error", err.Error())
			_, _ = s.Store.AppendMessage(ctx, p.ID, "assistant", "error", map[string]any{"message": err.Error()})
		})
		stream.emit("error", map[string]any{"message": err.Error()})
		stream.emit("done", map[string]any{"ok": false})
		return
	}
	stream.emit("done", map[string]any{"ok": true})
}

// resumePatch 应用已确认的补丁：把候选版本落成一个新版本。
func (s *Server) resumePatch(w http.ResponseWriter, r *http.Request, p *model.Project, run *model.Run) {
	if run.Status != "awaiting_apply" && run.Status != "applying" {
		fail(w, 409, "该修改不在待确认状态")
		return
	}
	if err := s.begin(r.Context(), p.ID); err != nil {
		fail(w, 429, err.Error())
		return
	}
	defer s.end(p.ID)
	defer s.finalizeRun(run.ID)
	defer s.keepRunAlive(run.ID)()

	_ = s.Store.SetRunStatus(r.Context(), run.ID, "applying", "")
	sseHeaders(w)
	stream := newSSEStream(w)
	stopHeartbeat := make(chan struct{})
	defer close(stopHeartbeat)
	go stream.heartbeat(stopHeartbeat)

	worker, cancel := workerCtx(r, 20*time.Minute)
	defer cancel()
	err := s.PatchGraph.Resume(worker, run.ID, stream.emit, run.Requirement)
	if err != nil {
		if info, interrupted := compose.ExtractInterruptInfo(err); interrupted {
			id := ""
			if len(info.InterruptContexts) > 0 {
				id = info.InterruptContexts[0].ID
			}
			s.withStoreCtx(r, func(ctx context.Context) {
				_ = s.Store.SetRunStatus(ctx, run.ID, "awaiting_apply", "")
				emitRunDiff(ctx, s.Store, run.ID, id, stream.emit)
			})
			stream.emit("done", map[string]any{"ok": true, "awaiting": true, "stage": "diff"})
			return
		}
		s.withStoreCtx(r, func(ctx context.Context) {
			_ = s.Store.AppendRunStep(ctx, run.ID, "error", err.Error(), 0, 0)
			_ = s.Store.SetRunStatus(ctx, run.ID, "error", err.Error())
			_, _ = s.Store.AppendMessage(ctx, p.ID, "assistant", "error", map[string]any{"message": err.Error()})
		})
		stream.emit("error", map[string]any{"message": err.Error()})
		stream.emit("done", map[string]any{"ok": false})
		return
	}
	stream.emit("done", map[string]any{"ok": true})
}

// restoreVersion 从历史版本恢复出一个新版本（旧版本恢复能力，路由迁到 /versions/restore）。
func (s *Server) restoreVersion(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireProject(w, r)
	if !ok {
		return
	}
	var body struct {
		VersionID string `json:"versionId"`
	}
	_ = decode(r, &body)
	v, err := s.Store.RestoreVersion(r.Context(), p.ID, body.VersionID)
	if err != nil || v == nil {
		fail(w, 404, "版本不存在")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "version": v})
}

// deleteProject 软删项目：正在生成时拒绝（409），成功返回 {"ok":true}。
func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireProject(w, r)
	if !ok {
		return
	}
	n, err := s.Store.CountActiveRuns(r.Context(), p.ID)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if n > 0 {
		fail(w, 409, "项目正在生成中，等任务结束后再删除")
		return
	}
	if err := s.Store.SoftDeleteProject(r.Context(), p.ID); err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// restoreProject 从回收站恢复项目：清空 deleted_at。
func (s *Server) restoreProject(w http.ResponseWriter, r *http.Request) {
	sid := session(r)
	if sid == "" {
		fail(w, 401, "缺少匿名会话")
		return
	}
	p, err := s.Store.GetProjectForSession(r.Context(), chi.URLParam(r, "id"), sid)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if p == nil {
		fail(w, 404, "项目不存在或无权访问")
		return
	}
	if err := s.Store.RestoreProject(r.Context(), p.ID); err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// purgeProject 物理删除项目及其全部子数据（回收站里的项目可彻底清除）。
func (s *Server) purgeProject(w http.ResponseWriter, r *http.Request) {
	sid := session(r)
	if sid == "" {
		fail(w, 401, "缺少匿名会话")
		return
	}
	p, err := s.Store.GetProjectForSession(r.Context(), chi.URLParam(r, "id"), sid)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if p == nil {
		fail(w, 404, "项目不存在或无权访问")
		return
	}
	if err := s.Store.PurgeProject(r.Context(), p.ID); err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) publish(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireProject(w, r)
	if !ok {
		return
	}
	var body struct {
		VersionID string `json:"versionId"`
	}
	_ = decode(r, &body)
	slug, v, err := s.Store.Publish(r.Context(), p.ID, body.VersionID)
	if err != nil || v == nil {
		fail(w, 500, "发布失败："+fmt.Sprint(err))
		return
	}
	base := s.PublicBaseURL
	if base == "" {
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	writeJSON(w, 200, map[string]any{"ok": true, "slug": slug, "versionId": v.ID, "url": base + "/p/" + slug})
}

func (s *Server) published(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	p, err := s.Store.GetProjectBySlug(r.Context(), slug)
	if err != nil || p == nil {
		http.NotFound(w, r)
		return
	}
	versionID := p.PublishedVersionID
	if versionID == "" {
		versionID = p.CurrentVersionID
	}
	v, err := s.Store.GetVersion(r.Context(), p.ID, versionID)
	if err != nil || v == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", shim.CSPHeader(true))
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = io.WriteString(w, shim.Published(v.HTML, slug))
}

var collectionRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

func (s *Server) projectRecords(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireProject(w, r)
	if !ok {
		return
	}
	s.handleRecords(w, r, p.ID, true)
}

func (s *Server) appRecords(w http.ResponseWriter, r *http.Request) {
	p, err := s.Store.GetProjectBySlug(r.Context(), chi.URLParam(r, "slug"))
	if err != nil || p == nil {
		fail(w, 404, "应用不存在")
		return
	}
	s.handleRecords(w, r, p.ID, false)
}

type recordsBody struct {
	Op         string         `json:"op"`
	Collection string         `json:"collection"`
	ID         string         `json:"id"`
	Record     map[string]any `json:"record"`
	Patch      map[string]any `json:"patch"`
}

func (s *Server) handleRecords(w http.ResponseWriter, r *http.Request, projectID string, requireSession bool) {
	var body recordsBody
	if err := decode(r, &body); err != nil {
		fail(w, 400, "请求体不是合法 JSON")
		return
	}
	if !collectionRE.MatchString(body.Collection) {
		fail(w, 400, "集合名不合法")
		return
	}
	switch body.Op {
	case "list":
		rows, err := s.Store.ListRecords(r.Context(), projectID, body.Collection)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "data": rows})
	case "create":
		if len(body.Record) == 0 {
			fail(w, 400, "记录不能为空")
			return
		}
		if b, _ := json.Marshal(body.Record); len(b) > 32*1024 {
			fail(w, 413, "单条记录超过 32KB")
			return
		}
		row, err := s.Store.CreateRecord(r.Context(), projectID, body.Collection, body.Record)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "data": row})
	case "update":
		if body.ID == "" || len(body.Patch) == 0 {
			fail(w, 400, "缺少 id 或 patch")
			return
		}
		row, err := s.Store.UpdateRecord(r.Context(), projectID, body.Collection, body.ID, body.Patch)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		if row == nil {
			fail(w, 404, "记录不存在")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "data": row})
	case "remove":
		if body.ID == "" {
			fail(w, 400, "缺少 id")
			return
		}
		ok, err := s.Store.DeleteRecord(r.Context(), projectID, body.Collection, body.ID)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "data": ok})
	default:
		fail(w, 400, "未知操作")
	}
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/")
	if path == "" {
		path = "index.html"
	}
	file := filepath.Join(s.WebRoot, filepath.Clean(path))
	if !strings.HasPrefix(file, filepath.Clean(s.WebRoot)) {
		http.NotFound(w, r)
		return
	}
	if st, err := os.Stat(file); err == nil && !st.IsDir() {
		if strings.HasPrefix(path, "_next/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		http.ServeFile(w, r, file)
		return
	}
	notFound := filepath.Join(s.WebRoot, "404.html")
	if data, err := os.ReadFile(notFound); err == nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(404)
		_, _ = w.Write(data)
		return
	}
	http.NotFound(w, r)
}
