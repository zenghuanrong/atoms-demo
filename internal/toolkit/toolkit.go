package toolkit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"
)

// Meta 描述一个工具，供前端、模型和校验器共同使用。
type Meta struct {
	Name        string         `json:"name"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Params      map[string]any `json:"params"`
	ReadOnly    bool           `json:"readOnly"`
}

type Tool struct {
	Meta
	Run func(ctx context.Context, args map[string]any) (any, error)
}

var (
	mu    sync.RWMutex
	table = map[string]*Tool{}
)

func register(t *Tool) {
	mu.Lock()
	defer mu.Unlock()
	table[t.Name] = t
}

func All() []Meta {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Meta, 0, len(table))
	for _, name := range order() {
		if t, ok := table[name]; ok {
			out = append(out, t.Meta)
		}
	}
	return out
}

func Exists(name string) bool {
	mu.RLock()
	defer mu.RUnlock()
	_, ok := table[name]
	return ok
}

func Order() []string { return order() }

func order() []string {
	return []string{"now", "calc", "uuid", "rand_int", "text_stats"}
}

var ErrToolNotFound = errors.New("工具不存在")

func Call(ctx context.Context, name string, args map[string]any) (any, error) {
	mu.RLock()
	t, ok := table[name]
	mu.RUnlock()
	if !ok {
		return nil, ErrToolNotFound
	}
	if len(args) > 0 {
		if raw := fmt.Sprint(args); len(raw) > 32*1024 {
			return nil, errors.New("参数超过 32KB")
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return t.Run(cctx, args)
}

func init() {
	register(&Tool{
		Meta: Meta{
			Name: "now", Title: "当前时间", ReadOnly: true,
			Description: "返回指定时区的当前时间，默认 Asia/Shanghai",
			Params: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"timezone": map[string]any{"type": "string", "description": "IANA 时区，例如 Asia/Shanghai"},
				},
			},
		},
		Run: func(ctx context.Context, args map[string]any) (any, error) {
			tz := str(args, "timezone")
			if tz == "" {
				tz = "Asia/Shanghai"
			}
			loc, err := time.LoadLocation(tz)
			if err != nil {
				return nil, fmt.Errorf("时区不合法：%s", tz)
			}
			now := time.Now().In(loc)
			return map[string]any{
				"iso":      now.Format(time.RFC3339),
				"human":    now.Format("2006年01月02日 15:04:05"),
				"weekday":  "周" + []string{"日", "一", "二", "三", "四", "五", "六"}[int(now.Weekday())],
				"timezone": tz,
				"unix":     now.Unix(),
			}, nil
		},
	})

	register(&Tool{
		Meta: Meta{
			Name: "calc", Title: "计算器", ReadOnly: true,
			Description: "计算四则运算表达式，支持 + - * / % 和括号",
			Params: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"expression": map[string]any{"type": "string", "description": "例如 (12+8)*3/2"},
				},
				"required": []string{"expression"},
			},
		},
		Run: func(ctx context.Context, args map[string]any) (any, error) {
			expr := str(args, "expression")
			if expr == "" {
				return nil, errors.New("缺少 expression")
			}
			value, err := eval(expr)
			if err != nil {
				return map[string]any{"expression": expr, "ok": false, "error": err.Error()}, nil
			}
			return map[string]any{"expression": expr, "value": value}, nil
		},
	})

	register(&Tool{
		Meta: Meta{
			Name: "uuid", Title: "生成 ID", ReadOnly: true,
			Description: "生成一个随机 id，可用于前端临时主键",
			Params:      map[string]any{"type": "object", "properties": map[string]any{}},
		},
		Run: func(ctx context.Context, args map[string]any) (any, error) {
			var b [8]byte
			_, _ = rand.Read(b[:])
			return map[string]any{"id": hex.EncodeToString(b[:])}, nil
		},
	})

	register(&Tool{
		Meta: Meta{
			Name: "rand_int", Title: "随机整数", ReadOnly: true,
			Description: "返回 [min,max] 区间内的随机整数",
			Params: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"min": map[string]any{"type": "number"},
					"max": map[string]any{"type": "number"},
				},
			},
		},
		Run: func(ctx context.Context, args map[string]any) (any, error) {
			lo := num(args, "min", 0)
			hi := num(args, "max", 100)
			if hi < lo {
				return nil, errors.New("max 不能小于 min")
			}
			var b [8]byte
			_, _ = rand.Read(b[:])
			frac := float64(uint64(b[0])<<48|uint64(b[1])<<40|uint64(b[2])<<32|uint64(b[3])<<24|uint64(b[4])<<16|uint64(b[5])<<8|uint64(b[6])) / float64(uint64(1)<<56)
			value := int64(math.Floor(lo + frac*float64(hi-lo+1)))
			if value > int64(hi) {
				value = int64(hi)
			}
			return map[string]any{"value": value}, nil
		},
	})

	register(&Tool{
		Meta: Meta{
			Name: "text_stats", Title: "文本统计", ReadOnly: true,
			Description: "统计字符数、去空白字符数、行数与词数",
			Params: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"text": map[string]any{"type": "string"},
				},
				"required": []string{"text"},
			},
		},
		Run: func(ctx context.Context, args map[string]any) (any, error) {
			text := str(args, "text")
			fields := strings.Fields(text)
			lines := 0
			if text != "" {
				lines = strings.Count(text, "\n") + 1
			}
			return map[string]any{
				"chars":   len([]rune(text)),
				"noSpace": len([]rune(strings.Join(fields, ""))),
				"words":   len(fields),
				"lines":   lines,
			}, nil
		},
	})
}

func str(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	if v, ok := args[key]; ok {
		if s, ok := v.(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func num(args map[string]any, key string, fallback float64) float64 {
	if args == nil {
		return fallback
	}
	switch v := args[key].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			return f
		}
	}
	return fallback
}

// eval 是一个只认四则运算的递归下降求值器，不执行任何代码。
func eval(expr string) (float64, error) {
	s := strings.ReplaceAll(expr, " ", "")
	s = strings.ReplaceAll(s, "×", "*")
	s = strings.ReplaceAll(s, "÷", "/")
	if s == "" {
		return 0, errors.New("表达式为空")
	}
	p := &parser{src: s}
	v, err := p.expr()
	if err != nil {
		return 0, err
	}
	if p.pos < len(p.src) {
		return 0, fmt.Errorf("表达式在第 %d 个字符处无法解析", p.pos+1)
	}
	if math.IsInf(v, 0) || math.IsNaN(v) {
		return 0, errors.New("结果不是有限数")
	}
	return v, nil
}

type parser struct {
	src string
	pos int
}

func (p *parser) peek() byte {
	if p.pos < len(p.src) {
		return p.src[p.pos]
	}
	return 0
}

func (p *parser) expr() (float64, error) {
	v, err := p.term()
	if err != nil {
		return 0, err
	}
	for {
		switch p.peek() {
		case '+':
			p.pos++
			r, err := p.term()
			if err != nil {
				return 0, err
			}
			v += r
		case '-':
			p.pos++
			r, err := p.term()
			if err != nil {
				return 0, err
			}
			v -= r
		default:
			return v, nil
		}
	}
}

func (p *parser) term() (float64, error) {
	v, err := p.factor()
	if err != nil {
		return 0, err
	}
	for {
		switch p.peek() {
		case '*':
			p.pos++
			r, err := p.factor()
			if err != nil {
				return 0, err
			}
			v *= r
		case '/':
			p.pos++
			r, err := p.factor()
			if err != nil {
				return 0, err
			}
			if r == 0 {
				return 0, errors.New("除数不能为 0")
			}
			v /= r
		case '%':
			p.pos++
			r, err := p.factor()
			if err != nil {
				return 0, err
			}
			if r == 0 {
				return 0, errors.New("取模不能为 0")
			}
			v = math.Mod(v, r)
		default:
			return v, nil
		}
	}
}

func (p *parser) factor() (float64, error) {
	if p.peek() == '-' {
		p.pos++
		v, err := p.factor()
		return -v, err
	}
	if p.peek() == '+' {
		p.pos++
		return p.factor()
	}
	if p.peek() == '(' {
		p.pos++
		v, err := p.expr()
		if err != nil {
			return 0, err
		}
		if p.peek() != ')' {
			return 0, errors.New("括号不匹配")
		}
		p.pos++
		return v, nil
	}
	start := p.pos
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if (c >= '0' && c <= '9') || c == '.' {
			p.pos++
			continue
		}
		break
	}
	if start == p.pos {
		return 0, fmt.Errorf("非法字符 %q", p.peek())
	}
	v, err := strconv.ParseFloat(p.src[start:p.pos], 64)
	if err != nil {
		return 0, fmt.Errorf("数字不合法：%s", p.src[start:p.pos])
	}
	return v, nil
}
