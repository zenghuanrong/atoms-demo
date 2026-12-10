package patch

import (
	"strings"
)

// DiffLine 是 diff 中的一行，Type 取 " "、"+"、"-"。
type DiffLine struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// Hunk 表示一段连续改动及其上下文。
type Hunk struct {
	OldStart int        `json:"oldStart"`
	NewStart int        `json:"newStart"`
	Lines    []DiffLine `json:"lines"`
}

type op struct {
	typ  byte
	text string
}

// Diff 计算两段文本的行级差异，context 为每段改动保留的上下文行数。
func Diff(oldText, newText string, context int) []Hunk {
	a := splitText(oldText)
	b := splitText(newText)

	// 去掉首尾完全相同的公共行，缩短 DP 规模。
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	ta := 0
	for ta < len(a)-head && ta < len(b)-head && a[len(a)-1-ta] == b[len(b)-1-ta] {
		ta++
	}

	prefix := a[:head]
	midA := a[head : len(a)-ta]
	midB := b[head : len(b)-ta]
	suffix := a[len(a)-ta:]

	var ops []op
	for _, line := range prefix {
		ops = append(ops, op{' ', line})
	}
	ops = append(ops, diffMiddle(midA, midB)...)
	for _, line := range suffix {
		ops = append(ops, op{' ', line})
	}

	if context < 0 {
		context = 0
	}
	return buildHunks(ops, 1, 1, context)
}

func splitText(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func diffMiddle(a, b []string) []op {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil
	}
	// 规模过大时退化为整段替换，避免内存与耗时失控。
	if n*m > 1_500_000 {
		out := make([]op, 0, n+m)
		for _, line := range a {
			out = append(out, op{'-', line})
		}
		for _, line := range b {
			out = append(out, op{'+', line})
		}
		return out
	}
	dp := make([]int32, (n+1)*(m+1))
	at := func(i, j int) int32 { return dp[i*(m+1)+j] }
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i*(m+1)+j] = at(i+1, j+1) + 1
				continue
			}
			left, down := at(i+1, j), at(i, j+1)
			if left >= down {
				dp[i*(m+1)+j] = left
			} else {
				dp[i*(m+1)+j] = down
			}
		}
	}
	out := make([]op, 0, n+m)
	i, j := 0, 0
	for i < n && j < m {
		if a[i] == b[j] {
			out = append(out, op{' ', a[i]})
			i++
			j++
			continue
		}
		if at(i+1, j) >= at(i, j+1) {
			out = append(out, op{'-', a[i]})
			i++
		} else {
			out = append(out, op{'+', b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, op{'-', a[i]})
	}
	for ; j < m; j++ {
		out = append(out, op{'+', b[j]})
	}
	return out
}

func buildHunks(ops []op, oldStart, newStart, context int) []Hunk {
	// 先标注每行操作前后的新旧行号。
	oldAt := make([]int, len(ops))
	newAt := make([]int, len(ops))
	oldLine, newLine := oldStart, newStart
	for i, o := range ops {
		oldAt[i] = oldLine
		newAt[i] = newLine
		switch o.typ {
		case ' ':
			oldLine++
			newLine++
		case '-':
			oldLine++
		case '+':
			newLine++
		}
	}

	var changes []int
	for i, o := range ops {
		if o.typ != ' ' {
			changes = append(changes, i)
		}
	}
	if len(changes) == 0 {
		return nil
	}

	hunks := []Hunk{}
	first := changes[0]
	last := changes[0]
	flush := func() {
		from := first - context
		if from < 0 {
			from = 0
		}
		to := last + context
		if to > len(ops)-1 {
			to = len(ops) - 1
		}
		h := Hunk{OldStart: oldAt[from], NewStart: newAt[from]}
		for i := from; i <= to; i++ {
			h.Lines = append(h.Lines, DiffLine{Type: string(ops[i].typ), Text: ops[i].text})
		}
		hunks = append(hunks, h)
	}
	for _, idx := range changes[1:] {
		if idx <= last+2*context+1 {
			last = idx
			continue
		}
		flush()
		first = idx
		last = idx
	}
	flush()
	return hunks
}
