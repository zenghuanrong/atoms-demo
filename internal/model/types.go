package model

import (
	"encoding/json"
	"time"

	"github.com/cloudwego/eino/schema"
)

type Entity struct {
	Name   string   `json:"name"`
	Fields []string `json:"fields"`
}

type Plan struct {
	Title      string   `json:"title"`
	Summary    string   `json:"summary"`
	Entities   []Entity `json:"entities"`
	Views      []string `json:"views"`
	Design     string   `json:"design"`
	Kind       string   `json:"kind"` // data | interactive
	Skill      string   `json:"skill,omitempty"`
	SkillHints string   `json:"skillHints,omitempty"`
	// Extra 是用户在方案确认卡里补充的自由文本：模型先出结构化方案，
	// 用户可以在确认前加任何结构化字段装不下的要求。
	Extra string `json:"extra,omitempty"`
}

type Project struct {
	ID                 string    `json:"id"`
	SessionID          string    `json:"-"`
	Title              string    `json:"title"`
	CurrentVersionID   string    `json:"currentVersionId"`
	PublishedSlug      string    `json:"publishedSlug"`
	PublishedVersionID string    `json:"publishedVersionId"`
	CreatedAt          time.Time `json:"createdAt"`
	UpdatedAt          time.Time `json:"updatedAt"`
	VersionCount       int       `json:"versionCount"`
	// DaysLeft 仅回收站列表返回：软删后剩余保留天数（0~3），正常列表为 0。
	DaysLeft int `json:"daysLeft,omitempty"`
}

type Version struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"projectId"`
	Seq       int       `json:"seq"`
	ParentID  string    `json:"parentId"`
	Plan      Plan      `json:"plan"`
	HTML      string    `json:"html"`
	Summary   string    `json:"summary"`
	Model     string    `json:"model"`
	Chars     int       `json:"chars"`
	Lines     int       `json:"lines"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
}

type Message struct {
	ID        string          `json:"id"`
	ProjectID string          `json:"projectId"`
	Role      string          `json:"role"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"createdAt"`
}

type Workspace struct {
	Project  Project   `json:"project"`
	Versions []Version `json:"versions"`
	Messages []Message `json:"messages"`
}

// Step 是一次运行过程中的一条进度记录：刷新页面后步骤流靠它恢复。
// Stage 是稳定英文枚举（plan / code / review / apply / error），Label 是给人看的中文，
// At 是服务端 UTC RFC3339 时间戳。
type Step struct {
	Stage string `json:"stage"`
	Label string `json:"label"`
	At    string `json:"at"`
	// Chars 可选：该步骤时刻已产出字符数，0/省略表示暂无。
	Chars int `json:"chars,omitempty"`
	// Lines 可选：该步骤时刻已完成的代码行数（按 '\n' 计数），0/省略表示暂无。
	Lines int `json:"lines,omitempty"`
}

type Run struct {
	ID          string          `json:"id"`
	ProjectID   string          `json:"projectId"`
	Requirement string          `json:"requirement"`
	Plan        *Plan           `json:"plan"`
	Status      string          `json:"status"`
	Error       string          `json:"error"`
	InterruptID string          `json:"interruptId"`
	Mode        string          `json:"mode"` // create | patch
	Intent      json.RawMessage `json:"intent,omitempty"`
	Steps       []Step          `json:"steps"`
	CreatedAt   time.Time       `json:"createdAt"`
	UpdatedAt   time.Time       `json:"updatedAt"`
}

type Meta struct {
	Chars int    `json:"chars"`
	MS    int64  `json:"ms"`
	Model string `json:"model"`
	Note  string `json:"note,omitempty"`
}

type Draft struct {
	Plan     Plan
	HTML     string
	Raw      string
	Meta     Meta
	Attempts int
}

type Result struct {
	VersionID string
	HTML      string
	Meta      Meta
}

func init() {
	schema.RegisterName[*Plan]("atoms_plan_v1")
	schema.RegisterName[*Draft]("atoms_draft_v1")
	schema.RegisterName[*Result]("atoms_result_v1")
}
