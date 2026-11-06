package rule

// Selector expressions (Match.Expr): a small boolean language over event
// fields and tags, ANDed with the structured selector fields.
//
//	zone = lab and severity >= warning
//	(source = mibee-nvr or source = mibee-steward) and zone not in (prod, dmz)
//	type =~ "health\..*" and not camera_name = 前院
//	disk_pct > 90
//
// Grammar (keywords and/or/not/in are case-insensitive and reserved — use
// tags.<key> for a tag literally named like one):
//
//	expr    := and { ("or" | "||") and }
//	and     := unary { ("and" | "&&") unary }
//	unary   := ("not" | "!") unary | "(" expr ")" | cond
//	cond    := field op value | field ["not"] "in" "(" value { "," value } ")"
//	op      := = | == | != | =~ | !~ | > | >= | < | <=
//	field   := source | type | severity | source_ref | ref | title | body
//	         | tags.<key> | <key>                  (bare word = tag key)
//	value   := bareword | "double" | 'single'      (\" \' \\ escape; any
//	                                                other \x is kept as-is)
//
// Semantics: a missing tag reads as "" (Alertmanager style); =~ and !~ are
// fully anchored RE2; severity compares by rank (info < warning < error <
// critical) and its values are checked at compile time; ordering operators
// on any other field compare numerically and never match a non-numeric
// event value.

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Expressions are admin-authored, but the parser is recursive and the API
// accepts arbitrary text, so both length and nesting are capped.
const (
	maxExprLen   = 2000 // runes
	maxExprDepth = 32   // nested groups + negations
)

// ErrUnexpected marks a token (or the end of input) the grammar does not
// allow at that point.
const ErrUnexpected = "unexpected_token"

// ErrUnterminated marks a quoted string without its closing quote.
const ErrUnterminated = "unterminated_string"

// ErrExpectOp marks a field not followed by a comparison operator.
const ErrExpectOp = "expected_operator"

// ErrExpectValue marks an operator not followed by a value.
const ErrExpectValue = "expected_value"

// ErrUnclosed marks an opening parenthesis that is never closed.
const ErrUnclosed = "unclosed_paren"

// ErrEmptyList marks an empty in (...) list.
const ErrEmptyList = "empty_list"

// ErrBadSeverity marks a severity value outside info/warning/error/critical.
const ErrBadSeverity = "unknown_severity"

// ErrBadRegex marks a =~ / !~ pattern RE2 cannot compile.
const ErrBadRegex = "bad_regex"

// ErrBadNumber marks a non-numeric operand of an ordering operator.
const ErrBadNumber = "bad_number"

// ErrTooLong marks an expression over the length cap.
const ErrTooLong = "too_long"

// ErrTooDeep marks an expression over the nesting cap.
const ErrTooDeep = "too_deep"

// ExprError is a compile error. Pos is a 0-based rune offset into the
// source (runes, not bytes, so a UI caret lines up with CJK text); Code is
// one of the Err* constants and stable for localization.
type ExprError struct {
	Pos    int
	Code   string
	Detail string
}

func (e *ExprError) Error() string {
	if e.Detail == "" {
		return fmt.Sprintf("expr: %s at %d", e.Code, e.Pos)
	}
	return fmt.Sprintf("expr: %s at %d: %s", e.Code, e.Pos, e.Detail)
}

// Expr is a compiled selector expression; safe for concurrent Eval.
type Expr struct {
	src  string
	root node
}

// String returns the source text the expression was compiled from.
func (x *Expr) String() string { return x.src }

// Eval reports whether ev satisfies the expression.
func (x *Expr) Eval(ev *bellapi.Event) bool { return x.root.eval(ev) }

// Compile parses src. A blank source is an error here — Match treats a
// blank Expr as "no condition" before ever compiling it.
func Compile(src string) (*Expr, error) {
	rs := []rune(src)
	if len(rs) > maxExprLen {
		return nil, &ExprError{Pos: maxExprLen, Code: ErrTooLong, Detail: strconv.Itoa(maxExprLen)}
	}
	toks, err := lex(rs)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	root, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t.kind != tEOF {
		return nil, unexpected(t)
	}
	return &Expr{src: src, root: root}, nil
}

// ── lexer ──────────────────────────────────────────────────────────────

type tokKind int

const (
	tEOF tokKind = iota
	tWord
	tStr
	tLParen
	tRParen
	tComma
	tOp
	tAnd
	tOr
	tNot
)

type token struct {
	kind tokKind
	val  string // word text, unescaped string body, or operator
	pos  int    // rune offset
}

func isWordRune(c rune) bool {
	return unicode.IsLetter(c) || unicode.IsDigit(c) || strings.ContainsRune("_.-/:@*", c)
}

func lex(rs []rune) ([]token, error) {
	var out []token
	at := func(i int) rune {
		if i < len(rs) {
			return rs[i]
		}
		return 0
	}
	for i := 0; i < len(rs); {
		c := rs[i]
		switch {
		case unicode.IsSpace(c):
			i++
		case c == '(':
			out = append(out, token{tLParen, "(", i})
			i++
		case c == ')':
			out = append(out, token{tRParen, ")", i})
			i++
		case c == ',':
			out = append(out, token{tComma, ",", i})
			i++
		case c == '"' || c == '\'':
			s, next, err := lexString(rs, i)
			if err != nil {
				return nil, err
			}
			out = append(out, token{tStr, s, i})
			i = next
		case c == '&' && at(i+1) == '&':
			out = append(out, token{tAnd, "&&", i})
			i += 2
		case c == '|' && at(i+1) == '|':
			out = append(out, token{tOr, "||", i})
			i += 2
		case c == '!' || c == '=':
			if n := at(i + 1); n == '=' || n == '~' {
				out = append(out, token{tOp, string([]rune{c, n}), i})
				i += 2
			} else if c == '!' {
				out = append(out, token{tNot, "!", i})
				i++
			} else {
				out = append(out, token{tOp, "=", i})
				i++
			}
		case c == '>' || c == '<':
			if at(i+1) == '=' {
				out = append(out, token{tOp, string([]rune{c, '='}), i})
				i += 2
			} else {
				out = append(out, token{tOp, string(c), i})
				i++
			}
		case isWordRune(c):
			j := i
			for j < len(rs) && isWordRune(rs[j]) {
				j++
			}
			out = append(out, token{tWord, string(rs[i:j]), i})
			i = j
		default:
			return nil, &ExprError{Pos: i, Code: ErrUnexpected, Detail: string(c)}
		}
	}
	return append(out, token{tEOF, "", len(rs)}), nil
}

// lexString reads a quoted string starting at rs[start]; \" \' and \\ are
// escapes, any other backslash is kept verbatim so regexes read naturally.
func lexString(rs []rune, start int) (string, int, error) {
	q := rs[start]
	var b strings.Builder
	for i := start + 1; i < len(rs); i++ {
		c := rs[i]
		if c == '\\' && i+1 < len(rs) {
			if n := rs[i+1]; n == '"' || n == '\'' || n == '\\' {
				b.WriteRune(n)
				i++
				continue
			}
		}
		if c == q {
			return b.String(), i + 1, nil
		}
		b.WriteRune(c)
	}
	return "", 0, &ExprError{Pos: start, Code: ErrUnterminated, Detail: string(q)}
}

// ── parser ─────────────────────────────────────────────────────────────

type parser struct {
	toks  []token
	i     int
	depth int
}

func (p *parser) peek() token { return p.toks[p.i] }

func (p *parser) next() token {
	t := p.toks[p.i]
	if t.kind != tEOF {
		p.i++
	}
	return t
}

func isKw(t token, kw string) bool { return t.kind == tWord && strings.EqualFold(t.val, kw) }

func isReserved(t token) bool {
	return isKw(t, "and") || isKw(t, "or") || isKw(t, "not") || isKw(t, "in")
}

func isValue(t token) bool { return t.kind == tStr || (t.kind == tWord && !isReserved(t)) }

func unexpected(t token) *ExprError {
	if t.kind == tEOF {
		return &ExprError{Pos: t.pos, Code: ErrUnexpected, Detail: "end of expression"}
	}
	return &ExprError{Pos: t.pos, Code: ErrUnexpected, Detail: t.val}
}

func (p *parser) enter(pos int) error {
	p.depth++
	if p.depth > maxExprDepth {
		return &ExprError{Pos: pos, Code: ErrTooDeep, Detail: strconv.Itoa(maxExprDepth)}
	}
	return nil
}

func (p *parser) parseOr() (node, error) {
	l, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for t := p.peek(); t.kind == tOr || isKw(t, "or"); t = p.peek() {
		p.next()
		r, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		l = orNode{l, r}
	}
	return l, nil
}

func (p *parser) parseAnd() (node, error) {
	l, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for t := p.peek(); t.kind == tAnd || isKw(t, "and"); t = p.peek() {
		p.next()
		r, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		l = andNode{l, r}
	}
	return l, nil
}

func (p *parser) parseUnary() (node, error) {
	t := p.next()
	switch {
	case t.kind == tNot || isKw(t, "not"):
		if err := p.enter(t.pos); err != nil {
			return nil, err
		}
		x, err := p.parseUnary()
		p.depth--
		if err != nil {
			return nil, err
		}
		return notNode{x}, nil
	case t.kind == tLParen:
		if err := p.enter(t.pos); err != nil {
			return nil, err
		}
		x, err := p.parseOr()
		p.depth--
		if err != nil {
			return nil, err
		}
		switch c := p.next(); c.kind {
		case tRParen:
			return x, nil
		case tEOF:
			return nil, &ExprError{Pos: t.pos, Code: ErrUnclosed, Detail: "("}
		default:
			return nil, unexpected(c)
		}
	case t.kind == tWord && !isReserved(t):
		return p.parseCond(t)
	}
	return nil, unexpected(t)
}

func (p *parser) parseCond(ft token) (node, error) {
	f := resolveField(ft.val)
	t := p.next()
	switch {
	case t.kind == tOp:
		v := p.next()
		if !isValue(v) {
			detail := v.val
			if v.kind == tEOF {
				detail = "end of expression"
			}
			return nil, &ExprError{Pos: v.pos, Code: ErrExpectValue, Detail: detail}
		}
		return newCmp(f, t.val, v)
	case isKw(t, "in"):
		return p.parseIn(f, false)
	case isKw(t, "not"):
		if n := p.next(); !isKw(n, "in") {
			return nil, unexpected(n)
		}
		return p.parseIn(f, true)
	}
	detail := t.val
	if t.kind == tEOF {
		detail = "end of expression"
	}
	return nil, &ExprError{Pos: t.pos, Code: ErrExpectOp, Detail: detail}
}

func (p *parser) parseIn(f field, negate bool) (node, error) {
	open := p.next()
	if open.kind != tLParen {
		return nil, unexpected(open)
	}
	if p.peek().kind == tRParen {
		return nil, &ExprError{Pos: open.pos, Code: ErrEmptyList, Detail: "()"}
	}
	set := map[string]bool{}
	for {
		v := p.next()
		if !isValue(v) {
			return nil, &ExprError{Pos: v.pos, Code: ErrExpectValue, Detail: v.val}
		}
		if f.kind == fSeverity && bellapi.SeverityRank(v.val) == 0 {
			return nil, &ExprError{Pos: v.pos, Code: ErrBadSeverity, Detail: v.val}
		}
		set[v.val] = true
		switch sep := p.next(); sep.kind {
		case tRParen:
			return inNode{f: f, set: set, negate: negate}, nil
		case tComma:
		case tEOF:
			return nil, &ExprError{Pos: open.pos, Code: ErrUnclosed, Detail: "("}
		default:
			return nil, unexpected(sep)
		}
	}
}

func newCmp(f field, op string, v token) (node, error) {
	switch op {
	case "=", "==", "!=":
		if f.kind == fSeverity && bellapi.SeverityRank(v.val) == 0 {
			return nil, &ExprError{Pos: v.pos, Code: ErrBadSeverity, Detail: v.val}
		}
		return eqNode{f: f, val: v.val, negate: op == "!="}, nil
	case "=~", "!~":
		re, err := regexp.Compile("^(?:" + v.val + ")$")
		if err != nil {
			return nil, &ExprError{Pos: v.pos, Code: ErrBadRegex, Detail: err.Error()}
		}
		return reNode{f: f, re: re, negate: op == "!~"}, nil
	}
	// ordering operators
	if f.kind == fSeverity {
		rank := bellapi.SeverityRank(v.val)
		if rank == 0 {
			return nil, &ExprError{Pos: v.pos, Code: ErrBadSeverity, Detail: v.val}
		}
		return ordNode{f: f, op: op, num: float64(rank)}, nil
	}
	num, err := strconv.ParseFloat(v.val, 64)
	if err != nil {
		return nil, &ExprError{Pos: v.pos, Code: ErrBadNumber, Detail: v.val}
	}
	return ordNode{f: f, op: op, num: num}, nil
}

// ── fields ─────────────────────────────────────────────────────────────

type fieldKind int

const (
	fTag fieldKind = iota
	fSource
	fType
	fSeverity
	fRef
	fTitle
	fBody
)

type field struct {
	kind fieldKind
	tag  string
}

// resolveField maps a field word: reserved names are case-insensitive,
// "tags.<key>" addresses any tag (including reserved-looking keys), and any
// other bare word is a tag key (case preserved).
func resolveField(name string) field {
	switch strings.ToLower(name) {
	case "source":
		return field{kind: fSource}
	case "type":
		return field{kind: fType}
	case "severity":
		return field{kind: fSeverity}
	case "source_ref", "ref":
		return field{kind: fRef}
	case "title":
		return field{kind: fTitle}
	case "body":
		return field{kind: fBody}
	}
	if len(name) > len("tags.") && strings.EqualFold(name[:len("tags.")], "tags.") {
		return field{kind: fTag, tag: name[len("tags."):]}
	}
	return field{kind: fTag, tag: name}
}

func (f field) get(ev *bellapi.Event) string {
	switch f.kind {
	case fSource:
		return ev.Source
	case fType:
		return ev.Type
	case fSeverity:
		return ev.Severity
	case fRef:
		return ev.SourceRef
	case fTitle:
		return ev.Title
	case fBody:
		return ev.Body
	}
	return ev.Tags[f.tag] // nil map reads as ""
}

// ── nodes ──────────────────────────────────────────────────────────────

type node interface{ eval(ev *bellapi.Event) bool }

type orNode struct{ l, r node }

func (n orNode) eval(ev *bellapi.Event) bool { return n.l.eval(ev) || n.r.eval(ev) }

type andNode struct{ l, r node }

func (n andNode) eval(ev *bellapi.Event) bool { return n.l.eval(ev) && n.r.eval(ev) }

type notNode struct{ x node }

func (n notNode) eval(ev *bellapi.Event) bool { return !n.x.eval(ev) }

type eqNode struct {
	f      field
	val    string
	negate bool
}

func (n eqNode) eval(ev *bellapi.Event) bool { return (n.f.get(ev) == n.val) != n.negate }

type reNode struct {
	f      field
	re     *regexp.Regexp
	negate bool
}

func (n reNode) eval(ev *bellapi.Event) bool { return n.re.MatchString(n.f.get(ev)) != n.negate }

type inNode struct {
	f      field
	set    map[string]bool
	negate bool
}

func (n inNode) eval(ev *bellapi.Event) bool { return n.set[n.f.get(ev)] != n.negate }

// ordNode compares severity by rank, any other field numerically; a
// non-numeric event value never satisfies the comparison.
type ordNode struct {
	f   field
	op  string
	num float64
}

func (n ordNode) eval(ev *bellapi.Event) bool {
	var have float64
	if n.f.kind == fSeverity {
		have = float64(bellapi.SeverityRank(ev.Severity))
	} else {
		v, err := strconv.ParseFloat(strings.TrimSpace(n.f.get(ev)), 64)
		if err != nil {
			return false
		}
		have = v
	}
	switch n.op {
	case ">":
		return have > n.num
	case ">=":
		return have >= n.num
	case "<":
		return have < n.num
	default: // "<="
		return have <= n.num
	}
}
