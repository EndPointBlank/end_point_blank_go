package endpointblank

import (
	"encoding/json"
	"reflect"
	"regexp"
	"testing"
)

func x(any) any { return "X" }

func parse(t *testing.T, path string) []pathToken {
	t.Helper()
	tokens, ok := parseMaskPath(path)
	if !ok {
		t.Fatalf("%q did not parse", path)
	}
	return tokens
}

func obj(s string) any {
	var v any
	_ = json.Unmarshal([]byte(s), &v)
	return v
}

func TestJSONPathSubset(t *testing.T) {
	cases := []struct{ path, in, want string }{
		{"$", `{"a":1}`, `"X"`},
		{"$.user.ssn", `{"user":{"ssn":"abc"}}`, `{"user":{"ssn":"X"}}`},
		{"$['a']['b']", `{"a":{"b":1}}`, `{"a":{"b":"X"}}`},
		{`$["a b"]`, `{"a b":1}`, `{"a b":"X"}`},
		{"$.items[1]", `{"items":[10,20]}`, `{"items":[10,"X"]}`},
		{"$.*", `{"a":1,"b":2}`, `{"a":"X","b":"X"}`},
		{"$.l[*]", `{"l":[1,2]}`, `{"l":["X","X"]}`},
		{"$.list[*].k", `{"list":[{"k":"p"},{"k":"q"}]}`, `{"list":[{"k":"X"},{"k":"X"}]}`},
		{"$..password", `{"a":{"password":1},"b":{"password":2}}`, `{"a":{"password":"X"},"b":{"password":"X"}}`},
		{"$..password", `[{"password":1},{"x":{"password":2}}]`, `[{"password":"X"},{"x":{"password":"X"}}]`},
		{"$.zzz", `{"a":1}`, `{"a":1}`},
		{"$.l[5]", `{"l":[1]}`, `{"l":[1]}`},
		{"$.User", `{"user":1}`, `{"user":1}`},
	}
	for _, tc := range cases {
		got := transformPath(obj(tc.in), parse(t, tc.path), x)
		if !reflect.DeepEqual(got, obj(tc.want)) {
			t.Errorf("%s on %s: %v, want %s", tc.path, tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{"", "a.b", "$.a[?(@.x)]", "$.a[1:2]", "$..", "$.", "$['a'", "$[a]", "$.a b"} {
		if _, ok := parseMaskPath(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestTransformDoesNotModifyItsInput(t *testing.T) {
	in := obj(`{"a":{"b":[1,{"c":2}]}}`)
	_ = transformPath(in, parse(t, "$..c"), x)
	if !reflect.DeepEqual(in, obj(`{"a":{"b":[1,{"c":2}]}}`)) {
		t.Fatal("input modified")
	}
}

func TestBackreferences(t *testing.T) {
	rr := func(pattern, s, tmpl string) string {
		return regexReplaceAll(regexp.MustCompile(pattern), s, tmpl)
	}
	cases := []struct{ got, want string }{
		{rr(`(\d{3})-(\d{2})-(\d{4})`, "123-45-6789", "$1-XX-XXXX"), "123-XX-XXXX"},
		{rr(`(\d{4})-\d{4}-\d{4}-(\d{4})`, "4111-1111-1111-1234", "$1-****-****-$2"), "4111-****-****-1234"},
		{rr(`(\d)`, "ab1c2", "[$1]"), "ab[1]c[2]"},
		{rr(`(\d+)-(\d+)`, "12-34", "$2/$1"), "34/12"},
		{rr(`(\d+)`, "42", "$3"), ""},
		{rr(`\d`, "5", "$$"), "$"},
		{rr(`\d`, "5", "a$b"), "a$b"},
		{rr(`\d`, "5", "end$"), "end$"},
		{rr(`(\d)`, "7", "$12"), ""},
		{rr(`(\d)`, "7", "$0$0"), "77"},
		{rr(`x*`, "abc", "-"), "-a-b-c-"},
		{rr(`(a)|(b)`, "b", "[$1]"), "[]"},
		{rr(`\d`, "no digits", "X"), "no digits"},
	}
	for i, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%d: %q, want %q", i, tc.got, tc.want)
		}
	}
}

func TestApplyMasking(t *testing.T) {
	req := func() map[string]any {
		return map[string]any{
			"request": `{"user":{"ssn":"123-45-6789","name":"Ada"},"card":"4111-1111-1111-1234"}`,
			"headers": map[string]any{"X-Trace": "abc", "X-Card": "4111-1111-1111-1234"},
			"path":    "/users/123-45-6789",
		}
	}
	rules := []MaskingRule{
		{Target: MaskRequestBody, Path: "$..ssn", ReplacementValue: "***"},
		{Target: MaskRequestBody, Path: "$.card", Regex: `(\d{4})-\d{4}-\d{4}-(\d{4})`, ReplacementValue: "$1-****-****-$2"},
		{Target: MaskRequestHeaders, Path: "$['X-Trace']"},
		{Target: MaskRequestHeaders, Regex: `\d{4}-\d{4}`, ReplacementValue: "#"},
		{Target: MaskPath, Regex: `\d{3}-\d{2}-\d{4}`, ReplacementValue: "SSN"},
	}
	in := req()
	out := ApplyMasking(in, "request", rules, nil)
	body := obj(out["request"].(string)).(map[string]any)
	if body["user"].(map[string]any)["ssn"] != "***" || body["user"].(map[string]any)["name"] != "Ada" || body["card"] != "4111-****-****-1234" {
		t.Errorf("body %v", body)
	}
	headers := out["headers"].(map[string]any)
	if headers["X-Trace"] != "..." || headers["X-Card"] != "#-#" {
		t.Errorf("headers %v", headers)
	}
	if out["path"] != "/users/SSN" {
		t.Errorf("path %v", out["path"])
	}
	if !reflect.DeepEqual(in, req()) {
		t.Fatal("input modified")
	}
}

func TestMaskingTargetsAreScopedToTheirRecordType(t *testing.T) {
	rule := MaskingRule{Target: MaskErrorMessage, Regex: `secret`, ReplacementValue: "[x]"}
	errPayload := map[string]any{"message": "a secret here", "stacktrace": []string{"secret"}}
	out := ApplyMasking(errPayload, "error", []MaskingRule{rule}, nil)
	if out["message"] != "a [x] here" || out["stacktrace"].([]string)[0] != "secret" {
		t.Fatalf("%v", out)
	}
	resp := map[string]any{"body": `{"token":"t"}`, "message": "secret"}
	out = ApplyMasking(resp, "response", []MaskingRule{rule, {Target: MaskResponseBody, Path: "$.token"}}, nil)
	if out["message"] != "secret" || out["body"] != `{"token":"..."}` {
		t.Fatalf("%v", out)
	}
	logPayload := map[string]any{"message": "secret"}
	if ApplyMasking(logPayload, "log", []MaskingRule{rule}, nil)["message"] != "secret" {
		t.Fatal("log masked")
	}
}

func TestMaskingDegradesToANoOp(t *testing.T) {
	p := map[string]any{"request": "not json 123", "path": "/a", "headers": map[string]any{"A": "1"}}
	cases := []MaskingRule{
		{Target: MaskRequestBody, Regex: `(`},
		{Target: MaskRequestBody, Path: "$.["},
		{Target: MaskRequestBody, Path: "nope", Regex: `\d+`},
		{Target: "unknown", Regex: `.`},
		{Target: MaskPath, Path: "$.a"},
		{Target: MaskRequestBody, Regex: `\d+`, Disabled: true},
	}
	for i, rule := range cases {
		out := ApplyMasking(p, "request", []MaskingRule{rule}, nil)
		if !reflect.DeepEqual(out, p) {
			t.Errorf("%d: %v", i, out)
		}
	}
	// A body that is not JSON still gets the regex as a string.
	out := ApplyMasking(p, "request", []MaskingRule{{Target: MaskRequestBody, Regex: `\d+`}}, nil)
	if out["request"] != "not json ..." {
		t.Fatal(out["request"])
	}
	// A missing or nil field is left alone.
	nilBody := map[string]any{"request": nil}
	if ApplyMasking(nilBody, "request", []MaskingRule{{Target: MaskRequestBody, Regex: `.`}}, nil)["request"] != nil {
		t.Fatal("nil masked")
	}
}

func TestMaskHookRunsLast(t *testing.T) {
	var seen map[string]any
	var seenType string
	out := ApplyMasking(map[string]any{"message": "a1"}, "error",
		[]MaskingRule{{Target: MaskErrorMessage, Regex: `\d`, ReplacementValue: "#"}},
		func(p map[string]any, recordType string) map[string]any {
			seen, seenType = p, recordType
			return map[string]any{"message": "hooked"}
		})
	if seen["message"] != "a#" || seenType != "error" || out["message"] != "hooked" {
		t.Fatalf("%v %q %v", seen, seenType, out)
	}
}

func TestExpandReplacement(t *testing.T) {
	if got := ExpandReplacement("$1|$2|$$|$x|$", []string{"all", "one"}); got != "one||$|$x|$" {
		t.Fatal(got)
	}
}
