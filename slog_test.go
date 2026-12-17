package endpointblank

import (
	"context"
	"io"
	"log"
	"log/slog"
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
