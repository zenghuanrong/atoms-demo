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
		{"现在几点了", false, KindClarify, ActionClarify, "now", "toolbox"},
		{"算一下 (12+8)*3/2", false, KindClarify, ActionClarify, "calc", "toolbox"},
		{"生成一个随机数", false, KindClarify, ActionClarify, "", ""},
		{"这个应用怎么用？", false, KindAsk, ActionClarify, "", ""},
		{"记账本，字段有金额、分类、备注、日期", false, KindNewApp, ActionGenerate, "", "expense"},
		{"我要一个番茄钟倒计时", false, KindNewApp, ActionGenerate, "", "clock"},
		{"嗯", false, KindClarify, ActionClarify, "", ""},
		{"今天好累", false, KindClarify, ActionClarify, "", ""},
		{"加一个搜索框", false, KindClarify, ActionClarify, "", ""},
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
