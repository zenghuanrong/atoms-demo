package graph

import "testing"

func TestCompleteHTML(t *testing.T) {
	if completeHTML("<!DOCTYPE html><html><body>x</body></html>") != true {
		t.Fatal("closed doc should be complete")
	}
	if completeHTML("<!DOCTYPE html><html><body><div>cut") {
		t.Fatal("truncated doc must be incomplete")
	}
}

func TestJoinContinuationRejectsFullRewrite(t *testing.T) {
	base := "<!DOCTYPE html><html><body><div id=\"a\">"
	if _, ok := joinContinuation(base, "<!DOCTYPE html><html><body>again</body></html>"); ok {
		t.Fatal("a full rewrite must not be appended")
	}
	if _, ok := joinContinuation(base, "   "); ok {
		t.Fatal("empty continuation must be rejected")
	}
}

func TestJoinContinuationAppendsTail(t *testing.T) {
	base := "<!DOCTYPE html><html><body>\n<div id=\"a\">第一部分</div>"
	cont := "<div id=\"b\">第二部分</div>\n</body></html>"
	merged, ok := joinContinuation(base, cont)
	if !ok {
		t.Fatal("tail continuation should merge")
	}
	if !completeHTML(merged) {
		t.Fatalf("merged doc should be complete: %q", merged)
	}
}

func TestJoinContinuationDropsDuplicatedLines(t *testing.T) {
	base := "<!DOCTYPE html><html><body>\n<script>\nconst a = 1;\nconst b = 2;"
	cont := "const b = 2;\nconst c = 3;\n</script></body></html>"
	merged, ok := joinContinuation(base, cont)
	if !ok {
		t.Fatal("should merge")
	}
	if count := countSub(merged, "const b = 2;"); count != 1 {
		t.Fatalf("duplicated line kept %d times", count)
	}
}

func TestTailOfKeepsEnd(t *testing.T) {
	s := "aaaa\nbbbb\ncccc"
	if got := tailOf(s, 9); got != "bbbb\ncccc" {
		t.Fatalf("unexpected tail: %q", got)
	}
}

func countSub(s, sub string) int {
	n := 0
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			n++
		}
	}
	return n
}
