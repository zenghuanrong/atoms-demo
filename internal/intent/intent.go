package intent

import (
	"os"
	"regexp"
	"strings"

	"atoms-full/internal/skillpack"
)

const (
	KindNewApp  = "new_app"
	KindModify  = "modify_app"
	KindTool    = "tool_call"
	KindAsk     = "ask"
	KindClarify = "clarify"
)

// 动作是真正要被执行的下一步。只有新建/修改是"动手做应用"，
// 其余一律返回 clarify，让前端引导用户把需求重新说清楚，而不是随手生成一个应用。
const (
	ActionGenerate = "generate"
	ActionRevise   = "revise"
	ActionTool     = "tool"
	ActionClarify  = "clarify"
)

// AllowDirectTool 保留旧的"直接调工具"旁路（问几点、算一下）。
// 默认关闭：这类消息也走引导，避免用户以为要生成应用却被当成计算器。
var AllowDirectTool = os.Getenv("INTENT_ALLOW_DIRECT_TOOL") == "1"

// Result 是一次意图识别的结论。Kind 说明这句话属于哪一类，
// Action 决定走哪条链路，Skill 决定注入哪个技能包，Tools 是这次要真正执行的工具。
type Result struct {
	Kind       string            `json:"kind"`
	Action     string            `json:"action"`
	Label      string            `json:"label"`
	Skill      string            `json:"skill"`
	SkillName  string            `json:"skillName"`
	Tools      []string          `json:"tools"`
	Slots      map[string]string `json:"slots,omitempty"`
	Confidence float64           `json:"confidence"`
	Reason     string            `json:"reason"`
	Hint       string            `json:"hint,omitempty"`
	Examples   []string          `json:"examples,omitempty"`
}

var buildVerbs = []string{"做一个", "做个", "帮我做", "开发一个", "开发个", "生成一个", "生成个",
	"搭一个", "搭个", "写一个", "写个", "来个", "弄一个", "建一个", "新建一个", "创建一个"}
var modifyVerbs = []string{"改", "修改", "加", "加上", "增加", "新增", "删", "删掉", "去掉", "移除",
	"换成", "换一个", "调整", "优化", "变成", "补", "支持", "把", "再", "继续"}
var appNouns = []string{"应用", "页面", "界面", "系统", "台账", "清单", "列表", "看板", "管理", "小工具", "计算器", "时钟"}

var askWords = []string{"怎么用", "是什么", "为什么", "能不能", "可不可以", "支持吗", "有哪些", "帮助", "介绍"}

var calcRE = regexp.MustCompile(`^[0-9+\-*/%().×÷\s]*$`)

func Classify(text string, hasVersion bool) Result {
	raw := strings.TrimSpace(text)
	lower := strings.ToLower(raw)
	res := Result{Slots: map[string]string{}}
	if raw == "" {
		res.Kind = KindClarify
		res.Label = "空消息"
		res.Reason = "没有内容"
		res.Confidence = 0
		return clarify(res, hasVersion, "先说一句要做什么应用，我就能开工。")
	}

	// 1) 工具直呼：消息很短、且没有"做/改"的动词时才认为是调工具。
	if tool, slots, ok := detectTool(lower); ok && (!containsAny(lower, buildVerbs) || (len([]rune(raw)) <= 24 && !containsAny(lower, appNouns))) {
		res.Kind = KindTool
		res.Tools = []string{tool}
		res.Slots = slots
		res.Label = "调用工具"
		res.Reason = "命中工具触发词 " + tool
		res.Confidence = 0.9
		res.Skill = "toolbox"
		res.SkillName = "工具包"
		if AllowDirectTool {
			res.Action = ActionTool
			return res
		}
		// 严格模式下这类消息不直接执行工具，但要保留工具信息供界面提示。
		res.Kind = KindClarify
		res.Label = "看起来是工具调用"
		return clarify(res, hasVersion, "这句像是在让我算数或查时间，不是要做应用。")
	}

	// 2) 新建 vs 修改：有历史版本 + 修改动词、且不是明确新建，判为修改。
	if hasVersion && containsAny(lower, modifyVerbs) && !containsAny(lower, buildVerbs) {
		res.Kind = KindModify
		res.Action = ActionRevise
		res.Label = "增量修改"
		res.Reason = "已有版本且命中修改动词"
		res.Confidence = 0.85
		if pack := skillpack.Match(raw); pack != nil {
			res.Skill, res.SkillName = pack.ID, pack.Name
		}
		return res
	}

	if containsAny(lower, buildVerbs) {
		res.Kind = KindNewApp
		res.Action = ActionGenerate
		res.Label = "新建应用"
		res.Reason = "命中新建动词"
		res.Confidence = 0.88
		if pack := skillpack.Match(raw); pack != nil {
			res.Skill, res.SkillName = pack.ID, pack.Name
		}
		return res
	}

	// 3) 没有动词：有技能包命中就当成新建需求（"喝水打卡"这类省略句），否则一律引导。
	if pack := skillpack.Match(raw); pack != nil {
		res.Kind = KindNewApp
		res.Action = ActionGenerate
		res.Label = "新建应用"
		res.Skill, res.SkillName = pack.ID, pack.Name
		res.Reason = "命中技能包 " + pack.ID
		res.Confidence = 0.7
		return res
	}

	if strings.ContainsAny(raw, "？?") || containsAny(lower, askWords) {
		res.Kind = KindAsk
		res.Label = "提问"
		res.Reason = "问句且没有可执行动作"
		res.Confidence = 0.6
		return clarify(res, hasVersion, "这句读起来像在提问，我没有动手，免得做错方向。")
	}

	res.Kind = KindClarify
	res.Label = "意图不明"
	res.Reason = "既没有新建动词，也没有修改动作，也没有命中技能包"
	res.Confidence = 0.2
	return clarify(res, hasVersion, "我没能确定你是要新建一个应用，还是要改现在的应用，所以先没有开始。")
}

// clarify 统一填上引导语和示例，前端直接展示，用户照着改一句再发就行。
func clarify(res Result, hasVersion bool, why string) Result {
	res.Action = ActionClarify
	res.Hint = why + " 把需求再说具体一点就行，比如："
	res.Examples = []string{
		"做一个喝水打卡应用，每天记录喝了几杯",
		"做一个客户跟进台账，字段有客户名称、阶段、负责人",
	}
	if hasVersion {
		res.Examples = []string{
			"在现在的应用里加一个「优先级」字段，红黄绿三档",
			"把列表改成按日期倒序，最新的一条在最上面",
		}
	}
	return res
}

func containsAny(text string, words []string) bool {
	for _, w := range words {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

func detectTool(text string) (string, map[string]string, bool) {
	// 算一下 12*8 这种：先剥掉口语，看剩下是不是纯表达式。
	if strings.Contains(text, "算") || strings.Contains(text, "计算") || strings.Contains(text, "等于") || strings.Contains(text, "多少") {
		if expr := extractExpr(text); expr != "" {
			return "calc", map[string]string{"expression": expr}, true
		}
	}
	if containsAny(text, []string{"几点", "什么时间", "几号", "星期几", "今天是"}) && len([]rune(text)) <= 20 {
		return "now", map[string]string{}, true
	}
	if strings.Contains(text, "uuid") || strings.Contains(text, "生成 id") || strings.Contains(text, "生成id") {
		return "uuid", map[string]string{}, true
	}
	if strings.Contains(text, "随机数") || strings.Contains(text, "随机整数") {
		return "rand_int", map[string]string{}, true
	}
	if strings.Contains(text, "字数") || strings.Contains(text, "统计字符") {
		return "text_stats", map[string]string{}, true
	}
	return "", nil, false
}

func extractExpr(text string) string {
	cleaned := text
	for _, prefix := range []string{"帮我", "请", "算一下", "算算", "计算一下", "计算", "等于多少", "是多少", "等于", "多少", "？", "?"} {
		cleaned = strings.ReplaceAll(cleaned, prefix, "")
	}
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" || !calcRE.MatchString(cleaned) {
		return ""
	}
	for _, c := range []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"} {
		if strings.Contains(cleaned, c) {
			return cleaned
		}
	}
	return ""
}
