package planner

import (
	"regexp"
	"strings"

	"atoms-full/internal/model"
	"atoms-full/internal/skillpack"
)

var fieldPattern = regexp.MustCompile(`(?:字段|列名)(?:有|包括|包含|是|为)?[：:]?\s*([^。；;\n]+)`)
var splitPattern = regexp.MustCompile(`[、,，;；/|和与]+`)
var titleTrim = regexp.MustCompile(`^(请|帮我|帮忙|我想|我要|需要)?\s*(做一个|做个|做|开发一个|开发|生成一个|生成|搭一个|搭)\s*`)

// BuildWithSkill 先做规则拆解，再用命中的技能包覆盖实体、视图、设计与交互要点。
// 用户自己写明的字段优先于技能包默认字段。
func BuildWithSkill(requirement string) model.Plan {
	plan := Build(requirement)
	pack := skillpack.Match(requirement)
	if pack == nil {
		return plan
	}
	plan.Skill = pack.ID
	plan.SkillHints = pack.Hints
	// 命中技能包且有要点时，把要点作为方案附加建议的初始值填进 extra；
	// 没命中或没有 hints 就留空，不编造。用户确认方案时可以在确认卡里修改这段文字。
	if hints := strings.TrimSpace(pack.Hints); hints != "" {
		plan.Extra = "建议：" + hints
	}
	if pack.Kind != "" {
		plan.Kind = pack.Kind
	}
	if len(pack.Views) > 0 {
		plan.Views = append([]string{}, pack.Views...)
	}
	if pack.Design != "" {
		plan.Design = pack.Design
	}
	if len(pack.Entities) > 0 {
		// 用户明确写了字段就用用户的；否则用技能包的完整字段集。
		if len(plan.Entities) == 0 {
			plan.Entities = append([]model.Entity{}, pack.Entities...)
		} else {
			fields := plan.Entities[0].Fields
			if len(fields) < len(pack.Entities[0].Fields) {
				merged := append([]string{}, pack.Entities[0].Fields...)
				seen := map[string]bool{}
				for _, f := range fields {
					seen[f] = true
				}
				for _, f := range merged {
					if !seen[f] {
						fields = append(fields, f)
						seen[f] = true
					}
				}
				plan.Entities[0].Fields = fields
			}
			plan.Entities[0].Name = pack.Entities[0].Name
		}
	}
	return plan
}

func Build(requirement string) model.Plan {
	req := strings.TrimSpace(requirement)
	title := buildTitle(req)
	fields := extractFields(req)
	kind := detectKind(req, fields)
	entities := []model.Entity{}
	if len(fields) > 0 {
		entities = append(entities, model.Entity{Name: entityName(title), Fields: fields})
	}
	views := []string{"主视图"}
	if kind == "data" {
		views = []string{"列表", "新增/编辑", "详情"}
	} else if strings.Contains(req, "计算器") {
		views = []string{"计算器"}
	} else if strings.Contains(req, "游戏") || strings.Contains(req, "沙盘") || strings.Contains(req, "模拟") {
		views = []string{"开始界面", "主画面", "结算"}
	}
	summary := req
	if len([]rune(summary)) > 80 {
		summary = string([]rune(summary)[:80]) + "…"
	}
	return model.Plan{
		Title:    title,
		Summary:  summary,
		Entities: entities,
		Views:    views,
		Design:   "浅色背景，主色 #5b6cff，圆角 10px，系统字体，适配手机宽度",
		Kind:     kind,
	}
}

func buildTitle(req string) string {
	line := req
	for _, sep := range []string{"。", "；", ";", "\n", "：", ":"} {
		if idx := strings.Index(line, sep); idx >= 0 {
			line = line[:idx]
		}
	}
	if idx := strings.Index(line, "，"); idx > 0 {
		first := line[:idx]
		if len([]rune(first)) >= 4 {
			line = first
		}
	}
	line = titleTrim.ReplaceAllString(line, "")
	line = strings.TrimSpace(strings.Trim(line, "，,。:：\"“”"))
	if line == "" {
		line = "新建应用"
	}
	runes := []rune(line)
	if len(runes) > 22 {
		line = string(runes[:22])
	}
	return line
}

func entityName(title string) string {
	if strings.Contains(title, "记账") || strings.Contains(title, "开销") {
		return "开销"
	}
	for _, suffix := range []string{"台账", "清单", "列表", "管理", "记录", "系统", "工具", "计算器", "应用"} {
		if strings.HasSuffix(title, suffix) {
			name := strings.TrimSuffix(title, suffix)
			if name != "" {
				return name
			}
		}
	}
	return "记录"
}

func extractFields(req string) []string {
	if match := fieldPattern.FindStringSubmatch(req); len(match) >= 2 {
		if fields := parseFields(match[1]); len(fields) > 0 {
			return fields
		}
	}
	for _, marker := range []string{"记录", "填写", "包含", "包括"} {
		idx := strings.Index(req, marker)
		if idx < 0 {
			continue
		}
		raw := req[idx+len(marker):]
		if end := strings.IndexAny(raw, "。；;\n"); end >= 0 {
			raw = raw[:end]
		}
		raw = strings.TrimPrefix(strings.TrimSpace(raw), "了")
		if fields := parseFields(raw); len(fields) >= 2 {
			return fields
		}
	}
	return defaultFields(req)
}

func parseFields(raw string) []string {
	parts := splitPattern.Split(raw, -1)
	fields := []string{}
	for _, part := range parts {
		part = strings.TrimSpace(part)
		part = strings.Trim(part, "：:。；;\"“”")
		part = strings.TrimPrefix(part, "可以")
		part = strings.TrimPrefix(part, "能够")
		if part == "" || len([]rune(part)) > 24 {
			continue
		}
		fields = append(fields, part)
		if len(fields) >= 10 {
			break
		}
	}
	return fields
}

func defaultFields(req string) []string {
	switch {
	case strings.Contains(req, "客户"):
		return []string{"客户名称", "阶段", "负责人", "预计金额", "下次跟进时间"}
	case strings.Contains(req, "待办"):
		return []string{"标题", "完成状态", "创建时间"}
	case strings.Contains(req, "设备") || strings.Contains(req, "巡检"):
		return []string{"设备编号", "巡检人", "结果", "下次巡检日期"}
	case strings.Contains(req, "库存"):
		return []string{"物品名称", "数量", "位置", "备注"}
	case strings.Contains(req, "订单"):
		return []string{"订单号", "客户", "金额", "状态"}
	case strings.Contains(req, "记账") || strings.Contains(req, "开销") || strings.Contains(req, "支出"):
		return []string{"金额", "分类", "备注", "日期"}
	case strings.Contains(req, "喝水") || strings.Contains(req, "饮水"):
		return []string{"杯数", "日期", "备注"}
	}
	if detectKind(req, nil) == "data" {
		return []string{"名称", "状态", "备注"}
	}
	return nil
}

func detectKind(req string, fields []string) string {
	interactive := []string{"计算器", "时钟", "计时器", "画板", "游戏", "抽奖", "转盘", "音乐", "视频", "沙盘", "模拟", "粒子", "五子棋", "俄罗斯方块", "贪吃蛇", "扫雷", "打砖块"}
	for _, word := range interactive {
		if strings.Contains(req, word) {
			return "interactive"
		}
	}
	if len(fields) > 0 {
		return "data"
	}
	dataWords := []string{"台账", "清单", "列表", "管理", "记录", "客户", "待办", "巡检", "库存", "订单", "名单", "表格", "统计", "筛选", "搜索"}
	for _, word := range dataWords {
		if strings.Contains(req, word) {
			return "data"
		}
	}
	return "interactive"
}
