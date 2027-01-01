package endpointblank

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"

	"github.com/EndPointBlank/end_point_blank_go/internal/uuid"
)

const (
	delayedQueueSize = 500
	delayedBatchSize = 4
	// MaxReportedRequestBody is how much of an inbound request body is
	// copied into its request record. Only a body with a declared
	// Content-Length is copied; the handler still reads the whole body.
	MaxReportedRequestBody = 1 << 20
	sentAtLayout           = "2006-01-02T15:04:05.000000+00:00"
)

func sentAt() string { return nowFunc().UTC().Format(sentAtLayout) }

// stream is one of the four log-plane endpoints a record goes to.
type stream struct {
	name    string
	url     func(Configuration) (string, error)
	mu      sync.Mutex
	delayed *delayedWriter
}

var (
	requestStream  = &stream{name: "RequestWriter", url: Configuration.RequestsURL}
	responseStream = &stream{name: "ResponseWriter", url: Configuration.ResponsesURL}
	logStream      = &stream{name: "LogWriter", url: Configuration.LogURL}
	errorStream    = &stream{name: "ExceptionWriter", url: Configuration.ApplicationErrorsURL}
	allStreams     = []*stream{requestStream, responseStream, logStream, errorStream}
)

// write sends one record now (LogDirect) or queues it (LogDelayed). It never
// fails into the caller: every failure is logged.
func (s *stream) write(ctx context.Context, payload map[string]any) {
	c := CurrentConfiguration()
	if c.LogMode() == LogDelayed {
		s.mu.Lock()
		if s.delayed == nil {
			s.delayed = startDelayedWriter(s, c.WorkerCount())
		}
		d := s.delayed
		s.mu.Unlock()
		d.enqueue(payload)
		return
	}
	s.send(context.WithoutCancel(ctx), []map[string]any{payload})
}

func (s *stream) send(ctx context.Context, payloads []map[string]any) {
	c := CurrentConfiguration()
	resp, err := sendToIntake(ctx, c, func() (string, error) { return s.url(c) }, map[string]any{"payload": payloads})
	if err != nil {
		logUnsent(s.name+" write", err)
		return
	}
	if resp.Status > 299 {
		c.log(slog.LevelWarn, fmt.Sprintf("Write failed: %d - %s", resp.Status, string(resp.Body)))
	}
}

// delayedWriter queues records (up to 500; more are dropped with a warning)
// and sends them from background workers in batches of up to four.
//
// Each accepted record gets a sequence number and stays in outstanding until
// its batch has been sent or has failed. Flush waits only for the records
// accepted before it was called, so steady traffic cannot hold it forever,
// and it waits on a channel rather than a WaitGroup, whose Add may not race
// a Wait.
type delayedWriter struct {
	stream *stream
	queue  chan queuedRecord

	mu          sync.Mutex
	last        uint64              // the sequence number given most recently
	outstanding map[uint64]struct{} // accepted and not yet sent or failed
	changed     chan struct{}       // closed, and replaced, when one finishes
}

type queuedRecord struct {
	seq     uint64
	payload map[string]any
}

func startDelayedWriter(s *stream, workers int) *delayedWriter {
	d := &delayedWriter{
		stream:      s,
		queue:       make(chan queuedRecord, delayedQueueSize),
		outstanding: map[uint64]struct{}{},
		changed:     make(chan struct{}),
	}
	if workers < 1 {
		workers = 1
	}
	for i := 0; i < workers; i++ {
		go d.work()
	}
	return d
}

func (d *delayedWriter) enqueue(p map[string]any) {
	d.mu.Lock()
	d.last++
	rec := queuedRecord{seq: d.last, payload: p}
	d.outstanding[rec.seq] = struct{}{}
	d.mu.Unlock()
	select {
	case d.queue <- rec:
	default:
		d.finished(rec.seq)
		logf(slog.LevelWarn, "DelayedWriter queue full, dropping payload")
	}
}

// finished marks records sent (or dropped, or failed) and wakes Flush.
func (d *delayedWriter) finished(seqs ...uint64) {
	d.mu.Lock()
	for _, seq := range seqs {
		delete(d.outstanding, seq)
	}
	close(d.changed)
	d.changed = make(chan struct{})
	d.mu.Unlock()
}

func (d *delayedWriter) work() {
	for first := range d.queue {
		batch := []queuedRecord{first}
	drain:
		for len(batch) < delayedBatchSize {
			select {
			case r := <-d.queue:
				batch = append(batch, r)
			default:
				break drain
			}
		}
		func() {
			seqs := make([]uint64, len(batch))
			payloads := make([]map[string]any, len(batch))
			for i, r := range batch {
				seqs[i], payloads[i] = r.seq, r.payload
			}
			defer func() {
				if p := recover(); p != nil {
					logf(slog.LevelError, fmt.Sprintf("DelayedWriter flush to EndPointBlank failed unexpectedly (%T)", p))
				}
				d.finished(seqs...)
			}()
			d.stream.send(context.Background(), payloads)
		}()
	}
}

// accepted is the sequence number of the most recent record accepted.
func (d *delayedWriter) accepted() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.last
}

// wait blocks until every record numbered upTo or lower has been sent (or
// has failed), or until ctx is done.
func (d *delayedWriter) wait(ctx context.Context, upTo uint64) error {
	for {
		d.mu.Lock()
		pending := false
		for seq := range d.outstanding {
			if seq <= upTo {
				pending = true
				break
			}
		}
		changed := d.changed
		d.mu.Unlock()
		if !pending {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Flush waits until every report queued in LogDelayed mode before the call
// has been sent (or has failed and been logged), or until ctx is done. Call
// it before the process exits. Reports queued while it waits are not waited
// for. In LogDirect mode it returns at once.
func Flush(ctx context.Context) error {
	type mark struct {
		d    *delayedWriter
		upTo uint64
	}
	var marks []mark
	for _, s := range allStreams {
		if d := s.delayedIfStarted(); d != nil {
			marks = append(marks, mark{d, d.accepted()})
		}
	}
	for _, m := range marks {
		if err := m.d.wait(ctx, m.upTo); err != nil {
			return err
		}
	}
	return nil
}

func (s *stream) delayedIfStarted() *delayedWriter {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.delayed
}

// mask applies the configured masking rules and hook. A hook that panics
// drops the record (it is logged), the same as any other writer failure.
func mask(c Configuration, payload map[string]any, recordType string) (out map[string]any, ok bool) {
	defer func() {
		if p := recover(); p != nil {
			c.log(slog.LevelError, fmt.Sprintf("Masking %s record failed (%T); record not sent", recordType, p))
			out, ok = nil, false
		}
	}()
	return ApplyMasking(payload, recordType, c.MaskingRules(), c.s.maskHook), true
}

// readBody copies the first min(Content-Length, MaxReportedRequestBody)
// bytes of r's body for the request record and puts the body back, whole,
// for the handler. A body of unknown length (chunked, streamed, HTTP/2
// without Content-Length) is not read and is reported as null, as Python
// reads exactly CONTENT_LENGTH bytes: reading it would hold the handler back
// until the client sent a full buffer or closed the stream.
func readBody(r *http.Request) any {
	if r.Body == nil || r.Body == http.NoBody || r.ContentLength <= 0 {
		return nil
	}
	head, err := io.ReadAll(io.LimitReader(r.Body, min(r.ContentLength, MaxReportedRequestBody)))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), r.Body), r.Body}
	if err != nil {
		logf(slog.LevelError, fmt.Sprintf("[request_writer] reading the request body failed (%T)", err))
	}
	if len(head) == 0 {
		return nil
	}
	return strings.ToValidUTF8(string(head), "\uFFFD")
}

// oversizedBodyMarker is reported in place of a request body too large to mask.
var oversizedBodyMarker = fmt.Sprintf("[redacted: over %d bytes, too large to mask]", MaxReportedRequestBody)

// maskableBody returns what the request record may carry of body, as readBody
// copied it. A JSON body longer than MaxReportedRequestBody was cut, so it no
// longer parses: a path rule would find nothing to mask in it and a regex
// could miss an escaped or split value (sc-1795). When a rule targets the
// request body, such a body is replaced whole by oversizedBodyMarker, as
// intake does with a body it cannot mask, rather than read into memory whole.
func maskableBody(body any, length int64, rules []MaskingRule) any {
	s, ok := body.(string)
	if !ok || length <= MaxReportedRequestBody || !startsLikeJSON(s) {
		return body
	}
	for _, rule := range rules {
		if rule.Target == MaskRequestBody && !rule.Disabled {
			return oversizedBodyMarker
		}
	}
	return body
}

// startsLikeJSON reports whether s begins as a JSON object, array or string.
func startsLikeJSON(s string) bool {
	s = strings.TrimLeft(s, " \t\r\n")
	return s != "" && strings.IndexByte(`{["`, s[0]) >= 0
}

func writeRequestRecord(r *http.Request, st *requestState) {
	defer recoverWriter("RequestWriter write")
	c := CurrentConfiguration()
	headers := recordHeaders(r.Header)
	if r.Host != "" {
		headers["Host"] = r.Host
	}
	payload := map[string]any{
		"app_name":         nullable(c.AppName()),
		"env":              nullable(c.Environment()),
		"uuid":             st.snapshot().uuid,
		"headers":          headers,
		"path":             r.URL.Path,
		"http_method":      r.Method,
		"endpoint_version": nullable(FindVersion(r)),
		"request":          maskableBody(readBody(r), r.ContentLength, c.MaskingRules()),
		"sent_at":          sentAt(),
	}
	for k, v := range ReportedBaseURL(r, c.TrustProxyHeaders()) {
		payload[k] = v
	}
	if masked, ok := mask(c, payload, "request"); ok {
		requestStream.write(r.Context(), masked)
	}
}

func writeResponseRecord(ctx context.Context, st *requestState, status int, headers http.Header) {
	defer recoverWriter("ResponseWriter write")
	c := CurrentConfiguration()
	snap := st.snapshot()
	var route any
	if snap.routePattern != "" {
		route = NormalizeRoutePattern(snap.routePattern)
	}
	var statusValue any
	if status != 0 {
		statusValue = status
	}
	payload := map[string]any{
		"app_name":                          nullable(c.AppName()),
		"env":                               nullable(c.Environment()),
		"uuid":                              snap.uuid,
		"status":                            statusValue,
		"headers":                           recordHeaders(headers),
		"body":                              nil,
		"sent_at":                           sentAt(),
		"route":                             route,
		"method":                            nullable(snap.method),
		"data":                              map[string]any{},
		"source_application_environment_id": nullable(snap.sourceEnvID),
	}
	if masked, ok := mask(c, payload, "response"); ok {
		responseStream.write(ctx, masked)
	}
}

// ReportError sends err to EndPointBlank as an application error, with the
// current goroutine's stack. In a request handled by Middleware, Authorized
// or Authenticated, pass the request's context: the record then carries the
// request id, route and caller. Outside a request, pass any context; the
// record gets a new id. A nil error and an *UnauthorizedError (expected
// traffic, not an error) are ignored. It never fails into the caller.
func ReportError(ctx context.Context, err error) {
	if err == nil {
		return
	}
	var ue *UnauthorizedError
	if errors.As(err, &ue) {
		return
	}
	writeErrorRecord(ctx, err.Error(), stackLines(fmt.Sprintf("%T: %s", err, err.Error()), debug.Stack()))
}

func reportPanic(ctx context.Context, value any, stack []byte) {
	msg := fmt.Sprint(value)
	if err, ok := value.(error); ok {
		msg = err.Error()
	}
	writeErrorRecord(ctx, msg, stackLines("panic: "+msg, stack))
}

func stackLines(head string, stack []byte) []string {
	lines := []string{head}
	for _, line := range strings.Split(string(stack), "\n") {
		if line = strings.TrimRight(line, " \t\r"); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func writeErrorRecord(ctx context.Context, message string, stacktrace []string) {
	defer recoverWriter("ExceptionWriter write")
	c := CurrentConfiguration()
	payload := map[string]any{
		"app_name":                          nullable(c.AppName()),
		"message":                           message,
		"stacktrace":                        stacktrace,
		"sent_at":                           sentAt(),
		"source_application_environment_id": nil,
		"uuid":                              uuid.New(),
		"stamped_path":                      nil,
		"stamped_http_method":               nil,
	}
	stamp(ctx, payload)
	if masked, ok := mask(c, payload, "error"); ok {
		errorStream.write(ctx, masked)
	}
}

// stamp fills the request id, caller and endpoint of the request in flight.
// Outside a request the record keeps its own new id: intake requires one.
func stamp(ctx context.Context, payload map[string]any) {
	st := stateFrom(ctx)
	if st == nil {
		return
	}
	snap := st.snapshot()
	payload["uuid"] = snap.uuid
	payload["source_application_environment_id"] = nullable(snap.sourceEnvID)
	payload["stamped_path"] = nullable(snap.path)
	payload["stamped_http_method"] = nullable(snap.method)
}

// Log levels accepted by Log.
const (
	LevelInfo  = "info"
	LevelWarn  = "warn"
	LevelError = "error"
	LevelFatal = "fatal"
)

// Log sends a structured log entry to EndPointBlank. level is one of
// LevelInfo, LevelWarn, LevelError or LevelFatal; data may be nil. Pass the
// request's context inside a handler so the entry is correlated with the
// request and names its caller. Log messages are never masked. It never
// fails into the caller. See also NewSlogHandler.
func Log(ctx context.Context, level, message string, data map[string]any) {
	defer recoverWriter("LogWriter write")
	if data == nil {
		data = map[string]any{}
	}
	c := CurrentConfiguration()
	payload := map[string]any{
		"message":                           message,
		"log_level":                         level,
		"sent_at":                           sentAt(),
		"app_name":                          nullable(c.AppName()),
		"uuid":                              uuid.New(),
		"data":                              data,
		"source_application_environment_id": nil,
		"stamped_path":                      nil,
		"stamped_http_method":               nil,
	}
	stamp(ctx, payload)
	logStream.write(ctx, payload)
}

// LogInfo sends an info log entry (see Log).
func LogInfo(ctx context.Context, message string, data map[string]any) {
	Log(ctx, LevelInfo, message, data)
}

// LogWarn sends a warn log entry (see Log).
func LogWarn(ctx context.Context, message string, data map[string]any) {
	Log(ctx, LevelWarn, message, data)
}

// LogError sends an error log entry (see Log).
func LogError(ctx context.Context, message string, data map[string]any) {
	Log(ctx, LevelError, message, data)
}

// LogFatal sends a fatal log entry (see Log). It does not exit.
func LogFatal(ctx context.Context, message string, data map[string]any) {
	Log(ctx, LevelFatal, message, data)
}

func recoverWriter(what string) {
	if p := recover(); p != nil {
		logf(slog.LevelError, fmt.Sprintf("%s to EndPointBlank failed unexpectedly (%T)", what, p))
	}
}
