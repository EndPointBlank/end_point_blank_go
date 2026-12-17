package endpointblank

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func authorizeRequest(path string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "http://students.test"+path, nil)
	r.Header.Set("Authorization", "Basic Y2xpZW50")
	return r
}

func TestRefusalCarriesIntakesStatus(t *testing.T) {
	cases := []struct {
		status int
		body   any
		want   int
		msg    string
	}{
		{401, map[string]any{"error": "invalid credential"}, 401, "Authorization failed: invalid credential"},
		{403, map[string]any{"error": "no grant"}, 403, "Authorization failed: no grant"},
		{422, map[string]any{"detail": "x"}, 422, `Authorization failed: {"detail":"x"}`},
		{500, "<html>oops</html>", 500, "Authorization failed: <html>oops</html>"},
	}
	for _, tc := range cases {
		f := newFakeIntake(t)
		configureFor(t, f)
		f.setRespond(func(recordedCall) (int, any) { return tc.status, tc.body })
		_, err := Authorize(authorizeRequest("/students"))
		var ue *UnauthorizedError
		if !errors.As(err, &ue) || ue.StatusCode != tc.want {
			t.Fatalf("%d: err = %#v", tc.status, err)
		}
		if got := ue.Message; got != tc.msg && got != tc.msg+"\n" {
			t.Errorf("message %q, want %q", got, tc.msg)
		}
	}
}

func TestAnUnreachableIntakeRefusesWith503(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	f.Close()
	for _, check := range []func(*http.Request) (*http.Request, error){Authorize, Authenticate} {
		_, err := check(authorizeRequest("/students"))
		var ue *UnauthorizedError
		if !errors.As(err, &ue) || ue.StatusCode != 503 {
			t.Fatalf("err = %#v", err)
		}
	}
}

func TestMissingCredentialsRefuseWith503WithoutARequest(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	Reset()
	must(t, Configure(WithBaseURL(f.URL)))
	_, err := Authorize(authorizeRequest("/students"))
	var ue *UnauthorizedError
	if !errors.As(err, &ue) || ue.StatusCode != 503 || len(f.allCalls()) != 0 {
		t.Fatalf("err = %#v, calls %d", err, len(f.allCalls()))
	}
}

func TestNewUnauthorizedErrorDefaultsTo401(t *testing.T) {
	if NewUnauthorizedError("x", 0).StatusCode != 401 || NewUnauthorizedError("x", 403).StatusCode != 403 {
		t.Fatal("wrong default")
	}
}

func TestAGrantIsRecordedAndCached(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	dep := map[string]any{"deprecated_at": "2026-01-01T00:00:00Z"}
	f.setRespond(func(recordedCall) (int, any) { return 201, granted(dep) })
	for i := 0; i < 3; i++ {
		r, err := Authorize(authorizeRequest("/students"))
		if err != nil {
			t.Fatal(err)
		}
		ctx := r.Context()
		if SourceApplicationEnvironmentID(ctx) != sourceEnvironmentID || SourceOrganizationID(ctx) != sourceOrganizationID {
			t.Fatalf("grant not recorded on request %d", i)
		}
		if Deprecation(ctx)["deprecated_at"] != "2026-01-01T00:00:00Z" {
			t.Fatalf("deprecation not recorded on request %d", i)
		}
	}
	if n := len(f.callsTo("/api/authorize")); n != 1 {
		t.Fatalf("%d authorize calls; the cache was not used", n)
	}
}

func TestTheCacheIsKeyedOnTheCallerRouteMethodAndVersion(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	variants := []func(*http.Request){
		func(r *http.Request) {},
		func(r *http.Request) { r.Header.Set("Authorization", "Basic b3RoZXI=") },
		func(r *http.Request) { r.Method = http.MethodPost },
		func(r *http.Request) { r.Header.Set("X-Api-Version", "v2") },
	}
	for _, v := range variants {
		r := authorizeRequest("/students")
		v(r)
		if _, err := Authorize(r); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(f.callsTo("/api/authorize")); n != len(variants) {
		t.Fatalf("%d calls for %d distinct keys", n, len(variants))
	}
}

func TestOnlyA201IsCached(t *testing.T) {
	for _, status := range []int{503, 429, 403} {
		f := newFakeIntake(t)
		configureFor(t, f)
		f.setRespond(func(recordedCall) (int, any) { return status, map[string]any{} })
		_, _ = Authorize(authorizeRequest("/students"))
		_, _ = Authorize(authorizeRequest("/students"))
		if n := len(f.callsTo("/api/authorize")); n != 2 {
			t.Fatalf("%d: %d calls", status, n)
		}
	}
}

func TestACacheTTLOfZeroAsksEveryTime(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f, WithCacheTTL(0))
	for i := 0; i < 3; i++ {
		if _, err := Authorize(authorizeRequest("/students")); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(f.callsTo("/api/authorize")); n != 3 {
		t.Fatalf("%d calls", n)
	}
}

func TestAuthenticateIsNeverCachedAndNamesOnlyTheEnvironment(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	f.setRespond(func(recordedCall) (int, any) {
		return 201, granted(map[string]any{"deprecated_at": "2026-01-01T00:00:00Z"})
	})
	var r *http.Request
	for i := 0; i < 2; i++ {
		var err error
		if r, err = Authenticate(authorizeRequest("/students")); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(f.callsTo("/api/authorize")); n != 2 {
		t.Fatalf("%d calls", n)
	}
	if AuthCache().Size() != 0 {
		t.Fatal("authenticate wrote to the cache")
	}
	if SourceApplicationEnvironmentID(r.Context()) != sourceEnvironmentID || SourceOrganizationID(r.Context()) != "" || Deprecation(r.Context()) != nil {
		t.Fatal("unexpected grant")
	}
}

func TestAGrantWithoutTheEnvironmentIDStillAuthorizes(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	f.setRespond(func(recordedCall) (int, any) { return 201, map[string]any{"data": []any{}} })
	r, err := Authorize(authorizeRequest("/students"))
	if err != nil || SourceApplicationEnvironmentID(r.Context()) != "" {
		t.Fatalf("%v", err)
	}
}

func TestAnOlderIntakeWithoutTheOrganizationIDNamesNone(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	f.setRespond(func(recordedCall) (int, any) {
		body := granted(nil)
		delete(body["data"].([]any)[0].(map[string]any), "source_organization_id")
		return 201, body
	})
	r, err := Authorize(authorizeRequest("/students"))
	if err != nil || SourceOrganizationID(r.Context()) != "" || SourceApplicationEnvironmentID(r.Context()) != sourceEnvironmentID {
		t.Fatal(err)
	}
}

func TestARefusedAuthorizationNamesNoEarlierCaller(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	r, err := Authorize(authorizeRequest("/students"))
	if err != nil {
		t.Fatal(err)
	}
	// The same request state authorized again, this time refused.
	f.setRespond(func(recordedCall) (int, any) { return 403, map[string]any{} })
	r.Header.Set("Authorization", "Basic b3RoZXI=")
	r, err = Authorize(r)
	if err == nil || SourceApplicationEnvironmentID(r.Context()) != "" || SourceOrganizationID(r.Context()) != "" {
		t.Fatal("a refused authorization kept the earlier caller")
	}
}

func TestTheRoutePatternIsSentNotTheURL(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	if !supportsRequestPattern {
		t.Skip("Request.Pattern needs Go 1.23")
	}
	mux := http.NewServeMux()
	mux.Handle("GET /students/{student_id}/grades/{rest...}", Authorized(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})))
	mux.Handle("GET example.com/exact/{$}", Authorized(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})))
	mux.ServeHTTP(httptest.NewRecorder(), authorizeRequest("/students/42/grades/a/b"))
	r := httptest.NewRequest(http.MethodGet, "http://example.com/exact/", nil)
	mux.ServeHTTP(httptest.NewRecorder(), r)
	calls := f.callsTo("/api/authorize")
	if calls[0].Body["path"] != "/students/{student_id}/grades/{rest}" || calls[1].Body["path"] != "/exact/" {
		t.Fatalf("paths %v, %v", calls[0].Body["path"], calls[1].Body["path"])
	}
}

func TestRoutePatternFuncAndFallbackToTheConcretePath(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f, WithRoutePatternFunc(func(r *http.Request) string {
		if r.URL.Path == "/users/7" {
			return "/users/:id"
		}
		return ""
	}))
	_, _ = Authorize(authorizeRequest("/users/7"))
	_, _ = Authorize(authorizeRequest("/nothing/matched"))
	calls := f.callsTo("/api/authorize")
	if calls[0].Body["path"] != "/users/{id}" || calls[1].Body["path"] != "/nothing/matched" {
		t.Fatalf("%v %v", calls[0].Body["path"], calls[1].Body["path"])
	}
}

func TestTargetHostnameIgnoresTheForwardedHost(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	r := authorizeRequest("/students")
	r.Host = "Internal.SVC:8080"
	r.Header.Set("X-Forwarded-Host", "api.example.com")
	r.Header.Set("X-Forwarded-For", "198.51.100.1, 10.0.0.2")
	_, _ = Authorize(r)
	body := f.callsTo("/api/authorize")[0].Body
	if body["target_hostname"] != "internal.svc" || body["source_ip"] != "198.51.100.1" {
		t.Fatalf("%v", body)
	}
}

func TestAuthorizedMiddlewareRefusesAndPasses(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	called := 0
	h := Authorized(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called++ }))

	f.setRespond(func(recordedCall) (int, any) { return 403, map[string]any{"error": "no grant"} })
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authorizeRequest("/students"))
	var body map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != 403 || body["error"] != "Authorization failed: no grant" || called != 0 {
		t.Fatalf("%d %v %d", rec.Code, body, called)
	}

	custom := Authorized(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), OnRefusal(func(w http.ResponseWriter, r *http.Request, err *UnauthorizedError) {
		w.WriteHeader(418)
	}))
	rec = httptest.NewRecorder()
	custom.ServeHTTP(rec, authorizeRequest("/students"))
	if rec.Code != 418 {
		t.Fatal(rec.Code)
	}

	f.setRespond(func(recordedCall) (int, any) {
		return 201, granted(map[string]any{"deprecated_at": "2026-01-01T00:00:00Z", "sunset_at": "2026-11-11T11:11:11Z"})
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authorizeRequest("/students"))
	if rec.Code != 200 || called != 1 {
		t.Fatalf("%d %d", rec.Code, called)
	}
	// Without Middleware around it, Authorized adds the headers itself.
	if rec.Header().Get("Deprecation") != "@1767225600" || rec.Header().Get("Sunset") != "Wed, 11 Nov 2026 11:11:11 GMT" {
		t.Fatalf("headers %v", rec.Header())
	}
}

func TestAuthCacheTTLSemantics(t *testing.T) {
	freshConfig(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return now }
	t.Cleanup(func() { nowFunc = time.Now })
	c := AuthCache()

	must(t, Configure(WithCacheTTL(300*time.Second)))
	c.Store("k", "v")
	c.Store("nil", nil)
	if _, ok := c.Retrieve("nil"); ok {
		t.Fatal("nil stored")
	}
	now = now.Add(100 * time.Second)
	if v, ok := c.Retrieve("k"); !ok || v != "v" {
		t.Fatal("miss inside the TTL")
	}
	// Lowering the TTL applies to entries already cached.
	must(t, Configure(WithCacheTTL(60*time.Second)))
	if c.Exists("k") {
		t.Fatal("hit older than the lowered TTL")
	}
	if c.Size() != 0 {
		t.Fatal("expired entry not deleted on read")
	}
	// Raising it never extends an entry past its written expiry.
	c.Store("k2", "v2")
	must(t, Configure(WithCacheTTL(3600*time.Second)))
	now = now.Add(30 * time.Second)
	if !c.Exists("k2") {
		t.Fatal("miss inside the written expiry")
	}
	now = now.Add(31 * time.Second)
	if c.Exists("k2") {
		t.Fatal("raising the TTL extended the entry")
	}
	// A read while disabled clears every entry, not only the one read.
	c.Store("a", 1)
	c.Store("b", 2)
	must(t, Configure(WithCacheTTL(0)))
	if c.Exists("a") {
		t.Fatal("hit while disabled")
	}
	must(t, Configure(WithCacheTTL(300*time.Second)))
	if c.Exists("b") {
		t.Fatal("an untouched entry survived a disabled read")
	}
	// A store while disabled inserts nothing.
	must(t, Configure(WithCacheTTL(0)))
	c.Store("c", 3)
	must(t, Configure(WithCacheTTL(300*time.Second)))
	if c.Size() != 0 {
		t.Fatal("stored while disabled")
	}
	if v, ok := c.Remove("missing"); ok || v != nil {
		t.Fatal("removed something absent")
	}
}

func TestAuthCacheIsBounded(t *testing.T) {
	freshConfig(t)
	c := AuthCache()
	for i := 0; i < authCacheMaxSize+10; i++ {
		c.Store(string(rune('a'+i%26))+time.Duration(i).String(), i)
	}
	if c.Size() != authCacheMaxSize {
		t.Fatal(c.Size())
	}
	if len(c.Keys()) != authCacheMaxSize {
		t.Fatal("keys")
	}
	if c.Exists("a0s") {
		t.Fatal("the oldest entry was kept")
	}
}

// recoverer is the usual outer recovery middleware: a panic becomes a 500.
func recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if p := recover(); p != nil {
				http.Error(w, "internal error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// Without Middleware the guards wrap the writer themselves; a handler panic
// must leave it untouched, so the outer recoverer's 500 is what the client
// gets, not an implicit 200 written on the way out (B2).
func TestAPanicUnderTheGuardsWithoutMiddlewareStaysA500(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	panicking := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { panic("boom") })
	for name, guard := range map[string]func(http.Handler, ...AuthOption) http.Handler{
		"Authorized": Authorized, "Authenticated": Authenticated,
	} {
		srv := httptest.NewServer(recoverer(guard(panicking)))
		resp, err := http.Get(srv.URL + "/students/1")
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("%s: a panicking handler answered %d", name, resp.StatusCode)
		}
	}
}
