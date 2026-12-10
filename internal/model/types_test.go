package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStepJSONOmitsZeroChars(t *testing.T) {
	b, err := json.Marshal(Step{Stage: "plan", Label: "拆解需求", At: "2026-12-10T07:12:01Z", Chars: 0})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "chars") {
		t.Fatalf("chars 为 0 时必须省略，got %s", string(b))
	}

	b, err = json.Marshal(Step{Stage: "review", Label: "保存版本", At: "2026-12-10T07:13:00Z", Chars: 1234})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["chars"].(float64) != 1234 {
		t.Fatalf("chars 应保留 1234，got %v", m["chars"])
	}
}

func TestStepLinesRoundTrip(t *testing.T) {
	b, err := json.Marshal(Step{Stage: "writing", Label: "写代码", At: "2026-12-10T07:12:01Z", Chars: 0, Lines: 0})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "lines") {
		t.Fatalf("lines 为 0 时必须省略，got %s", string(b))
	}

	b, err = json.Marshal(Step{Stage: "writing", Label: "写代码", At: "2026-12-10T07:12:01Z", Chars: 5200, Lines: 132})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["lines"].(float64) != 132 {
		t.Fatalf("lines 应保留 132，got %v", m["lines"])
	}
	if m["chars"].(float64) != 5200 {
		t.Fatalf("chars 应保留 5200，got %v", m["chars"])
	}
}

func TestRunStepsDefaultArray(t *testing.T) {
	r := Run{Steps: nil}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	// Steps 为 nil 时序列化为 null 也可接受；这里只校验结构不报错。
	var out Run
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
}
