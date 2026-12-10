package store

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"atoms-full/internal/model"
)

type Store struct {
	pool *pgxpool.Pool
}

func New(ctx context.Context, url string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = 4
	cfg.MinConns = 0
	cfg.MaxConnIdleTime = 5 * time.Minute
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Close() { s.pool.Close() }

func (s *Store) Migrate(ctx context.Context) error {
	schema := `
CREATE TABLE IF NOT EXISTS projects (
  id text PRIMARY KEY,
  session_id text NOT NULL,
  title text NOT NULL,
  current_version_id text,
  published_slug text UNIQUE,
  published_version_id text,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS projects_session_idx ON projects(session_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS versions (
  id text PRIMARY KEY,
  project_id text NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  seq int NOT NULL,
  parent_id text,
  plan jsonb NOT NULL,
  html text NOT NULL,
  summary text NOT NULL DEFAULT '',
  model text NOT NULL DEFAULT '',
  chars int NOT NULL DEFAULT 0,
  status text NOT NULL DEFAULT 'ready',
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE(project_id, seq)
);
CREATE INDEX IF NOT EXISTS versions_project_idx ON versions(project_id, seq DESC);

CREATE TABLE IF NOT EXISTS messages (
  id text PRIMARY KEY,
  project_id text NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  role text NOT NULL,
  type text NOT NULL,
  payload jsonb NOT NULL DEFAULT '{}',
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS messages_project_idx ON messages(project_id, created_at ASC);

CREATE TABLE IF NOT EXISTS records (
  id text PRIMARY KEY,
  project_id text NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  collection text NOT NULL,
  data jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS records_project_collection_idx ON records(project_id, collection, created_at ASC);

CREATE TABLE IF NOT EXISTS runs (
  id text PRIMARY KEY,
  project_id text NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  requirement text NOT NULL,
  plan jsonb,
  status text NOT NULL,
  error text NOT NULL DEFAULT '',
  interrupt_id text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS runs_project_idx ON runs(project_id, created_at DESC);

CREATE TABLE IF NOT EXISTS checkpoints (
  id text PRIMARY KEY,
  value bytea NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS tool_calls (
  id text PRIMARY KEY,
  project_id text NOT NULL DEFAULT '',
  tool text NOT NULL,
  args jsonb,
  ok boolean NOT NULL DEFAULT false,
  result text NOT NULL DEFAULT '',
  error text NOT NULL DEFAULT '',
  ms integer NOT NULL DEFAULT 0,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS tool_calls_project_idx ON tool_calls(project_id, created_at DESC);
ALTER TABLE runs ADD COLUMN IF NOT EXISTS intent jsonb;
ALTER TABLE runs ADD COLUMN IF NOT EXISTS skill text NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN IF NOT EXISTS mode text NOT NULL DEFAULT 'create';
ALTER TABLE runs ADD COLUMN IF NOT EXISTS strategy text NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN IF NOT EXISTS candidate_html text NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN IF NOT EXISTS diff jsonb;
ALTER TABLE runs ADD COLUMN IF NOT EXISTS note text NOT NULL DEFAULT '';
-- 运行时步骤：刷新页面后要把「识别意图 / 正在定位代码」这类过程信息恢复回来。
ALTER TABLE runs ADD COLUMN IF NOT EXISTS steps jsonb NOT NULL DEFAULT '[]'::jsonb;
-- 回收站：软删除 3 天后由后台任务物理清除。
ALTER TABLE projects ADD COLUMN IF NOT EXISTS deleted_at timestamptz;
CREATE INDEX IF NOT EXISTS projects_trash_idx ON projects(session_id, deleted_at DESC) WHERE deleted_at IS NOT NULL;
`
	_, err := s.pool.Exec(ctx, schema)
	return err
}

func newID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

func newSlug() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	s := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:]))
	if len(s) > 10 {
		s = s[:10]
	}
	return s
}

func jsonArg(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func scanProject(row pgx.Row) (*model.Project, error) {
	var p model.Project
	err := row.Scan(&p.ID, &p.SessionID, &p.Title, &p.CurrentVersionID, &p.PublishedSlug, &p.PublishedVersionID, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) CreateProject(ctx context.Context, sessionID, title string) (*model.Project, error) {
	id := newID("p")
	if strings.TrimSpace(title) == "" {
		title = "未命名应用"
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO projects (id, session_id, title) VALUES ($1,$2,$3)`, id, sessionID, title)
	if err != nil {
		return nil, err
	}
	return s.GetProjectByID(ctx, id)
}

func (s *Store) GetProjectByID(ctx context.Context, id string) (*model.Project, error) {
	return scanProject(s.pool.QueryRow(ctx, `SELECT id, session_id, title, coalesce(current_version_id,''), coalesce(published_slug,''), coalesce(published_version_id,''), created_at, updated_at FROM projects WHERE id=$1 AND deleted_at IS NULL`, id))
}

func (s *Store) GetProject(ctx context.Context, id, sessionID string) (*model.Project, error) {
	p, err := s.GetProjectByID(ctx, id)
	if err != nil || p == nil {
		return p, err
	}
	if sessionID == "" || p.SessionID != sessionID {
		return nil, nil
	}
	return p, nil
}

// GetProjectForSession 按 id + 会话取项目，不排除回收站项目，供恢复 / 物理删除使用。
func (s *Store) GetProjectForSession(ctx context.Context, id, sessionID string) (*model.Project, error) {
	return scanProject(s.pool.QueryRow(ctx, `SELECT id, session_id, title, coalesce(current_version_id,''), coalesce(published_slug,''), coalesce(published_version_id,''), created_at, updated_at FROM projects WHERE id=$1 AND session_id=$2`, id, sessionID))
}

func (s *Store) GetProjectBySlug(ctx context.Context, slug string) (*model.Project, error) {
	return scanProject(s.pool.QueryRow(ctx, `SELECT id, session_id, title, coalesce(current_version_id,''), coalesce(published_slug,''), coalesce(published_version_id,''), created_at, updated_at FROM projects WHERE published_slug=$1 AND deleted_at IS NULL`, slug))
}

func (s *Store) ListProjects(ctx context.Context, sessionID string) ([]model.Project, error) {
	rows, err := s.pool.Query(ctx, `
SELECT p.id, p.session_id, p.title, coalesce(p.current_version_id,''), coalesce(p.published_slug,''), coalesce(p.published_version_id,''), p.created_at, p.updated_at,
       (SELECT count(*) FROM versions v WHERE v.project_id=p.id)
FROM projects p WHERE p.session_id=$1 AND p.deleted_at IS NULL ORDER BY p.updated_at DESC LIMIT 50`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Project{}
	for rows.Next() {
		var p model.Project
		if err := rows.Scan(&p.ID, &p.SessionID, &p.Title, &p.CurrentVersionID, &p.PublishedSlug, &p.PublishedVersionID, &p.CreatedAt, &p.UpdatedAt, &p.VersionCount); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) UpdateProjectTitle(ctx context.Context, id, title string) error {
	_, err := s.pool.Exec(ctx, `UPDATE projects SET title=$2, updated_at=now() WHERE id=$1 AND title <> $2`, id, title)
	return err
}

func (s *Store) CreateVersion(ctx context.Context, projectID string, plan model.Plan, html, summary, modelName string) (*model.Version, error) {
	id := newID("v")
	var seq int
	var createdAt time.Time
	err := s.pool.QueryRow(ctx, `
INSERT INTO versions (id, project_id, seq, plan, html, summary, model, chars, status)
VALUES ($1,$2,(SELECT coalesce(max(seq),0)+1 FROM versions WHERE project_id=$2),$3::jsonb,$4,$5,$6,$7,'ready')
RETURNING seq, created_at`, id, projectID, jsonArg(plan), html, summary, modelName, len(html)).Scan(&seq, &createdAt)
	if err != nil {
		return nil, err
	}
	_, err = s.pool.Exec(ctx, `UPDATE projects SET current_version_id=$2, updated_at=now() WHERE id=$1`, projectID, id)
	if err != nil {
		return nil, err
	}
	return &model.Version{ID: id, ProjectID: projectID, Seq: seq, Plan: plan, HTML: html, Summary: summary, Model: modelName, Chars: len(html), Status: "ready", CreatedAt: createdAt}, nil
}

// Lines 按「已完成的代码行」算：换行数 + 1，空内容算 0。
func Lines(html string) int {
	if strings.TrimSpace(html) == "" {
		return 0
	}
	return strings.Count(html, "\n") + 1
}

func (s *Store) GetVersion(ctx context.Context, projectID, versionID string) (*model.Version, error) {
	var v model.Version
	var planRaw []byte
	err := s.pool.QueryRow(ctx, `SELECT id, project_id, seq, coalesce(parent_id,''), plan, html, summary, model, chars, status, created_at FROM versions WHERE project_id=$1 AND id=$2`, projectID, versionID).
		Scan(&v.ID, &v.ProjectID, &v.Seq, &v.ParentID, &planRaw, &v.HTML, &v.Summary, &v.Model, &v.Chars, &v.Status, &v.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(planRaw, &v.Plan); err != nil {
		return nil, err
	}
	v.Lines = Lines(v.HTML)
	return &v, nil
}

func (s *Store) ListVersions(ctx context.Context, projectID string) ([]model.Version, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, project_id, seq, coalesce(parent_id,''), plan, html, summary, model, chars, status, created_at FROM versions WHERE project_id=$1 ORDER BY seq DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Version{}
	for rows.Next() {
		var v model.Version
		var planRaw []byte
		if err := rows.Scan(&v.ID, &v.ProjectID, &v.Seq, &v.ParentID, &planRaw, &v.HTML, &v.Summary, &v.Model, &v.Chars, &v.Status, &v.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(planRaw, &v.Plan)
		v.Lines = Lines(v.HTML)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) RestoreVersion(ctx context.Context, projectID, versionID string) (*model.Version, error) {
	old, err := s.GetVersion(ctx, projectID, versionID)
	if err != nil || old == nil {
		return nil, err
	}
	id := newID("v")
	var seq int
	var createdAt time.Time
	err = s.pool.QueryRow(ctx, `
INSERT INTO versions (id, project_id, seq, parent_id, plan, html, summary, model, chars, status)
VALUES ($1,$2,(SELECT coalesce(max(seq),0)+1 FROM versions WHERE project_id=$2),$3,$4::jsonb,$5,$6,$7,$8,'ready')
RETURNING seq, created_at`, id, projectID, old.ID, jsonArg(old.Plan), old.HTML, fmt.Sprintf("恢复 v%d", old.Seq), old.Model, old.Chars).Scan(&seq, &createdAt)
	if err != nil {
		return nil, err
	}
	_, err = s.pool.Exec(ctx, `UPDATE projects SET current_version_id=$2, updated_at=now() WHERE id=$1`, projectID, id)
	if err != nil {
		return nil, err
	}
	return &model.Version{ID: id, ProjectID: projectID, Seq: seq, ParentID: old.ID, Plan: old.Plan, HTML: old.HTML, Summary: fmt.Sprintf("恢复 v%d", old.Seq), Model: old.Model, Chars: old.Chars, Status: "ready", CreatedAt: createdAt}, nil
}

func (s *Store) Publish(ctx context.Context, projectID, versionID string) (string, *model.Version, error) {
	p, err := s.GetProjectByID(ctx, projectID)
	if err != nil || p == nil {
		return "", nil, err
	}
	if versionID == "" {
		versionID = p.CurrentVersionID
	}
	v, err := s.GetVersion(ctx, projectID, versionID)
	if err != nil || v == nil {
		return "", nil, err
	}
	slug := p.PublishedSlug
	if slug == "" {
		for i := 0; i < 5; i++ {
			candidate := newSlug()
			var exists int
			err := s.pool.QueryRow(ctx, `SELECT count(*) FROM projects WHERE published_slug=$1`, candidate).Scan(&exists)
			if err != nil {
				return "", nil, err
			}
			if exists == 0 {
				slug = candidate
				break
			}
		}
		if slug == "" {
			return "", nil, fmt.Errorf("无法生成发布地址")
		}
	}
	_, err = s.pool.Exec(ctx, `UPDATE projects SET published_slug=$2, published_version_id=$3, updated_at=now() WHERE id=$1`, projectID, slug, versionID)
	if err != nil {
		return "", nil, err
	}
	return slug, v, nil
}

func (s *Store) GetWorkspace(ctx context.Context, projectID, sessionID string) (*model.Workspace, error) {
	p, err := s.GetProject(ctx, projectID, sessionID)
	if err != nil || p == nil {
		return nil, err
	}
	versions, err := s.ListVersions(ctx, projectID)
	if err != nil {
		return nil, err
	}
	messages, err := s.ListMessages(ctx, projectID)
	if err != nil {
		return nil, err
	}
	return &model.Workspace{Project: *p, Versions: versions, Messages: messages}, nil
}

func (s *Store) AppendMessage(ctx context.Context, projectID, role, typ string, payload any) (*model.Message, error) {
	id := newID("m")
	var createdAt time.Time
	err := s.pool.QueryRow(ctx, `INSERT INTO messages (id, project_id, role, type, payload) VALUES ($1,$2,$3,$4,$5::jsonb) RETURNING created_at`, id, projectID, role, typ, jsonArg(payload)).Scan(&createdAt)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(payload)
	return &model.Message{ID: id, ProjectID: projectID, Role: role, Type: typ, Payload: raw, CreatedAt: createdAt}, nil
}

func (s *Store) ListMessages(ctx context.Context, projectID string) ([]model.Message, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, project_id, role, type, payload, created_at FROM messages WHERE project_id=$1 ORDER BY created_at ASC LIMIT 200`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Message{}
	for rows.Next() {
		var m model.Message
		var payload []byte
		if err := rows.Scan(&m.ID, &m.ProjectID, &m.Role, &m.Type, &payload, &m.CreatedAt); err != nil {
			return nil, err
		}
		m.Payload = payload
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) CreateRun(ctx context.Context, projectID, requirement string) (*model.Run, error) {
	return s.CreateRunMode(ctx, projectID, requirement, "create")
}

func (s *Store) CreateRunMode(ctx context.Context, projectID, requirement, mode string) (*model.Run, error) {
	id := newID("run")
	if mode == "" {
		mode = "create"
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO runs (id, project_id, requirement, status, mode) VALUES ($1,$2,$3,$4,$5)`, id, projectID, requirement, "planning", mode)
	if err != nil {
		return nil, err
	}
	return s.GetRun(ctx, id)
}

func (s *Store) GetRun(ctx context.Context, id string) (*model.Run, error) {
	var r model.Run
	var planRaw []byte
	err := s.pool.QueryRow(ctx, `SELECT id, project_id, requirement, coalesce(plan,'null'::jsonb), status, error, interrupt_id, mode, created_at, updated_at FROM runs WHERE id=$1`, id).
		Scan(&r.ID, &r.ProjectID, &r.Requirement, &planRaw, &r.Status, &r.Error, &r.InterruptID, &r.Mode, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(planRaw) > 0 && string(planRaw) != "null" {
		var p model.Plan
		if err := json.Unmarshal(planRaw, &p); err == nil {
			r.Plan = &p
		}
	}
	return &r, nil
}

func (s *Store) SetRunPlan(ctx context.Context, id string, plan model.Plan, status string) error {
	_, err := s.pool.Exec(ctx, `UPDATE runs SET plan=$2::jsonb, status=$3, updated_at=now() WHERE id=$1`, id, jsonArg(plan), status)
	return err
}

// SetRunRequirement 覆盖式更新 run 的完整要求链。草稿续改时由调用方先累积好
// 「首轮要求 + 追加修改：…」再写入，保留完整意图链给补丁模型。
func (s *Store) SetRunRequirement(ctx context.Context, id, requirement string) error {
	_, err := s.pool.Exec(ctx, `UPDATE runs SET requirement=$2, updated_at=now() WHERE id=$1`, id, requirement)
	return err
}

func (s *Store) SetRunInterrupt(ctx context.Context, id, interruptID string) error {
	_, err := s.pool.Exec(ctx, `UPDATE runs SET interrupt_id=$2, status='awaiting_confirm', updated_at=now() WHERE id=$1`, id, interruptID)
	return err
}

// SetRunCandidate 暂存待确认的候选版本与 diff，不写入 versions。
// strategy 记录这一版是用补丁块还是整体重写生成的，mode 只表示任务类型。
func (s *Store) SetRunCandidate(ctx context.Context, id, html, strategy, note string, diff any) error {
	if diff == nil {
		diff = []any{}
	}
	_, err := s.pool.Exec(ctx, `UPDATE runs SET candidate_html=$2, diff=$3::jsonb, strategy=$4, note=$5, status='awaiting_apply', updated_at=now() WHERE id=$1`, id, html, jsonArg(diff), strategy, note)
	return err
}

// GetRunCandidate 读取暂存的候选版本、diff 与生成方式。
func (s *Store) GetRunCandidate(ctx context.Context, id string) (html, strategy, note string, diff []byte, err error) {
	var diffRaw []byte
	err = s.pool.QueryRow(ctx, `SELECT candidate_html, strategy, note, coalesce(diff,'[]'::jsonb) FROM runs WHERE id=$1`, id).Scan(&html, &strategy, &note, &diffRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", "", nil, nil
	}
	return html, strategy, note, diffRaw, err
}

func (s *Store) SetRunStatus(ctx context.Context, id, status, errText string) error {
	_, err := s.pool.Exec(ctx, `UPDATE runs SET status=$2, error=$3, updated_at=now() WHERE id=$1`, id, status, errText)
	return err
}

// SetRunIntent 记录这次任务的意图识别结论，方便回溯"为什么走了这条链路"。
func (s *Store) SetRunIntent(ctx context.Context, id string, intentValue any, skill string) error {
	b, _ := json.Marshal(intentValue)
	_, err := s.pool.Exec(ctx, `UPDATE runs SET intent=$2::jsonb, skill=$3, updated_at=now() WHERE id=$1`, id, string(b), skill)
	return err
}

// LogToolCall 记一条工具调用审计。审计失败不影响业务返回。
func (s *Store) LogToolCall(ctx context.Context, projectID, tool, result, errText string, ok bool, ms int) {
	_, _ = s.pool.Exec(ctx, `INSERT INTO tool_calls (id, project_id, tool, ok, result, error, ms)
VALUES ($1,$2,$3,$4,$5,$6,$7)`, newID("tc"), projectID, tool, ok, truncate(result, 2000), truncate(errText, 500), ms)
}

func truncate(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

// activeRunStatuses 是仍在进行中、不能被软删的 run 状态。
var activeRunStatuses = []string{"planning", "generating", "patching", "applying"}

// CountActiveRuns 返回项目里仍在进行中的 run 数量；软删前用它拦截"正在生成"的项目。
func (s *Store) CountActiveRuns(ctx context.Context, projectID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM runs WHERE project_id=$1 AND status = ANY($2)`, projectID, activeRunStatuses).Scan(&n)
	return n, err
}

// AppendRunStep 向 runs.steps 追加一条进度记录（jsonb 数组拼接，绝不覆盖旧步骤）。
// stage 用稳定英文枚举，label 是中文展示文案；at 取服务端 UTC RFC3339；chars/lines 为可选进度。
func (s *Store) AppendRunStep(ctx context.Context, runID, stage, label string, chars, lines int) error {
	step, _ := json.Marshal(model.Step{
		Stage: stage,
		Label: label,
		At:    time.Now().UTC().Format(time.RFC3339),
		Chars: chars,
		Lines: lines,
	})
	_, err := s.pool.Exec(ctx, `UPDATE runs SET steps = steps || $2::jsonb, updated_at=now() WHERE id=$1`, runID, string(step))
	return err
}

// UpsertRunStep 同 stage 的最后一步原地更新（label/chars/lines/at），没有则追加；
// 用于高频进度（如流式写作），避免步骤流被刷爆。
func (s *Store) UpsertRunStep(ctx context.Context, runID, stage, label string, chars, lines int) error {
	var stepsRaw []byte
	err := s.pool.QueryRow(ctx, `SELECT coalesce(steps,'[]'::jsonb) FROM runs WHERE id=$1`, runID).Scan(&stepsRaw)
	if err != nil {
		return err
	}
	var steps []model.Step
	_ = json.Unmarshal(stepsRaw, &steps)
	step := model.Step{Stage: stage, Label: label, At: time.Now().UTC().Format(time.RFC3339), Chars: chars, Lines: lines}
	if n := len(steps); n > 0 && steps[n-1].Stage == stage {
		steps[n-1] = step
	} else {
		steps = append(steps, step)
	}
	b, _ := json.Marshal(steps)
	_, err = s.pool.Exec(ctx, `UPDATE runs SET steps=$2::jsonb, updated_at=now() WHERE id=$1`, runID, string(b))
	return err
}

// TouchRun 刷新 run 的 updated_at。模型思考期间可能十几分钟没有任何步骤写入，
// 不保活的话 pending 会误判成「没有进行中的任务」，前端一刷新进度就白了。
func (s *Store) TouchRun(ctx context.Context, runID string) error {
	_, err := s.pool.Exec(ctx, `UPDATE runs SET updated_at=now() WHERE id=$1 AND status = ANY($2)`, runID, activeRunStatuses)
	return err
}

// IsRunActive 判断 run 是否仍处于进行中状态。
func (s *Store) IsRunActive(ctx context.Context, runID string) (bool, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM runs WHERE id=$1 AND status = ANY($2)`, runID, activeRunStatuses).Scan(&n)
	return n > 0, err
}

// MarkRunError 把 run 置为 error 终态并附可重试提示，同时追加一条 error 步骤。
func (s *Store) MarkRunError(ctx context.Context, runID, message string) error {
	_, err := s.pool.Exec(ctx, `UPDATE runs SET status='error', error=$2, updated_at=now() WHERE id=$1`, runID, message)
	if err != nil {
		return err
	}
	return s.AppendRunStep(ctx, runID, "error", message, 0, 0)
}

// MarkActiveRunsError 批量把进行中的 run 标成 error（启动自愈：重启必然中断这批任务）。
// 返回被标记的条数。
func (s *Store) MarkActiveRunsError(ctx context.Context, message string) (int, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE runs SET status='error', error=$2, updated_at=now() WHERE status = ANY($1)`, activeRunStatuses, message)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// LatestPendingRun 找出项目里还需要前端恢复的任务，用于刷新页面后还原待确认 / 待应用 /
// 进行中 / 失败等状态。判定口径：
//   - awaiting_confirm：方案卡；awaiting_apply：diff 卡；
//   - planning/generating/patching/applying：进行中（5 分钟内有更新才算，避免卡死 run 一直挂着）；
//   - error：失败气泡（5 分钟内的最近一次错误也带出来，超时后不再恢复，避免旧错误反复出现）。
func (s *Store) LatestPendingRun(ctx context.Context, projectID string) (*model.Run, error) {
	var r model.Run
	var planRaw, intentRaw, stepsRaw []byte
	err := s.pool.QueryRow(ctx, `SELECT id, project_id, requirement, coalesce(plan,'null'::jsonb), status, error, interrupt_id, mode, intent, coalesce(steps,'[]'::jsonb), created_at, updated_at
FROM runs WHERE project_id=$1 AND (
  status IN ('awaiting_apply','awaiting_confirm')
  OR (status = ANY($2) AND updated_at > now() - interval '20 minutes')
  OR (status = 'error' AND updated_at > now() - interval '20 minutes')
) ORDER BY created_at DESC LIMIT 1`, projectID, activeRunStatuses).
		Scan(&r.ID, &r.ProjectID, &r.Requirement, &planRaw, &r.Status, &r.Error, &r.InterruptID, &r.Mode, &intentRaw, &stepsRaw, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(planRaw) > 0 && string(planRaw) != "null" {
		var p model.Plan
		if err := json.Unmarshal(planRaw, &p); err == nil {
			r.Plan = &p
		}
	}
	if len(intentRaw) > 0 && string(intentRaw) != "null" {
		r.Intent = intentRaw
	}
	if len(stepsRaw) > 0 {
		_ = json.Unmarshal(stepsRaw, &r.Steps)
	}
	if r.Steps == nil {
		r.Steps = []model.Step{}
	}
	return &r, nil
}

// LatestRun 返回项目最近一次 run（不限状态），pending 用它判断是否卡在进行中需要兜底。
func (s *Store) LatestRun(ctx context.Context, projectID string) (*model.Run, error) {
	var r model.Run
	var planRaw, intentRaw, stepsRaw []byte
	err := s.pool.QueryRow(ctx, `SELECT id, project_id, requirement, coalesce(plan,'null'::jsonb), status, error, interrupt_id, mode, intent, coalesce(steps,'[]'::jsonb), created_at, updated_at
FROM runs WHERE project_id=$1 ORDER BY created_at DESC LIMIT 1`, projectID).
		Scan(&r.ID, &r.ProjectID, &r.Requirement, &planRaw, &r.Status, &r.Error, &r.InterruptID, &r.Mode, &intentRaw, &stepsRaw, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(planRaw) > 0 && string(planRaw) != "null" {
		var p model.Plan
		if err := json.Unmarshal(planRaw, &p); err == nil {
			r.Plan = &p
		}
	}
	if len(intentRaw) > 0 && string(intentRaw) != "null" {
		r.Intent = intentRaw
	}
	if len(stepsRaw) > 0 {
		_ = json.Unmarshal(stepsRaw, &r.Steps)
	}
	if r.Steps == nil {
		r.Steps = []model.Step{}
	}
	return &r, nil
}

func (s *Store) ListRecords(ctx context.Context, projectID, collection string) ([]map[string]any, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, data FROM records WHERE project_id=$1 AND collection=$2 ORDER BY created_at ASC LIMIT 500`, projectID, collection)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id string
		var data []byte
		if err := rows.Scan(&id, &data); err != nil {
			return nil, err
		}
		var row map[string]any
		if err := json.Unmarshal(data, &row); err != nil {
			continue
		}
		row["id"] = id
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Store) CreateRecord(ctx context.Context, projectID, collection string, data map[string]any) (map[string]any, error) {
	id := newID("rec")
	delete(data, "id")
	_, err := s.pool.Exec(ctx, `INSERT INTO records (id, project_id, collection, data) VALUES ($1,$2,$3,$4::jsonb)`, id, projectID, collection, jsonArg(data))
	if err != nil {
		return nil, err
	}
	row := map[string]any{"id": id}
	for k, v := range data {
		row[k] = v
	}
	return row, nil
}

func (s *Store) UpdateRecord(ctx context.Context, projectID, collection, id string, patch map[string]any) (map[string]any, error) {
	delete(patch, "id")
	row := s.pool.QueryRow(ctx, `
UPDATE records SET data = data || $4::jsonb, updated_at=now()
WHERE project_id=$1 AND collection=$2 AND id=$3
RETURNING id, data`, projectID, collection, id, jsonArg(patch))
	var outID string
	var data []byte
	err := row.Scan(&outID, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	out["id"] = outID
	return out, nil
}

func (s *Store) DeleteRecord(ctx context.Context, projectID, collection, id string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM records WHERE project_id=$1 AND collection=$2 AND id=$3`, projectID, collection, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// CheckPointStore implements compose.CheckPointStore.
func (s *Store) Get(ctx context.Context, id string) ([]byte, bool, error) {
	var value []byte
	err := s.pool.QueryRow(ctx, `SELECT value FROM checkpoints WHERE id=$1`, id).Scan(&value)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return value, true, nil
}

func (s *Store) Set(ctx context.Context, id string, value []byte) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO checkpoints (id, value) VALUES ($1,$2) ON CONFLICT (id) DO UPDATE SET value=$2, updated_at=now()`, id, value)
	return err
}

func (s *Store) Delete(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM checkpoints WHERE id=$1`, id)
	return err
}

// --- 回收站：软删 / 恢复 / 列表 / 物理删除 / 后台清扫 ---

// RetentionHours 回收站保留时长：软删超过 72 小时由后台任务物理删除。
const RetentionHours = 72

// daysLeft 计算软删后剩余保留天数：按剩余秒数向上取整到天，下限 0、上限 3。
// 口径与 RetentionHours 保持一致，纯函数便于单测。
func daysLeft(deletedAt, now time.Time) int {
	remaining := RetentionHours*time.Hour - now.Sub(deletedAt)
	if remaining <= 0 {
		return 0
	}
	days := int(math.Ceil(remaining.Hours() / 24))
	if max := RetentionHours / 24; days > max {
		days = max
	}
	if days < 0 {
		days = 0
	}
	return days
}

// SoftDeleteProject 软删项目：只写 deleted_at，子数据保留。
func (s *Store) SoftDeleteProject(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `UPDATE projects SET deleted_at=now(), updated_at=now() WHERE id=$1 AND deleted_at IS NULL`, id)
	return err
}

// RestoreProject 从回收站恢复：清空 deleted_at。
func (s *Store) RestoreProject(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `UPDATE projects SET deleted_at=NULL, updated_at=now() WHERE id=$1`, id)
	return err
}

// ListTrashProjects 只返回已删项目，按 deleted_at DESC，每个项目带 daysLeft。
func (s *Store) ListTrashProjects(ctx context.Context, sessionID string) ([]model.Project, error) {
	rows, err := s.pool.Query(ctx, `
SELECT p.id, p.session_id, p.title, coalesce(p.current_version_id,''), coalesce(p.published_slug,''), coalesce(p.published_version_id,''), p.created_at, p.updated_at, p.deleted_at,
       (SELECT count(*) FROM versions v WHERE v.project_id=p.id)
FROM projects p WHERE p.session_id=$1 AND p.deleted_at IS NOT NULL ORDER BY p.deleted_at DESC LIMIT 50`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Project{}
	now := time.Now()
	for rows.Next() {
		var p model.Project
		var deletedAt *time.Time
		if err := rows.Scan(&p.ID, &p.SessionID, &p.Title, &p.CurrentVersionID, &p.PublishedSlug, &p.PublishedVersionID, &p.CreatedAt, &p.UpdatedAt, &deletedAt, &p.VersionCount); err != nil {
			return nil, err
		}
		if deletedAt != nil {
			p.DaysLeft = daysLeft(*deletedAt, now)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// purgeOrder 物理删除固定顺序：tool_calls → checkpoints → records → messages →
// runs → versions → projects。checkpoints 无 project_id，按 runs.id 集合关联，
// 所以必须在删 runs 之前执行。
var purgeOrder = []string{
	`DELETE FROM tool_calls WHERE project_id=$1`,
	`DELETE FROM checkpoints WHERE id IN (SELECT id FROM runs WHERE project_id=$1)`,
	`DELETE FROM records WHERE project_id=$1`,
	`DELETE FROM messages WHERE project_id=$1`,
	`DELETE FROM runs WHERE project_id=$1`,
	`DELETE FROM versions WHERE project_id=$1`,
	`DELETE FROM projects WHERE id=$1`,
}

// PurgeProject 在单事务内按固定顺序物理删除项目及其全部子数据。
func (s *Store) PurgeProject(ctx context.Context, projectID string) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, q := range purgeOrder {
		if _, err := tx.Exec(ctx, q, projectID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// SweepExpired 物理删除 deleted_at 早于 ttl 的项目，返回本次删除条数。
func (s *Store) SweepExpired(ctx context.Context, ttl time.Duration) (int, error) {
	cutoff := time.Now().Add(-ttl)
	rows, err := s.pool.Query(ctx, `SELECT id FROM projects WHERE deleted_at IS NOT NULL AND deleted_at < $1`, cutoff)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		if err := s.PurgeProject(ctx, id); err != nil {
			log.Printf("物理删除回收站项目 %s 失败: %v", id, err)
			continue
		}
		n++
	}
	return n, nil
}

// StartTrashSweeper 后台按 interval 清扫回收站，ctx 取消时退出；ttl 为保留时长。
func (s *Store) StartTrashSweeper(ctx context.Context, interval, ttl time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n, err := s.SweepExpired(ctx, ttl)
			if err != nil {
				log.Printf("回收站清扫失败: %v", err)
			} else if n > 0 {
				log.Printf("回收站清扫：物理删除 %d 个过期项目", n)
			}
		}
	}
}
