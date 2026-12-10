package skillpack

import (
	"strings"

	"atoms-full/internal/model"
)

// Pack 是一个"技能包"：命中后给方案补充实体、视图、设计基调与可用工具，
// 同时约束生成物的交互重点。
type Pack struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Summary  string         `json:"summary"`
	Keywords []string       `json:"keywords"`
	Kind     string         `json:"kind"`
	Entities []model.Entity `json:"entities"`
	Views    []string       `json:"views"`
	Design   string         `json:"design"`
	Tools    []string       `json:"tools"`
	Hints    string         `json:"hints"`
}

var packs = []Pack{
	{
		ID: "ledger", Name: "客户台账", Kind: "data",
		Summary:  "客户/项目跟进台账：阶段推进、下次跟进、金额汇总",
		Keywords: []string{"客户", "跟进", "台账", "线索", "商机", "CRM", "销售"},
		Entities: []model.Entity{{Name: "客户跟进", Fields: []string{"客户名称", "阶段", "负责人", "预计金额", "下次跟进时间", "备注"}}},
		Views:    []string{"列表", "新增/编辑", "阶段看板"},
		Design:   "浅色背景，主色 #5b6cff，圆角 10px，列表行保持紧凑，金额右对齐",
		Tools:    []string{"now"},
		Hints:    "阶段用标签展示并支持按阶段筛选；超过 7 天未跟进的记录标红；金额合计显示在顶部。",
	},
	{
		ID: "todo", Name: "待办清单", Kind: "data",
		Summary:  "个人/团队待办：勾选完成、优先级、按状态过滤",
		Keywords: []string{"待办", "清单", "任务", "todo", "事项"},
		Entities: []model.Entity{{Name: "待办", Fields: []string{"标题", "完成状态", "优先级", "创建时间"}}},
		Views:    []string{"列表", "新增"},
		Design:   "浅色背景，主色 #5b6cff，圆角 10px，完成项置灰加删除线",
		Tools:    []string{},
		Hints:    "支持全部/未完成/已完成过滤；回车快速添加；剩余数量实时更新。",
	},
	{
		ID: "expense", Name: "开销记账", Kind: "data",
		Summary:  "记一笔、看总额、按分类统计",
		Keywords: []string{"记账", "开销", "支出", "账单", "消费", "报销", "预算"},
		Entities: []model.Entity{{Name: "开销", Fields: []string{"金额", "分类", "备注", "日期"}}},
		Views:    []string{"列表", "记一笔", "分类统计"},
		Design:   "浅色背景，主色 #2f9e73，圆角 10px，金额用等宽数字",
		Tools:    []string{"now", "calc"},
		Hints:    "顶部显示总支出与本日支出；分类占比用横向条；金额之和可以用工具算，也可以本地累加。",
	},
	{
		ID: "inventory", Name: "库存管理", Kind: "data",
		Summary:  "物品数量、位置、低库存提醒",
		Keywords: []string{"库存", "物料", "出入库", "盘点", "仓库", "备件"},
		Entities: []model.Entity{{Name: "物品", Fields: []string{"物品名称", "数量", "位置", "安全库存", "备注"}}},
		Views:    []string{"列表", "出入库"},
		Design:   "浅色背景，主色 #b26a00，圆角 10px，低库存行用橙色提示",
		Tools:    []string{"calc"},
		Hints:    "数量低于安全库存时高亮；出库不能把数量减成负数。",
	},
	{
		ID: "calc", Name: "计算工具", Kind: "interactive",
		Summary:  "带历史记录的计算器，支持四则运算",
		Keywords: []string{"计算器", "算一下", "换算", "汇率", "利息", "公式"},
		Views:    []string{"计算器"},
		Design:   "深色按键布局，数字区 4 列网格，结果区等宽字体放大",
		Tools:    []string{"calc"},
		Hints:    "按键要有真实点击反馈；历史记录用 atomData 存到 collections。",
	},
	{
		ID: "clock", Name: "时间工具", Kind: "interactive",
		Summary:  "时钟、倒计时与当前时间展示",
		Keywords: []string{"时钟", "倒计时", "计时器", "番茄钟", "now"},
		Views:    []string{"时钟"},
		Design:   "深色背景，时间用大号等宽字体，圆环进度",
		Tools:    []string{"now"},
		Hints:    "启动时用 tools.now 校准一次时间；倒计时结束要有提示音或页面提示，不要用 alert。",
	},
	{
		ID: "notes", Name: "笔记积累", Kind: "data",
		Summary:  "读书笔记、灵感速记、标签检索",
		Keywords: []string{"笔记", "读书", "书摘", "灵感", "摘录", "知识库"},
		Entities: []model.Entity{{Name: "笔记", Fields: []string{"标题", "来源", "标签", "内容", "创建时间"}}},
		Views:    []string{"列表", "编辑"},
		Design:   "浅色背景，主色 #4b6bff，卡片式列表，正文行高 1.7",
		Tools:    []string{"text_stats"},
		Hints:    "标签支持多选过滤；用 text_stats 显示字数。",
	},
}

func All() []Pack { return packs }

func Get(id string) *Pack {
	for i := range packs {
		if packs[i].ID == id {
			return &packs[i]
		}
	}
	return nil
}

// Match 按关键词命中技能包，返回命中最多的那个；没有命中返回 nil。
func Match(text string) *Pack {
	lower := strings.ToLower(text)
	best := -1
	var hit *Pack
	for i := range packs {
		score := 0
		for _, kw := range packs[i].Keywords {
			if strings.Contains(lower, strings.ToLower(kw)) {
				score += len([]rune(kw))
			}
		}
		if score > best {
			best = score
			hit = &packs[i]
		}
	}
	if best <= 0 {
		return nil
	}
	return hit
}
