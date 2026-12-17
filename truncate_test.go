package endpointblank

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateString(t *testing.T) {
	if TruncateString("", 0, DefaultStringSuffix) != "" || TruncateString("hello", 0, DefaultStringSuffix) != "hello" {
		t.Fatal("short strings")
	}
	if TruncateString("abcde", 5, DefaultStringSuffix) != "abcde" {
		t.Fatal("at the limit")
	}
	got := TruncateString(strings.Repeat("abcdefghij", 5), 20, DefaultStringSuffix)
	if !strings.HasSuffix(got, "<truncated>") || len(got) > 20 || !strings.HasPrefix(got, "abcdefghi") {
		t.Fatal(got)
	}
	got = TruncateString(strings.Repeat("x", 50), 20, "...")
	if !strings.HasSuffix(got, "...") || len(got) > 20 {
		t.Fatal(got)
	}
	for _, s := range []string{strings.Repeat("é", 30), strings.Repeat("日本", 30), strings.Repeat("😀", 30)} {
		got = TruncateString(s, 30, DefaultStringSuffix)
		if !utf8.ValidString(got) || len(got) > 30 || strings.Contains(got, "\uFFFD") {
			t.Fatalf("%q", got)
		}
	}
	if len(TruncateString(strings.Repeat("a", 2000), 0, "")) != DefaultStringLimit {
		t.Fatal("default limit")
	}
}

func roundTrip(t *testing.T, v any) any {
	t.Helper()
	var out any
	if err := json.Unmarshal([]byte(TruncateJSON(v, 0)), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTruncateJSON(t *testing.T) {
	if !reflect.DeepEqual(roundTrip(t, map[string]any{"name": "ada", "age": 36.0}), map[string]any{"name": "ada", "age": 36.0}) {
		t.Fatal("flat object")
	}
	for _, v := range []any{"s", 1.5, true, false, nil, []any{1.0, 2.0}} {
		if !reflect.DeepEqual(roundTrip(t, v), v) {
			t.Fatalf("%v", v)
		}
	}
	if !strings.Contains(TruncateJSON(map[string]any{"name": "café"}, 0), "é") {
		t.Fatal("non-ASCII escaped")
	}
	if TruncateJSON(map[string]any{"a": []any{1, "x"}}, 0) != `{"a": [1, "x"]}` {
		t.Fatal(TruncateJSON(map[string]any{"a": []any{1, "x"}}, 0))
	}
	deep := map[string]any{"a": map[string]any{"b": map[string]any{"c": map[string]any{"d": map[string]any{"e": map[string]any{"f": map[string]any{"g": 1}}}}}}}
	got := roundTrip(t, deep).(map[string]any)
	if got["a"].(map[string]any)["b"].(map[string]any)["c"].(map[string]any)["d"].(map[string]any)["e"].(map[string]any)["f"] != "[truncated]" {
		t.Fatal(got)
	}
	deepList := []any{[]any{[]any{[]any{[]any{[]any{[]any{1}}}}}}}
	if !reflect.DeepEqual(roundTrip(t, deepList), []any{[]any{[]any{[]any{[]any{[]any{"[truncated]"}}}}}}) {
		t.Fatal(roundTrip(t, deepList))
	}
	long := make([]any, 100)
	for i := range long {
		long[i] = float64(i)
	}
	if len(roundTrip(t, long).([]any)) != 20 {
		t.Fatal("list cap")
	}
	keys := map[string]any{}
	for i := 0; i < 50; i++ {
		keys[fmt.Sprintf("k%02d", i)] = i
	}
	gotKeys := roundTrip(t, keys).(map[string]any)
	if len(gotKeys) != 20 || gotKeys["k00"] == nil || gotKeys["k19"] == nil || gotKeys["k20"] != nil {
		t.Fatal("key cap")
	}
	s := roundTrip(t, strings.Repeat("é", 300)).(string)
	if !strings.HasSuffix(s, "...") || len(s) > 203 || !utf8.ValidString(s) {
		t.Fatal(len(s))
	}
	big := map[string]any{}
	for i := 0; i < 20; i++ {
		big[fmt.Sprintf("k%d", i)] = strings.Repeat("x", 200)
	}
	out := TruncateJSON(big, 1000)
	if len(out) > 1000 || !strings.HasSuffix(out, `...,"truncated":true}`) {
		t.Fatal(out)
	}
}

const filler = "<item>alpha</item><item>beta</item><item>gamma</item><item>delta</item>"

func parsedXML(t *testing.T, doc string) *xmlNode {
	t.Helper()
	if err := xml.Unmarshal([]byte(doc), new(any)); err != nil {
		t.Fatalf("not XML: %v: %s", err, doc)
	}
	n, ok := parseXML(doc)
	if !ok {
		t.Fatalf("not parseable: %s", doc)
	}
	return n
}

func TestTruncateXML(t *testing.T) {
	if TruncateXML("", 0) != "" {
		t.Fatal("empty")
	}
	small := `<root a="1"><b>x</b></root>`
	if TruncateXML(small, 0) != small {
		t.Fatal("small changed")
	}
	doc := "<orders>" + strings.Repeat(filler, 100) + "</orders>"
	root := parsedXML(t, TruncateXML(doc, 2000))
	if root.name != "orders" || len(root.children) != 21 || root.children[20].name != "truncated" || root.children[0].text != "alpha" {
		t.Fatalf("%+v", root)
	}
	long := "<root><t>" + strings.Repeat("é", 300) + "</t>" + strings.Repeat(filler, 200) + "</root>"
	text := parsedXML(t, TruncateXML(long, 3000)).children[0].text
	if !strings.HasSuffix(text, "...") || len(text) > 200 {
		t.Fatal(len(text))
	}
	var attrs strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&attrs, ` a%d="v%d"`, i, i)
	}
	el := parsedXML(t, TruncateXML("<root"+attrs.String()+` flag="" note="`+strings.Repeat("n", 300)+`">`+strings.Repeat(filler, 200)+"</root>", 3000))
	if len(el.attrs) != 20 || el.attrs[0] != [2]string{"a0", "v0"} {
		t.Fatalf("%v", el.attrs)
	}
	el = parsedXML(t, TruncateXML(`<root flag="" note="`+strings.Repeat("n", 300)+`">`+strings.Repeat(filler, 200)+"</root>", 3000))
	if el.attrs[0] != [2]string{"flag", ""} || !strings.HasSuffix(el.attrs[1][1], "...") || len(el.attrs[1][1]) > 100 {
		t.Fatalf("%v", el.attrs)
	}
	nested := "<l0><l1><l2><l3><l4><l5><l6><l7><l8>deep</l8></l7></l6></l5></l4></l3></l2></l1></l0>"
	n := parsedXML(t, TruncateXML(nested+strings.Repeat(" ", 200), 150))
	depth := 0
	for len(n.children) > 0 {
		n = n.children[0]
		depth++
	}
	if n.name != "truncated" || depth != 7 {
		t.Fatalf("%s at %d", n.name, depth)
	}
	bad := "<root><unclosed>" + strings.Repeat("x", 500)
	got := TruncateXML(bad, 100)
	if !strings.HasSuffix(got, "<truncated/>") || len(got) > 100 {
		t.Fatal(got)
	}
	wide := "<root>" + strings.Repeat("<c>"+strings.Repeat("y", 190)+"</c>", 30) + "</root>"
	if got := TruncateXML(wide, 100); got != "<root><truncated/></root>" {
		t.Fatal(got)
	}
	if got := TruncateXML("<averyveryverylongrootelementname>"+strings.Repeat("z", 100)+"</averyveryverylongrootelementname>", 30); got != "<truncated/>" {
		t.Fatal(got)
	}
	escaped := TruncateXML(`<r a="&quot;&lt;">`+strings.Repeat("<i>&amp;</i>", 3000)+"</r>", 500)
	parsedXML(t, escaped)
}
