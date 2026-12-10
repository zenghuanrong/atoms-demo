package store

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	return scanProject(s.pool.QueryRow(ctx, `SELECT id, session_id, title, coalesce(current_version_id,''), coalesce(published_slug,''), coalesce(published_version_id,''), created_at, updated_at FROM projects WHERE id=$1`, id))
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

func (s *Store) GetProjectBySlug(ctx context.Context, slug string) (*model.Project, error) {
	return scanProject(s.pool.QueryRow(ctx, `SELECT id, session_id, title, coalesce(current_version_id,''), coalesce(published_slug,''), coalesce(published_version_id,''), created_at, updated_at FROM projects WHERE published_slug=$1`, slug))
}

func (s *Store) ListProjects(ctx context.Context, sessionID string) ([]model.Project, error) {
	rows, err := s.pool.Query(ctx, `
SELECT p.id, p.session_id, p.title, coalesce(p.current_version_id,''), coalesce(p.published_slug,''), coalesce(p.published_version_id,''), p.created_at, p.updated_at,
       (SELECT count(*) FROM versions v WHERE v.project_id=p.id)
FROM projects p WHERE p.session_id=$1 ORDER BY p.updated_at DESC LIMIT 50`, sessionID)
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

// LatestPendingRun 找出项目里还没确认的任务，用于刷新页面后恢复待确认状态。
func (s *Store) LatestPendingRun(ctx context.Context, projectID string) (*model.Run, error) {
	var r model.Run
	var planRaw []byte
	err := s.pool.QueryRow(ctx, `SELECT id, project_id, requirement, coalesce(plan,'null'::jsonb), status, error, interrupt_id, mode, created_at, updated_at
FROM runs WHERE project_id=$1 AND (status IN ('awaiting_apply','awaiting_confirm') OR (status = 'generating' AND updated_at > now() - interval '5 minutes')) ORDER BY created_at DESC LIMIT 1`, projectID).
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
