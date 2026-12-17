package management

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testKey = "epb_mk_test_9f8e7d6c5b4a"
)

// reply is one scripted answer. drop closes the connection without an
// answer.
type reply struct {
	status  int
	body    string
	headers map[string]string
	drop    bool
}

func jsonReply(status int, v any) reply {
	b, _ := json.Marshal(v)
	return reply{status: status, body: string(b), headers: map[string]string{"Content-Type": "application/json"}}
}

func errorReply(status int, code string) reply {
	return jsonReply(status, map[string]any{"error": map[string]any{"code": code, "message": "refused: " + code}})
}

type recorded struct {
	Method string
	Path   string // escaped path
	Query  url.Values
	Header http.Header
	Body   []byte
}

// bodyJSON decodes the recorded body (nil when there was none).
func (r recorded) bodyJSON(t *testing.T) any {
	t.Helper()
	if len(r.Body) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(r.Body, &v); err != nil {
		t.Fatalf("body is not JSON: %q", r.Body)
	}
	return v
}

// fakeAPI is a management API stub: replies are queued per "METHOD path"
// (escaped path, no query); the last one queued is repeated.
type fakeAPI struct {
	t       *testing.T
	server  *httptest.Server
	mu      sync.Mutex
	replies map[string][]reply
	calls   []recorded
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{t: t, replies: map[string][]reply{}}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeAPI) on(method, path string, replies ...reply) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := method + " /api/v1" + path
	f.replies[key] = append(f.replies[key], replies...)
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.calls = append(f.calls, recorded{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.Query(),
		Header: r.Header.Clone(), Body: body})
	key := r.Method + " " + r.URL.EscapedPath()
	queue := f.replies[key]
	var rep reply
	switch {
	case len(queue) == 0:
		rep = jsonReply(599, map[string]any{"unexpected": key})
	case len(queue) == 1:
		rep = queue[0]
	default:
		rep = queue[0]
		f.replies[key] = queue[1:]
	}
	f.mu.Unlock()
	if rep.drop {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			conn.Close()
		}
		return
	}
	for k, v := range rep.headers {
		w.Header().Set(k, v)
	}
	w.WriteHeader(rep.status)
	_, _ = io.WriteString(w, rep.body)
}

func (f *fakeAPI) requests() []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recorded(nil), f.calls...)
}

func (f *fakeAPI) last() recorded {
	f.t.Helper()
	calls := f.requests()
	if len(calls) == 0 {
		f.t.Fatal("no request was sent")
	}
	return calls[len(calls)-1]
}

// sleepRecorder records the waits between retries without waiting.
type sleepRecorder struct {
	mu     sync.Mutex
	sleeps []time.Duration
}

func (s *sleepRecorder) sleep(_ context.Context, d time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sleeps = append(s.sleeps, d)
	return nil
}

func (s *sleepRecorder) got() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Duration(nil), s.sleeps...)
}

// logBuffer collects log output.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

type harness struct {
	api    *fakeAPI
	client *Client
	sleeps *sleepRecorder
	logs   *logBuffer
}

func newHarness(t *testing.T, opts ...Option) *harness {
	t.Helper()
	h := &harness{api: newFakeAPI(t), sleeps: &sleepRecorder{}, logs: &logBuffer{}}
	logger := slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	all := append([]Option{WithBaseURL(h.api.server.URL), WithSleep(h.sleeps.sleep), WithLogger(logger)}, opts...)
	c, err := New(testKey, all...)
	if err != nil {
		t.Fatal(err)
	}
	h.client = c
	return h
}

func ctx() context.Context { return context.Background() }

func ptr[T any](v T) *T { return &v }

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
