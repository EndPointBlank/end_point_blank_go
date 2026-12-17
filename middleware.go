package endpointblank

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"runtime/debug"
	"sync"
)

// Middleware reports every request and response passing through next to
// EndPointBlank, and every panic as an application error:
//
//   - it gives the request a per-request store in its context, with the id
//     from X-Request-Id or a generated UUID, so the request, response, log and
//     error records of one request correlate;
//   - it sends the request record before next runs (a body with a declared
//     Content-Length is copied, up to MaxReportedRequestBody bytes, and
//     handed on whole; a body of unknown length, such as a chunked upload or
//     a stream, is not read and is reported as null). Because that copy
//     happens before next runs, a client sending Expect: 100-continue is
//     told to continue before Authorized can refuse it, and a slow upload
//     delays next until up to MaxReportedRequestBody bytes have arrived;
//   - it adds the Deprecation and Sunset headers when the authorized version
//     is deprecated, leaving alone any the handler set itself;
//   - it sends the response record after next returns, with the status and
//     headers the caller received, the matched route and the caller's source
//     application environment;
//   - a panic is reported (with its stack), recorded as a 500 response unless
//     a status was already written, and re-panicked, so net/http or an outer
//     recovery middleware handles it as before. http.ErrAbortHandler is not
//     reported, and neither is a panic with an *UnauthorizedError, which is
//     recorded with its own status.
//
// In LogDirect mode (the default) the request and response records are sent
// synchronously on the request's goroutine, so the log plane's latency (up
// to 3 attempts of 15 seconds each per record) is added to every request;
// servers should configure LogDelayed and call Flush on shutdown.
//
// Credential and cookie headers are never sent (see SensitiveHeaderNames), and
// the masking rules run on every record. Wrap the outermost handler, e.g. a
// ServeMux, so the matched route is known.
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st := newState(r)
		st.reporting = true
		r = r.WithContext(context.WithValue(r.Context(), stateKey{}, st))

		writeRequestRecord(r, st)

		rec := newResponseRecorder(w, st)
		defer func() {
			p := recover()
			status := 0
			if p != nil {
				status = rec.statusOr(0)
				var ue *UnauthorizedError
				err, isErr := p.(error)
				switch {
				case p == http.ErrAbortHandler:
				case isErr && errors.As(err, &ue):
					if status == 0 {
						status = ue.StatusCode
					}
				default:
					reportPanic(r.Context(), p, debug.Stack())
					if status == 0 {
						status = http.StatusInternalServerError
					}
				}
			} else {
				rec.finish()
				status = rec.statusOr(http.StatusOK)
			}
			recordRoute(st, r)
			writeResponseRecord(r.Context(), st, status, rec.recordedHeaders())
			if p != nil {
				panic(p)
			}
		}()
		next.ServeHTTP(rec, r)
	})
}

// RecordRoute is middleware for routers that build their own copy of the
// request (chi, gorilla/mux): mounted inside the router, it reads the matched
// route pattern after the handler runs (via WithRoutePatternFunc) and keeps
// it for the response record. Authorized and Authenticated do this already.
func RecordRoute(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		if st := stateFrom(r.Context()); st != nil {
			recordRoute(st, r)
		}
	})
}

// responseRecorder captures the status and headers a handler sends, and adds
// the deprecation headers at the one point the headers exist and have not
// been sent.
type responseRecorder struct {
	http.ResponseWriter
	st      *requestState
	mu      sync.Mutex
	status  int
	wrote   bool
	headers http.Header
}

func newResponseRecorder(w http.ResponseWriter, st *requestState) *responseRecorder {
	return &responseRecorder{ResponseWriter: w, st: st}
}

func (w *responseRecorder) WriteHeader(code int) {
	w.mu.Lock()
	if w.wrote || (code >= 100 && code < 200 && code != http.StatusSwitchingProtocols) {
		w.mu.Unlock()
		w.ResponseWriter.WriteHeader(code)
		return
	}
	applyDeprecationHeaders(w.Header(), w.st.snapshot().deprecation)
	w.status, w.wrote, w.headers = code, true, w.Header().Clone()
	w.mu.Unlock()
	w.ResponseWriter.WriteHeader(code)
}

func (w *responseRecorder) Write(b []byte) (int, error) {
	w.ensureHeader()
	return w.ResponseWriter.Write(b)
}

func (w *responseRecorder) ensureHeader() {
	w.mu.Lock()
	wrote := w.wrote
	w.mu.Unlock()
	if !wrote {
		w.WriteHeader(http.StatusOK)
	}
}

// ReadFrom implements io.ReaderFrom, so io.Copy to the writer keeps the
// underlying writer's fast path (sendfile) after the headers are sent.
func (w *responseRecorder) ReadFrom(src io.Reader) (int64, error) {
	w.ensureHeader()
	return io.Copy(w.ResponseWriter, src)
}

// finish sends the implicit 200 of a handler that wrote nothing, so it too
// carries the deprecation headers.
func (w *responseRecorder) finish() { w.ensureHeader() }

// Flush implements http.Flusher.
func (w *responseRecorder) Flush() {
	w.ensureHeader()
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

// Hijack implements http.Hijacker, recording a 101.
func (w *responseRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil {
		w.mu.Lock()
		if !w.wrote {
			w.status, w.wrote, w.headers = http.StatusSwitchingProtocols, true, w.Header().Clone()
		}
		w.mu.Unlock()
	}
	return conn, rw, err
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *responseRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *responseRecorder) statusOr(def int) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.wrote {
		return w.status
	}
	return def
}

func (w *responseRecorder) recordedHeaders() http.Header {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.wrote {
		return w.headers
	}
	return w.Header().Clone()
}
