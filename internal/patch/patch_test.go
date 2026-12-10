package patch

import (
	"strings"
	"testing"
)

const sample = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<title>待办</title>
<style>
.card { padding: 12px; }
</style>
</head>
<body>
<div class="card">
  <ul id="list"></ul>
  <button id="add">新增</button>
</div>
<script>
document.getElementById('add').addEventListener('click', function () {
  console.log('add');
});
</script>
</body>
</html>
`

func TestParseSingleBlock(t *testing.T) {
	raw := "好的，改动如下：\n<<<<<<< SEARCH\n.card { padding: 12px; }\n=======\n.card { padding: 16px; border-radius: 10px; }\n>>>>>>> REPLACE\n"
	blocks, err := Parse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("want 1 block, got %d", len(blocks))
	}
	if blocks[0].Search != ".card { padding: 12px; }" {
		t.Fatalf("search mismatch: %q", blocks[0].Search)
	}
	if !strings.Contains(blocks[0].Replace, "border-radius") {
		t.Fatalf("replace mismatch: %q", blocks[0].Replace)
	}
}

func TestParseMultiBlockWithFence(t *testing.T) {
	raw := "```diff\n<<<<<<< SEARCH\n<script>\n=======\n<script>\n// 注释\n>>>>>>> REPLACE\n\n<<<<<<< SEARCH\n</body>\n=======\n</body>\n>>>>>>> REPLACE\n```\n"
	blocks, err := Parse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(blocks) != 2 {
		t.Fatalf("want 2 blocks, got %d", len(blocks))
	}
}

func TestParseFailures(t *testing.T) {
	if _, err := Parse("这里是完整的新文件 <!DOCTYPE html>..."); err == nil {
		t.Fatal("should fail without blocks")
	}
	if _, err := Parse("<<<<<<< SEARCH\nfoo\n=======\nbar\n"); err == nil {
		t.Fatal("should fail without closing mark")
	}
	if _, err := Parse("<<<<<<< SEARCH\nfoo ...\n=======\nbar\n>>>>>>> REPLACE\n"); err == nil {
		t.Fatal("should fail on ellipsis anchor")
	}
}

func TestApplyReplace(t *testing.T) {
	blocks := []Block{{Search: ".card { padding: 12px; }", Replace: ".card { padding: 16px; }"}}
	out, err := Apply(sample, blocks)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !strings.Contains(out, "padding: 16px") || strings.Contains(out, "padding: 12px") {
		t.Fatalf("replace not applied:\n%s", out)
	}
}

func TestApplyDeleteAndInsert(t *testing.T) {
	blocks := []Block{
		{Search: "document.getElementById('add').addEventListener('click', function () {", Replace: ""},
		{Search: `<button id="add">新增</button>`, Replace: ""},
		{Search: "", Replace: `<div id="tip">空态提示</div>`},
	}
	out, err := Apply(sample, blocks)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if strings.Contains(out, `id="add"`) {
		t.Fatal("delete failed")
	}
	if !strings.Contains(out, "空态提示") {
		t.Fatal("insert failed")
	}
	if !strings.Contains(out, "</body>") {
		t.Fatal("insert broke body tag")
	}
}

func TestApplyFuzzyIndent(t *testing.T) {
	blocks := []Block{{Search: "  <ul id=\"list\"></ul>", Replace: "  <ul id=\"list\"></ul>\n  <p id=\"empty\">暂无数据</p>"}}
	out, err := Apply(sample, blocks)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !strings.Contains(out, `id="empty"`) {
		t.Fatal("fuzzy apply failed")
	}
}

func TestApplyAmbiguousFails(t *testing.T) {
	dup := "<div>x</div>\n<div>x</div>\n"
	blocks := []Block{{Search: "<div>x</div>", Replace: "<div>y</div>"}}
	if _, err := Apply(dup, blocks); err == nil {
		t.Fatal("ambiguous anchor should fail")
	}
}

func TestApplyMissingAnchorFails(t *testing.T) {
	blocks := []Block{{Search: "<span>不存在</span>", Replace: "<span>新的</span>"}}
	if _, err := Apply(sample, blocks); err == nil {
		t.Fatal("missing anchor should fail")
	}
}

func TestApplySequentialBlocks(t *testing.T) {
	blocks := []Block{
		{Search: "<title>待办</title>", Replace: "<title>待办清单</title>"},
		{Search: `console.log('add');`, Replace: "render();"},
	}
	out, err := Apply(sample, blocks)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !strings.Contains(out, "待办清单") || !strings.Contains(out, "render()") {
		t.Fatalf("sequential apply failed:\n%s", out)
	}
}

func TestDiffBasic(t *testing.T) {
	oldText := "a\nb\nc\nd\n"
	newText := "a\nb\nC\nd\n"
	hunks := Diff(oldText, newText, 1)
	if len(hunks) != 1 {
		t.Fatalf("want 1 hunk, got %d", len(hunks))
	}
	h := hunks[0]
	if h.OldStart != 2 || h.NewStart != 2 {
		t.Fatalf("start mismatch: %d %d", h.OldStart, h.NewStart)
	}
	var minus, plus int
	for _, line := range h.Lines {
		switch line.Type {
		case "-":
			minus++
			if line.Text != "c" {
				t.Fatalf("bad deleted line %q", line.Text)
			}
		case "+":
			plus++
			if line.Text != "C" {
				t.Fatalf("bad added line %q", line.Text)
			}
		}
	}
	if minus != 1 || plus != 1 {
		t.Fatalf("edit counts: -%d +%d", minus, plus)
	}
}

func TestDiffRoundTrip(t *testing.T) {
	oldText := sample
	newText := strings.ReplaceAll(sample, "12px", "16px")
	newText = strings.Replace(newText, "<ul id=\"list\"></ul>", "<ul id=\"list\"></ul>\n  <p id=\"empty\">暂无</p>", 1)
	hunks := Diff(oldText, newText, 2)
	if len(hunks) == 0 {
		t.Fatal("no hunks")
	}
	// 用 hunk 重放，结果必须等于 newText。
	var out []string
	oldLines := splitText(oldText)
	cursor := 0
	for _, h := range hunks {
		start := h.OldStart - 1
		for cursor < start {
			out = append(out, oldLines[cursor])
			cursor++
		}
		for _, line := range h.Lines {
			if line.Type == "-" {
				cursor++
				continue
			}
			out = append(out, line.Text)
			if line.Type == " " {
				cursor++
			}
		}
	}
	for cursor < len(oldLines) {
		out = append(out, oldLines[cursor])
		cursor++
	}
	if strings.Join(out, "\n") != strings.Join(splitText(newText), "\n") {
		t.Fatalf("replay mismatch\n--- got ---\n%s", strings.Join(out, "\n"))
	}
}

func TestDiffIdentical(t *testing.T) {
	if hunks := Diff(sample, sample, 3); len(hunks) != 0 {
		t.Fatalf("identical texts should have no hunks, got %d", len(hunks))
	}
}
