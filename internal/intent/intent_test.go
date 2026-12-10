package intent

import "testing"

func TestClassify(t *testing.T) {
	cases := []struct {
		text       string
		hasVersion bool
		kind       string
		action     string
		tool       string
		skill      string
	}{
		{"帮我做一个客户跟进台账，字段有客户名称、阶段、负责人", false, KindNewApp, ActionGenerate, "", "ledger"},
		{"把待办清单的优先级改成红黄绿三档", true, KindModify, ActionRevise, "", "todo"},
		{"现在几点了", false, KindTool, ActionClarify, "now", "toolbox"},
		{"算一下 (12+8)*3/2", false, KindTool, ActionClarify, "calc", "toolbox"},
		{"生成一个随机数", false, KindTool, ActionClarify, "rand_int", "toolbox"},
		{"这个应用怎么用？", false, KindAsk, ActionClarify, "", ""},
		{"记账本，字段有金额、分类、备注、日期", false, KindNewApp, ActionGenerate, "", "expense"},
		{"我要一个番茄钟倒计时", false, KindNewApp, ActionGenerate, "", "clock"},
		{"嗯", false, KindClarify, ActionClarify, "", ""},
		{"今天好累", false, KindClarify, ActionClarify, "", ""},
		{"加一个搜索框", false, KindClarify, ActionClarify, "", ""},
		// 已有版本：评价性/方向性反馈应判为修改
		{"不够好看", true, KindModify, ActionRevise, "", ""},
		{"鱼的种类可以选，页面上会出现这条鱼实际的样子", true, KindModify, ActionRevise, "", ""},
		{"希望页面按日期倒序排列，最新的一条在最上面", true, KindModify, ActionRevise, "", ""},
		{"太丑了，颜色也单调", true, KindModify, ActionRevise, "", ""},
		{"太丑了，重做", true, KindModify, ActionRevise, "", ""},
		{"页面上会出现这条鱼实际的样子", true, KindModify, ActionRevise, "", ""},
		{"帮我把颜色换成蓝色", true, KindModify, ActionRevise, "", ""},
		// 剥掉提问词后仍有明确动作词，应仍是修改请求
		{"能不能加一个筛选", true, KindModify, ActionRevise, "", ""},
		// 已有版本：闸门不能回归——问句、新建意图、工具意图、模糊输入
		{"这个怎么用", true, KindAsk, ActionClarify, "", ""},
		{"做个计算器", true, KindNewApp, ActionGenerate, "", ""},
		{"现在几点了", true, KindTool, ActionClarify, "now", "toolbox"},
		{"嗯", true, KindClarify, ActionClarify, "", ""},
		// 回归：问句「支持吗」不能被修改动词里的「支持」误判成 revise
		{"支持吗", true, KindAsk, ActionClarify, "", ""},
		{"支持吗", false, KindAsk, ActionClarify, "", ""},
		// 没有版本：纯评价仍是引导，不能误判成修改
		{"不够好看", false, KindClarify, ActionClarify, "", ""},
		{"鱼的种类可以选，页面上会出现这条鱼实际的样子", false, KindClarify, ActionClarify, "", ""},
		{"做个计算器", false, KindNewApp, ActionGenerate, "", ""},
		{"今天天气不错", false, KindClarify, ActionClarify, "", ""},
		{"可以吗", false, KindClarify, ActionClarify, "", ""},
		{"太好了", false, KindClarify, ActionClarify, "", ""},
	}
	for _, c := range cases {
		got := Classify(c.text, c.hasVersion)
		if got.Kind != c.kind {
			t.Fatalf("%q 期望 kind=%s 实际 %s（%s）", c.text, c.kind, got.Kind, got.Reason)
		}
		if got.Action != c.action {
			t.Fatalf("%q 期望 action=%s 实际 %s", c.text, c.action, got.Action)
		}
		if c.tool != "" {
			if len(got.Tools) == 0 || got.Tools[0] != c.tool {
				t.Fatalf("%q 期望工具 %s 实际 %v", c.text, c.tool, got.Tools)
			}
		}
		if c.skill != "" && got.Skill != c.skill {
			t.Fatalf("%q 期望技能 %s 实际 %s", c.text, c.skill, got.Skill)
		}
	}
}

func TestClarifyCarriesHintAndExamples(t *testing.T) {
	got := Classify("你好", false)
	if got.Action != ActionClarify {
		t.Fatalf("闲聊应走引导，实际 %s", got.Action)
	}
	if got.Hint == "" || len(got.Examples) < 2 {
		t.Fatalf("引导必须带提示和至少两个示例：%+v", got)
	}
	if got.Kind != KindClarify {
		t.Fatalf("应标为意图不明，实际 %s", got.Kind)
	}
	mod := Classify("嗯", true)
	if mod.Action != ActionClarify {
		t.Fatalf("有版本时的模糊输入也应引导，实际 %s", mod.Action)
	}
	for _, e := range mod.Examples {
		if !containsAny(e, []string{"应用", "列表", "字段"}) {
			t.Fatalf("有版本时示例应指向修改，实际 %q", e)
		}
	}
}

func TestCalcSlots(t *testing.T) {
	got := Classify("帮我算一下 12*8 等于多少", false)
	if len(got.Tools) == 0 || got.Tools[0] != "calc" {
		t.Fatalf("应识别为 calc，实际 %v", got.Tools)
	}
	if got.Slots["expression"] != "12*8" {
		t.Fatalf("表达式提取错误：%q", got.Slots["expression"])
	}
}

func TestDirectToolSwitch(t *testing.T) {
	AllowDirectTool = true
	defer func() { AllowDirectTool = false }()
	got := Classify("现在几点了", false)
	if got.Action != ActionTool {
		t.Fatalf("开关打开时应放行工具直呼，实际 %s", got.Action)
	}
}

func TestNoVersionPrefersBuild(t *testing.T) {
	got := Classify("加一个搜索框", false)
	if got.Action == ActionRevise {
		t.Fatalf("没有版本时不该判为修改，实际 %s", got.Action)
	}
	if got.Hint == "" {
		t.Fatalf("没识别到新建/修改时必须给引导语")
	}
}

func TestRegenerateAndBrokenFeedback(t *testing.T) {
	cases := []struct {
		text       string
		hasVersion bool
		wantKind   string
		wantAction string
	}{
		{"没法玩，重新生成", true, KindModify, ActionRevise},
		{"重新生成", true, KindModify, ActionRevise},
		{"重做一遍", true, KindModify, ActionRevise},
		{"没法玩", true, KindModify, ActionRevise},
		{"玩不了", true, KindModify, ActionRevise},
		{"打不开了", true, KindModify, ActionRevise},
		{"白屏了", true, KindModify, ActionRevise},
		{"重新生成", false, KindNewApp, ActionGenerate},
		// 无版本时不能把抱怨当成修改
		{"没法玩", false, KindClarify, ActionClarify},
	}
	for _, c := range cases {
		got := Classify(c.text, c.hasVersion)
		if got.Kind != c.wantKind || got.Action != c.wantAction {
			t.Fatalf("%q(hasVersion=%v): got %s/%s, want %s/%s (%s)",
				c.text, c.hasVersion, got.Kind, got.Action, c.wantKind, c.wantAction, got.Reason)
		}
	}
}
