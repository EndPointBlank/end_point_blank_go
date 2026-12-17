package management

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/EndPointBlank/end_point_blank_go/internal/logctx"
	"github.com/EndPointBlank/end_point_blank_go/internal/uuid"
)

const (
	apiPrefix   = "/api/v1"
	backoffBase = 500 * time.Millisecond
	backoffCap  = 8 * time.Second
	maxBodySize = 16 << 20
)

const replayUnavailableHint = " The first request with this Idempotency-Key succeeded, so it was not " +
	"retried: read or list the resource to see its current state (rotate the " +
	"credential if its secret was lost); for a portal session, create a new one " +
	"with a new key."

// transport sends one management API request: headers, Idempotency-Key,
// retries and error mapping. It holds the key; nothing else does.
type transport struct {
	key          string
	baseURL      string
	maxRetries   int
	maxRetryWait time.Duration
	httpClient   *http.Client
	sleep        func(context.Context, time.Duration) error
	logger       *slog.Logger
	userAgent    string
}

func defaultSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// request is one call: method, path under /api/v1, query, JSON body.
type request struct {
	method         string
	path           string
	query          url.Values
	body           any
	idempotencyKey string
}

// response is a 2xx answer: the parsed JSON body (nil for an empty one).
type response struct {
	payload map[string]json.RawMessage
	status  int
}

func retriedAfterFailure(method string) bool {
	return method == http.MethodGet || method == http.MethodDelete || method == http.MethodPost
}

func (t *transport) do(ctx context.Context, req request) (*response, error) {
	target := t.baseURL + apiPrefix + req.path
	if len(req.query) > 0 {
		target += "?" + req.query.Encode()
	}
	var data []byte
	if req.body != nil {
		var err error
		if data, err = json.Marshal(req.body); err != nil {
			return nil, &Error{Code: CodeRequestError, Message: fmt.Sprintf("The request could not be sent (%T).", err),
				Method: req.method, Path: req.path}
		}
	}
	idemKey := ""
	if req.method == http.MethodPost {
		// Generated once, before the first attempt, so every retry presents
		// the same key and the API runs the call at most once.
		idemKey = req.idempotencyKey
		if idemKey == "" {
			idemKey = uuid.New()
		}
	}

	for attempt := 0; ; attempt++ {
		var body io.Reader
		if data != nil {
			body = bytes.NewReader(data)
		}
		httpReq, err := http.NewRequestWithContext(ctx, req.method, target, body)
		if err != nil {
			return nil, &Error{Code: CodeRequestError, Message: fmt.Sprintf("The request could not be sent (%T).", err),
				Method: req.method, Path: req.path}
		}
		httpReq.Header.Set("Authorization", "Bearer "+t.key)
		httpReq.Header.Set("Accept", "application/json")
		httpReq.Header.Set("User-Agent", t.userAgent)
		if data != nil {
			httpReq.Header.Set("Content-Type", "application/json")
		}
		if idemKey != "" {
			httpReq.Header.Set("Idempotency-Key", idemKey)
		}

		resp, err := t.httpClient.Do(httpReq)
		var raw []byte
		if err == nil {
			raw, err = io.ReadAll(io.LimitReader(resp.Body, maxBodySize))
			resp.Body.Close()
		}
		if err != nil {
			// Named by kind only: an error's text can quote the request.
			apiErr := &Error{Code: CodeConnectionError, class: ErrConnection,
				Message: fmt.Sprintf("The request did not complete (%s).", describe(err)),
				Method:  req.method, Path: req.path}
			if ctxErr := ctx.Err(); ctxErr != nil {
				apiErr.cause = ctxErr
				return nil, apiErr
			}
			delay, ok := t.backoff(attempt)
			if !ok || !retriedAfterFailure(req.method) {
				return nil, apiErr
			}
			t.logger.Log(logctx.Context(), slog.LevelWarn, fmt.Sprintf("EndPointBlank management API %s %s did not complete (%s); retry %d/%d in %s",
				req.method, req.path, describe(err), attempt+1, t.maxRetries, delay))
			if err := t.sleep(ctx, delay); err != nil {
				apiErr.cause = err
				return nil, apiErr
			}
			continue
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return parseSuccess(resp.StatusCode, raw, req)
		}
		apiErr := parseError(resp, raw, req)
		delay, ok := t.retryDelay(req.method, apiErr, attempt)
		if !ok {
			return nil, apiErr
		}
		t.logger.Log(logctx.Context(), slog.LevelWarn, fmt.Sprintf("EndPointBlank management API %s %s answered %d %s; retry %d/%d in %s",
			req.method, req.path, apiErr.Status, apiErr.Code, attempt+1, t.maxRetries, delay))
		if err := t.sleep(ctx, delay); err != nil {
			apiErr.cause = err
			return nil, apiErr
		}
	}
}

func (t *transport) backoff(attempt int) (time.Duration, bool) {
	if attempt >= t.maxRetries {
		return 0, false
	}
	d := time.Duration(float64(backoffBase) * math.Pow(2, float64(attempt)))
	if d > backoffCap {
		d = backoffCap
	}
	return d, true
}

func (t *transport) retryDelay(method string, e *Error, attempt int) (time.Duration, bool) {
	if attempt >= t.maxRetries {
		return 0, false
	}
	if e.Status == http.StatusTooManyRequests {
		// Refused before anything ran, so even a PATCH is safe to resend.
		var delay time.Duration
		if e.RetryAfter != nil {
			delay = *e.RetryAfter
		} else {
			delay, _ = t.backoff(attempt)
		}
		return delay, delay <= t.maxRetryWait
	}
	if !retriedAfterFailure(method) {
		return 0, false
	}
	if e.Code == CodeIdempotencyRequestInProgress || e.Status >= 500 {
		return t.backoff(attempt)
	}
	return 0, false
}

func describe(err error) string {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "context canceled"
	}
	var op *net.OpError
	if errors.As(err, &op) {
		return op.Op + " error"
	}
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return "connection closed"
	}
	inner := err
	var ue *url.Error
	if errors.As(err, &ue) {
		inner = ue.Err
	}
	return fmt.Sprintf("%T", inner)
}

func invalidResponse(message string, req request, status int) *Error {
	return &Error{Code: CodeInvalidResponse, class: ErrInvalidResponse, Message: message, Status: status,
		Method: req.method, Path: req.path}
}

func parseSuccess(status int, raw []byte, req request) (*response, error) {
	if status == http.StatusNoContent || len(bytes.TrimSpace(raw)) == 0 {
		return &response{status: status}, nil
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil {
		var anyJSON any
		if json.Unmarshal(raw, &anyJSON) == nil {
			// JSON, but not an object: there is no data in it.
			return &response{status: status}, nil
		}
		return nil, invalidResponse(fmt.Sprintf("The API answered %d with a body that is not JSON.", status), req, status)
	}
	return &response{payload: payload, status: status}, nil
}

func parseError(resp *http.Response, raw []byte, req request) *Error {
	status := resp.StatusCode
	e := &Error{Status: status, Method: req.method, Path: req.path, Location: resp.Header.Get("Location"),
		RetryAfter: retryAfter(resp.Header.Get("Retry-After"))}
	var body struct {
		Error *struct {
			Code    any             `json:"code"`
			Message any             `json:"message"`
			Details json.RawMessage `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &body) == nil && body.Error != nil {
		if code, ok := body.Error.Code.(string); ok {
			e.Code = ErrorCode(code)
			if msg, ok := body.Error.Message.(string); ok {
				e.Message = msg
			}
			if len(body.Error.Details) > 0 && string(body.Error.Details) != "null" {
				e.RawDetails = body.Error.Details
				var details map[string]any
				if json.Unmarshal(body.Error.Details, &details) == nil {
					e.Details = details
				}
			}
		}
	}
	if e.Code == "" {
		contentType := resp.Header.Get("Content-Type")
		if contentType == "" {
			contentType = "unknown content type"
		}
		e.Code = ErrorCode(fmt.Sprintf("http_%d", status))
		e.Message = fmt.Sprintf("The API answered %d without an error body (%s).", status, contentType)
	}
	if e.Message == "" {
		e.Message = fmt.Sprintf("The API answered %d %s.", status, e.Code)
	}
	if e.Code == CodeIdempotencyReplayUnavailable {
		e.Message += replayUnavailableHint
	}
	e.class = errorClass(e.Code, status)
	return e
}

// retryAfter reads Retry-After as delta-seconds or an HTTP date.
func retryAfter(value string) *time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if secs, err := strconv.ParseFloat(value, 64); err == nil {
		d := time.Duration(math.Max(0, secs) * float64(time.Second))
		return &d
	}
	if at, err := http.ParseTime(value); err == nil {
		d := time.Until(at)
		if d < 0 {
			d = 0
		}
		return &d
	}
	return nil
}
