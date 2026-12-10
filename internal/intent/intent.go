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

// 评价性/方向性反馈：已有版本里，用户没有用"改/加/删"这类动词，
// 但在评价现有结果（不够好看、太丑、不好用）或描述期望效果（种类可以选、页面上会出现…的样子）。
// 只在 hasVersion=true 时启用，避免把新项目里的闲聊/评价误判成修改。
//
// evalRE 匹配对现有结果的不满评价：不够 + 形容词，以及常见贬义评价词。
var evalRE = regexp.MustCompile(`不够[一-龥]{1,2}|不好[看用意]?|太丑|好丑|难看|好难看|太乱|太单调|太简陋|太复杂|太简单|不满意|不美观|不太行|不好看|没法玩|没法用|没法点|玩不了|用不了|不能用|点不动|打不开|加载不出|白屏|黑屏|没反应|卡住|卡死|闪退|报错`)

// regenWords 是"整体重做"的要求：语义上等于把这一版推翻重来，
// 之前完全没覆盖，导致「没法玩，重新生成」这种最直白的指令被判成 clarify。
var regenWords = []string{"重新生成", "重新做", "重新来", "重新写", "重做", "重来", "重写", "重生成",
	"再生成", "再做一遍", "再来一遍", "再试一次", "换个版本", "换一版", "换一个版本"}

// expectMarkers 表达"希望/想要/可以/会出现…"等期望口吻；effectMarkers 说明句子在描述应用上的具体效果。
// 两类同时命中才判为修改方向，避免"可以吗"这类客套/问句误判。
var expectMarkers = []string{"希望", "想要", "我想", "期待", "最好", "可以", "能够", "会出现", "会显示", "显示出", "看起来", "看上去", "样子"}
var effectMarkers = []string{"种类", "页面", "界面", "选", "挑", "出现", "显示", "样子", "图片", "颜色", "字体", "列表", "按钮", "筛选", "搜索", "排序", "分类", "字段", "标签", "弹窗", "导航", "菜单", "样式", "布局"}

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
		// 严格模式下这类消息不直接执行工具，但保留工具识别结果（kind=tool_call）供界面提示，
		// 只把动作降为 clarify，避免被当成新建/修改应用。
		res.Action = ActionClarify
		res.Label = "看起来是工具调用"
		return clarify(res, hasVersion, "这句像是在让我算数或查时间，不是要做应用。")
	}

	// 2) 新建 vs 修改：有历史版本 + 修改动词、且不是明确新建，判为修改。
	// 匹配修改动词前先剥掉提问词（stripAskWords），避免「支持吗」这类问句被
	// modifyVerbs 里的「支持」提前吃掉；剥完若仍有明确动作词（如「能不能加一个筛选」
	// 剥掉「能不能」后还剩「加」），仍按动作句处理。
	stripped := stripAskWords(lower)

	// 2.0) 明确要求整体重做：有版本就是改这一版，没版本就按原样新建一次。
	if containsAny(lower, regenWords) {
		if hasVersion {
			res.Kind = KindModify
			res.Action = ActionRevise
			res.Label = "重新生成"
			res.Reason = "命中重新生成/重做要求"
			res.Confidence = 0.85
			if pack := skillpack.Match(raw); pack != nil {
				res.Skill, res.SkillName = pack.ID, pack.Name
			}
			return res
		}
		res.Kind = KindNewApp
		res.Action = ActionGenerate
		res.Label = "新建应用"
		res.Reason = "没有版本时按重新生成处理"
		res.Confidence = 0.8
		return res
	}

	if hasVersion && containsAny(stripped, modifyVerbs) && !containsAny(lower, buildVerbs) {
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

	// 2.5) 已有版本里的评价性/方向性反馈：没出现修改动词，但在评价现有结果或描述期望效果。
	// 闸门：必须有版本；不含新建动词；不是问句；与修改动词分支同样的保守口径。
	if hasVersion && !containsAny(lower, buildVerbs) && !isQuestion(raw) {
		if reason, ok := feedbackRevise(raw); ok {
			res.Kind = KindModify
			res.Action = ActionRevise
			res.Label = "增量修改"
			res.Reason = reason
			res.Confidence = 0.75
			if pack := skillpack.Match(raw); pack != nil {
				res.Skill, res.SkillName = pack.ID, pack.Name
			}
			return res
		}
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

	if isQuestion(raw) {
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

// isQuestion 判断这句话是不是提问（带问号或命中提问词），提问一律不走修改分支。
func isQuestion(raw string) bool {
	return strings.ContainsAny(raw, "？?") || containsAny(strings.ToLower(raw), askWords)
}

// stripAskWords 剥掉句子里的提问词/客套问法，再去匹配动作动词。
// 「支持吗」剥掉「支持吗」后剩余为空，不会被修改动词里的「支持」命中；
// 「能不能加一个筛选」剥掉「能不能」后仍保留「加」，仍按修改请求处理。
func stripAskWords(text string) string {
	out := text
	for _, w := range askWords {
		out = strings.ReplaceAll(out, w, "")
	}
	return strings.TrimSpace(out)
}

// feedbackRevise 判断已有版本下的"评价性/方向性反馈"是否构成修改方向，
// 返回可解释的命中原因。两类命中其一：
//  1. 对现有结果的不满评价：不够好看、太丑、不好用…
//  2. 描述期望效果的需求句：希望/可以/会出现…，且说清了具体效果（种类、页面、样子…）。
func feedbackRevise(raw string) (string, bool) {
	if match := evalRE.FindStringSubmatch(raw); match != nil {
		return "已有版本，命中对现有结果的评价/不满：" + match[0], true
	}
	if len([]rune(raw)) >= 10 && containsAny(raw, expectMarkers) && containsAny(raw, effectMarkers) {
		return "已有版本，命中描述期望效果的修改方向", true
	}
	return "", false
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

// ApplyVerdict 把模型复核的结果合进本地结论。
// 原则：本地已经判出来的（新建/修改/工具）不动，只有本地拿不准（clarify）时才采纳模型，
// 避免模型一句话把本地稳定的规则推翻。
func ApplyVerdict(local Result, verdict, reason string) Result {
	if local.Action != ActionClarify {
		return local
	}
	switch verdict {
	case "revise":
		out := Result{
			Kind:       KindModify,
			Action:     ActionRevise,
			Label:      "增量修改",
			Confidence: 0.7,
			Reason:     "本地未命中，模型判定为修改/修复：" + strings.TrimSpace(reason),
			Slots:      map[string]string{},
			Skill:      local.Skill,
			SkillName:  local.SkillName,
		}
		return out
	case "new_app":
		out := Result{
			Kind:       KindNewApp,
			Action:     ActionGenerate,
			Label:      "新建应用",
			Confidence: 0.7,
			Reason:     "本地未命中，模型判定为新建：" + strings.TrimSpace(reason),
			Slots:      map[string]string{},
			Skill:      local.Skill,
			SkillName:  local.SkillName,
		}
		return out
	}
	return local
}

// EnsureRunnable 保证结论一定可执行：项目还没有版本时没东西可修，
// 模型即使判成 revise 也按新建处理，避免前端拿着 revise 去调修改接口被 409。
func EnsureRunnable(in Result, hasVersion bool) Result {
	if in.Kind == KindModify && !hasVersion {
		in.Kind = KindNewApp
		in.Action = ActionGenerate
		in.Label = "新建应用"
		in.Reason = "本地未命中，模型判定为新建（项目还没有版本）"
		in.Confidence = 0.7
	}
	return in
}
