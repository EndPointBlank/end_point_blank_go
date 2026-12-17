package endpointblank

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"
)

const (
	intakeAttempts   = 3
	intakeRetryDelay = 200 * time.Millisecond
	maxIntakeBody    = 1 << 20
)

// defaultHTTPClient mirrors the other SDKs' budget: a 3 second connect (and
// TLS handshake) timeout and 5 seconds to the first response byte, per
// attempt, three attempts.
var defaultHTTPClient = &http.Client{
	Timeout: 15 * time.Second,
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   3 * time.Second,
		ResponseHeaderTimeout: 5 * time.Second,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
	},
}

// retrySleep waits between attempts; tests replace it.
var retrySleep = func(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// intakeResponse is a completed answer from intake.
type intakeResponse struct {
	Status int
	Body   []byte
}

// json decodes the body, or returns nil when it is not JSON.
func (r *intakeResponse) json() any {
	var v any
	dec := json.NewDecoder(bytes.NewReader(r.Body))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil
	}
	return v
}

// transportError means the request never completed: a refused or dropped
// connection, DNS, TLS or proxy failure, a timeout, or a body cut off
// mid-stream, on every attempt. Only these are retried.
type transportError struct{ err error }

func (e *transportError) Error() string { return "intake could not be reached: " + e.err.Error() }
func (e *transportError) Unwrap() error { return e.err }

func isTransport(err error) bool {
	var te *transportError
	return errors.As(err, &te)
}

func (c Configuration) httpClient() *http.Client {
	if c.s.httpClient != nil {
		return c.s.httpClient
	}
	return defaultHTTPClient
}

// intakeHeader is the Basic header for calls to EndPointBlank's own intake
// only. Never use it for a call to a provider: that would send this service's
// own credential to a third party.
func (c Configuration) intakeHeader() (string, error) {
	id, secret := c.ClientID(), c.ClientSecret()
	var missing []string
	if id == "" {
		missing = append(missing, "client_id")
	}
	if secret == "" {
		missing = append(missing, "client_secret")
	}
	if len(missing) > 0 {
		what := missing[0]
		if len(missing) == 2 {
			what = "client_id and client_secret"
		}
		return "", &ConfigurationError{Message: "EndPointBlank is missing " + what + ": set it with " +
			"endpointblank.Configure or " + EnvClientID + " / " + EnvClientSecret + ". The SDK cannot " +
			"authenticate to its intake without both."}
	}
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(id+":"+secret)), nil
}

// post sends body as JSON to url with the given Authorization header and the
// x-epb-sdk header. It answers the response for any status. A request that
// never completed is retried up to three times and then reported as a
// *transportError; any other failure (a body that will not encode, a URL that
// will not parse) is returned at once, as itself.
func (c Configuration) post(ctx context.Context, url, auth string, body any) (*intakeResponse, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	var last error
	for attempt := 1; attempt <= intakeAttempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", auth)
		req.Header.Set("Content-Type", "application/json")
		// Set verbatim rather than canonicalized, so the wire carries
		// exactly "x-epb-sdk" as every other SDK sends it.
		req.Header["x-epb-sdk"] = []string{SDKHeader()}

		resp, err := c.httpClient().Do(req)
		if err == nil {
			data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxIntakeBody))
			resp.Body.Close()
			if readErr == nil {
				return &intakeResponse{Status: resp.StatusCode, Body: data}, nil
			}
			err = readErr
		}
		last = err
		c.log(slog.LevelError, fmt.Sprintf("HTTP POST to %s failed (attempt %d/%d): %s",
			url, attempt, intakeAttempts, describeTransport(err)))
		if ctx.Err() != nil {
			break
		}
		if attempt < intakeAttempts {
			retrySleep(ctx, intakeRetryDelay)
		}
	}
	return nil, &transportError{err: last}
}

// describeTransport names a transport failure without repeating anything a
// server or proxy said.
func describeTransport(err error) string {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "context canceled"
	}
	var op *net.OpError
	if errors.As(err, &op) {
		return op.Op + " failed"
	}
	return fmt.Sprintf("%T", errors.Unwrap(err))
}

type internalLogKey struct{}

// isInternal reports whether a context carries the marker the SDK puts on
// its own log records, so the slog Handler never reports the SDK's own
// diagnostics back to intake.
func isInternal(ctx context.Context) bool {
	return ctx != nil && ctx.Value(internalLogKey{}) != nil
}

var internalCtx = context.WithValue(context.Background(), internalLogKey{}, true)

func (c Configuration) log(level slog.Level, msg string, args ...any) {
	c.logger().Log(internalCtx, level, "[EndPointBlank] "+msg, args...)
}

func logf(level slog.Level, msg string, args ...any) {
	CurrentConfiguration().log(level, msg, args...)
}

// logUnsent logs an intake call on a request, boot or background path that
// failed before it was answered. A ConfigurationError's text is the SDK's own
// and says what to set; anything else is named by type only.
func logUnsent(what string, err error) {
	var ce *ConfigurationError
	if errors.As(err, &ce) {
		logf(slog.LevelError, what+" not sent to EndPointBlank: "+ce.Message)
		return
	}
	if isTransport(err) {
		logf(slog.LevelError, what+" to EndPointBlank did not complete")
		return
	}
	logf(slog.LevelError, fmt.Sprintf("%s to EndPointBlank failed unexpectedly (%T)", what, err))
}
