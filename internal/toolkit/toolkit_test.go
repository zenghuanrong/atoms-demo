package toolkit

import (
	"context"
	"testing"
)

func TestCalc(t *testing.T) {
	cases := []struct {
		expr string
		want float64
		bad  bool
	}{
		{"1+2*3", 7, false},
		{"(12+8)*3/2", 30, false},
		{"-4+10%4", -2, false},
		{"2*3/0", 0, true},
		{"1+", 0, true},
		{"abc", 0, true},
	}
	for _, c := range cases {
		got, err := eval(c.expr)
		if c.bad {
			if err == nil {
				t.Fatalf("%s 应该报错，实际 %v", c.expr, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s 解析失败：%v", c.expr, err)
		}
		if got != c.want {
			t.Fatalf("%s 期望 %v 实际 %v", c.expr, c.want, got)
		}
	}
}

func TestCallBuiltin(t *testing.T) {
	data, err := Call(context.Background(), "calc", map[string]any{"expression": "6*7"})
	if err != nil {
		t.Fatal(err)
	}
	m := data.(map[string]any)
	if m["value"].(float64) != 42 {
		t.Fatalf("期望 42 实际 %v", m["value"])
	}

	if _, err := Call(context.Background(), "nope", nil); err == nil {
		t.Fatal("未知工具应该报错")
	}

	if _, err := Call(context.Background(), "now", map[string]any{"timezone": "Mars/Base"}); err == nil {
		t.Fatal("非法时区应该报错")
	}
}

func TestListOrder(t *testing.T) {
	metas := All()
	if len(metas) != len(order()) {
		t.Fatalf("工具数量不一致：%d", len(metas))
	}
	for i, name := range order() {
		if metas[i].Name != name {
			t.Fatalf("顺序不对：%s != %s", metas[i].Name, name)
		}
	}
	if !Exists("text_stats") {
		t.Fatal("text_stats 未注册")
	}
}
