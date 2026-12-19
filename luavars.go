package main

// A parser for WoW SavedVariables files: a list of `Name = value` assignments where values are
// nil, booleans, numbers, strings and tables. WoW writes them with CRLF line endings, `["key"] = value,`
// fields, and `value, -- [1]` for sequence entries.
//
// Tables become []any when their keys are exactly 1..n (Lua sequences), otherwise map[string]any
// (numeric keys turned into strings). Numbers become float64. That maps straight onto JSON.
//
// An infinite or not-a-number value (an addon stored math.huge or 0/0) comes out the way the game's C
// library prints it, any of: inf, -inf, nan, -nan, -nan(ind), nan(snan), and on older Windows builds
// 1.#INF, -1.#INF, -1.#IND, 1.#QNAN. None of them is a Lua number: the game itself reads a bare inf
// or nan as an unset global (nil) and fails on the others. Here they all read as nil, so the field
// is left out instead of the whole file being skipped (and JSON, for uploads and the app window,
// couldn't carry them anyway). As a table key they become a string ("+Inf", "-Inf", "NaN").

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

const maxDepth = 200

func ParseSavedVariables(src []byte) (map[string]any, error) {
	p := &luaParser{src: src}
	out := map[string]any{}
	for {
		p.skipSpace()
		if p.eof() {
			return out, nil
		}
		name, ok := p.name()
		if !ok {
			return nil, p.errorf("expected a variable name")
		}
		p.skipSpace()
		if !p.consume('=') {
			return nil, p.errorf("expected '=' after %s", name)
		}
		v, err := p.fieldValue(0)
		if err != nil {
			return nil, err
		}
		out[name] = v
	}
}

type luaParser struct {
	src []byte
	pos int
}

func (p *luaParser) eof() bool { return p.pos >= len(p.src) }

func (p *luaParser) peek(offset int) byte {
	if p.pos+offset < len(p.src) {
		return p.src[p.pos+offset]
	}
	return 0
}

func (p *luaParser) consume(c byte) bool {
	if !p.eof() && p.src[p.pos] == c {
		p.pos++
		return true
	}
	return false
}

func (p *luaParser) errorf(format string, args ...any) error {
	line := 1 + strings.Count(string(p.src[:min(p.pos, len(p.src))]), "\n")
	return fmt.Errorf("saved variables, line %d: %s", line, fmt.Sprintf(format, args...))
}

func isNameStart(c byte) bool { return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }
func isDigit(c byte) bool     { return c >= '0' && c <= '9' }
func isNameChar(c byte) bool  { return isNameStart(c) || isDigit(c) }

func (p *luaParser) skipSpace() {
	if p.pos == 0 && len(p.src) >= 3 && p.src[0] == 0xEF && p.src[1] == 0xBB && p.src[2] == 0xBF {
		p.pos = 3 // UTF-8 byte order mark
	}
	for !p.eof() {
		c := p.src[p.pos]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			p.pos++
			continue
		}
		if c == '-' && p.peek(1) == '-' {
			p.pos += 2
			if level, ok := p.longBracketOpen(); ok {
				p.skipToLongBracketClose(level)
				continue
			}
			for !p.eof() && p.src[p.pos] != '\n' {
				p.pos++
			}
			continue
		}
		return
	}
}

// At "[[" or "[==[": consume it and return the level (number of '=').
func (p *luaParser) longBracketOpen() (int, bool) {
	if p.peek(0) != '[' {
		return 0, false
	}
	level := 0
	for p.peek(1+level) == '=' {
		level++
	}
	if p.peek(1+level) != '[' {
		return 0, false
	}
	p.pos += 2 + level
	return level, true
}

func (p *luaParser) skipToLongBracketClose(level int) (string, bool) {
	closer := "]" + strings.Repeat("=", level) + "]"
	idx := strings.Index(string(p.src[p.pos:]), closer)
	if idx < 0 {
		p.pos = len(p.src)
		return "", false
	}
	s := string(p.src[p.pos : p.pos+idx])
	p.pos += idx + len(closer)
	return s, true
}

func (p *luaParser) name() (string, bool) {
	if p.eof() || !isNameStart(p.src[p.pos]) {
		return "", false
	}
	start := p.pos
	for !p.eof() && isNameChar(p.src[p.pos]) {
		p.pos++
	}
	return string(p.src[start:p.pos]), true
}

func (p *luaParser) value(depth int) (any, error) {
	if depth > maxDepth {
		return nil, p.errorf("tables nested too deeply")
	}
	p.skipSpace()
	if p.eof() {
		return nil, p.errorf("unexpected end of file")
	}
	c := p.src[p.pos]
	switch {
	case c == '{':
		return p.table(depth)
	case c == '"' || c == '\'':
		return p.str()
	case c == '[':
		if level, ok := p.longBracketOpen(); ok {
			s, closed := p.skipToLongBracketClose(level)
			if !closed {
				return nil, p.errorf("unterminated long string")
			}
			// Lua drops a newline right after the opening bracket.
			s = strings.TrimPrefix(strings.TrimPrefix(s, "\r"), "\n")
			return s, nil
		}
		return nil, p.errorf("unexpected '['")
	case c == '-' || c == '.' || isDigit(c):
		return p.number()
	case isNameStart(c):
		start := p.pos
		word, _ := p.name()
		switch word {
		case "nil":
			return nil, nil
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
		if f, ok := p.nonFinite(word, false); ok {
			return f, nil
		}
		p.pos = start
		return nil, p.errorf("unexpected word %q", word)
	}
	return nil, p.errorf("unexpected character %q", c)
}

// fieldValue reads a value that goes into a variable or a table field: a number that isn't finite
// reads as nil (see the top of this file).
func (p *luaParser) fieldValue(depth int) (any, error) {
	v, err := p.value(depth)
	if f, ok := v.(float64); ok && (math.IsInf(f, 0) || math.IsNaN(f)) {
		return nil, err
	}
	return v, err
}

// nonFinite reads inf, infinity or nan in any case, with an optional suffix like (ind) or (snan),
// once its word is consumed.
func (p *luaParser) nonFinite(word string, negative bool) (float64, bool) {
	var f float64
	switch strings.ToLower(word) {
	case "inf", "infinity":
		f = math.Inf(1)
		if negative {
			f = math.Inf(-1)
		}
	case "nan":
		f = math.NaN()
	default:
		return 0, false
	}
	if p.peek(0) == '(' {
		n := 1
		for isNameChar(p.peek(n)) {
			n++
		}
		if p.peek(n) == ')' {
			p.pos += n + 1
		}
	}
	return f, true
}

func (p *luaParser) number() (float64, error) {
	start := p.pos
	negative := p.consume('-')
	if !p.eof() && isNameStart(p.src[p.pos]) { // -inf, -nan, -nan(ind)
		word, _ := p.name()
		if f, ok := p.nonFinite(word, negative); ok {
			return f, nil
		}
		return 0, p.errorf("bad number %q", string(p.src[start:p.pos]))
	}
	hex := p.peek(0) == '0' && (p.peek(1) == 'x' || p.peek(1) == 'X')
	if hex {
		p.pos += 2
	}
	for !p.eof() {
		c := p.src[p.pos]
		switch {
		case isDigit(c) || c == '.':
		case hex && ((c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')):
		case !hex && (c == 'e' || c == 'E'):
			if n := p.peek(1); n == '+' || n == '-' {
				p.pos++
			}
		default:
			goto done
		}
		p.pos++
	}
done:
	if !hex && p.peek(0) == '#' && isNameChar(p.peek(1)) {
		// Older Windows builds: 1.#INF, -1.#INF, -1.#IND, 1.#QNAN, 1.#SNAN (maybe 1.#INF00, 1.#IND00e+000).
		p.pos++
		for !p.eof() {
			c := p.src[p.pos]
			if !isNameChar(c) && !((c == '+' || c == '-') && (p.src[p.pos-1] == 'e' || p.src[p.pos-1] == 'E')) {
				break
			}
			p.pos++
		}
		if strings.Contains(strings.ToUpper(string(p.src[start:p.pos])), "#INF") {
			if negative {
				return math.Inf(-1), nil
			}
			return math.Inf(1), nil
		}
		return math.NaN(), nil
	}
	token := string(p.src[start:p.pos])
	if hex {
		n, err := strconv.ParseInt(token, 0, 64)
		if err != nil {
			return 0, p.errorf("bad number %q", token)
		}
		return float64(n), nil
	}
	f, err := strconv.ParseFloat(token, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) { // too big (1e999) is inf, as in Lua
		return 0, p.errorf("bad number %q", token)
	}
	return f, nil
}

func (p *luaParser) str() (string, error) {
	quote := p.src[p.pos]
	p.pos++
	var b strings.Builder
	for {
		if p.eof() {
			return "", p.errorf("unterminated string")
		}
		c := p.src[p.pos]
		p.pos++
		switch {
		case c == quote:
			return b.String(), nil
		case c == '\n':
			return "", p.errorf("line break inside a string")
		case c != '\\':
			b.WriteByte(c)
		default:
			if p.eof() {
				return "", p.errorf("unterminated string")
			}
			e := p.src[p.pos]
			p.pos++
			switch e {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case 'a':
				b.WriteByte(7)
			case 'b':
				b.WriteByte(8)
			case 'f':
				b.WriteByte(12)
			case 'v':
				b.WriteByte(11)
			case '\\', '"', '\'':
				b.WriteByte(e)
			case '\n':
				b.WriteByte('\n')
			case '\r':
				b.WriteByte('\n')
				p.consume('\n')
			default:
				if !isDigit(e) {
					return "", p.errorf("bad escape \\%c", e)
				}
				n := int(e - '0')
				for i := 0; i < 2 && !p.eof() && isDigit(p.src[p.pos]); i++ {
					n = n*10 + int(p.src[p.pos]-'0')
					p.pos++
				}
				if n > 255 {
					return "", p.errorf("bad escape \\%d", n)
				}
				b.WriteByte(byte(n))
			}
		}
	}
}

func (p *luaParser) table(depth int) (any, error) {
	p.pos++                // {
	items := map[any]any{} // keys: int64 or string
	next := int64(1)
	for {
		p.skipSpace()
		if p.eof() {
			return nil, p.errorf("unterminated table")
		}
		if p.consume('}') {
			break
		}
		c := p.src[p.pos]
		isLongString := c == '[' && (p.peek(1) == '[' || p.peek(1) == '=')
		switch {
		case c == '[' && !isLongString: // [key] = value
			p.pos++
			k, err := p.value(depth + 1)
			if err != nil {
				return nil, err
			}
			p.skipSpace()
			if !p.consume(']') {
				return nil, p.errorf("expected ']'")
			}
			p.skipSpace()
			if !p.consume('=') {
				return nil, p.errorf("expected '=' after a table key")
			}
			v, err := p.fieldValue(depth + 1)
			if err != nil {
				return nil, err
			}
			key, err := normalizeKey(k)
			if err != nil {
				return nil, p.errorf("%v", err)
			}
			if v != nil {
				items[key] = v
			}
		case isNameStart(c): // name = value, or a positional true/false/nil
			save := p.pos
			name, _ := p.name()
			p.skipSpace()
			if p.peek(0) == '=' && p.peek(1) != '=' {
				p.pos++
				v, err := p.fieldValue(depth + 1)
				if err != nil {
					return nil, err
				}
				if v != nil {
					items[name] = v
				}
				break
			}
			p.pos = save
			fallthrough
		default: // positional value
			v, err := p.fieldValue(depth + 1)
			if err != nil {
				return nil, err
			}
			if v != nil {
				items[next] = v
			}
			next++
		}
		p.skipSpace()
		if !p.consume(',') {
			p.consume(';')
		}
	}
	return tableToGo(items), nil
}

func normalizeKey(k any) (any, error) {
	switch v := k.(type) {
	case float64:
		if v == math.Trunc(v) && math.Abs(v) < 1<<53 {
			return int64(v), nil
		}
		return strconv.FormatFloat(v, 'g', -1, 64), nil
	case string:
		return v, nil
	case bool:
		return strconv.FormatBool(v), nil
	}
	return nil, fmt.Errorf("unsupported table key %v", k)
}

func tableToGo(items map[any]any) any {
	n := len(items)
	if n == 0 {
		return []any{}
	}
	sequence := true
	for i := int64(1); i <= int64(n); i++ {
		if _, ok := items[i]; !ok {
			sequence = false
			break
		}
	}
	if sequence {
		out := make([]any, n)
		for i := 0; i < n; i++ {
			out[i] = items[int64(i+1)]
		}
		return out
	}
	out := make(map[string]any, n)
	for k, v := range items {
		switch key := k.(type) {
		case int64:
			out[strconv.FormatInt(key, 10)] = v
		case string:
			out[key] = v
		}
	}
	return out
}
