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
	{
		ID: "game", Name: "小游戏", Kind: "interactive",
		Summary:  "Canvas 渲染的键盘/触屏小游戏，带分数存档与排行榜",
		Keywords: []string{"游戏", "俄罗斯方块", "贪吃蛇", "2048", "打砖块", "五子棋", "扫雷", "连连看", "塔防", "迷宫", "推箱子", "飞机大战", "消消乐", "斗地主", "象棋"},
		Entities: []model.Entity{{Name: "分数记录", Fields: []string{"玩家", "分数", "关卡", "耗时", "创建时间"}}},
		Views:    []string{"开始界面", "游戏画面", "结算与排行榜"},
		Design:   "深色背景，主色 #5b6cff 配高对比强调色，游戏区居中，分数与关卡用等宽数字，按键提示常驻底部",
		Tools:    []string{"now", "rand_int"},
		Hints:    "用 canvas 绘制游戏区 + requestAnimationFrame 定步长循环（累加 deltaTime，别用帧数当时间）；键盘方向键/WASD 与触屏滑动都要支持；必须有暂停/继续、重新开始、结算界面；结束时用 atomData 存分数并拉排行榜；音效可用 WebAudio 合成，不要引用音频文件；禁止 alert。",
	},
	{
		ID: "editor", Name: "编辑器与画板", Kind: "data",
		Summary:  "画板、白板、Markdown 或富文本编辑器，支持撤销重做与导出",
		Keywords: []string{"编辑器", "画板", "白板", "画布", "脑图", "思维导图", "markdown", "富文本", "标本", "日记本", "手帐"},
		Entities: []model.Entity{{Name: "作品", Fields: []string{"标题", "内容", "类型", "创建时间", "更新时间"}}},
		Views:    []string{"作品列表", "编辑画布", "属性面板"},
		Design:   "浅色背景，主色 #5b6cff，工具条紧凑图标化，画布留白充足，选中态用 2px 描边",
		Tools:    []string{"now", "text_stats"},
		Hints:    "pointerdown/move/up 绘制（含触摸），用 canvas 或 SVG 均可；必须实现撤销/重做栈（Ctrl+Z / Ctrl+Shift+Z）；支持画笔粗细与颜色、橡皮、清空（要二次确认）；导出用 canvas.toDataURL 直接下载，不发网络请求；作品内容序列化后存 atomData，支持再次打开继续编辑。",
	},
	{
		ID: "dashboard", Name: "数据看板", Kind: "data",
		Summary:  "指标总览、趋势图与明细联动，纯 SVG 自绘",
		Keywords: []string{"仪表盘", "看板", "报表", "图表", "趋势", "大屏", "数据看板", "经营分析", "监控面板", "折线图", "柱状图", "饼图"},
		Entities: []model.Entity{{Name: "数据点", Fields: []string{"指标", "分类", "数值", "日期", "备注"}}},
		Views:    []string{"总览", "趋势图", "明细表"},
		Design:   "浅色背景，主色 #5b6cff 配 #2f9e73 辅助色，卡片式指标区，图表用内联 SVG，数字等宽右对齐",
		Tools:    []string{"now", "calc", "text_stats"},
		Hints:    "顶部 3–4 个指标卡（总量、均值、环比）；折线/柱状/环形图全部手写 SVG 路径，坐标轴与刻度自己算；时间范围切换（本周/本月/全部）联动图表与明细；明细支持排序和分页；空数据要有插画式空态而不是白屏。",
	},
	{
		ID: "simulator", Name: "模拟沙盘", Kind: "interactive",
		Summary:  "可调参数的物理/排队/生命游戏模拟，实时渲染",
		Keywords: []string{"模拟", "沙盘", "仿真", "物理", "粒子", "流体", "排队", "交通流", "人流", "蚁群", "生命游戏", "元胞", "弹簧", "碰撞"},
		Views:    []string{"模拟画面", "参数面板"},
		Design:   "深色背景，主色 #5b6cff，画面占主区域，参数用滑杆即时生效，右上角显示帧率",
		Tools:    []string{"rand_int", "calc"},
		Hints:    "canvas + requestAnimationFrame 固定步长积分，参数滑杆改动立即重建状态；必须支持暂停/单步/重置；显示 FPS 与实体数量；用 rand_int 做初始随机分布；画面自适应容器尺寸（监听 resize 重算坐标）。",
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
