package endpointblank

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	sourceEnvironmentID  = "0b6f7c1e-3a52-4d8e-9f10-5c2a7e4b9d31"
	sourceOrganizationID = "7d2e9a40-1c6b-4f3e-8a95-3b0c6e2f1d84"
	providerID           = "provider-id"
	providerSecret       = "provider-secret"
)

// stdDefaultHandler is slog.Default().Handler() as the process starts:
// stdlib's handler writing through the log package. TestMain replaces the
// default, so tests that need the original take it from here.
var stdDefaultHandler slog.Handler

func TestMain(m *testing.M) {
	stdDefaultHandler = slog.Default().Handler()
	retrySleep = func(context.Context, time.Duration) {}
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Exit(m.Run())
}

// granted is what intake answers a granted POST /api/authorize with:
// IntakeWeb.AuthorizationJSON.show/1 puts the access list under "data".
// One copy, transcribed from intake, so the SDK cannot pass against a shape
// of its own.
func granted(deprecation map[string]any) map[string]any {
	access := map[string]any{
		"id":                                "gen-1",
		"source_application_environment_id": sourceEnvironmentID,
		"target_application_environment_id": "tgt-env",
		"inserted_at":                       "2026-01-01T00:00:00Z",
		"source_organization_id":            sourceOrganizationID,
	}
	body := map[string]any{"authorized": true, "data": []any{access}}
	if deprecation != nil {
		body["deprecation"] = deprecation
	}
	return body
}

type recordedCall struct {
	Method string
	Path   string
	Header http.Header
	Body   map[string]any
}

// fakeIntake stands in for intake and the log plane on loopback.
type fakeIntake struct {
	*httptest.Server
	mu      sync.Mutex
	calls   []recordedCall
	respond func(call recordedCall) (int, any)
}

func newFakeIntake(t *testing.T) *fakeIntake {
	t.Helper()
	f := &fakeIntake{}
	f.respond = func(call recordedCall) (int, any) {
		switch call.Path {
		case "/api/authorize":
			return 201, granted(nil)
		case "/api/access_token":
			return 201, map[string]any{"token": "tok-1", "base_url": "https://api.example.com", "expired_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
		}
		return 201, map[string]any{}
	}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		_ = dec.Decode(&body)
		call := recordedCall{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: body}
		f.mu.Lock()
		f.calls = append(f.calls, call)
		respond := f.respond
		f.mu.Unlock()
		status, answer := respond(call)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		switch a := answer.(type) {
		case string:
			_, _ = io.WriteString(w, a)
		case nil:
		default:
			_ = json.NewEncoder(w).Encode(a)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeIntake) setRespond(fn func(call recordedCall) (int, any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.respond = fn
}

func (f *fakeIntake) callsTo(path string) []recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []recordedCall
	for _, c := range f.calls {
		if c.Path == path {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeIntake) allCalls() []recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedCall(nil), f.calls...)
}

func (f *fakeIntake) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
}

// rows are the records the writers sent to one log-plane endpoint.
func (f *fakeIntake) rows(stream string) []map[string]any {
	var out []map[string]any
	for _, c := range f.callsTo("/api/application_" + stream) {
		items, _ := c.Body["payload"].([]any)
		for _, item := range items {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
	}
	return out
}

func (f *fakeIntake) callersOn(stream string) []any {
	var out []any
	for _, row := range f.rows(stream) {
		out = append(out, row["source_application_environment_id"])
	}
	return out
}

// clearEnv blanks every ENDPOINTBLANK_* variable for the test.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{EnvClientID, EnvClientSecret, EnvBaseURL, EnvLogBaseURL, EnvAppName, EnvEnvironment} {
		t.Setenv(k, "")
	}
}

// configureFor points the SDK at f with the provider's credential.
func configureFor(t *testing.T, f *fakeIntake, opts ...Option) {
	t.Helper()
	clearEnv(t)
	Reset()
	t.Cleanup(Reset)
	base := []Option{
		WithBaseURL(f.URL), WithLogBaseURL(f.URL), WithClientID(providerID),
		WithClientSecret(providerSecret), WithAppName("students-api"),
	}
	if err := Configure(append(base, opts...)...); err != nil {
		t.Fatal(err)
	}
}

func jsonNumber(t *testing.T, v any) int {
	t.Helper()
	n, ok := v.(json.Number)
	if !ok {
		t.Fatalf("%v (%T) is not a number", v, v)
	}
	i, err := n.Int64()
	if err != nil {
		t.Fatal(err)
	}
	return int(i)
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

func decodeJSONBody(r *http.Request, v any) error {
	return json.NewDecoder(r.Body).Decode(v)
}
