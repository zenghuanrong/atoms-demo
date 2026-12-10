package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"atoms-full/internal/model"
)

const systemPrompt = `你是 Atoms 的代码生成器。用户描述需求，你要输出一个可以直接运行的单文件 Web 应用。

必须遵守以下契约，违反任何一条都算失败：
1. 只输出一个 ` + "```html" + ` 代码块，从 <!DOCTYPE html> 开始，到 </html> 结束；代码块外不写任何解释。
2. 单文件：CSS 写在 <style> 里，JS 写在 <script> 里。零外链：不引用 CDN、远程字体、远程图片；图标用内联 SVG，字体用系统字体栈。
3. 数据只能通过平台注入的 window.atomData 读写，禁止使用 localStorage、IndexedDB 和 fetch。可用方法：
   - window.atomData.list(collection) 返回 Promise<数组>
   - window.atomData.create(collection, record) 返回 Promise<带 id 的记录>
   - window.atomData.update(collection, id, patch) 返回 Promise<更新后的记录>
   - window.atomData.remove(collection, id) 返回 Promise<true>
   记录 id 由平台生成，前端不要自己造 id；集合名用英文小写，例如 "items"。
3.1 需要当前时间、四则运算、随机数、唯一 id、字数统计时，用平台注入的 window.atoms.tools.call(name, args)，它返回 Promise，不要自己实现时间/计算逻辑，更不要发网络请求。可用工具：
   - call("now", {timezone?}) 返回 {iso, human, weekday, timezone}，human 已经是可直接显示的中文时间字符串，不要传给 new Date()
   - call("calc", {expression}) 返回 {expression, value}
   - call("uuid") 返回 {id}
   - call("rand_int", {min, max}) 返回 {value}
   - call("text_stats", {text}) 返回 {chars, words, lines}
   工具调用必须用 try/catch 包住，失败时降级到本地实现，保证页面还能用。
4. 每个按钮都必须有真实的事件处理；DOM id 唯一；不写 TODO、不写占位文案、不写"功能开发中"。
5. 生成的应用必须中文界面，适配手机宽度，具备空态、必填校验、删除确认。
6. 体积控制在 120KB 以内；最多 4 个主视图（例如列表 + 详情 + 统计 + 设置），也可以单页多面板。不要为了压体积砍掉功能，宁可把重复代码抽成函数。

设计要求：现代扁平风格，浅色背景，主色不超过两种，圆角 10px 左右，间距统一；不要使用 emoji 当图标；不要写营销文案，直接给能用的工具。

复杂度要求：允许做真正有交互深度的应用，不要只做增删改查表单。在单文件 + 零外链的前提下，以下能力都可以用，鼓励按需求选用：
- Canvas 2D 渲染 + requestAnimationFrame 动画循环（游戏、博弈模拟、图表、粒子/物理沙盘、像素画板）
- 键盘事件（keydown/keyup，含方向键与 WASD）、Pointer/Touch 拖拽（pointerdown/move/up）、缩放与吸附
- WebAudio 生成音效或节拍（AudioContext 合成，不加载音频文件）
- 明确的状态机：菜单 / 进行中 / 暂停 / 结算，或 编辑 / 预览 / 导出
- 算法逻辑：寻路、碰撞检测、排序与筛选、分页、撤销重做（undo/redo 栈）、本地缓存草稿
- 复杂表单：多步向导、动态增删行、字段联动与校验、批量操作、键盘快捷键
- 基于数据的可视化：内联 SVG 折线/柱状/环形图、热力格子、进度条组，全部自己算自己画

代码要求：原生 JS + DOM API，不用框架；用 IIFE 或命名空间把逻辑分成几块（如 state / render / events / storage），避免一个巨型函数；初始化时从 atomData.list 读取数据并渲染；所有写操作后重新渲染；表单提交后清空并关闭弹层；错误用页面内的提示条展示，不要 alert。`

const patchSystemPrompt = `你是 Atoms 的增量代码修改器。用户给出一个已经跑通的单文件 HTML 应用和一句修改要求，你要输出最小改动补丁。

输出格式（只能输出补丁块，不要输出整份 HTML，不要解释）：
<<<<<<< SEARCH
（原文里逐字出现的连续若干完整行，含原始缩进）
=======
（替换后的内容，可以是空，表示删除）
>>>>>>> REPLACE

硬性规则，违反任何一条都算失败：
1. SEARCH 必须是原文里逐字存在的连续完整行，不能改写缩进、不能补空格、不能加省略号、不能只写片段行的半句；SEARCH 必须在原文里唯一出现，否则请多复制上下几行让它唯一。
2. 只输出需要改动的块，未改动的代码一个字都不要复述。通常一个需求 1~4 个块就够。
3. 新增内容：如果只是追加，SEARCH 写插入点前后的一两行原文，REPLACE 写原文再加新行；纯追加到 body 末尾允许 SEARCH 为空。
4. 删除内容：REPLACE 留空。
5. 多个块按从上到下的顺序给出；块与块之间不要重叠同一个位置。
6. 不要用 markdown 代码块包裹整份文档；除补丁标记外不要输出任何自然语言。

代码契约必须继续满足：单文件、零外链、数据只能走 window.atomData（禁止 localStorage / IndexedDB / fetch）、按钮必须有真实事件、中文界面、适配手机。需要时间/计算/随机数时可以调用 window.atoms.tools.call（同样禁止直接 fetch）。修改时不要破坏已有功能和已有 class/id，除非用户明确要求。`

// ErrPatchUnsupported 表示当前模型配置不支持补丁模式。
var ErrPatchUnsupported = errors.New("当前模型配置不支持补丁模式")

type Client struct {
	GatewayURL string
	BaseURL    string
	APIKey     string
	Model      string
}

type gatewayArtifact struct {
	HTML string `json:"html"`
	Meta struct {
		Chars int    `json:"chars"`
		MS    int64  `json:"ms"`
		Note  string `json:"note"`
	} `json:"meta"`
}

type arkResponse struct {
	Choices []struct {
		Message struct {
			Content any `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

const continuePrompt = `你负责续写一个被截断的单文件 HTML 应用。规则：
1. 只输出剩余的代码，从用户给出的片段之后继续，直到 </html> 结束。
2. 不要重复已有代码，不要重新输出 <!DOCTYPE、<html>、<head> 的开头部分。
3. 不要输出解释、不要输出多余的空行，直接给代码。
4. 保持原有代码风格、命名和变量（同一套 state、同一批 DOM id），不要引入新的全局变量名。
5. 零外链，样式与脚本继续内联。`

func (c *Client) ModelName() string {
	if c.Model != "" {
		return c.Model
	}
	if c.GatewayURL != "" {
		return "ark-gateway"
	}
	return "unknown"
}

// CanPatch 表示当前配置能否走真正的增量补丁模式。
// 旧的最小版网关只会回整份 HTML，因此补丁模式必须直连模型。
func (c *Client) CanPatch() bool {
	return c.BaseURL != "" && c.APIKey != "" && c.Model != ""
}

// Patch 让模型只输出 SEARCH/REPLACE 补丁块，返回原始补丁文本。
func (c *Client) Patch(ctx context.Context, requirement string, plan model.Plan, previousHTML string) (string, model.Meta, error) {
	if !c.CanPatch() {
		return "", model.Meta{}, ErrPatchUnsupported
	}
	started := time.Now()
	user := "当前应用（这是唯一需要修改的文件）：\n\n" + previousHTML +
		"\n\n修改要求：" + requirement +
		"\n\n应用方案（仅供参考，不要整份重写）：\n" + planText(plan) +
		"\n\n请只输出 SEARCH/REPLACE 补丁块。"
	body := map[string]any{
		"model":       c.Model,
		"temperature": 0,
		"max_tokens":  6000,
		"stream":      false,
		"messages": []map[string]string{
			{"role": "system", "content": patchSystemPrompt},
			{"role": "user", "content": user},
		},
	}
	content, err := c.callChat(ctx, body)
	if err != nil {
		return "", model.Meta{}, err
	}
	return content, model.Meta{Chars: len(content), MS: time.Since(started).Milliseconds(), Model: c.ModelName()}, nil
}

func (c *Client) Generate(ctx context.Context, requirement string, plan model.Plan, previousHTML string) (string, model.Meta, error) {
	started := time.Now()
	if c.GatewayURL != "" {
		html, chars, err := c.callGateway(ctx, requirement, plan, previousHTML)
		if err != nil {
			return "", model.Meta{}, err
		}
		return html, model.Meta{Chars: chars, MS: time.Since(started).Milliseconds(), Model: c.ModelName()}, nil
	}
	if c.BaseURL == "" || c.APIKey == "" || c.Model == "" {
		return "", model.Meta{}, fmt.Errorf("缺少模型配置：MODEL_BASE_URL / MODEL_API_KEY / MODEL_NAME，或配置 MODEL_GATEWAY_URL")
	}
	content, err := c.callArk(ctx, requirement, plan, previousHTML)
	if err != nil {
		return "", model.Meta{}, err
	}
	return content, model.Meta{Chars: len(content), MS: time.Since(started).Milliseconds(), Model: c.ModelName()}, nil
}

func planText(plan model.Plan) string {
	var b strings.Builder
	b.WriteString("标题：" + plan.Title + "\n")
	b.WriteString("摘要：" + plan.Summary + "\n")
	if len(plan.Entities) > 0 {
		b.WriteString("数据实体：\n")
		for _, e := range plan.Entities {
			b.WriteString("- " + e.Name + "：" + strings.Join(e.Fields, "、") + "\n")
		}
	}
	if len(plan.Views) > 0 {
		b.WriteString("页面：" + strings.Join(plan.Views, "、") + "\n")
	}
	b.WriteString("设计：" + plan.Design + "\n")
	if plan.Skill != "" {
		b.WriteString("技能包：" + plan.Skill + "\n")
	}
	if plan.SkillHints != "" {
		b.WriteString("技能要点：" + plan.SkillHints + "\n")
	}
	if plan.Extra != "" {
		b.WriteString("用户附加要求（必须满足）：\n" + plan.Extra + "\n")
	}
	return b.String()
}

func (c *Client) callGateway(ctx context.Context, requirement string, plan model.Plan, previousHTML string) (string, int, error) {
	toolHint := "\n\n平台能力：页面里已经注入 window.atomData（数据读写）和 window.atoms.tools.call(name, args)（实时能力，返回 Promise）。" +
		"需要当前时间、四则运算、随机数、唯一 id、字数统计时，必须调用 window.atoms.tools.call，不要自己实现，也不要发网络请求；调用要 try/catch，失败时降级到本地实现。" +
		"可用工具：now({timezone?})、calc({expression})、uuid()、rand_int({min,max})、text_stats({text})。now 返回的 human 字段是可直接显示的中文时间字符串，不要再套 new Date()。"
	reqText := requirement
	if previousHTML != "" {
		reqText = "修改要求：" + requirement + "\n\n已确认方案：\n" + planText(plan) + toolHint
	} else {
		reqText = "需求：" + requirement + "\n\n已确认方案：\n" + planText(plan) + "\n请严格按方案生成。" + toolHint
	}
	body := map[string]any{
		"requirement": reqText,
		"appKey":      "atoms-full",
	}
	if previousHTML != "" {
		body["previousHtml"] = previousHTML
	}
	raw, _ := json.Marshal(body)
	client := &http.Client{Timeout: 150 * time.Second}
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.GatewayURL, bytes.NewReader(raw))
		if err != nil {
			return "", 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("模型网关请求失败：%w", err)
			if attempt < 3 && waitGateway(ctx) {
				continue
			}
			return "", 0, lastErr
		}
		if resp.StatusCode != http.StatusOK {
			text, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			resp.Body.Close()
			lastErr = fmt.Errorf("模型网关返回 %d：%s", resp.StatusCode, strings.TrimSpace(string(text)))
			if attempt < 3 && waitGateway(ctx) {
				continue
			}
			return "", 0, lastErr
		}
		if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
			var wake struct {
				Status  string `json:"status"`
				Message string `json:"message"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&wake)
			resp.Body.Close()
			lastErr = fmt.Errorf("模型网关返回 %s：%s", wake.Status, wake.Message)
			if attempt < 3 && waitGateway(ctx) {
				continue
			}
			return "", 0, lastErr
		}
		html, chars, err := parseGatewaySSE(resp.Body)
		resp.Body.Close()
		if err != nil {
			lastErr = err
			if attempt < 3 && waitGateway(ctx) {
				continue
			}
			return "", 0, err
		}
		return html, chars, nil
	}
	return "", 0, lastErr
}

func waitGateway(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(2 * time.Second):
		return true
	}
}

func parseGatewaySSE(body io.Reader) (string, int, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 1024), 1024*1024)
	var event, data string
	var artifact *gatewayArtifact
	var gatewayErr string
	consume := func() {
		if data == "" {
			return
		}
		switch event {
		case "artifact":
			var a gatewayArtifact
			if err := json.Unmarshal([]byte(data), &a); err == nil {
				artifact = &a
			}
		case "error":
			var e struct {
				Message string `json:"message"`
			}
			if err := json.Unmarshal([]byte(data), &e); err == nil {
				gatewayErr = e.Message
			}
		}
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			consume()
			event, data = "", ""
			continue
		}
		if strings.HasPrefix(line, "event:") {
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			data += strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		}
	}
	consume()
	if err := scanner.Err(); err != nil {
		return "", 0, err
	}
	if artifact == nil {
		if gatewayErr != "" {
			return "", 0, fmt.Errorf("%s", gatewayErr)
		}
		return "", 0, fmt.Errorf("模型网关没有返回 artifact")
	}
	return artifact.HTML, artifact.Meta.Chars, nil
}

func (c *Client) callArk(ctx context.Context, requirement string, plan model.Plan, previousHTML string) (string, error) {
	user := "需求：" + requirement + "\n\n已确认方案：\n" + planText(plan) + "\n请直接生成应用。"
	if previousHTML != "" {
		user = "这是上一版应用的完整 HTML：\n\n" + previousHTML + "\n\n修改要求：" + requirement + "\n\n已确认方案：\n" + planText(plan) + "\n请输出修改后的完整 HTML，未要求改动的部分保持原样。"
	}
	body := map[string]any{
		"model":       c.Model,
		"temperature": 0.2,
		"max_tokens":  24000,
		"stream":      true,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": user},
		},
	}
	// 流式：24000 token 的产物要跑好几分钟，非流式会整段卡在等响应头直到超时。
	return c.streamChat(ctx, body)
}

// Continue 只让模型产出「剩余的那一段」：产物被 max_tokens 截断时，
// 整份重写等于再付一次完整生成的代价，续写能把修复成本压到几十分之一。
func (c *Client) Continue(ctx context.Context, plan model.Plan, tail, problems string) (string, model.Meta, error) {
	started := time.Now()
	if c.GatewayURL != "" || c.BaseURL == "" || c.APIKey == "" || c.Model == "" {
		return "", model.Meta{}, fmt.Errorf("模型配置不支持续写")
	}
	user := "下面是一个单文件 HTML 应用的最后一段代码，它的输出在这里被长度上限截断了（后面还有内容，但缺少 </html> 收尾）。\n" +
		"请只输出「从断点继续到文档结束」的剩余代码：不要重复已给出的任何一行，不要重新写 <!DOCTYPE 或 <html 开头，不要输出解释文字。\n\n" +
		"已确认方案：\n" + planText(plan) + "\n\n" +
		"同时注意这些校验问题：\n- " + problems + "\n\n" +
		"已有代码的结尾片段（从这之后接续）：\n" + tail
	body := map[string]any{
		"model":       c.Model,
		"temperature": 0.2,
		"max_tokens":  16000,
		"stream":      true,
		"messages": []map[string]string{
			{"role": "system", "content": continuePrompt},
			{"role": "user", "content": user},
		},
	}
	out, err := c.streamChat(ctx, body)
	if err != nil {
		return "", model.Meta{}, err
	}
	return out, model.Meta{Chars: len(out), MS: time.Since(started).Milliseconds(), Model: c.ModelName()}, nil
}

// streamChat 走 OpenAI 兼容的 SSE 流，边收边拼正文。
// 只取 delta.content，忽略 reasoning_content；[DONE] 或流结束即收工。
func (c *Client) streamChat(ctx context.Context, body map[string]any) (string, error) {
	raw, _ := json.Marshal(body)
	url := strings.TrimRight(c.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Accept", "text/event-stream")
	// 不设 Client.Timeout，交给 ctx（worker 预算）控制整体时长。
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("模型接口请求失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("模型接口返回 %d：%s", resp.StatusCode, strings.TrimSpace(string(text)))
	}
	var b strings.Builder
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" {
			continue
		}
		if payload == "[DONE]" {
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			continue
		}
		for _, ch := range chunk.Choices {
			b.WriteString(ch.Delta.Content)
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("读取模型流失败：%w", err)
	}
	out := b.String()
	if strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("模型返回为空")
	}
	return out, nil
}

func (c *Client) callChat(ctx context.Context, body map[string]any) (string, error) {
	raw, _ := json.Marshal(body)
	url := strings.TrimRight(c.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	// 120KB 契约下模型输出可能上万 token，150s 不够用；给到 320s，
	// 仍小于 worker 的 6 分钟预算，留出校验与落库时间。
	client := &http.Client{Timeout: 320 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("模型接口请求失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("模型接口返回 %d：%s", resp.StatusCode, strings.TrimSpace(string(text)))
	}
	var data arkResponse
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return "", err
	}
	if len(data.Choices) == 0 {
		return "", fmt.Errorf("模型返回为空")
	}
	switch content := data.Choices[0].Message.Content.(type) {
	case string:
		return content, nil
	case []any:
		var b strings.Builder
		for _, part := range content {
			if m, ok := part.(map[string]any); ok {
				if text, ok := m["text"].(string); ok {
					b.WriteString(text)
				}
			}
		}
		return b.String(), nil
	}
	return "", fmt.Errorf("模型返回里没有可用的正文")
}
