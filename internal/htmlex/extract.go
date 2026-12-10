package htmlex

import (
	"fmt"
	"regexp"
	"strings"
)

var fenceRE = regexp.MustCompile("(?is)```(?:html)?\\s*([\\s\\S]*?)```")
var gatewayShimRE = regexp.MustCompile(`(?s)<script>\s*\(function \(\) \{\s*var PREFIX = "atoms:[^"]*";.*?</script>`)

func Extract(raw string) (html string, note string, err error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", "", fmt.Errorf("模型返回为空")
	}
	candidate := text
	if m := fenceRE.FindStringSubmatch(text); len(m) == 2 {
		candidate = m[1]
	} else {
		note = "未找到代码围栏，已按 DOCTYPE 截取"
	}
	lower := strings.ToLower(candidate)
	start := strings.Index(lower, "<!doctype")
	end := strings.LastIndex(lower, "</html>")
	if start >= 0 && end > start {
		candidate = candidate[start : end+len("</html>")]
	} else {
		htmlStart := strings.Index(lower, "<html")
		if htmlStart >= 0 && end > htmlStart {
			candidate = "<!DOCTYPE html>\n" + candidate[htmlStart:end+len("</html>")]
			note = "缺少 DOCTYPE，已补齐"
		} else {
			return "", "", fmt.Errorf("输出里没有完整的 html 文档（缺 DOCTYPE 或 </html>）")
		}
	}
	if !strings.Contains(strings.ToLower(candidate), "<body") {
		return "", "", fmt.Errorf("输出缺少 body 标签")
	}
	if len(candidate) < 1200 {
		return "", "", fmt.Errorf("输出过短（%d 字符），大概率是残稿", len(candidate))
	}
	return candidate, note, nil
}

func StripGatewayShim(html string) string {
	return gatewayShimRE.ReplaceAllString(html, "")
}
