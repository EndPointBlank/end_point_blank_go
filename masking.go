package endpointblank

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// Masking targets: the parts of a record a MaskingRule can mask.
const (
	MaskRequestBody    = "request_body"
	MaskRequestHeaders = "request_headers"
	MaskPath           = "path"
	MaskResponseBody   = "response_body"
	MaskErrorMessage   = "error_message"
)

// MaskingRule masks one field of the records sent to EndPointBlank, before
// they leave the application. (Intake also masks independently; this is
// defense in depth.)
//
// With only a Path, the selected node is replaced entirely. With only a
// Regex, every match in every string is replaced. With both, the regex is
// applied only within the path-selected node(s). When a Regex is present,
// ReplacementValue supports backreferences: $1, $2, ... insert capture groups
// ($0 the whole match, $$ a literal "$"; an out-of-range or non-participating
// group expands to "").
//
// Masking never fails: an uncompilable regex, a blank, malformed or
// unsupported path, a body that is not JSON, or a missing field all degrade
// to doing nothing. Stacktraces and log messages are never masked.
type MaskingRule struct {
	// Target is one of MaskRequestBody, MaskRequestHeaders, MaskPath,
	// MaskResponseBody or MaskErrorMessage.
	Target string
	// Path is an optional JSONPath. The supported subset is $, .name,
	// ['name'], ["name"], [n], .* / [*], and ..name for recursive descent.
	// Keys are case-sensitive.
	Path string
	// Regex is an optional regular expression, in Go's RE2 syntax.
	Regex string
	// ReplacementValue replaces what is masked; "..." when empty.
	ReplacementValue string
	// Disabled keeps a rule defined but skips it.
	Disabled bool
}

// maskFieldMap maps a masking target to the record key it masks, per record
// type. These are intake's ingest keys.
var maskFieldMap = map[string]map[string]string{
	"request":  {MaskRequestBody: "request", MaskRequestHeaders: "headers", MaskPath: "path"},
	"response": {MaskResponseBody: "body"},
	"error":    {MaskErrorMessage: "message"},
	"log":      {},
}

// ApplyMasking applies rules to a record of recordType ("request",
// "response", "error" or "log") and then hook, if any, and returns the
// result. The payload passed in is not modified.
func ApplyMasking(payload map[string]any, recordType string, rules []MaskingRule, hook MaskHook) map[string]any {
	masked := payload
	for _, rule := range rules {
		if rule.Disabled {
			continue
		}
		masked = applyRule(masked, recordType, rule)
	}
	if hook != nil {
		return hook(masked, recordType)
	}
	return masked
}

func applyRule(payload map[string]any, recordType string, rule MaskingRule) (out map[string]any) {
	defer func() {
		if recover() != nil {
			out = payload
		}
	}()
	key := maskFieldMap[recordType][rule.Target]
	if key == "" {
		return payload
	}
	value, ok := payload[key]
	if !ok || value == nil {
		return payload
	}
	masked, changed := maskField(value, rule)
	if !changed {
		return payload
	}
	out = make(map[string]any, len(payload))
	for k, v := range payload {
		out[k] = v
	}
	out[key] = masked
	return out
}

type compiledRule struct {
	tokens  []pathToken
	hasPath bool
	re      *regexp.Regexp
	repl    string
}

var regexCache sync.Map // pattern -> *regexp.Regexp (nil when invalid)

func compileRule(rule MaskingRule) compiledRule {
	c := compiledRule{repl: rule.ReplacementValue}
	if c.repl == "" {
		c.repl = "..."
	}
	pathInvalid := false
	if rule.Path != "" {
		c.tokens, c.hasPath = parseMaskPath(rule.Path)
		pathInvalid = !c.hasPath
	}
	if !pathInvalid && rule.Regex != "" {
		if cached, ok := regexCache.Load(rule.Regex); ok {
			c.re, _ = cached.(*regexp.Regexp)
		} else {
			re, err := regexp.Compile(rule.Regex)
			if err != nil {
				re = nil
			}
			regexCache.Store(rule.Regex, re)
			c.re = re
		}
	}
	return c
}

func maskField(value any, rule MaskingRule) (any, bool) {
	c := compileRule(rule)
	switch v := value.(type) {
	case string:
		if rule.Target == MaskRequestBody || rule.Target == MaskResponseBody {
			decoded, err := decodeJSON(v)
			if err != nil {
				return c.rawString(v)
			}
			encoded, err := encodeJSON(c.applyToValue(decoded))
			if err != nil {
				return value, false
			}
			return encoded, true
		}
		return c.rawString(v)
	case map[string]any:
		return c.applyToValue(v), true
	}
	return value, false
}

func (c compiledRule) rawString(v string) (any, bool) {
	if c.re == nil {
		return v, false
	}
	return regexReplaceAll(c.re, v, c.repl), true
}

func (c compiledRule) applyToValue(value any) any {
	switch {
	case c.hasPath && c.re != nil:
		return transformPath(value, c.tokens, func(old any) any { return regexReplaceLeaves(old, c.re, c.repl) })
	case c.hasPath:
		return transformPath(value, c.tokens, func(any) any { return c.repl })
	case c.re != nil:
		return regexReplaceLeaves(value, c.re, c.repl)
	}
	return value
}

func decodeJSON(s string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, &json.SyntaxError{}
	}
	return v, nil
}

func encodeJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// --- the JSONPath subset ---------------------------------------------------

type pathTokenKind int

const (
	tokChild pathTokenKind = iota + 1
	tokIndex
	tokWildcard
	tokDescendant
)

type pathToken struct {
	kind  pathTokenKind
	name  string
	index int
}

var (
	maskNameRe  = regexp.MustCompile(`\A[A-Za-z0-9_]+`)
	maskIndexRe = regexp.MustCompile(`\A(\d+)\]`)
)

// parseMaskPath parses the supported JSONPath subset, and reports whether the
// path was valid. A blank, unsupported or garbled path is invalid and masks
// nothing.
func parseMaskPath(path string) ([]pathToken, bool) {
	if path == "" || path[0] != '$' {
		return nil, false
	}
	rest := path[1:]
	tokens := []pathToken{}
	for rest != "" {
		switch {
		case strings.HasPrefix(rest, ".."):
			m := maskNameRe.FindString(rest[2:])
			if m == "" {
				return nil, false
			}
			tokens = append(tokens, pathToken{kind: tokDescendant, name: m})
			rest = rest[2+len(m):]
		case strings.HasPrefix(rest, ".*"):
			tokens = append(tokens, pathToken{kind: tokWildcard})
			rest = rest[2:]
		case strings.HasPrefix(rest, "."):
			m := maskNameRe.FindString(rest[1:])
			if m == "" {
				return nil, false
			}
			tokens = append(tokens, pathToken{kind: tokChild, name: m})
			rest = rest[1+len(m):]
		case strings.HasPrefix(rest, "["):
			tok, remaining, ok := parseBracket(rest[1:])
			if !ok {
				return nil, false
			}
			tokens = append(tokens, tok)
			rest = remaining
		default:
			return nil, false
		}
	}
	return tokens, true
}

func parseBracket(rest string) (pathToken, string, bool) {
	if strings.HasPrefix(rest, "*]") {
		return pathToken{kind: tokWildcard}, rest[2:], true
	}
	for _, quote := range []string{"'", `"`} {
		if strings.HasPrefix(rest, quote) {
			closing := quote + "]"
			idx := strings.Index(rest[1:], closing)
			if idx < 0 {
				return pathToken{}, "", false
			}
			return pathToken{kind: tokChild, name: rest[1 : 1+idx]}, rest[1+idx+len(closing):], true
		}
	}
	if m := maskIndexRe.FindStringSubmatch(rest); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			return pathToken{}, "", false
		}
		return pathToken{kind: tokIndex, index: n}, rest[len(m[0]):], true
	}
	return pathToken{}, "", false
}

// transformPath walks value following tokens, replacing each fully matched
// location with fn(old) and rebuilding its parents; value is not modified.
func transformPath(value any, tokens []pathToken, fn func(any) any) any {
	if len(tokens) == 0 {
		return fn(value)
	}
	tok, rest := tokens[0], tokens[1:]
	switch tok.kind {
	case tokChild:
		if m, ok := value.(map[string]any); ok {
			if child, ok := m[tok.name]; ok {
				out := copyMap(m)
				out[tok.name] = transformPath(child, rest, fn)
				return out
			}
		}
	case tokIndex:
		if s, ok := value.([]any); ok && tok.index >= 0 && tok.index < len(s) {
			out := append([]any(nil), s...)
			out[tok.index] = transformPath(s[tok.index], rest, fn)
			return out
		}
	case tokWildcard:
		switch v := value.(type) {
		case map[string]any:
			out := make(map[string]any, len(v))
			for k, child := range v {
				out[k] = transformPath(child, rest, fn)
			}
			return out
		case []any:
			out := make([]any, len(v))
			for i, child := range v {
				out[i] = transformPath(child, rest, fn)
			}
			return out
		}
	case tokDescendant:
		return descend(value, tok.name, rest, fn)
	}
	return value
}

func descend(value any, key string, rest []pathToken, fn func(any) any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, child := range v {
			d := descend(child, key, rest, fn)
			if k == key {
				d = transformPath(d, rest, fn)
			}
			out[k] = d
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = descend(child, key, rest, fn)
		}
		return out
	}
	return value
}

func copyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func regexReplaceLeaves(node any, re *regexp.Regexp, repl string) any {
	switch v := node.(type) {
	case string:
		return regexReplaceAll(re, v, repl)
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = regexReplaceLeaves(child, re, repl)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, child := range v {
			out[k] = regexReplaceLeaves(child, re, repl)
		}
		return out
	}
	return node
}

// regexReplaceAll replaces every match of re in s with template expanded by
// ExpandReplacement, the shared backreference contract (not Go's own $name
// syntax).
func regexReplaceAll(re *regexp.Regexp, s, template string) string {
	matches := re.FindAllStringSubmatchIndex(s, -1)
	if matches == nil {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		b.WriteString(s[last:m[0]])
		groups := make([]string, len(m)/2)
		for g := range groups {
			if m[2*g] >= 0 {
				groups[g] = s[m[2*g]:m[2*g+1]]
			}
		}
		b.WriteString(ExpandReplacement(template, groups))
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

// ExpandReplacement expands a masking replacement template: $$ is a literal
// "$", $<digits> is groups[N] (the whole run of digits is one N) or "" when
// out of range, and a "$" followed by anything else (or nothing) is literal.
func ExpandReplacement(template string, groups []string) string {
	var b strings.Builder
	for i := 0; i < len(template); {
		ch := template[i]
		if ch != '$' {
			b.WriteByte(ch)
			i++
			continue
		}
		if i+1 < len(template) && template[i+1] == '$' {
			b.WriteByte('$')
			i += 2
			continue
		}
		j := i + 1
		for j < len(template) && template[j] >= '0' && template[j] <= '9' {
			j++
		}
		if j == i+1 {
			b.WriteByte('$')
			i++
			continue
		}
		if n, err := strconv.Atoi(template[i+1 : j]); err == nil && n < len(groups) {
			b.WriteString(groups[n])
		}
		i = j
	}
	return b.String()
}
