package llm

import "testing"

func TestParseVerdict(t *testing.T) {
	cases := []struct {
		in     string
		action string
	}{
		{`{"action":"revise","reason":"用户在抱怨现有应用"}`, "revise"},
		{"```json\n{\"action\":\"new_app\",\"reason\":\"明确要做新东西\"}\n```", "new_app"},
		{`{"action":"none"}`, "none"},
		{`{"action":"REVISE","reason":"大写也要认"}`, "revise"},
		{"我觉得是 revise，用户在骂现在这版", "revise"},
		{"完全不搭边的输出", "none"},
		{"", "none"},
	}
	for _, c := range cases {
		if got, _ := parseVerdict(c.in); got != c.action {
			t.Fatalf("parseVerdict(%q)=%s，期望 %s", c.in, got, c.action)
		}
	}
}
