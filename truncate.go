package endpointblank

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"sort"
	"strings"
	"unicode/utf8"
)

// Truncation defaults, the same in every EndPointBlank SDK.
const (
	DefaultStringLimit  = 1000
	DefaultStringSuffix = "<truncated>"

	jsonMaxBytes  = 10_000
	jsonMaxDepth  = 5
	jsonMaxList   = 20
	jsonMaxString = 200
	jsonMaxKeys   = 20

	xmlMaxBytes      = 10_000
	xmlMaxDepth      = 6
	xmlMaxChildren   = 20
	xmlMaxAttributes = 20
	xmlMaxText       = 200
	xmlTextSuffix    = "..."
)

// jsonTruncatedSuffix closes a JSON encoding cut to fit its budget.
const jsonTruncatedSuffix = `...,"truncated":true}`

// cutUTF8 returns at most n bytes of s, never splitting a character.
func cutUTF8(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// TruncateString cuts s so its UTF-8 length does not exceed limit bytes
// (suffix included), never splitting a character, and appends suffix when it
// cuts. A limit of 0 or less means DefaultStringLimit.
func TruncateString(s string, limit int, suffix string) string {
	if limit <= 0 {
		limit = DefaultStringLimit
	}
	if len(s) <= limit {
		return s
	}
	return cutUTF8(s, limit-len(suffix)) + suffix
}

// TruncateJSON prunes a JSON-like value (maps, slices, strings, numbers,
// booleans, nil, as encoding/json decodes them) so it fits a byte budget,
// and returns it encoded. Nesting deeper than 5 becomes "[truncated]", lists
// keep 20 items, objects 20 keys (in sorted order, for a stable result) and
// strings 200 bytes plus "...". If the encoding is still over limit it is cut
// and closed with ...,"truncated":true}. A limit of 0 or less means 10,000.
func TruncateJSON(value any, limit int) string {
	if limit <= 0 {
		limit = jsonMaxBytes
	}
	var b strings.Builder
	writePyJSON(&b, pruneJSON(value, 0))
	out := b.String()
	if len(out) <= limit {
		return out
	}
	return cutUTF8(out, limit-len(jsonTruncatedSuffix)) + jsonTruncatedSuffix
}

func pruneJSON(value any, depth int) any {
	if depth > jsonMaxDepth {
		return "[truncated]"
	}
	switch v := value.(type) {
	case map[string]any:
		keys := sortedKeys(v)
		if len(keys) > jsonMaxKeys {
			keys = keys[:jsonMaxKeys]
		}
		out := make(map[string]any, len(keys))
		for _, k := range keys {
			out[k] = pruneJSON(v[k], depth+1)
		}
		return out
	case []any:
		if len(v) > jsonMaxList {
			v = v[:jsonMaxList]
		}
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = pruneJSON(item, depth+1)
		}
		return out
	case string:
		if len(v) > jsonMaxString {
			return cutUTF8(v, jsonMaxString) + "..."
		}
	}
	return value
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// writePyJSON encodes v with ", " and ": " separators and no ASCII
// escaping, the layout the other SDKs measure the byte budget against.
func writePyJSON(b *strings.Builder, v any) {
	switch t := v.(type) {
	case map[string]any:
		b.WriteByte('{')
		for i, k := range sortedKeys(t) {
			if i > 0 {
				b.WriteString(", ")
			}
			writeJSONString(b, k)
			b.WriteString(": ")
			writePyJSON(b, t[k])
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		for i, item := range t {
			if i > 0 {
				b.WriteString(", ")
			}
			writePyJSON(b, item)
		}
		b.WriteByte(']')
	case string:
		writeJSONString(b, t)
	default:
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(t); err != nil {
			b.WriteString("null")
			return
		}
		b.WriteString(strings.TrimSuffix(buf.String(), "\n"))
	}
}

func writeJSONString(b *strings.Builder, s string) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	b.WriteString(strings.TrimSuffix(buf.String(), "\n"))
}

// TruncateXML fits an XML document into a byte budget. A document within the
// limit is returned as is. Otherwise it is parsed and pruned (nesting deeper
// than 6 becomes <truncated/>, elements keep 20 children and 20 attributes,
// text keeps 200 bytes plus "...", attribute values 100); if that is still too
// long, the root is emptied to <root><truncated/></root>, and failing that
// the result is <truncated/>. A document that does not parse is cut as a
// string with the suffix <truncated/>. A limit of 0 or less means 10,000.
func TruncateXML(doc string, limit int) string {
	if limit <= 0 {
		limit = xmlMaxBytes
	}
	if doc == "" {
		return ""
	}
	if len(doc) <= limit {
		return doc
	}
	root, ok := parseXML(doc)
	if !ok {
		return TruncateString(doc, limit, "<truncated/>")
	}
	var b strings.Builder
	writeXML(&b, pruneXML(root, 0))
	if out := b.String(); len(out) <= limit {
		return out
	}
	compact := "<" + root.name + "><truncated/></" + root.name + ">"
	if len(compact) <= limit {
		return compact
	}
	return "<truncated/>"
}

type xmlNode struct {
	name     string
	attrs    [][2]string
	text     string
	children []*xmlNode
}

func xmlName(n xml.Name) string {
	if n.Space != "" && !strings.Contains(n.Space, "/") && !strings.Contains(n.Space, ":") {
		return n.Space + ":" + n.Local
	}
	return n.Local
}

func parseXML(doc string) (*xmlNode, bool) {
	dec := xml.NewDecoder(strings.NewReader(doc))
	dec.Strict = true
	var stack []*xmlNode
	var root *xmlNode
	for {
		tok, err := dec.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if root != nil && len(stack) == 0 {
				return nil, false // a second root element
			}
			node := &xmlNode{name: xmlName(t.Name)}
			for _, a := range t.Attr {
				node.attrs = append(node.attrs, [2]string{xmlName(a.Name), a.Value})
			}
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.children = append(parent.children, node)
			} else {
				root = node
			}
			stack = append(stack, node)
		case xml.EndElement:
			if len(stack) == 0 || stack[len(stack)-1].name != xmlName(t.Name) {
				return nil, false
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			// Only the text before an element's first child is kept: text
			// after a child is that child's tail, which the pruned copy
			// drops.
			if len(stack) > 0 {
				top := stack[len(stack)-1]
				if len(top.children) == 0 {
					top.text += string(t)
				}
			} else if strings.TrimSpace(string(t)) != "" {
				return nil, false
			}
		}
	}
	if root == nil || len(stack) != 0 {
		return nil, false
	}
	return root, true
}

func pruneXML(n *xmlNode, depth int) *xmlNode {
	out := &xmlNode{name: n.name}
	for i, a := range n.attrs {
		if i >= xmlMaxAttributes {
			break
		}
		out.attrs = append(out.attrs, [2]string{a[0], truncateXMLText(a[1], 100)})
	}
	if depth >= xmlMaxDepth {
		out.children = []*xmlNode{{name: "truncated"}}
		return out
	}
	out.text = truncateXMLText(n.text, xmlMaxText)
	for i, child := range n.children {
		if i >= xmlMaxChildren {
			out.children = append(out.children, &xmlNode{name: "truncated"})
			break
		}
		out.children = append(out.children, pruneXML(child, depth+1))
	}
	return out
}

func truncateXMLText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return cutUTF8(s, max-len(xmlTextSuffix)) + xmlTextSuffix
}

var (
	xmlTextEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	xmlAttrEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "\n", "&#10;")
)

func writeXML(b *strings.Builder, n *xmlNode) {
	b.WriteString("<" + n.name)
	for _, a := range n.attrs {
		b.WriteString(" " + a[0] + `="` + xmlAttrEscaper.Replace(a[1]) + `"`)
	}
	if n.text == "" && len(n.children) == 0 {
		b.WriteString(" />")
		return
	}
	b.WriteString(">")
	b.WriteString(xmlTextEscaper.Replace(n.text))
	for _, child := range n.children {
		writeXML(b, child)
	}
	b.WriteString("</" + n.name + ">")
}
