package api

import (
	"strings"
	"testing"

	"atoms-full/internal/model"
)

func TestReusableDraft(t *testing.T) {
	project := "p1"
	cases := []struct {
		name string
		run  *model.Run
		want bool
	}{
		{"待应用草稿且属于本项目", &model.Run{ProjectID: project, Status: "awaiting_apply"}, true},
		{"nil", nil, false},
		{"别的项目", &model.Run{ProjectID: "p2", Status: "awaiting_apply"}, false},
		{"进行中", &model.Run{ProjectID: project, Status: "patching"}, false},
		{"已完成", &model.Run{ProjectID: project, Status: "done"}, false},
		{"已放弃", &model.Run{ProjectID: project, Status: "discarded"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := reusableDraft(c.run, project); got != c.want {
				t.Fatalf("reusableDraft = %v, want %v", got, c.want)
			}
		})
	}
}

func TestAccumulateRequirement(t *testing.T) {
	// 首轮：prev 为空，直接用新要求。
	if got := accumulateRequirement("", "加一个删除按钮"); got != "加一个删除按钮" {
		t.Fatalf("首轮 requirement = %q", got)
	}
	// 续改：保留首轮，新一轮以「追加修改：」追加。
	chain := accumulateRequirement("加一个删除按钮", "按钮改成红色")
	if !strings.HasPrefix(chain, "加一个删除按钮\n追加修改：按钮改成红色") {
		t.Fatalf("累积链 = %q", chain)
	}
	// 第三轮：两轮追加都保留，追加次数 = 「追加修改：」出现次数。
	chain = accumulateRequirement(chain, "加确认弹窗")
	if n := strings.Count(chain, "追加修改："); n != 2 {
		t.Fatalf("追加轮次 = %d, want 2; chain=%q", n, chain)
	}
}
