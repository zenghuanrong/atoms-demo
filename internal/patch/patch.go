package patch

import (
	"fmt"
	"strings"
)

// Block 是一段 SEARCH/REPLACE 补丁块。
type Block struct {
	Search  string
	Replace string
}

const (
	searchMark  = "<<<<<<<"
	splitMark   = "======="
	replaceMark = ">>>>>>>"
)

// Parse 解析模型输出的补丁文本。支持 aider 风格的 SEARCH/REPLACE 块，
// 允许外层误包代码围栏，也允许标记后附带多余单词。
func Parse(raw string) ([]Block, error) {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	var blocks []Block
	var search, replace []string
	state := 0 // 0 空闲，1 收集 search，2 收集 replace

	flush := func() error {
		if state != 2 {
			return fmt.Errorf("补丁块缺少结束标记 >>>>>>>")
		}
		blocks = append(blocks, Block{
			Search:  strings.TrimSpace(strings.Join(search, "\n")),
			Replace: strings.TrimSpace(strings.Join(replace, "\n")),
		})
		search, replace = nil, nil
		state = 0
		return nil
	}

	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		switch {
		case strings.HasPrefix(lower, searchMark):
			if state != 0 {
				if err := flush(); err != nil {
					return nil, err
				}
			}
			state = 1
			search = nil
			replace = nil
		case trimmed == splitMark && state == 1:
			state = 2
		case strings.HasPrefix(lower, replaceMark):
			if state == 2 {
				if err := flush(); err != nil {
					return nil, err
				}
			} else if state == 1 {
				return nil, fmt.Errorf("补丁块缺少 ======= 分隔符")
			}
		default:
			if strings.HasPrefix(trimmed, "```") {
				continue
			}
			switch state {
			case 1:
				search = append(search, line)
			case 2:
				replace = append(replace, line)
			}
		}
	}
	if state != 0 {
		if state == 1 {
			return nil, fmt.Errorf("补丁块缺少 ======= 分隔符")
		}
		return nil, fmt.Errorf("补丁块缺少结束标记 >>>>>>>")
	}
	if len(blocks) == 0 {
		return nil, fmt.Errorf("输出里没有 SEARCH/REPLACE 补丁块")
	}
	for i, block := range blocks {
		if strings.Contains(block.Search, "...") && !strings.Contains(block.Search, "…") {
			return nil, fmt.Errorf("第 %d 个补丁块含省略号，锚点不完整", i+1)
		}
	}
	return blocks, nil
}

// Apply 把补丁块依次作用到原始 HTML 上，任何一块无法唯一定位都整体失败。
func Apply(html string, blocks []Block) (string, error) {
	if len(blocks) == 0 {
		return "", fmt.Errorf("没有可应用的补丁块")
	}
	out := strings.ReplaceAll(html, "\r\n", "\n")
	for i, block := range blocks {
		if strings.TrimSpace(block.Search) == "" {
			if strings.TrimSpace(block.Replace) == "" {
				return "", fmt.Errorf("第 %d 个补丁块 search 与 replace 都为空", i+1)
			}
			next, err := insertBeforeBodyEnd(out, block.Replace)
			if err != nil {
				return "", fmt.Errorf("第 %d 个补丁块插入失败：%w", i+1, err)
			}
			out = next
			continue
		}
		start, end, err := locate(out, block.Search)
		if err != nil {
			return "", fmt.Errorf("第 %d 个补丁块定位失败：%w", i+1, err)
		}
		replacement := block.Replace
		if replacement != "" && !strings.HasSuffix(replacement, "\n") {
			replacement += "\n"
		}
		out = out[:start] + replacement + out[end:]
	}
	return out, nil
}

func insertBeforeBodyEnd(html, extra string) (string, error) {
	if strings.TrimSpace(extra) == "" {
		return "", fmt.Errorf("插入内容为空")
	}
	lower := strings.ToLower(html)
	idx := strings.LastIndex(lower, "</body>")
	if idx < 0 {
		return "", fmt.Errorf("原文件缺少 </body>")
	}
	block := extra
	if !strings.HasSuffix(block, "\n") {
		block += "\n"
	}
	if idx > 0 && html[idx-1] != '\n' {
		block = "\n" + block
	}
	return html[:idx] + block + html[idx:], nil
}

// locate 在原文里定位补丁锚点，返回替换区间 [start,end)。
// 依次尝试：逐字精确匹配、忽略行尾空白、忽略行首尾空白；只有唯一命中才算成功。
func locate(html, search string) (int, int, error) {
	lines, offsets := splitLines(html)
	searchLines := toLines(search)
	if len(searchLines) == 0 {
		return 0, 0, fmt.Errorf("锚点为空")
	}

	type matcher func(a, b string) bool
	strategies := []matcher{
		func(a, b string) bool { return a == b },
		func(a, b string) bool { return strings.TrimRight(a, " \t") == strings.TrimRight(b, " \t") },
		func(a, b string) bool { return strings.TrimSpace(a) == strings.TrimSpace(b) },
	}
	for _, eq := range strategies {
		hits := findRuns(lines, searchLines, eq)
		if len(hits) == 1 {
			start := offsets[hits[0]]
			lineEnd := hits[0] + len(searchLines)
			if lineEnd >= len(lines) {
				return start, len(html), nil
			}
			return start, offsets[lineEnd], nil
		}
		if len(hits) > 1 {
			return 0, 0, fmt.Errorf("锚点在原文里出现 %d 次，不唯一", len(hits))
		}
	}
	return 0, 0, fmt.Errorf("锚点在原文里找不到：%q", firstLine(search))
}

func firstLine(s string) string {
	line := strings.SplitN(strings.TrimSpace(s), "\n", 2)[0]
	if len(line) > 60 {
		line = line[:60] + "…"
	}
	return line
}

func findRuns(lines, search []string, eq func(a, b string) bool) []int {
	var hits []int
	limit := len(lines) - len(search)
	for i := 0; i <= limit; i++ {
		ok := true
		for j := range search {
			if !eq(lines[i+j], search[j]) {
				ok = false
				break
			}
		}
		if ok {
			hits = append(hits, i)
		}
	}
	return hits
}

func toLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	raw := strings.Split(s, "\n")
	start, end := 0, len(raw)
	for start < end && strings.TrimSpace(raw[start]) == "" {
		start++
	}
	for end > start && strings.TrimSpace(raw[end-1]) == "" {
		end--
	}
	return raw[start:end]
}

// splitLines 返回每行内容（不含换行符）与每行起始字节偏移。
func splitLines(s string) ([]string, []int) {
	var lines []string
	var offsets []int
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			lines = append(lines, s[start:i])
			offsets = append(offsets, start)
			start = i + 1
		}
	}
	lines = append(lines, s[start:])
	offsets = append(offsets, start)
	return lines, offsets
}
