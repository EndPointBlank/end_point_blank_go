package endpointblank

import (
	"bytes"
	"context"
	"io"
	"log"
	"log/slog"
	"sync"
	"testing"
	"time"
)

// installStdDefault makes slog's default what it is when a process starts
// (stdlib's handler writing through the log package, here to io.Discard), and
// restores the test binary's default afterwards. It reports through the
// returned func whether the restore is safe: after a deadlock the log
// package's mutex is held forever, and restoring would hang too.
func installStdDefault(t *testing.T) (deadlocked func()) {
	t.Helper()
	prev := slog.Default()
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(io.Discard)
	slog.SetDefault(slog.New(stdDefaultHandler))
	stuck := false
	t.Cleanup(func() {
		if stuck {
			return
		}
		slog.SetDefault(prev)
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
	})
	return func() { stuck = true }
}

func returnsWithin(d time.Duration, fn func()) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

// The README's slog wiring, verbatim: forwarding to the handler slog.Default
// had before SetDefault. That handler writes through the log package, which
// SetDefault points back at the new default; without the SDK breaking the
// loop, the first record deadlocks the goroutine that logs it (B1).
func TestTheREADMESlogWiringDoesNotDeadlock(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	deadlocked := installStdDefault(t)

	slog.SetDefault(slog.New(NewSlogHandler(&SlogHandlerOptions{
		Level: slog.LevelWarn,
		Next:  slog.Default().Handler(),
	})))

	ok := returnsWithin(2*time.Second, func() {
		slog.Info("below the EndPointBlank level, forwarded only")
		slog.Warn("sent and forwarded", "order", 42)
		// An SDK diagnostic goes to slog.Default too.
		CurrentConfiguration().log(slog.LevelError, "an SDK diagnostic")
	})
	if !ok {
		deadlocked()
		t.Fatal("logging through the README's slog wiring did not return: deadlock")
	}
	rows := f.rows("logs")
	if len(rows) != 1 || rows[0]["message"] != "sent and forwarded" {
		t.Fatalf("log rows %v", rows)
	}
}

func TestStdDefaultHandlerAsNextStillForwards(t *testing.T) {
	freshConfig(t)
	deadlocked := installStdDefault(t)
	h := NewSlogHandler(&SlogHandlerOptions{Level: slog.LevelError + 100, Next: slog.Default().Handler()})
	if isStdDefaultHandler(h.next) {
		t.Fatal("the stdlib default handler was kept as Next")
	}
	if !h.Enabled(context.Background(), slog.LevelInfo) || h.Enabled(context.Background(), slog.LevelDebug) {
		t.Fatal("the replacement does not keep the default handler's Info level")
	}
	slog.SetDefault(slog.New(h))
	if !returnsWithin(2*time.Second, func() { slog.Info("hello") }) {
		deadlocked()
		t.Fatal("deadlock")
	}
}

// QA SHOULD-FIX-1: install the SDK handler as slog's default, then restore
// stdlib's. Restoring a *slog.defaultHandler does not re-point the log
// package, so log output still flows into the SDK handler. When that
// handler's send fails, the SDK's diagnostic must not go to slog.Default()
// (stdlib's handler, which writes through the log package whose mutex the
// outer log.Print already holds): that deadlocked every goroutine that logged.
func TestRestoringTheStdDefaultAfterTheSDKHandlerDoesNotDeadlock(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f, WithLogBaseURL("http://127.0.0.1:1")) // log plane down
	var diag syncBuffer
	prevDiag := stderrDiagnostics
	stderrDiagnostics = slog.New(slog.NewTextHandler(&diag, nil))
	t.Cleanup(func() { stderrDiagnostics = prevDiag })
	deadlocked := installStdDefault(t)

	old := slog.Default()
	slog.SetDefault(slog.New(NewSlogHandler(&SlogHandlerOptions{Next: slog.NewTextHandler(io.Discard, nil)})))
	slog.SetDefault(old) // e.g. a test helper restoring the default

	if !returnsWithin(3*time.Second, func() { log.Print("hello") }) {
		deadlocked()
		t.Fatal("log.Print did not return: the SDK's diagnostic re-entered the log package")
	}
	if !contains(diag.String(), "[EndPointBlank]") {
		t.Fatalf("the SDK's diagnostic was lost: %q", diag.String())
	}
}

// With nothing redirected, the SDK's diagnostics still go to slog.Default()
// (and so follow log.SetOutput).
func TestDiagnosticsFollowTheStdDefaultWhenTheLogPackageIsNotRedirected(t *testing.T) {
	freshConfig(t)
	deadlocked := installStdDefault(t)
	var out syncBuffer
	log.SetOutput(&out)
	if !returnsWithin(2*time.Second, func() { CurrentConfiguration().log(slog.LevelError, "an SDK diagnostic") }) {
		deadlocked()
		t.Fatal("deadlock")
	}
	if !contains(out.String(), "[EndPointBlank] an SDK diagnostic") {
		t.Fatalf("log output %q", out.String())
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// Final review SHOULD-FIX-1: with no WithLogger and stdlib's default handler
// (the common setup), a diagnostic below the default's level (the
// per-request Debug lines on the authorize path) must cost nothing: no stack
// walk, no message built.
func TestADisabledDiagnosticAllocatesNothing(t *testing.T) {
	freshConfig(t)
	installStdDefault(t)
	c := CurrentConfiguration()
	if n := testing.AllocsPerRun(100, func() {
		c.log(slog.LevelDebug, "Authorization cache hit")
	}); n != 0 {
		t.Fatalf("a disabled Debug diagnostic allocated %v times per call", n)
	}
}

func BenchmarkDisabledDiagnosticWithTheStdDefault(b *testing.B) {
	prev := slog.Default()
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(io.Discard)
	slog.SetDefault(slog.New(stdDefaultHandler))
	defer func() {
		slog.SetDefault(prev)
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
	}()
	c := CurrentConfiguration()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		c.log(slog.LevelDebug, "Authorization cache hit")
	}
}

// restoreStdDefaultOverTheSDKHandler is the final review's SHOULD-FIX-2
// setup: the SDK handler is installed with slog.SetDefault and stdlib's
// default restored after it, which leaves the log package writing into the
// SDK handler. The log plane answers 500. The SDK's diagnostics go to the
// returned buffer when they cannot go to slog.Default().
func restoreStdDefaultOverTheSDKHandler(t *testing.T, mode LogMode) (*fakeIntake, *syncBuffer, func()) {
	t.Helper()
	f := newFakeIntake(t)
	f.setRespond(func(call recordedCall) (int, any) {
		if call.Path == "/api/application_logs" {
			return 500, map[string]any{"error": "down"}
		}
		return 201, map[string]any{}
	})
	configureFor(t, f, WithLogMode(mode))
	diag := &syncBuffer{}
	prevDiag := stderrDiagnostics
	stderrDiagnostics = slog.New(slog.NewTextHandler(diag, nil))
	t.Cleanup(func() { stderrDiagnostics = prevDiag })
	deadlocked := installStdDefault(t)

	old := slog.Default()
	slog.SetDefault(slog.New(NewSlogHandler(&SlogHandlerOptions{Next: slog.NewTextHandler(io.Discard, nil)})))
	slog.SetDefault(old)
	return f, diag, deadlocked
}

// diagnosticRows are the log-plane rows carrying an SDK diagnostic.
func diagnosticRows(f *fakeIntake) []map[string]any {
	var out []map[string]any
	for _, row := range f.rows("logs") {
		if msg, _ := row["message"].(string); contains(msg, "[EndPointBlank]") {
			out = append(out, row)
		}
	}
	return out
}

// In LogDelayed mode a worker's failure diagnostic went to stdlib's handler,
// through the log package into the SDK handler (the internal marker lost on
// the way), and was queued as an application log; its failed send raised
// the next diagnostic. One log.Print became thousands of POSTs a second for
// as long as the log plane failed.
func TestAFailingLogPlaneDoesNotFeedSDKDiagnosticsBackInDelayedMode(t *testing.T) {
	f, diag, deadlocked := restoreStdDefaultOverTheSDKHandler(t, LogDelayed)

	if !returnsWithin(3*time.Second, func() { log.Print("hello") }) {
		deadlocked()
		t.Fatal("log.Print did not return")
	}
	time.Sleep(500 * time.Millisecond)
	posts := len(f.callsTo("/api/application_logs"))
	time.Sleep(500 * time.Millisecond)
	later := len(f.callsTo("/api/application_logs"))
	if posts == 0 || later != posts || posts > 3 {
		t.Fatalf("log-plane POSTs: %d after 0.5 s, %d after 1 s; want the one application log's attempts only", posts, later)
	}
	if rows := diagnosticRows(f); len(rows) != 0 {
		t.Fatalf("%d SDK diagnostics were sent to the log plane, e.g. %v", len(rows), rows[0])
	}
	if !contains(diag.String(), "[EndPointBlank]") {
		t.Fatalf("the SDK's diagnostic was lost: %q", diag.String())
	}
}

// In LogDirect mode the same route sent each diagnostic raised outside the
// log package to the log plane once, as an application log.
func TestNoSDKDiagnosticReachesTheLogPlaneInDirectMode(t *testing.T) {
	f, diag, deadlocked := restoreStdDefaultOverTheSDKHandler(t, LogDirect)

	ok := returnsWithin(3*time.Second, func() {
		Log(context.Background(), LevelInfo, "app message", nil)
		log.Print("hello")
	})
	if !ok {
		deadlocked()
		t.Fatal("logging did not return")
	}
	if rows := diagnosticRows(f); len(rows) != 0 {
		t.Fatalf("%d SDK diagnostics were sent to the log plane, e.g. %v", len(rows), rows[0])
	}
	if !contains(diag.String(), "[EndPointBlank]") {
		t.Fatalf("the SDK's diagnostic was lost: %q", diag.String())
	}
}
