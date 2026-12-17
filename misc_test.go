package endpointblank

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDeprecationHeaders(t *testing.T) {
	got := DeprecationHeaders(deprecationBlock)
	if got["Deprecation"] != expectedDeprecation || got["Sunset"] != expectedSunset {
		t.Fatal(got)
	}
	if len(DeprecationHeaders(nil)) != 0 || len(DeprecationHeaders(map[string]any{"deprecated_at": 12345})) != 0 {
		t.Fatal("a number became a header")
	}
	got = DeprecationHeaders(map[string]any{"deprecated_at": "2018-12-31T23:59:59+01:00", "sunset_at": "2018-12-31T23:59:59"})
	if got["Deprecation"] != "@1546297199" || got["Sunset"] != "Mon, 31 Dec 2018 23:59:59 GMT" {
		t.Fatal(got)
	}
	got = DeprecationHeaders(map[string]any{"sunset_at": time.Date(2018, 12, 31, 23, 59, 59, 500, time.UTC)})
	if got["Sunset"] != "Mon, 31 Dec 2018 23:59:59 GMT" || got["Deprecation"] != "" {
		t.Fatal(got)
	}
	h := http.Header{"sunset": {"theirs"}}
	applyDeprecationHeaders(h, deprecationBlock)
	if h.Get("Sunset") != "" || h["sunset"][0] != "theirs" || h.Get("Deprecation") != expectedDeprecation {
		t.Fatal(h)
	}
}

func TestFindVersion(t *testing.T) {
	freshConfig(t)
	cases := []struct {
		mod  func(r *http.Request)
		url  string
		want string
	}{
		{func(r *http.Request) { r.Header.Set("Accept", "application/vnd.api.v3+json") }, "/", "3"},
		{func(r *http.Request) { r.Header.Set("X-Api-Version", "v2") }, "/", "2"},
		{func(r *http.Request) { r.Header.Set("Content-Type", "application/vnd.acme.v4+json") }, "/", "4"},
		{nil, "/x?a=1&version=v5", "5"},
		{nil, "/api/v6/students", "6"},
		{nil, "/api/v6", ""},
		{nil, "/students", ""},
		{func(r *http.Request) {
			r.Header.Set("Accept", "application/vnd.api.v1+json")
			r.Header.Set("X-Api-Version", "v2")
		}, "/v3/x?version=v4", "1"},
	}
	for i, tc := range cases {
		r := httptest.NewRequest(http.MethodGet, tc.url, nil)
		if tc.mod != nil {
			tc.mod(r)
		}
		if got := FindVersion(r); got != tc.want {
			t.Errorf("%d: %q, want %q", i, got, tc.want)
		}
	}
	must(t, Configure(WithVersionFinder(func(r *http.Request) string { return "custom" })))
	if FindVersion(httptest.NewRequest(http.MethodGet, "/v1/x", nil)) != "custom" {
		t.Fatal("custom finder not used")
	}
}

func TestNormalizeRoutePattern(t *testing.T) {
	cases := map[string]string{
		"GET /students/{id}":                   "/students/{id}",
		"/students/{id}":                       "/students/{id}",
		"POST example.com/students/{id}":       "/students/{id}",
		"example.com/x":                        "/x",
		"/files/{path...}":                     "/files/{path}",
		"/posts/{$}":                           "/posts/",
		"/users/{id:[0-9]+}":                   "/users/{id}",
		"/users/:id/posts/:post_id":            "/users/{id}/posts/{post_id}",
		"/static/*filepath":                    "/static/{filepath}",
		"/students/<int:student_id>":           "/students/{student_id}",
		"students/<id>":                        "/students/{id}",
		"/":                                    "/",
		"/Trailing/":                           "/Trailing/",
		"GET /classes/{class_id}/students/{$}": "/classes/{class_id}/students/",
	}
	for in, want := range cases {
		if got := NormalizeRoutePattern(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestEndpointsForPatternAndRouter(t *testing.T) {
	if got := EndpointsForPattern("POST /students/{id}", "v1", "v2", "v1"); !reflect.DeepEqual(got, []Endpoint{{"/students/{id}", "POST", []string{"v1", "v2"}}}) {
		t.Fatal(got)
	}
	if got := EndpointsForPattern("/health"); got[0].HTTPMethod != "GET" || len(got[0].EndpointVersions) != 0 {
		t.Fatal(got)
	}
	if EndpointsForPattern("HEAD /x") != nil || EndpointsForPattern("OPTIONS /x") != nil {
		t.Fatal("HEAD/OPTIONS registered")
	}

	f := newFakeIntake(t)
	configureFor(t, f, WithEnvironment("production"), WithApplicationVersion("2.3.4"))
	router := NewRouter(nil)
	router.HandleFunc("GET /api/v1/users", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("users")) }, "v1")
	router.Handle("DELETE /api/v1/users/{id}", http.NotFoundHandler())
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/users", nil))
	if rec.Body.String() != "users" || router.Mux() == nil {
		t.Fatal("route not served")
	}
	if err := router.Register(context.Background()); err != nil {
		t.Fatal(err)
	}
	body := f.callsTo("/api/application_updates")[0].Body
	if body["application"] != "students-api" || body["environment"] != "production" || body["app_version"] != "2.3.4" ||
		body["lib_version"] != Version || body["hostname"] == "" {
		t.Fatal(body)
	}
	raw, _ := json.Marshal(body["endpoints"])
	if string(raw) != `[{"endpoint_versions":["v1"],"http_method":"GET","path":"/api/v1/users"},{"endpoint_versions":[],"http_method":"DELETE","path":"/api/v1/users/{id}"}]` {
		t.Fatal(string(raw))
	}

	f.setRespond(func(recordedCall) (int, any) { return 500, map[string]any{} })
	if err := RegisterEndpoints(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatal(err)
	}
	Reset()
	if err := RegisterEndpoints(context.Background(), nil); err == nil {
		t.Fatal("registered without credentials")
	}
}

func TestDelayedModeBatchesAndFlushes(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f, WithLogMode(LogDelayed), WithWorkerCount(2))
	for i := 0; i < 25; i++ {
		LogInfo(context.Background(), "queued", map[string]any{"i": i})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(f.rows("logs")); n != 25 {
		t.Fatalf("%d rows", n)
	}
	for _, c := range f.callsTo("/api/application_logs") {
		if n := len(c.Body["payload"].([]any)); n < 1 || n > 4 {
			t.Fatalf("batch of %d", n)
		}
	}
}

func TestFlushInDirectModeReturnsAtOnce(t *testing.T) {
	freshConfig(t)
	if err := Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWritersMaskAndNeverFail(t *testing.T) {
	f := newFakeIntake(t)
	hookCalls := 0
	configureFor(t, f,
		WithMaskingRules(
			MaskingRule{Target: MaskErrorMessage, Regex: `\d{4}-\d{4}-\d{4}-(\d{4})`, ReplacementValue: "****$1"},
			MaskingRule{Target: MaskRequestBody, Path: "$..ssn", ReplacementValue: "***"},
		),
		WithMaskHook(func(p map[string]any, recordType string) map[string]any {
			hookCalls++
			if recordType == "response" {
				panic("hook bug")
			}
			return p
		}))
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ReportError(r.Context(), &testErr{"card 4111-1111-1111-1234 declined"})
		LogInfo(r.Context(), "card 4111-1111-1111-1234", nil)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/pay", strings.NewReader(`{"user":{"ssn":"123"}}`)))
	if got := f.rows("errors")[0]["message"]; got != "card ****1234 declined" {
		t.Fatal(got)
	}
	if got := f.rows("errors")[0]["stacktrace"].([]any)[0]; !strings.Contains(got.(string), "4111-1111-1111-1234") {
		t.Fatal("the stacktrace was masked")
	}
	if got := f.rows("logs")[0]["message"]; got != "card 4111-1111-1111-1234" {
		t.Fatal("a log message was masked")
	}
	if got := f.rows("requests")[0]["request"]; got != `{"user":{"ssn":"***"}}` {
		t.Fatal(got)
	}
	if len(f.rows("responses")) != 0 || hookCalls != 3 {
		t.Fatalf("a record whose hook panicked was sent (%d hook calls)", hookCalls)
	}
	for _, c := range f.allCalls() {
		if c.Header.Get("x-epb-sdk") != "go/0.1.0" || !strings.HasPrefix(c.Header.Get("Authorization"), "Basic ") {
			t.Fatalf("%s headers %v", c.Path, c.Header)
		}
	}
	// No intake at all: still nothing raised into the application.
	f.Close()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	ReportError(context.Background(), nil)
	ReportError(context.Background(), NewUnauthorizedError("expected", 401))
}

type testErr struct{ msg string }

func (e *testErr) Error() string { return e.msg }

func TestSlogHandler(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	var next strings.Builder
	h := NewSlogHandler(&SlogHandlerOptions{Next: slog.NewTextHandler(&next, nil)})
	logger := slog.New(h).With("service", "students").WithGroup("req")
	logger.Debug("dropped")
	logger.Info("listed", "count", 3, slog.Group("page", "n", 1), "err", io.EOF, "took", time.Second)
	logger.Warn("slow")
	logger.Error("failed")
	logger.Log(context.Background(), slog.LevelError+4, "dying")

	rows := f.rows("logs")
	if len(rows) != 4 {
		t.Fatalf("%d rows", len(rows))
	}
	levels := []string{}
	for _, r := range rows {
		levels = append(levels, r["log_level"].(string))
	}
	if !reflect.DeepEqual(levels, []string{"info", "warn", "error", "fatal"}) {
		t.Fatal(levels)
	}
	data := rows[0]["data"].(map[string]any)
	req := data["req"].(map[string]any)
	if data["service"] != "students" || jsonNumber(t, req["count"]) != 3 || req["err"] != "EOF" || req["took"] != "1s" ||
		jsonNumber(t, req["page"].(map[string]any)["n"]) != 1 || rows[0]["message"] != "listed" {
		t.Fatal(data)
	}
	if !strings.Contains(next.String(), "msg=listed") {
		t.Fatal("next handler not called")
	}

	// The SDK's own diagnostics never go through it.
	f.reset()
	must(t, Configure(WithLogger(slog.New(h))))
	logf(slog.LevelError, "internal")
	if len(f.rows("logs")) != 0 {
		t.Fatal("an SDK diagnostic was reported to intake")
	}
	if !h.Enabled(context.Background(), slog.LevelInfo) || h.Enabled(internalCtx, slog.LevelDebug) {
		t.Fatal("Enabled")
	}
}

func TestLogWithARequestContext(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	r := httptest.NewRequest(http.MethodPut, "/things/1", nil)
	r.Header.Set("X-Request-Id", "rid")
	Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		LogWarn(r.Context(), "w", map[string]any{"k": "v"})
		LogError(r.Context(), "e", nil)
		LogFatal(r.Context(), "f", nil)
		if RequestUUID(r.Context()) != "rid" {
			t.Error("uuid")
		}
	})).ServeHTTP(httptest.NewRecorder(), r)
	for _, row := range f.rows("logs") {
		if row["uuid"] != "rid" || row["stamped_path"] != "/things/1" || row["stamped_http_method"] != "PUT" || row["app_name"] != "students-api" {
			t.Fatal(row)
		}
	}
	if RequestUUID(context.Background()) != "" || Deprecation(context.Background()) != nil {
		t.Fatal("state outside a request")
	}
}

// Under steady traffic Flush waits for what was queued when it was called,
// not for a moment with nothing queued at all, which may never come (S3).
func TestFlushReturnsUnderSteadyTraffic(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f, WithLogMode(LogDelayed), WithWorkerCount(2))
	var slow atomic.Bool
	slow.Store(true)
	f.setRespond(func(recordedCall) (int, any) {
		if slow.Load() {
			time.Sleep(20 * time.Millisecond)
		}
		return 201, map[string]any{}
	})
	stop := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			LogInfo(context.Background(), "steady", map[string]any{"i": i})
			time.Sleep(200 * time.Microsecond)
		}
	}()
	time.Sleep(100 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := Flush(ctx)
	close(stop)
	<-stopped
	slow.Store(false)
	drain, cancelDrain := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelDrain()
	if derr := Flush(drain); derr != nil {
		t.Fatalf("draining after the traffic stopped: %v", derr)
	}
	if err != nil {
		t.Fatalf("Flush under steady traffic: %v", err)
	}
}

func TestFlushConcurrentWithWrites(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f, WithLogMode(LogDelayed), WithWorkerCount(2))
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				LogInfo(context.Background(), "concurrent", nil)
			}
		}()
	}
	for i := 0; i < 50; i++ {
		if err := Flush(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
	if err := Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(f.rows("logs")); n != 400 {
		t.Fatalf("%d of 400 rows sent", n)
	}
}

// RegisterEndpoints sends a nil version list as [] without writing that into
// the caller's slice (N4).
func TestRegisterEndpointsLeavesItsInputAlone(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	endpoints := []Endpoint{{Path: "/students", HTTPMethod: "GET"}}
	if err := RegisterEndpoints(context.Background(), endpoints); err != nil {
		t.Fatal(err)
	}
	if endpoints[0].EndpointVersions != nil {
		t.Fatal("the caller's endpoint was changed")
	}
	sent := f.callsTo("/api/application_updates")[0].Body["endpoints"].([]any)[0].(map[string]any)
	if v, ok := sent["endpoint_versions"].([]any); !ok || len(v) != 0 {
		t.Fatalf("endpoint_versions sent as %#v", sent["endpoint_versions"])
	}
}

// Deprecation hands out a copy: the block is shared with the authorization
// cache entry, so a handler changing it must not change later requests (N5).
func TestDeprecationReturnsACopy(t *testing.T) {
	r, st := ensureState(httptest.NewRequest(http.MethodGet, "http://api.example.com/x", nil))
	shared := map[string]any{"deprecated_at": "2018-12-31T23:59:59Z"}
	st.setGrant("env", "org", shared)
	Deprecation(r.Context())["deprecated_at"] = "changed"
	if shared["deprecated_at"] != "2018-12-31T23:59:59Z" || Deprecation(r.Context())["deprecated_at"] != "2018-12-31T23:59:59Z" {
		t.Fatal("the shared deprecation block was changed through Deprecation")
	}
}
