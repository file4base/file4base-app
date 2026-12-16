package fmodata

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/shopspring/decimal"
)

type queryOptions struct {
	Select    []string
	FilterRaw string
	Filter    filterNode
	OrderBy   []orderTerm
	Top       *int
	Skip      int
	Count     bool
}

type orderTerm struct {
	Field string
	Desc  bool
}

type filterNode interface {
	eval(row map[string]any, resolve func(string) (string, bool)) (bool, error)
}

type logicalNode struct {
	op          string // "and" or "or"
	left, right filterNode
}

func (n logicalNode) eval(row map[string]any, resolve func(string) (string, bool)) (bool, error) {
	lv, err := n.left.eval(row, resolve)
	if err != nil {
		return false, err
	}
	if n.op == "and" {
		if !lv {
			return false, nil
		}
		return n.right.eval(row, resolve)
	}
	if lv {
		return true, nil
	}
	return n.right.eval(row, resolve)
}

type compareNode struct {
	field string
	op    string // "eq", "ne", "gt", "ge", "lt", "le"
	lit   literal
}

type funcNode struct {
	fn    string // "contains", "startswith", "endswith"
	field string
	arg   string
}

type literal struct {
	isNull bool
	isBool bool
	boolV  bool
	isNum  bool
	numV   decimal.Decimal
	strV   string
}

func parseQueryOptions(q url.Values, allowCount bool) (queryOptions, error) {
	var opts queryOptions
	for k, vals := range q {
		val := ""
		if len(vals) > 0 {
			val = vals[0]
		}
		switch k {
		case "$select":
			for _, part := range strings.Split(val, ",") {
				f := strings.TrimSpace(part)
				if f == "" {
					return opts, fmt.Errorf("invalid empty field in $select")
				}
				opts.Select = append(opts.Select, f)
			}
		case "$filter":
			trimmed := strings.TrimSpace(val)
			if trimmed == "" {
				return opts, fmt.Errorf("$filter cannot be empty")
			}
			node, err := parseFilter(trimmed)
			if err != nil {
				return opts, err
			}
			opts.FilterRaw = trimmed
			opts.Filter = node
		case "$orderby":
			for _, part := range strings.Split(val, ",") {
				fields := strings.Fields(strings.TrimSpace(part))
				if len(fields) == 0 || len(fields) > 2 {
					return opts, fmt.Errorf("invalid $orderby clause %q", part)
				}
				term := orderTerm{Field: fields[0]}
				if len(fields) == 2 {
					switch strings.ToLower(fields[1]) {
					case "asc":
					case "desc":
						term.Desc = true
					default:
						return opts, fmt.Errorf("invalid $orderby direction %q", fields[1])
					}
				}
				opts.OrderBy = append(opts.OrderBy, term)
			}
		case "$top":
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil || n < 0 {
				return opts, fmt.Errorf("invalid $top %q", val)
			}
			opts.Top = &n
		case "$skip":
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil || n < 0 {
				return opts, fmt.Errorf("invalid $skip %q", val)
			}
			opts.Skip = n
		case "$count":
			if !allowCount {
				return opts, fmt.Errorf("$count query option is not supported on this resource")
			}
			switch strings.ToLower(strings.TrimSpace(val)) {
			case "true":
				opts.Count = true
			case "false":
				opts.Count = false
			default:
				return opts, fmt.Errorf("invalid $count %q", val)
			}
		default:
			if strings.HasPrefix(k, "$") {
				return opts, fmt.Errorf("unsupported system query option %q", k)
			}
		}
	}
	return opts, nil
}

func (opts queryOptions) referencedFields() []string {
	var out []string
	out = append(out, opts.Select...)
	for _, o := range opts.OrderBy {
		out = append(out, o.Field)
	}
	if opts.Filter != nil {
		collectFilterFields(opts.Filter, &out)
	}
	return out
}

func collectFilterFields(n filterNode, out *[]string) {
	switch x := n.(type) {
	case logicalNode:
		collectFilterFields(x.left, out)
		collectFilterFields(x.right, out)
	case compareNode:
		*out = append(*out, x.field)
	case funcNode:
		*out = append(*out, x.field)
	}
}

type token struct {
	kind string // "ident", "string", "number", "lparen", "rparen", "comma", "op"
	text string
}

func tokenizeFilter(s string) ([]token, error) {
	var out []token
	i := 0
	for i < len(s) {
		r := rune(s[i])
		if unicode.IsSpace(r) {
			i++
			continue
		}
		switch s[i] {
		case '(':
			out = append(out, token{kind: "lparen", text: "("})
			i++
		case ')':
			out = append(out, token{kind: "rparen", text: ")"})
			i++
		case ',':
			out = append(out, token{kind: "comma", text: ","})
			i++
		case '\'':
			i++
			var b strings.Builder
			closed := false
			for i < len(s) {
				if s[i] == '\'' {
					if i+1 < len(s) && s[i+1] == '\'' {
						b.WriteByte('\'')
						i += 2
						continue
					}
					closed = true
					i++
					break
				}
				b.WriteByte(s[i])
				i++
			}
			if !closed {
				return nil, fmt.Errorf("unterminated string literal in $filter")
			}
			out = append(out, token{kind: "string", text: b.String()})
		default:
			if (s[i] >= '0' && s[i] <= '9') || ((s[i] == '-' || s[i] == '+') && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9') {
				start := i
				i++
				for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
					i++
				}
				out = append(out, token{kind: "number", text: s[start:i]})
				continue
			}
			if unicode.IsLetter(r) || s[i] == '_' {
				start := i
				for i < len(s) {
					c := s[i]
					if unicode.IsLetter(rune(c)) || (c >= '0' && c <= '9') || c == '_' {
						i++
						continue
					}
					break
				}
				out = append(out, token{kind: "ident", text: s[start:i]})
				continue
			}
			return nil, fmt.Errorf("unexpected character %q in $filter", s[i])
		}
	}
	return out, nil
}

type filterParser struct {
	toks []token
	pos  int
}

func parseFilter(s string) (filterNode, error) {
	toks, err := tokenizeFilter(s)
	if err != nil {
		return nil, err
	}
	p := &filterParser{toks: toks}
	n, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.pos < len(p.toks) {
		return nil, fmt.Errorf("unexpected token %q in $filter", p.toks[p.pos].text)
	}
	return n, nil
}

func (p *filterParser) peek() (token, bool) {
	if p.pos >= len(p.toks) {
		return token{}, false
	}
	return p.toks[p.pos], true
}

func (p *filterParser) next() (token, bool) {
	if p.pos >= len(p.toks) {
		return token{}, false
	}
	t := p.toks[p.pos]
	p.pos++
	return t, true
}

func (p *filterParser) parseOr() (filterNode, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for {
		t, ok := p.peek()
		if !ok || t.kind != "ident" || !strings.EqualFold(t.text, "or") {
			break
		}
		p.pos++
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = logicalNode{op: "or", left: left, right: right}
	}
	return left, nil
}

func (p *filterParser) parseAnd() (filterNode, error) {
	left, err := p.parseAtom()
	if err != nil {
		return nil, err
	}
	for {
		t, ok := p.peek()
		if !ok || t.kind != "ident" || !strings.EqualFold(t.text, "and") {
			break
		}
		p.pos++
		right, err := p.parseAtom()
		if err != nil {
			return nil, err
		}
		left = logicalNode{op: "and", left: left, right: right}
	}
	return left, nil
}

func (p *filterParser) parseAtom() (filterNode, error) {
	t, ok := p.peek()
	if !ok {
		return nil, fmt.Errorf("unexpected end of $filter")
	}
	if t.kind == "lparen" {
		p.pos++
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		closeTok, ok := p.next()
		if !ok || closeTok.kind != "rparen" {
			return nil, fmt.Errorf("missing closing parenthesis in $filter")
		}
		return inner, nil
	}
	if t.kind != "ident" {
		return nil, fmt.Errorf("expected field or function in $filter, got %q", t.text)
	}
	p.pos++
	if nxt, has := p.peek(); has && nxt.kind == "lparen" {
		fn := strings.ToLower(t.text)
		switch fn {
		case "contains", "startswith", "endswith":
		default:
			return nil, fmt.Errorf("unsupported $filter function %q", t.text)
		}
		p.pos++ // '('
		fieldTok, ok := p.next()
		if !ok || fieldTok.kind != "ident" {
			return nil, fmt.Errorf("expected field name in %s()", fn)
		}
		commaTok, ok := p.next()
		if !ok || commaTok.kind != "comma" {
			return nil, fmt.Errorf("expected comma in %s()", fn)
		}
		argTok, ok := p.next()
		if !ok || argTok.kind != "string" {
			return nil, fmt.Errorf("expected string literal in %s()", fn)
		}
		rparenTok, ok := p.next()
		if !ok || rparenTok.kind != "rparen" {
			return nil, fmt.Errorf("expected ')' in %s()", fn)
		}
		return funcNode{fn: fn, field: fieldTok.text, arg: argTok.text}, nil
	}

	opTok, ok := p.next()
	if !ok || opTok.kind != "ident" {
		return nil, fmt.Errorf("expected comparison operator after %q in $filter", t.text)
	}
	op := strings.ToLower(opTok.text)
	switch op {
	case "eq", "ne", "gt", "ge", "lt", "le":
	default:
		return nil, fmt.Errorf("unsupported $filter operator %q", opTok.text)
	}
	valTok, ok := p.next()
	if !ok {
		return nil, fmt.Errorf("expected value after operator %q", opTok.text)
	}
	var lit literal
	switch valTok.kind {
	case "string":
		lit.strV = valTok.text
	case "number":
		d, err := decimal.NewFromString(valTok.text)
		if err != nil {
			return nil, fmt.Errorf("invalid numeric literal %q in $filter", valTok.text)
		}
		lit.isNum = true
		lit.numV = d
		lit.strV = valTok.text
	case "ident":
		switch strings.ToLower(valTok.text) {
		case "null":
			lit.isNull = true
		case "true":
			lit.isBool = true
			lit.boolV = true
		case "false":
			lit.isBool = true
			lit.boolV = false
		default:
			return nil, fmt.Errorf("unexpected identifier %q on right side of $filter", valTok.text)
		}
	default:
		return nil, fmt.Errorf("unexpected literal %q in $filter", valTok.text)
	}
	return compareNode{field: t.text, op: op, lit: lit}, nil
}

func (n funcNode) eval(row map[string]any, resolve func(string) (string, bool)) (bool, error) {
	key, ok := resolve(n.field)
	if !ok {
		return false, fmt.Errorf("unknown field %q", n.field)
	}
	raw := row[key]
	if raw == nil {
		return false, nil
	}
	text := strings.ToLower(fmt.Sprint(raw))
	needle := strings.ToLower(n.arg)
	switch n.fn {
	case "contains":
		return strings.Contains(text, needle), nil
	case "startswith":
		return strings.HasPrefix(text, needle), nil
	case "endswith":
		return strings.HasSuffix(text, needle), nil
	}
	return false, nil
}

func (n compareNode) eval(row map[string]any, resolve func(string) (string, bool)) (bool, error) {
	key, ok := resolve(n.field)
	if !ok {
		return false, fmt.Errorf("unknown field %q", n.field)
	}
	raw := row[key]
	if n.lit.isNull {
		isNil := raw == nil
		switch n.op {
		case "eq":
			return isNil, nil
		case "ne":
			return !isNil, nil
		default:
			return false, nil
		}
	}
	if raw == nil {
		return n.op == "ne", nil
	}
	if n.lit.isBool {
		bv, ok := asBool(raw)
		if !ok {
			return false, nil
		}
		switch n.op {
		case "eq":
			return bv == n.lit.boolV, nil
		case "ne":
			return bv != n.lit.boolV, nil
		default:
			return false, nil
		}
	}
	if n.lit.isNum {
		rv, ok := asDecimal(raw)
		if !ok {
			return n.op == "ne", nil
		}
		cmp := rv.Cmp(n.lit.numV)
		return applyCmp(cmp, n.op), nil
	}
	rs := fmt.Sprint(raw)
	return applyCmp(strings.Compare(rs, n.lit.strV), n.op), nil
}

func applyCmp(cmp int, op string) bool {
	switch op {
	case "eq":
		return cmp == 0
	case "ne":
		return cmp != 0
	case "gt":
		return cmp > 0
	case "ge":
		return cmp >= 0
	case "lt":
		return cmp < 0
	case "le":
		return cmp <= 0
	}
	return false
}

func asBool(v any) (bool, bool) {
	switch t := v.(type) {
	case bool:
		return t, true
	case int64:
		return t != 0, true
	case int:
		return t != 0, true
	case float64:
		return t != 0, true
	case string:
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "true", "1":
			return true, true
		case "false", "0":
			return false, true
		}
	}
	return false, false
}

func asDecimal(v any) (decimal.Decimal, bool) {
	switch t := v.(type) {
	case decimal.Decimal:
		return t, true
	case int:
		return decimal.NewFromInt(int64(t)), true
	case int64:
		return decimal.NewFromInt(t), true
	case float64:
		return decimal.NewFromFloat(t), true
	case float32:
		return decimal.NewFromFloat32(t), true
	case string:
		d, err := decimal.NewFromString(strings.TrimSpace(t))
		return d, err == nil
	}
	return decimal.Zero, false
}

func compareAny(a, b any) int {
	if a == nil && b == nil {
		return 0
	}
	if a == nil {
		return -1
	}
	if b == nil {
		return 1
	}
	if da, okA := asDecimal(a); okA {
		if db, okB := asDecimal(b); okB {
			return da.Cmp(db)
		}
	}
	return strings.Compare(fmt.Sprint(a), fmt.Sprint(b))
}
