package graph

import "testing"

func TestDraftBaseHTML(t *testing.T) {
	prev := "<html>v1</html>"
	candidate := "<html>draft</html>"
	// 待应用草稿且已有候选：在上一轮草稿上继续改。
	if got := draftBaseHTML("awaiting_apply", candidate, prev); got != candidate {
		t.Fatalf("续改基准 = %q, want 草稿候选", got)
	}
	// 首轮进行中：基准是已应用版本。
	if got := draftBaseHTML("patching", candidate, prev); got != prev {
		t.Fatalf("首轮基准 = %q, want 线上版本", got)
	}
	// 待应用但候选为空（异常兜底）：退回线上版本，不能拿空 HTML 当基准。
	if got := draftBaseHTML("awaiting_apply", "  ", prev); got != prev {
		t.Fatalf("空候选基准 = %q, want 线上版本", got)
	}
}
