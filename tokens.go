package endpointblank

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

const (
	tokenRefreshBuffer = 2 * time.Minute
	tokenMinTTL        = 30 * time.Second
	// failureCap bounds the failure records. Failures are keyed on the URL
	// the caller asked about, which a caller can invent without limit; with a
	// revoked credential every mint fails forever, so an unbounded map would
	// leak in a long-lived process. The oldest record goes to make room.
	failureCap = 64
)

// nowFunc is the clock for the token and authorization caches; tests
// replace it.
var nowFunc = time.Now

type tokenEntry struct {
	token     string
	expiredAt time.Time
}

// AccessTokens holds this process's access tokens for outbound calls, one per
// application environment, and why the most recent mint for a target failed.
//
// A token is cached under the canonical base URL intake resolved the request
// to, not under the URL the caller supplied: a caller asks for the URL it is
// about to call, intake answers with the base URL of the environment that URL
// belongs to, and later calls anywhere under that base URL reuse the entry.
// Lookup is exact-or-path-prefix, longest match wins; the SDK does not
// normalize (intake owns that rule, and a miss costs one extra request rather
// than a wrong answer). Tokens are refreshed when within 2 minutes of expiry.
//
// Safe for concurrent use. Get the process-wide instance with Tokens.
type AccessTokens struct {
	mu           sync.RWMutex
	mintMu       sync.Mutex
	entries      map[string]tokenEntry
	failures     map[string]TokenResult
	failureOrder []string
}

var accessTokens = &AccessTokens{entries: map[string]tokenEntry{}, failures: map[string]TokenResult{}}

// Tokens returns the process-wide access-token cache.
func Tokens() *AccessTokens { return accessTokens }

// Token returns a valid access token for baseURL, minting one if no usable
// entry covers it. It answers "" (and a nil error) when no token could be
// minted, including for a URL that is not http or https with a host; call
// TokenResult to learn why. The error is non-nil only for a
// *ConfigurationError or a mint that could not be attempted at all.
func (t *AccessTokens) Token(ctx context.Context, baseURL string) (string, error) {
	if _, ok := StripURL(baseURL); !ok {
		return "", nil
	}
	result, err := t.TokenResult(ctx, baseURL)
	if err != nil {
		return "", err
	}
	return result.Token(), nil
}

// TokenResult is like Token but answers the whole TokenResult for this call.
// Use it, not Token followed by LastFailure, when the reason matters: the
// failure record is shared per target and another goroutine can overwrite it
// in between.
//
// It returns ErrInvalidURL (wrapped) for a URL that is not an absolute http
// or https URL with a host, a *ConfigurationError when the client ID or
// secret is missing, and any other error that prevented the mint from being
// attempted; nothing is recorded for those.
func (t *AccessTokens) TokenResult(ctx context.Context, baseURL string) (TokenResult, error) {
	url, ok := StripURL(baseURL)
	if !ok {
		return TokenResult{}, fmt.Errorf("an access token needs a URL: %w", ErrInvalidURL)
	}
	if cached, ok := t.cachedResult(url); ok {
		return cached, nil
	}

	t.mintMu.Lock()
	defer t.mintMu.Unlock()
	if cached, ok := t.cachedResult(url); ok {
		return cached, nil
	}

	t.mu.RLock()
	matched := matchKey(url, t.entries)
	t.mu.RUnlock()

	result, err := MintAccessToken(ctx, url)
	if err != nil {
		return TokenResult{}, err
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if result.Outcome == TokenSuccess {
		// The key is what intake resolved to, and only that: keying on the
		// URL asked about would store a token per resource.
		key := result.Payload["base_url"].(string)
		if matched != "" && matched != key {
			delete(t.entries, matched)
		}
		t.entries[key] = tokenEntry{
			token:     result.Payload["token"].(string),
			expiredAt: parseExpiry(result.Payload["expired_at"]),
		}
		t.forgetFailuresLocked(url, key)
		return result, nil
	}

	// A failed refresh must not leave an expiring token behind claiming to
	// be usable. Only the entry that covers this URL goes.
	if matched != "" {
		delete(t.entries, matched)
	}
	t.recordFailureLocked(url, result)
	if result.Outcome == TokenCredentialRejected {
		logf(slog.LevelError, fmt.Sprintf("EndPointBlank rejected the credential while generating an access "+
			"token for %s (HTTP 401). Retrying will not help: the client_id/client_secret is invalid or "+
			"revoked and must be re-issued.", url))
	} else {
		logf(slog.LevelError, fmt.Sprintf("Failed to generate access token for %s: %s", url, failureReason(result)))
	}
	return result, nil
}

// Exists reports whether a token covering baseURL has 30 seconds or more
// left.
func (t *AccessTokens) Exists(baseURL string) bool {
	url, ok := StripURL(baseURL)
	if !ok {
		return false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	key := matchKey(url, t.entries)
	if key == "" {
		return false
	}
	return t.entries[key].expiredAt.After(nowFunc().Add(tokenMinTTL))
}

// LastFailure returns the most recent mint failure covering baseURL, and
// whether there is one. A record is dropped as soon as a mint covering the
// same URL works, and by Clear. Only the most recent 64 targets are kept.
func (t *AccessTokens) LastFailure(baseURL string) (TokenResult, bool) {
	url, ok := StripURL(baseURL)
	if !ok {
		return TokenResult{}, false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	key := matchKey(url, t.failures)
	if key == "" {
		return TokenResult{}, false
	}
	return t.failures[key], true
}

// Invalidate discards a held token, but only if it is still the one held.
// Every request in flight when a token is rejected reports the same stale
// value; only the first should cause a new mint.
func (t *AccessTokens) Invalidate(staleToken string) {
	if staleToken == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for key, entry := range t.entries {
		if entry.token == staleToken {
			delete(t.entries, key)
		}
	}
}

// Clear discards every held token and every recorded failure.
func (t *AccessTokens) Clear() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.entries = map[string]tokenEntry{}
	t.failures = map[string]TokenResult{}
	t.failureOrder = nil
}

func (t *AccessTokens) cachedResult(url string) (TokenResult, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	key := matchKey(url, t.entries)
	if key == "" {
		return TokenResult{}, false
	}
	entry := t.entries[key]
	if !entry.expiredAt.After(nowFunc().Add(tokenRefreshBuffer)) {
		return TokenResult{}, false
	}
	return TokenResult{Outcome: TokenSuccess, Payload: map[string]any{
		"token":      entry.token,
		"base_url":   key,
		"expired_at": entry.expiredAt.UTC().Format(time.RFC3339),
	}}, true
}

func (t *AccessTokens) recordFailureLocked(url string, result TokenResult) {
	if _, ok := t.failures[url]; !ok {
		t.failureOrder = append(t.failureOrder, url)
	}
	t.failures[url] = result
	for len(t.failureOrder) > failureCap {
		delete(t.failures, t.failureOrder[0])
		t.failureOrder = t.failureOrder[1:]
	}
}

// forgetFailuresLocked drops the records a successful mint has answered: the
// URL asked for and everything under the canonical key.
func (t *AccessTokens) forgetFailuresLocked(url, key string) {
	order := t.failureOrder[:0:0]
	for _, u := range t.failureOrder {
		if u == url || u == key || strings.HasPrefix(u, key+"/") {
			delete(t.failures, u)
			continue
		}
		order = append(order, u)
	}
	t.failureOrder = order
}

// matchKey returns the longest key covering url (equal to it, or a path
// prefix of it), or "".
func matchKey[V any](url string, entries map[string]V) string {
	if url == "" {
		return ""
	}
	best := ""
	for key := range entries {
		if (url == key || strings.HasPrefix(url, key+"/")) && len(key) > len(best) {
			best = key
		}
	}
	return best
}

func parseExpiry(v any) time.Time {
	if s, ok := v.(string); ok {
		if t, ok := parseTimestamp(s); ok {
			return t
		}
	}
	return nowFunc().Add(time.Hour)
}

// parseTimestamp reads an ISO 8601 timestamp as intake sends it. One without
// a zone is taken as UTC.
func parseTimestamp(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// failureReason says why a mint produced no usable token, for the log.
func failureReason(r TokenResult) string {
	if r.Outcome == TokenTransportError {
		return "no response"
	}
	detail := ""
	if r.Payload != nil {
		if d, ok := r.Payload["error"]; ok && d != nil && d != "" {
			detail = fmt.Sprint(d)
		}
	}
	if r.Status >= 200 && r.Status < 300 {
		if r.Payload == nil {
			return fmt.Sprintf("HTTP %d with no usable body", r.Status)
		}
		if detail != "" {
			return detail
		}
		if tok, ok := r.Payload["token"].(string); ok && tok != "" {
			return "response carried a token but no base_url"
		}
		return "no token in response"
	}
	if detail != "" {
		return fmt.Sprintf("HTTP %d: %s", r.Status, detail)
	}
	return fmt.Sprintf("HTTP %d", r.Status)
}

// MintAccessToken asks intake for a new access token for baseURL (POST
// <base_url>/api/access_token, Basic-authenticated with this service's own
// credential) and reports how it went. Most callers want AuthorizationHeader
// or Tokens().TokenResult, which cache; this always makes a request.
//
// The URL is sent with userinfo, query and fragment removed (see StripURL);
// the configured token TTL, if any, is sent as token_ttl seconds. The status
// is classified first and the body second, so a 401 answered by a proxy with
// an HTML page is still TokenCredentialRejected. Only a request that never
// completed is TokenTransportError.
func MintAccessToken(ctx context.Context, baseURL string) (TokenResult, error) {
	url, ok := StripURL(baseURL)
	if !ok {
		return TokenResult{}, fmt.Errorf("an access token needs a URL: %w", ErrInvalidURL)
	}
	c := CurrentConfiguration()
	auth, err := c.intakeHeader()
	if err != nil {
		return TokenResult{}, err
	}
	tokenURL, err := c.AccessTokenURL()
	if err != nil {
		return TokenResult{}, err
	}
	body := map[string]any{"base_url": url}
	if ttl := c.TokenTTL(); ttl > 0 {
		body["token_ttl"] = int64(ttl / time.Second)
	}
	resp, err := c.post(ctx, tokenURL, auth, body)
	if err != nil {
		if isTransport(err) {
			c.log(slog.LevelError, "Access token request to "+url+" did not complete")
			return TokenResult{Outcome: TokenTransportError}, nil
		}
		return TokenResult{}, err
	}
	c.log(slog.LevelDebug, fmt.Sprintf("Access token response: %d", resp.Status))

	outcome := tokenOutcome(resp.Status)
	var payload map[string]any
	if err := json.Unmarshal(resp.Body, &payload); err != nil {
		payload = nil
	}
	if outcome == TokenSuccess && !(present(payload["token"]) && present(payload["base_url"])) {
		// A 2xx without a usable mint is a server that broke its own
		// contract, not a refused request: intake answers 4xx rather than
		// minting when the URL resolves to no environment.
		outcome = TokenServerError
	}
	return TokenResult{Outcome: outcome, Status: resp.Status, Payload: payload}, nil
}

func present(v any) bool {
	s, ok := v.(string)
	return ok && s != ""
}

func tokenOutcome(status int) TokenOutcome {
	switch {
	case status >= 200 && status < 300:
		return TokenSuccess
	case status == 401:
		return TokenCredentialRejected
	case status >= 400 && status < 500:
		return TokenRequestRejected
	}
	return TokenServerError
}
