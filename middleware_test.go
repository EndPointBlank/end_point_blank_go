package endpointblank

// The behaviours a provider expects from the integration whatever router it
// uses (a port of the Python SDK's test_integration_contract.py), through the
// real Middleware, the real Authorized and the real writers, into a fake
// intake on loopback.

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	deprecationBlock    = map[string]any{"deprecated_at": "2026-01-01T00:00:00Z", "sunset_at": "2026-11-11T11:11:11Z"}
	expectedDeprecation = "@1767225600"
	expectedSunset      = "Wed, 11 Nov 2026 11:11:11 GMT"
)

// respond runs one request through Middleware, with an app that stands in
// for Authorized by recording deprecation on the request.
func respond(t *testing.T, f *fakeIntake, deprecation map[string]any, appHeaders map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if deprecation != nil {
			stateFrom(r.Context()).setGrant("", "", deprecation)
		}
		w.Header().Set("Content-Type", "application/json")
		for k, v := range appHeaders {
			w.Header().Set(k, v)
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	rec := httptest.NewRecorder()
	Middleware(app).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://localhost/students", nil))
	return rec
}

func recordedHeader(row map[string]any, name string) any {
	headers, _ := row["headers"].(map[string]any)
	for k, v := range headers {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return nil
}

func TestDeprecationHeaderContract(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)

	rec := respond(t, f, deprecationBlock, nil)
	if rec.Header().Get("Deprecation") != expectedDeprecation || rec.Header().Get("Sunset") != expectedSunset {
		t.Fatalf("headers %v", rec.Header())
	}
	// The response record shows what the caller received.
	row := f.rows("responses")[0]
	if recordedHeader(row, "Deprecation") != expectedDeprecation || recordedHeader(row, "Sunset") != expectedSunset {
		t.Fatalf("recorded %v", row["headers"])
	}
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/json" || rec.Body.String() != `{"ok":true}` {
		t.Fatal("the application's response did not reach the caller intact")
	}

	rec = respond(t, f, map[string]any{"deprecated_at": "2026-01-01T00:00:00Z", "sunset_at": nil}, nil)
	if rec.Header().Get("Deprecation") != expectedDeprecation || rec.Header().Get("Sunset") != "" {
		t.Fatal("deprecation alone")
	}

	rec = respond(t, f, nil, nil)
	if rec.Header().Get("Deprecation") != "" || rec.Header().Get("Sunset") != "" {
		t.Fatal("headers for a version that is not deprecated")
	}

	theirs := "Mon, 01 Jan 2029 00:00:00 GMT"
	rec = respond(t, f, deprecationBlock, map[string]string{"Sunset": theirs})
	if rec.Header().Get("Sunset") != theirs || rec.Header().Get("Deprecation") != expectedDeprecation {
		t.Fatal("overwrote the application's Sunset")
	}

	rec = respond(t, f, map[string]any{"deprecated_at": "not a date"}, nil)
	if rec.Code != 200 || rec.Header().Get("Deprecation") != "" {
		t.Fatal("a malformed timestamp broke the response")
	}
}

func TestTheImplicit200AlsoCarriesTheHeaders(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	rec := httptest.NewRecorder()
	Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stateFrom(r.Context()).setGrant("", "", deprecationBlock)
	})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Header().Get("Deprecation") != expectedDeprecation {
		t.Fatal(rec.Header())
	}
	if jsonNumber(t, f.rows("responses")[0]["status"]) != 200 {
		t.Fatal("status not recorded")
	}
}

func TestRefusalContract(t *testing.T) {
	for _, status := range []int{403, 401, 503} {
		f := newFakeIntake(t)
		configureFor(t, f)
		f.setRespond(func(c recordedCall) (int, any) {
			if c.Path == "/api/authorize" {
				return status, map[string]any{"error": "refused"}
			}
			return 201, map[string]any{}
		})
		if status == 503 {
			// Intake not answering at all is what a 503 means.
			f.setRespond(func(c recordedCall) (int, any) { return 201, map[string]any{} })
			must(t, Configure(WithBaseURL("http://127.0.0.1:1")))
		}
		h := Middleware(Authorized(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Error("a refused request reached the handler")
		})))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, authorizeRequest("/students"))
		if rec.Code != status {
			t.Fatalf("answered %d, want %d", rec.Code, status)
		}
		rows := f.rows("responses")
		if len(rows) != 1 || rows[0]["status"] == nil || jsonNumber(t, rows[0]["status"]) != status {
			t.Fatalf("response rows %v", rows)
		}
		if len(f.rows("errors")) != 0 {
			t.Fatal("a refusal was reported as an application error")
		}
	}
}

func TestAPanickedUnauthorizedErrorIsRecordedWithItsStatus(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	h := Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(NewUnauthorizedError("denied", 403))
	}))
	func() {
		defer func() { _ = recover() }()
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	}()
	if jsonNumber(t, f.rows("responses")[0]["status"]) != 403 || len(f.rows("errors")) != 0 {
		t.Fatal("unexpected records")
	}
}

// serveAuthorized runs one request through Middleware, a ServeMux and
// Authorized, running view inside the route.
func serveAuthorized(view func(ctx context.Context)) {
	mux := http.NewServeMux()
	mux.Handle("/students", Authorized(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		view(r.Context())
		_, _ = w.Write([]byte(`{"ok":true}`))
	})))
	Middleware(mux).ServeHTTP(httptest.NewRecorder(), authorizeRequest("/students"))
}

func TestTheCallerIsNamedOnWhatIsReported(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	serveAuthorized(func(ctx context.Context) {
		LogInfo(ctx, "listed the students", nil)
		ReportError(ctx, errors.New("handled here, and reported by hand"))
	})
	if n := len(f.callsTo("/api/authorize")); n != 1 {
		t.Fatal(n)
	}
	for _, stream := range []string{"responses", "logs", "errors"} {
		callers := f.callersOn(stream)
		if len(callers) != 1 || callers[0] != sourceEnvironmentID {
			t.Errorf("%s callers %v", stream, callers)
		}
	}
	// The request record is written before authorization, so it names no
	// caller; all four rows share one id.
	id := f.rows("requests")[0]["uuid"]
	for _, stream := range []string{"responses", "logs", "errors"} {
		if f.rows(stream)[0]["uuid"] != id {
			t.Errorf("%s uuid %v, request %v", stream, f.rows(stream)[0]["uuid"], id)
		}
	}
}

func TestAnErrorTheMiddlewareReportsNamesTheCaller(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		serveAuthorized(func(context.Context) { panic("unhandled") })
	}()
	if recovered != "unhandled" {
		t.Fatalf("the panic was not re-raised: %v", recovered)
	}
	errs := f.rows("errors")
	if len(errs) != 1 || errs[0]["source_application_environment_id"] != sourceEnvironmentID || errs[0]["message"] != "unhandled" {
		t.Fatalf("error rows %v", errs)
	}
	stack, _ := errs[0]["stacktrace"].([]any)
	if len(stack) < 2 || stack[0] != "panic: unhandled" {
		t.Fatalf("stacktrace %v", stack)
	}
	if errs[0]["stamped_path"] != "/students" || errs[0]["stamped_http_method"] != "GET" {
		t.Fatalf("stamps %v %v", errs[0]["stamped_path"], errs[0]["stamped_http_method"])
	}
	resp := f.rows("responses")
	if len(resp) != 1 || resp[0]["source_application_environment_id"] != sourceEnvironmentID || jsonNumber(t, resp[0]["status"]) != 500 {
		t.Fatalf("response rows %v", resp)
	}
}

func TestARequestAuthorizedFromTheCacheNamesTheCallerToo(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	serveAuthorized(func(context.Context) {})
	f.reset()
	var org string
	serveAuthorized(func(ctx context.Context) {
		LogInfo(ctx, "listed the students again", nil)
		org = SourceOrganizationID(ctx)
	})
	if n := len(f.callsTo("/api/authorize")); n != 0 {
		t.Fatal("the second request was not a cache hit")
	}
	if c := f.callersOn("responses"); len(c) != 1 || c[0] != sourceEnvironmentID {
		t.Fatal(c)
	}
	if c := f.callersOn("logs"); len(c) != 1 || c[0] != sourceEnvironmentID {
		t.Fatal(c)
	}
	if org != sourceOrganizationID {
		t.Fatal(org)
	}
}

func TestTheCallerDoesNotOutliveTheRequest(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	serveAuthorized(func(context.Context) {})
	LogInfo(context.Background(), "after the request", nil)
	ReportError(context.Background(), errors.New("in a background job"))
	logs := f.rows("logs")
	if len(logs) != 1 || logs[0]["source_application_environment_id"] != nil || logs[0]["stamped_path"] != nil {
		t.Fatalf("log rows %v", logs)
	}
	errs := f.rows("errors")
	if len(errs) != 1 || errs[0]["uuid"] == nil || errs[0]["uuid"] == "" {
		t.Fatal("an error outside a request needs its own uuid")
	}
}

func TestTheRequestRecord(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f, WithEnvironment("production"))
	var handlerBody string
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		handlerBody = string(b)
		w.Header().Set("Set-Cookie", "session=secret")
		w.Header().Set("X-Custom", "kept")
		w.WriteHeader(201)
	}))
	r := httptest.NewRequest(http.MethodPost, "http://api.example.com:8443/v2/students?version=v9", strings.NewReader(`{"name":"Ada"}`))
	r.Header.Set("X-Request-Id", "req-123")
	r.Header.Set("Authorization", "Bearer caller-token")
	r.Header.Set("Cookie", "a=b")
	r.Header.Set("X-Api-Key", "k")
	r.Header.Set("Accept", "application/json")
	r.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(httptest.NewRecorder(), r)

	if handlerBody != `{"name":"Ada"}` {
		t.Fatalf("handler read %q", handlerBody)
	}
	req := f.rows("requests")[0]
	want := map[string]any{
		"app_name": "students-api", "env": "production", "uuid": "req-123", "path": "/v2/students",
		"http_method": "POST", "endpoint_version": "9", "request": `{"name":"Ada"}`, "scheme": "http",
		"host": "api.example.com",
	}
	for k, v := range want {
		if req[k] != v {
			t.Errorf("request %s = %v, want %v", k, req[k], v)
		}
	}
	if jsonNumber(t, req["port"]) != 8443 {
		t.Error("port")
	}
	for _, name := range []string{"Authorization", "Cookie", "X-Api-Key"} {
		if recordedHeader(req, name) != nil {
			t.Errorf("%s was sent", name)
		}
	}
	if recordedHeader(req, "Accept") != "application/json" || recordedHeader(req, "X-Request-Id") != "req-123" || recordedHeader(req, "Host") != "api.example.com:8443" {
		t.Errorf("headers %v", req["headers"])
	}
	if !strings.HasSuffix(req["sent_at"].(string), "+00:00") {
		t.Error(req["sent_at"])
	}

	resp := f.rows("responses")[0]
	if resp["uuid"] != "req-123" || jsonNumber(t, resp["status"]) != 201 || resp["method"] != "POST" || resp["body"] != nil {
		t.Errorf("response %v", resp)
	}
	if recordedHeader(resp, "Set-Cookie") != nil || recordedHeader(resp, "X-Custom") != "kept" {
		t.Errorf("response headers %v", resp["headers"])
	}
	if data, ok := resp["data"].(map[string]any); !ok || len(data) != 0 {
		t.Error("data")
	}
}

func TestTheResponseRecordNamesTheRoute(t *testing.T) {
	if !supportsRequestPattern {
		t.Skip("Request.Pattern needs Go 1.23")
	}
	f := newFakeIntake(t)
	configureFor(t, f)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /students/{id}", func(w http.ResponseWriter, r *http.Request) {})
	Middleware(mux).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/students/42", nil))
	if route := f.rows("responses")[0]["route"]; route != "/students/{id}" {
		t.Fatal(route)
	}
}

func TestRecordRouteForOtherRouters(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f, WithRoutePatternFunc(func(r *http.Request) string { return "/things/:id" }))
	// A router that hands its handlers a copy of the request.
	router := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := r.WithContext(context.WithValue(r.Context(), struct{}{}, 1))
		RecordRoute(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(w, r2)
	})
	Middleware(router).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/things/1", nil))
	if route := f.rows("responses")[0]["route"]; route != "/things/{id}" {
		t.Fatal(route)
	}
}

func TestAbortHandlerIsNotReported(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	func() {
		defer func() { _ = recover() }()
		Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })).
			ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	}()
	if len(f.rows("errors")) != 0 {
		t.Fatal("ErrAbortHandler reported")
	}
}

func TestMiddlewareOverARealServer(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	srv := httptest.NewServer(Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		_, _ = w.Write([]byte("streamed"))
	})))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/x")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "streamed" {
		t.Fatal(string(b))
	}
	req := f.rows("requests")[0]
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if req["host"] != host || jsonNumber(t, req["port"]) == 0 || port == "" {
		t.Fatalf("%v", req)
	}
}

// A body of unknown length (chunked, a pipe, an HTTP/2 stream) is not read
// before the handler runs: the handler must start at once, as Python's
// writer reads only CONTENT_LENGTH bytes (S1).
func TestABodyOfUnknownLengthDoesNotHoldBackTheHandler(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	pr, pw := io.Pipe()
	defer pw.Close()
	r := httptest.NewRequest(http.MethodPost, "http://api.example.com/upload", nil)
	r.Body, r.ContentLength = pr, -1
	go func() { _, _ = pw.Write([]byte("hello")) }() // and the stream stays open

	ran := make(chan string, 1)
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 5)
		_, _ = io.ReadFull(r.Body, b)
		ran <- string(b)
	}))
	go h.ServeHTTP(httptest.NewRecorder(), r)
	select {
	case got := <-ran:
		if got != "hello" {
			t.Fatalf("handler read %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the handler did not run while the body stream was open")
	}
	req := f.rows("requests")
	if len(req) != 1 || req[0]["request"] != nil {
		t.Fatalf("request rows %v", req)
	}
}

func TestADeclaredBodyIsReportedUpToTheCapAndHandedOnWhole(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	body := strings.Repeat("a", MaxReportedRequestBody) + "tail"
	var got int
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = len(b)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "http://api.example.com/upload", strings.NewReader(body)))
	if got != len(body) {
		t.Fatalf("handler read %d bytes, want %d", got, len(body))
	}
	if n := len(f.rows("requests")[0]["request"].(string)); n != MaxReportedRequestBody {
		t.Fatalf("reported %d bytes", n)
	}
}

// sc-1795: a JSON body over the cap is cut and no longer parses, so a path rule
// masks nothing in it. It must not be sent as it is.
func TestABodyOverTheCapIsNotSentUnmasked(t *testing.T) {
	pathRule := MaskingRule{Target: MaskRequestBody, Path: "$.password", ReplacementValue: "[redacted]"}
	disabled := pathRule
	disabled.Disabled = true
	jsonBody := func(pad int) string {
		return `{"password":"hunter2","zpad":"` + strings.Repeat("x", pad) + `"}`
	}
	cut := func(s string) string { return s[:MaxReportedRequestBody] }
	big := jsonBody(MaxReportedRequestBody)
	text := strings.Repeat("a", MaxReportedRequestBody) + "tail"
	for _, tc := range []struct {
		name  string
		rules []MaskingRule
		body  string
		want  string
	}{
		{"under the cap, over 1024 bytes", []MaskingRule{pathRule}, jsonBody(2000), strings.Replace(jsonBody(2000), "hunter2", "[redacted]", 1)},
		{"object over the cap", []MaskingRule{pathRule}, big, oversizedBodyMarker},
		{"array over the cap, after whitespace", []MaskingRule{pathRule}, " \n[" + big + "]", oversizedBodyMarker},
		{"regex rule", []MaskingRule{{Target: MaskRequestBody, Regex: "^hunter2$"}}, big, oversizedBodyMarker},
		{"text over the cap", []MaskingRule{pathRule}, text, cut(text)},
		{"disabled rule", []MaskingRule{disabled}, big, cut(big)},
		{"rule for another target", []MaskingRule{{Target: MaskPath, Regex: "x"}}, big, cut(big)},
		{"no rules", nil, big, cut(big)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeIntake(t)
			configureFor(t, f, WithMaskingRules(tc.rules...))
			var got string
			h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				got = string(b)
			}))
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "http://api.example.com/login", strings.NewReader(tc.body)))
			if got != tc.body {
				t.Fatalf("handler read %d bytes, want the whole body (%d)", len(got), len(tc.body))
			}
			if sent := f.rows("requests")[0]["request"].(string); sent != tc.want {
				t.Fatalf("reported %d bytes starting %.60q, want %d starting %.60q", len(sent), sent, len(tc.want), tc.want)
			}
		})
	}
}

// The README recommends LogDelayed for servers because it keeps the log
// plane off the request path: a request completes while the log plane hangs
// (S5).
func TestDelayedModeKeepsAHungLogPlaneOffTheRequestPath(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f, WithLogMode(LogDelayed))
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	f.setRespond(func(call recordedCall) (int, any) {
		if strings.HasPrefix(call.Path, "/api/application_") {
			<-gate
		}
		return 201, map[string]any{}
	})
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		LogInfo(r.Context(), "handled", nil)
		w.WriteHeader(http.StatusNoContent)
	}))
	done := make(chan int, 1)
	go func() {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://api.example.com/x", strings.NewReader("{}")))
		done <- rec.Code
	}()
	select {
	case code := <-done:
		if code != http.StatusNoContent {
			t.Fatalf("status %d", code)
		}
	case <-time.After(time.Second):
		t.Fatal("the request waited for the log plane in delayed mode")
	}
	release()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.rows("requests")) != 1 || len(f.rows("responses")) != 1 || len(f.rows("logs")) != 1 {
		t.Fatal("records not sent after the log plane recovered")
	}
}

// io.Copy to the ResponseWriter keeps the underlying writer's ReadFrom (the
// sendfile path), and still sends the deprecation headers first (N8).
func TestTheRecorderForwardsReadFrom(t *testing.T) {
	freshConfig(t)
	r, st := ensureState(httptest.NewRequest(http.MethodGet, "http://api.example.com/x", nil))
	st.setGrant("env", "org", deprecationBlock)
	base := httptest.NewRecorder()
	rec := newResponseRecorder(base, st)
	var w http.ResponseWriter = rec
	rf, ok := w.(io.ReaderFrom)
	if !ok {
		t.Fatal("the recorder is not an io.ReaderFrom")
	}
	n, err := rf.ReadFrom(strings.NewReader("hello"))
	if err != nil || n != 5 || base.Body.String() != "hello" || base.Code != 200 {
		t.Fatalf("n=%d err=%v body=%q code=%d", n, err, base.Body.String(), base.Code)
	}
	if base.Header().Get("Deprecation") != expectedDeprecation || rec.statusOr(0) != 200 {
		t.Fatal("the headers were not sent through the recorder")
	}
	_ = r
}
