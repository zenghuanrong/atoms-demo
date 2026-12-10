package intent

import "testing"

func TestApplyVerdictKeepsLocalDecision(t *testing.T) {
	local := Classify("帮我做一个记账应用", false)
	if local.Action != ActionGenerate {
		t.Fatalf("前置条件失败：本地应判成新建，实际 %s", local.Action)
	}
	out := ApplyVerdict(local, "revise", "模型认为要改")
	if out.Action != ActionGenerate || out.Kind != KindNewApp {
		t.Fatalf("本地已判出新建时不该被模型推翻，实际 %s/%s", out.Kind, out.Action)
	}
}

func TestApplyVerdictTakesRepair(t *testing.T) {
	local := Classify("这玩意不行啊", true)
	if local.Action != ActionClarify {
		t.Skipf("这句话已被本地规则命中（%s），换一句再测", local.Reason)
	}
	out := ApplyVerdict(local, "revise", "在抱怨当前应用")
	if out.Kind != KindModify || out.Action != ActionRevise {
		t.Fatalf("模型判 revise 时应转成增量修改，实际 %s/%s", out.Kind, out.Action)
	}
	if out.Reason == "" {
		t.Fatal("需要把模型判定写进 reason，界面上要能看出是模型补判的")
	}
}

func TestApplyVerdictNoneKeepsClarify(t *testing.T) {
	local := Classify("今天天气怎么样", true)
	out := ApplyVerdict(local, "none", "")
	if out.Action != local.Action || out.Kind != local.Kind {
		t.Fatalf("模型判 none 时应保持本地结论，实际 %s/%s", out.Kind, out.Action)
	}
}

func TestEnsureRunnableDowngradesWithoutVersion(t *testing.T) {
	revise := Result{Kind: KindModify, Action: ActionRevise, Label: "增量修改"}
	out := EnsureRunnable(revise, false)
	if out.Action != ActionGenerate || out.Kind != KindNewApp {
		t.Fatalf("没有版本时应当降级为新建，实际 %s/%s", out.Kind, out.Action)
	}
	kept := EnsureRunnable(revise, true)
	if kept.Action != ActionRevise {
		t.Fatalf("有版本时不该被降级，实际 %s", kept.Action)
	}
}
