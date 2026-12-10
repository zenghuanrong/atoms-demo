package validate

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/evanw/esbuild/pkg/api"

	"atoms-full/internal/model"
	"atoms-full/internal/toolkit"
)

type Result struct {
	OK        bool     `json:"ok"`
	Errors    []string `json:"errors"`
	Warnings  []string `json:"warnings"`
	Chars     int      `json:"chars"`
	Scripts   int      `json:"scripts"`
	AtomCalls int      `json:"atomCalls"`
	ToolCalls int      `json:"toolCalls"`
	Events    int      `json:"events"`
}

var (
	scriptRE   = regexp.MustCompile(`(?is)<script([^>]*)>(.*?)</script>`)
	externalRE = regexp.MustCompile(`(?i)(?:src|href)\s*=\s*["']https?://`)
	cssURLRE   = regexp.MustCompile(`(?i)url\(\s*["']?https?://`)
	idRE       = regexp.MustCompile(`(?i)\bid\s*=\s*["']([^"']+)["']`)
	eventRE    = regexp.MustCompile(`(?i)addEventListener|onclick\s*=`)
	atomRE     = regexp.MustCompile(`atomData\.`)
	toolRE     = regexp.MustCompile(`atoms\.tools\s*\.\s*call\s*\(\s*["']([a-zA-Z_][a-zA-Z0-9_]*)["']`)
	badDataRE  = regexp.MustCompile(`(?i)\blocalStorage\b|\bindexedDB\b|\bfetch\s*\(`)
)

func Validate(html string, plan model.Plan) Result {
	res := Result{Chars: len(html)}
	lower := strings.ToLower(html)
	if !strings.Contains(lower, "<!doctype") {
		res.Errors = append(res.Errors, "缺少 DOCTYPE")
	}
	if !strings.Contains(lower, "<html") {
		res.Errors = append(res.Errors, "缺少 html 标签")
	}
	if !strings.Contains(lower, "<body") {
		res.Errors = append(res.Errors, "缺少 body 标签")
	}
	if !strings.Contains(lower, "</html>") {
		res.Errors = append(res.Errors, "缺少 </html> 结尾，可能被截断")
	}
	if len(html) < 6000 {
		res.Errors = append(res.Errors, fmt.Sprintf("体积过小（%d 字符），大概率是残稿", len(html)))
	}
	if len(html) > 130000 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("体积 %d 字符，超过 120KB 契约", len(html)))
	}
	if externalRE.MatchString(html) || cssURLRE.MatchString(html) {
		res.Errors = append(res.Errors, "存在外链资源（http/https），违反零外链契约")
	}

	matches := scriptRE.FindAllStringSubmatchIndex(html, -1)
	for _, m := range matches {
		attrs := html[m[2]:m[3]]
		body := html[m[4]:m[5]]
		if strings.Contains(strings.ToLower(attrs), "src=") {
			res.Errors = append(res.Errors, "存在外部 script src，违反零外链契约")
			continue
		}
		if strings.TrimSpace(body) == "" {
			continue
		}
		res.Scripts++
		out := api.Transform(body, api.TransformOptions{Loader: api.LoaderJS, Target: api.ESNext})
		for _, msg := range out.Errors {
			line := 0
			if msg.Location != nil {
				line = msg.Location.Line
			}
			offset := strings.Count(html[:m[4]], "\n") + 1
			res.Errors = append(res.Errors, fmt.Sprintf("内联脚本第 %d 行：%s", offset+line-1, msg.Text))
		}
	}
	if res.Scripts == 0 {
		res.Errors = append(res.Errors, "没有内联脚本，生成物不可交互")
	}

	res.Events = len(eventRE.FindAllString(html, -1))
	if res.Events < 2 {
		res.Warnings = append(res.Warnings, "事件绑定少于 2 处，交互可能不完整")
	}
	if plan.Kind == "data" {
		res.AtomCalls = len(atomRE.FindAllString(html, -1))
		if res.AtomCalls == 0 {
			res.Errors = append(res.Errors, "数据类应用没有调用 window.atomData，数据不会落库")
		}
	} else {
		res.AtomCalls = len(atomRE.FindAllString(html, -1))
	}
	if badDataRE.MatchString(html) {
		res.Errors = append(res.Errors, "生成物使用了 localStorage / indexedDB / fetch，违反数据桥契约")
	}

	toolNames := map[string]bool{}
	for _, m := range toolRE.FindAllStringSubmatch(html, -1) {
		name := m[1]
		res.ToolCalls++
		if !toolkit.Exists(name) {
			toolNames[name] = true
		}
	}
	if len(toolNames) > 0 {
		names := make([]string, 0, len(toolNames))
		for name := range toolNames {
			names = append(names, name)
		}
		sort.Strings(names)
		res.Errors = append(res.Errors, "调用了不存在的工具："+strings.Join(names, "、"))
	}

	ids := idRE.FindAllStringSubmatch(html, -1)
	seen := map[string]int{}
	dup := []string{}
	for _, id := range ids {
		if len(id) < 2 {
			continue
		}
		seen[id[1]]++
		if seen[id[1]] == 2 {
			dup = append(dup, id[1])
		}
	}
	if len(dup) > 0 {
		res.Warnings = append(res.Warnings, "重复 DOM id："+strings.Join(dup, "、"))
	}

	res.OK = len(res.Errors) == 0
	return res
}

func ErrorText(r Result) string {
	if len(r.Errors) == 0 {
		return ""
	}
	return strings.Join(r.Errors, "；")
}
