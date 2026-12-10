package graph

import (
	"strings"
	"time"

	"atoms-full/internal/htmlex"
)

// callBudget 是单次模型调用的预算。整轮生成（首轮 + 修复轮）在 worker 预算内
// 各自计时，避免「首轮吃掉全部预算、修复轮一开口就超时」。
const callBudget = 9 * time.Minute

// completeHTML 判断产物是否是一个闭合的文档：被 max_tokens 截断的产物没有 </html>，
// 这种残缺文档只能靠续写补齐，整份重写只会再撞一次上限。
func completeHTML(html string) bool {
	return strings.Contains(strings.ToLower(html), "</html>")
}

// tailOf 取尾部 n 字节，按行边界对齐，作为续写的上下文锚点。
func tailOf(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := s[len(s)-n:]
	if i := strings.Index(cut, "\n"); i >= 0 && i < len(cut)/2 {
		cut = cut[i+1:]
	}
	return cut
}

// joinContinuation 把续写片段接到已有产物后面。模型经常不听话地重新起一个
// <!DOCTYPE，或者把断点前的最后几行重复一遍，这里做去重与截断清理。
func joinContinuation(base, cont string) (string, bool) {
	if extracted, _, err := htmlex.Extract(cont); err == nil && extracted != "" {
		cont = extracted
	}
	cont = strings.TrimSpace(cont)
	if cont == "" {
		return "", false
	}
	low := strings.ToLower(cont)
	// 模型整份重写：直接丢弃，交给后面的整份修复兜底。
	if strings.HasPrefix(low, "<!doctype") || strings.HasPrefix(low, "<html") {
		return "", false
	}
	// 去掉与已有结尾重复的最长前缀行，避免半行拼接。
	base = strings.TrimRight(base, "\n")
	contLines := strings.Split(cont, "\n")
	for drop := min(len(contLines), 12); drop > 0; drop-- {
		prefix := strings.Join(contLines[:drop], "\n")
		if strings.Contains(base[len(base)-min(len(base), len(prefix)+200):], prefix) {
			contLines = contLines[drop:]
			break
		}
	}
	merged := base + "\n" + strings.TrimLeft(strings.Join(contLines, "\n"), "\n")
	if strings.TrimSpace(merged) == "" {
		return "", false
	}
	return merged, true
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
