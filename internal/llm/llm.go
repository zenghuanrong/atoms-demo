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
	"sync/atomic"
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
6. 产物硬上限 60KB；视图按需求给，不要堆多余面板。重复代码抽成函数，不要为了压体积砍掉核心功能。

设计要求：现代扁平风格，浅色背景，主色不超过两种，圆角 10px 左右，间距统一；不要使用 emoji 当图标；不要写营销文案，直接给能用的工具。

复杂度按需求来：简单应用把核心流程做扎实即可，不要为了凑交互深度加多余的面板、动画或工具调用；确实需要时再用 Canvas、键盘/拖拽、音效、状态机、撤销重做、SVG 图表等能力。

时间基准必须统一：用 requestAnimationFrame 做循环时，回调参数 timestamp 是 performance.now() 基准，deltaTime 只能和上一次的 performance.now() 相减；绝对不要拿 Date.now() 去减 timestamp（会得到巨大的负数，表现为方块不会自动下落、倒计时不动、动画卡住）。需要展示当前真实时间就用 window.atoms.tools.call("now")。

画板 / Canvas 类应用的运行时契约，违反任何一条都算失败：
1. 画布尺寸必须在布局完成后再初始化：在 requestAnimationFrame 或 ResizeObserver 回调里读取尺寸，禁止脚本一开始就同步读 getBoundingClientRect 定尺寸；
2. 读到的宽高为 0 或异常时必须重试 / 重算，不能拿 0 尺寸建画布；
3. 统一用 pointerdown / pointermove / pointerup 事件，坐标先用 getBoundingClientRect() 把 clientX / clientY 换算成画布内坐标，不要直接用 clientX / clientY；
4. 画布尺寸变化时用 ctx.setTransform(1,0,0,1,0,0) 重置变换，禁止在 resize 回调里反复 ctx.scale 导致坐标系累积放大；
5. 每次重绘前先从 history 记录或底图恢复画布，再画当前路径，禁止只往上叠加当前路径，否则线条会糊成一团。

代码要求：原生 JS + DOM API，不用框架；用 IIFE 或命名空间把逻辑分成几块（如 state / render / events / storage），避免一个巨型函数；初始化时从 atomData.list 读取数据并渲染；所有写操作后重新渲染；表单提交后清空并关闭弹层；错误用页面内的提示条展示，不要 alert。`

const patchSystemPrompt = `你是 Atoms 的增量代码修改器。用户给出一个已经跑通的单文件 HTML 应用和一句修改要求，你要输出最小改动补丁。

输出格式（只能输出补丁块，不要输出整份 HTML，不要解释）：
<<<<<<< SEARCH
（原文里逐字出现的连续若干完整行，含原始缩进）
=======
（替换后的内容，可以是空，表示删除）
>>>>>>> REPLACE

硬性规则，违反任何一条都算失败：
0. 先定位根因再改：用户说「方块不会自动下落」「倒计时不动」「点了没反应」这类现象时，必须找到真正导致它不动的代码（常见是 requestAnimationFrame 的 timestamp 与 Date.now() 混用、定时器没启动、状态变量没更新），改那段逻辑；只改注释、文案、样式或无关变量视为没修好。
0.1 当用户反馈「画不出来 / 没反应 / 点不动」等运行时功能失效（尤其是画板、触摸、拖拽类交互），必须先定位初始化时机、坐标换算和事件绑定三处：画布是否在布局完成后才初始化、pointer 事件是否绑到正确元素、坐标是否经 getBoundingClientRect 换算；只改样式、只加注释、只换文案一律视为没修好。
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
func (c *Client) Patch(ctx context.Context, requirement string, plan model.Plan, previousHTML string, onProgress func(int, int)) (string, model.Meta, error) {
	if !c.CanPatch() {
		return "", model.Meta{}, ErrPatchUnsupported
	}
	started := time.Now()
	user := "当前应用（这是唯一需要修改的文件）：\n\n" + previousHTML +
		"\n\n修改要求：" + requirement +
		"\n\n应用方案（仅供参考，不要整份重写）：\n" + planText(plan) +
		"\n\n请只输出 SEARCH/REPLACE 补丁块。"
	// 补丁也走流式：改一版同样要几十秒，没有进度用户会以为卡死。
	body := map[string]any{
		"model":       c.Model,
		"temperature": 0,
		"max_tokens":  6000,
		"stream":      true,
		"messages": []map[string]string{
			{"role": "system", "content": patchSystemPrompt},
			{"role": "user", "content": user},
		},
	}
	content, err := c.streamChat(ctx, body, onProgress)
	if err != nil {
		return "", model.Meta{}, err
	}
	return content, model.Meta{Chars: len(content), MS: time.Since(started).Milliseconds(), Model: c.ModelName()}, nil
}

// sizeTier 按需求复杂度分档：目标体积区间与实现建议。
type sizeTier struct {
	Key    string
	Target string
	Advice string
}

func sizeTierFor(plan model.Plan) sizeTier {
	switch plan.Skill {
	case "game", "simulator":
		return sizeTier{"complex", "30–35KB", "复杂应用：可保留多面板、Canvas/音效/状态机等能力，但代码保持紧凑；超长产物允许走续写补齐收尾。"}
	case "dashboard", "editor":
		return sizeTier{"medium", "20–35KB", "中等应用：多视图或编辑器/看板足够，不要为凑体积加多余图表与面板。"}
	case "ledger", "todo", "expense", "inventory", "notes", "clock", "calc":
		return sizeTier{"simple", "8–15KB", "简单应用：不要堆功能，先把核心做对。数据类列表 + 新增/编辑 + 详情足够；交互类只保留核心流程，不加多余动画与工具调用。"}
	}
	if plan.Kind == "interactive" {
		return sizeTier{"medium", "20–35KB", "中等应用：多视图或编辑器/看板足够，不要为凑体积加多余图表与面板。"}
	}
	return sizeTier{"simple", "8–15KB", "简单应用：不要堆功能，先把核心做对。数据类列表 + 新增/编辑 + 详情足够；交互类只保留核心流程，不加多余动画与工具调用。"}
}

// sizeGuidance 输出本次复杂度档位的体积目标与实现建议，拼进用户消息。
func sizeGuidance(plan model.Plan) string {
	t := sizeTierFor(plan)
	return "本次复杂度档位：" + t.Key + "（目标体积 " + t.Target + "）。" + t.Advice
}

// Generate 调模型生成应用。onProgress 可选：流式写作中按节流回调已收字符数与行数，传 nil 表示不需要进度。
func (c *Client) Generate(ctx context.Context, requirement string, plan model.Plan, previousHTML string, onProgress func(int, int)) (string, model.Meta, error) {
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
	content, err := c.callArk(ctx, requirement, plan, previousHTML, onProgress)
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
		reqText = "修改要求：" + requirement + "\n\n已确认方案：\n" + planText(plan) + "\n" + sizeGuidance(plan) + toolHint
	} else {
		reqText = "需求：" + requirement + "\n\n已确认方案：\n" + planText(plan) + "\n" + sizeGuidance(plan) + "\n请严格按方案生成。" + toolHint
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

func (c *Client) callArk(ctx context.Context, requirement string, plan model.Plan, previousHTML string, onProgress func(int, int)) (string, error) {
	selfCheck := ""
	if plan.Extra != "" {
		selfCheck = "交付前逐条自查上面「用户附加要求」：每一条都必须有可见、可用的实现（不是注释、不是 TODO），缺任何一条都算不合格。"
	}
	user := "需求：" + requirement + "\n\n已确认方案：\n" + planText(plan) + "\n" + sizeGuidance(plan)
	if selfCheck != "" {
		user += "\n" + selfCheck
	}
	user += "\n请直接生成应用。"
	if selfCheck != "" {
		user += "\n" + selfCheck
	}
	if previousHTML != "" {
		user = "这是上一版应用的完整 HTML：\n\n" + previousHTML + "\n\n修改要求：" + requirement + "\n\n已确认方案：\n" + planText(plan) + "\n" + sizeGuidance(plan)
		if selfCheck != "" {
			user += "\n" + selfCheck
		}
		user += "\n请输出修改后的完整 HTML，未要求改动的部分保持原样。"
		if selfCheck != "" {
			user += "\n" + selfCheck
		}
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
	return c.streamChat(ctx, body, onProgress)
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
	out, err := c.streamChat(ctx, body, nil)
	if err != nil {
		return "", model.Meta{}, err
	}
	return out, model.Meta{Chars: len(out), MS: time.Since(started).Milliseconds(), Model: c.ModelName()}, nil
}

var (
	errStreamFirstByte = errors.New("模型首包超时")
	errStreamIdle      = errors.New("模型流空闲超时")
)

const (
	// streamFirstByteTimeout 请求发出后等待第一个 SSE 数据行的上限。
	streamFirstByteTimeout = 90 * time.Second
	// streamIdleTimeout 流中途相邻两个数据行之间的最大间隔。
	streamIdleTimeout = 60 * time.Second
)

// streamChat 走 OpenAI 兼容的 SSE 流，边收边拼正文。
// 只取 delta.content，忽略 reasoning_content；[DONE] 或流结束即收工。
// 阶段超时：首字节 90 秒、读流空闲 60 秒；这两类超时自动重试一次（新建连接、同一 body），
// 其余错误（HTTP 状态、空返回）不重试。父 ctx 取消立即返回。
func (c *Client) streamChat(ctx context.Context, body map[string]any, onProgress func(int, int)) (string, error) {
	for attempt := 0; attempt < 2; attempt++ {
		out, err := c.streamChatOnce(ctx, body, onProgress)
		if err == nil {
			return out, nil
		}
		if !errors.Is(err, errStreamFirstByte) && !errors.Is(err, errStreamIdle) {
			return "", err
		}
	}
	return "", fmt.Errorf("模型响应超时，已重试一次仍无响应，请稍后重试")
}

func (c *Client) streamChatOnce(ctx context.Context, body map[string]any, onProgress func(int, int)) (string, error) {
	raw, _ := json.Marshal(body)
	url := strings.TrimRight(c.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Accept", "text/event-stream")
	// 不设 Client.Timeout，整体时长交给 ctx（worker 预算）；分段超时由下面的计时器判定。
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

	lines := make(chan string)
	readDone := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
		for scanner.Scan() {
			select {
			case <-ctx.Done():
				readDone <- ctx.Err()
				return
			case lines <- scanner.Text():
			}
		}
		readDone <- scanner.Err()
	}()

	var b strings.Builder
	var chars, lineCount int32
	// 进度回调：每 2 秒最多推一次已收字符数与行数；结束时补一次终值。
	if onProgress != nil {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					onProgress(int(atomic.LoadInt32(&chars)), int(atomic.LoadInt32(&lineCount)))
				}
			}
		}()
		defer func() { onProgress(int(atomic.LoadInt32(&chars)), int(atomic.LoadInt32(&lineCount))) }()
	}
	firstByte := time.NewTimer(streamFirstByteTimeout)
	defer firstByte.Stop()
	var idle *time.Timer
	defer func() {
		if idle != nil {
			idle.Stop()
		}
	}()
	receivedFirst := false

	for {
		var idleCh <-chan time.Time
		if idle != nil {
			idleCh = idle.C
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-firstByte.C:
			return "", errStreamFirstByte
		case <-idleCh:
			return "", errStreamIdle
		case err := <-readDone:
			return b.String(), err
		case line, ok := <-lines:
			if !ok {
				select {
				case err := <-readDone:
					return b.String(), err
				default:
					return b.String(), nil
				}
			}
			if strings.HasPrefix(line, "data:") {
				payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				if payload != "" && payload != "[DONE]" {
					var chunk struct {
						Choices []struct {
							Delta struct {
								Content string `json:"content"`
							} `json:"delta"`
						} `json:"choices"`
					}
					if err := json.Unmarshal([]byte(payload), &chunk); err == nil {
						for _, ch := range chunk.Choices {
							b.WriteString(ch.Delta.Content)
							atomic.AddInt32(&chars, int32(len(ch.Delta.Content)))
							atomic.AddInt32(&lineCount, int32(strings.Count(ch.Delta.Content, "\n")))
						}
					}
				}
			}
			// 每收到一行就重置空闲计时器；首行到达后才启用空闲判定。
			if !receivedFirst {
				receivedFirst = true
				firstByte.Stop()
				idle = time.NewTimer(streamIdleTimeout)
			} else {
				idle.Reset(streamIdleTimeout)
			}
		}
	}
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

// judgeSystemPrompt 只做一件事：判断用户这句话是在"修/改现有应用"、"新建应用"，
// 还是两者都不是。输出极短，避免把分类变成又一次生成。
const judgeSystemPrompt = `你是应用生成平台的意图分类器。用户已经有一个可运行的应用，现在说了一句话。
请判断这句话属于哪一类：
- revise：在要求修好/改好/重做当前这个应用（报错、白屏、没法玩、太丑、要加功能、要换样式、要重新生成）
- new_app：明确要做一个全新的、与当前应用不同的应用
- none：既不是修也不是建（闲聊、提问、问怎么用、说不清楚要干什么）

只输出一行 JSON，不要解释，格式：{"action":"revise|new_app|none","reason":"不超过20字的中文理由"}`

// JudgeRepair 让模型复核一次意图。本地规则没判出来时才会调到这里，
// 所以它必须便宜、快、失败可降级：max_tokens 很小，超时由调用方控制。
func (c *Client) JudgeRepair(ctx context.Context, text string, hasVersion bool) (string, string, error) {
	hint := "当前项目还没有任何版本。"
	if hasVersion {
		hint = "当前项目已经有一个可运行的版本。"
	}
	body := map[string]any{
		"model":       c.Model,
		"temperature": 0,
		"max_tokens":  80,
		"stream":      false,
		"messages": []map[string]string{
			{"role": "system", "content": judgeSystemPrompt + "\n" + hint},
			{"role": "user", "content": text},
		},
	}
	content, err := c.callChat(ctx, body)
	if err != nil {
		return "", "", err
	}
	verdict, reason := parseVerdict(content)
	return verdict, reason, nil
}

// parseVerdict 容错解析模型输出：优先当 JSON，解析不出来再按关键词兜底，
// 都认不出来就返回 none，交给本地引导，绝不因为格式问题把用户的修改请求吞掉。
func parseVerdict(content string) (string, string) {
	trimmed := strings.TrimSpace(content)
	if start := strings.Index(trimmed, "{"); start >= 0 {
		if end := strings.LastIndex(trimmed, "}"); end > start {
			var parsed struct {
				Action string `json:"action"`
				Reason string `json:"reason"`
			}
			if err := json.Unmarshal([]byte(trimmed[start:end+1]), &parsed); err == nil {
				action := strings.ToLower(strings.TrimSpace(parsed.Action))
				switch action {
				case "revise", "new_app", "none":
					return action, strings.TrimSpace(parsed.Reason)
				}
			}
		}
	}
	lower := strings.ToLower(trimmed)
	switch {
	case strings.Contains(lower, "revise"):
		return "revise", "模型判定为修改/修复现有应用"
	case strings.Contains(lower, "new_app") || strings.Contains(lower, "new app"):
		return "new_app", "模型判定为新建应用"
	}
	return "none", ""
}
