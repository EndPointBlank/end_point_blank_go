package endpointblank

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func tokenAnswer(token, baseURL string) map[string]any {
	return map[string]any{"token": token, "base_url": baseURL, "expired_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
}

func TestAuthorizationHeaderMintsABearerToken(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	header, err := AuthorizationHeader(context.Background(), "https://api.example.com/orders")
	if err != nil || header != "Bearer tok-1" {
		t.Fatalf("%q %v", header, err)
	}
	calls := f.callsTo("/api/access_token")
	if len(calls) != 1 {
		t.Fatalf("%d mints", len(calls))
	}
	call := calls[0]
	if call.Method != http.MethodPost || call.Body["base_url"] != "https://api.example.com/orders" {
		t.Fatalf("unexpected mint %+v", call)
	}
	if _, ok := call.Body["token_ttl"]; ok {
		t.Fatal("token_ttl sent without being configured")
	}
	if call.Header.Get("Authorization") != "Basic cHJvdmlkZXItaWQ6cHJvdmlkZXItc2VjcmV0" {
		t.Fatalf("intake auth = %q", call.Header.Get("Authorization"))
	}
	if call.Header.Get("x-epb-sdk") != "go/0.1.0" || call.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("headers = %v", call.Header)
	}
}

func TestTokensAreCachedUnderTheCanonicalBaseURL(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	ctx := context.Background()
	for _, url := range []string{"https://api.example.com/orders/1", "https://api.example.com/orders/2", "https://api.example.com"} {
		if h, err := AuthorizationHeader(ctx, url); err != nil || h != "Bearer tok-1" {
			t.Fatalf("%s: %q %v", url, h, err)
		}
	}
	if n := len(f.callsTo("/api/access_token")); n != 1 {
		t.Fatalf("%d mints for one environment", n)
	}
	// A different host is not covered by the entry.
	_, _ = AuthorizationHeader(ctx, "https://other.example.com/x")
	if n := len(f.callsTo("/api/access_token")); n != 2 {
		t.Fatalf("%d mints", n)
	}
	// Prefix matching is by path segment, not by string.
	if Tokens().Exists("https://api.example.community/x") {
		t.Fatal("matched a different host by string prefix")
	}
	if !Tokens().Exists("https://api.example.com/orders") {
		t.Fatal("entry not found")
	}
}

func TestUserinfoQueryAndFragmentNeverReachIntake(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	f.setRespond(func(recordedCall) (int, any) { return 422, map[string]any{"error": "no environment"} })
	_, err := AuthorizationHeader(context.Background(), "https://user:pw@API.example.com:443/orders?api_key=SECRET#frag")
	var tu *TokenUnavailableError
	if !errors.As(err, &tu) {
		t.Fatalf("err = %v", err)
	}
	sent := f.callsTo("/api/access_token")[0].Body["base_url"]
	if sent != "https://api.example.com/orders" {
		t.Fatalf("sent %q", sent)
	}
	for _, text := range []string{err.Error(), tu.BaseURL, fmt.Sprintf("%+v", tu)} {
		if strings.Contains(text, "SECRET") || strings.Contains(text, "pw") || strings.Contains(text, "frag") {
			t.Fatalf("leaked: %s", text)
		}
	}
	if tu.BaseURL != "https://api.example.com/orders" {
		t.Fatal(tu.BaseURL)
	}
}

func TestTokenUnavailableOutcomes(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    any
		outcome TokenOutcome
		reason  string
	}{
		{"credential rejected", 401, map[string]any{"error": "invalid credentials"}, TokenCredentialRejected, "re-issue the credential"},
		{"credential rejected by an html proxy", 401, "<html>nope</html>", TokenCredentialRejected, "(HTTP 401)"},
		{"request rejected", 422, map[string]any{"error": "unknown base url"}, TokenRequestRejected, "check the URL"},
		{"bad request", 400, map[string]any{"error": "bad ttl"}, TokenRequestRejected, "(HTTP 400)"},
		{"server error", 500, map[string]any{"error": "boom"}, TokenServerError, "may be transient"},
		{"2xx without base_url", 201, map[string]any{"token": "live-token"}, TokenServerError, "(HTTP 201)"},
		{"2xx without token", 200, map[string]any{"base_url": "https://api.example.com"}, TokenServerError, "(HTTP 200)"},
		{"2xx that is not json", 200, "<html>", TokenServerError, "(HTTP 200)"},
		{"2xx json array", 200, []any{"x"}, TokenServerError, "(HTTP 200)"},
		{"2xx token not a string", 201, map[string]any{"token": 5, "base_url": "https://api.example.com"}, TokenServerError, "(HTTP 201)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeIntake(t)
			configureFor(t, f)
			f.setRespond(func(recordedCall) (int, any) { return tc.status, tc.body })
			_, err := AuthorizationHeader(context.Background(), "https://api.example.com/orders")
			var tu *TokenUnavailableError
			if !errors.As(err, &tu) {
				t.Fatalf("err = %v", err)
			}
			if tu.Outcome() != tc.outcome || tu.Status != tc.status || tu.Unexpected {
				t.Fatalf("outcome %v status %d unexpected %v", tu.Outcome(), tu.Status, tu.Unexpected)
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.reason) || !strings.Contains(msg, CredentialsNeverSent) {
				t.Fatalf("message %q", msg)
			}
			for _, leak := range []string{"invalid credentials", "boom", "live-token", "<html", "unknown base url"} {
				if strings.Contains(msg, leak) {
					t.Fatalf("message repeats intake's body: %q", msg)
				}
			}
			if tu.Failure.Payload != nil {
				t.Fatal("the failure carries the payload")
			}
			failure, ok := Tokens().LastFailure("https://api.example.com/orders/7")
			if !ok || failure.Outcome != tc.outcome {
				t.Fatalf("LastFailure = %+v %v", failure, ok)
			}
		})
	}
}

func TestAnUnreachableIntakeIsATransportError(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	f.Close()
	_, err := AuthorizationHeader(context.Background(), "https://api.example.com/orders")
	var tu *TokenUnavailableError
	if !errors.As(err, &tu) || tu.Outcome() != TokenTransportError || tu.Status != 0 || tu.Unexpected {
		t.Fatalf("err = %#v", err)
	}
	if !strings.Contains(err.Error(), "could not be reached") {
		t.Fatal(err)
	}
}

func TestAMintThatCannotBeAttemptedIsUnexpected(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	t.Setenv(EnvBaseURL, "")
	must(t, Configure(WithBaseURL("http://bad host")))
	_, err := AuthorizationHeader(context.Background(), "https://api.example.com/orders")
	var tu *TokenUnavailableError
	if !errors.As(err, &tu) || !tu.Unexpected || tu.Outcome() != TokenTransportError || tu.Cause == nil {
		t.Fatalf("err = %#v", err)
	}
	if !strings.Contains(err.Error(), "failed unexpectedly") || strings.Contains(err.Error(), "bad host") {
		t.Fatal(err)
	}
	if errors.Unwrap(err) != tu.Cause {
		t.Fatal("Unwrap does not return the cause")
	}
}

func TestInvalidURLsAreRefusedWithoutARequest(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	for _, url := range []string{"", "ftp://h/x", "api.example.com", "https://h:99999/"} {
		_, err := AuthorizationHeader(context.Background(), url)
		if !errors.Is(err, ErrInvalidURL) {
			t.Errorf("%q: err = %v", url, err)
		}
		if tok, err := Tokens().Token(context.Background(), url); tok != "" || err != nil {
			t.Errorf("Token(%q) = %q, %v", url, tok, err)
		}
		if _, err := Tokens().TokenResult(context.Background(), url); !errors.Is(err, ErrInvalidURL) {
			t.Errorf("TokenResult(%q) err = %v", url, err)
		}
	}
	if len(f.allCalls()) != 0 {
		t.Fatal("a request was made")
	}
}

func TestMissingCredentialsAreAConfigurationErrorNotTokenUnavailable(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	Reset()
	must(t, Configure(WithBaseURL(f.URL)))
	_, err := AuthorizationHeader(context.Background(), "https://api.example.com/orders")
	var ce *ConfigurationError
	var tu *TokenUnavailableError
	if !errors.As(err, &ce) || errors.As(err, &tu) {
		t.Fatalf("err = %#v", err)
	}
	if len(f.allCalls()) != 0 {
		t.Fatal("a request was made")
	}
}

func TestTokenTTLIsSentInSeconds(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f, WithTokenTTL(10*time.Minute))
	_, _ = AuthorizationHeader(context.Background(), "https://api.example.com/")
	if got := jsonNumber(t, f.callsTo("/api/access_token")[0].Body["token_ttl"]); got != 600 {
		t.Fatal(got)
	}
}

func TestAFailedRefreshDropsTheExpiringTokenAndASuccessClearsTheFailure(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	ctx := context.Background()
	soon := time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
	f.setRespond(func(recordedCall) (int, any) {
		return 201, map[string]any{"token": "old", "base_url": "https://api.example.com", "expired_at": soon}
	})
	if tok, _ := Tokens().Token(ctx, "https://api.example.com/a"); tok != "old" {
		t.Fatal(tok)
	}
	// Within the 2 minute refresh buffer, so the next call mints again.
	f.setRespond(func(recordedCall) (int, any) { return 503, map[string]any{} })
	if tok, _ := Tokens().Token(ctx, "https://api.example.com/a"); tok != "" {
		t.Fatalf("got %q from a failed refresh", tok)
	}
	if Tokens().Exists("https://api.example.com/a") {
		t.Fatal("expiring token kept after a failed refresh")
	}
	if _, ok := Tokens().LastFailure("https://api.example.com/a"); !ok {
		t.Fatal("failure not recorded")
	}
	f.setRespond(func(recordedCall) (int, any) { return 201, tokenAnswer("new", "https://api.example.com") })
	if tok, _ := Tokens().Token(ctx, "https://api.example.com/a"); tok != "new" {
		t.Fatal(tok)
	}
	if _, ok := Tokens().LastFailure("https://api.example.com/a"); ok {
		t.Fatal("failure kept after a success")
	}
}

func TestAResolvedKeyReplacesTheEntryItRefreshed(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	ctx := context.Background()
	soon := time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
	f.setRespond(func(recordedCall) (int, any) {
		return 201, map[string]any{"token": "a", "base_url": "https://api.example.com/orders", "expired_at": soon}
	})
	_, _ = Tokens().Token(ctx, "https://api.example.com/orders/1")
	f.setRespond(func(recordedCall) (int, any) { return 201, tokenAnswer("b", "https://api.example.com") })
	if tok, _ := Tokens().Token(ctx, "https://api.example.com/orders/1"); tok != "b" {
		t.Fatal(tok)
	}
	Tokens().mu.RLock()
	defer Tokens().mu.RUnlock()
	if _, ok := Tokens().entries["https://api.example.com/orders"]; ok || len(Tokens().entries) != 1 {
		t.Fatalf("entries = %v", Tokens().entries)
	}
}

func TestFailureRecordsAreBounded(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	f.setRespond(func(recordedCall) (int, any) { return 401, map[string]any{} })
	for i := 0; i < 100; i++ {
		_, _ = Tokens().Token(context.Background(), fmt.Sprintf("https://api.example.com/orders/%d", i))
	}
	Tokens().mu.RLock()
	n := len(Tokens().failures)
	Tokens().mu.RUnlock()
	if n != failureCap {
		t.Fatalf("%d failure records", n)
	}
	if _, ok := Tokens().LastFailure("https://api.example.com/orders/0"); ok {
		t.Fatal("the oldest record was kept")
	}
	if _, ok := Tokens().LastFailure("https://api.example.com/orders/99"); !ok {
		t.Fatal("the newest record was dropped")
	}
}

func TestInvalidateOnlyDropsTheTokenStillHeld(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	_, _ = Tokens().Token(context.Background(), "https://api.example.com/x")
	Tokens().Invalidate("someone-elses")
	if !Tokens().Exists("https://api.example.com/x") {
		t.Fatal("dropped for a token not held")
	}
	Tokens().Invalidate("tok-1")
	if Tokens().Exists("https://api.example.com/x") {
		t.Fatal("not dropped")
	}
}

func TestConcurrentCallersShareOneMint(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if h, err := AuthorizationHeader(context.Background(), fmt.Sprintf("https://api.example.com/o/%d", i)); err != nil || h != "Bearer tok-1" {
				t.Errorf("%q %v", h, err)
			}
		}(i)
	}
	wg.Wait()
	if n := len(f.callsTo("/api/access_token")); n != 1 {
		t.Fatalf("%d mints", n)
	}
}

func TestTransportAndSetBearer(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	var seen []string
	var status = http.StatusOK
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		w.WriteHeader(status)
	}))
	defer provider.Close()
	f.setRespond(func(recordedCall) (int, any) { return 201, tokenAnswer("tok-p", provider.URL) })

	client := &http.Client{Transport: NewTransport(nil)}
	resp, err := client.Get(provider.URL + "/orders?x=1")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(seen) != 1 || seen[0] != "Bearer tok-p" {
		t.Fatalf("provider saw %v", seen)
	}

	// A 401 from the provider discards the token, so the next call mints.
	status = http.StatusUnauthorized
	resp, _ = client.Get(provider.URL + "/orders")
	resp.Body.Close()
	if Tokens().Exists(provider.URL) {
		t.Fatal("refused token kept")
	}

	req, _ := http.NewRequest(http.MethodGet, provider.URL+"/orders", nil)
	if err := SetBearer(req); err != nil || req.Header.Get("Authorization") != "Bearer tok-p" {
		t.Fatalf("%v %q", err, req.Header.Get("Authorization"))
	}

	// No token: nothing is sent to the provider, and no Basic header either.
	Tokens().Clear()
	f.setRespond(func(recordedCall) (int, any) { return 401, map[string]any{} })
	before := len(seen)
	_, err = client.Post(provider.URL+"/orders", "text/plain", io.NopCloser(strings.NewReader("x")))
	var tu *TokenUnavailableError
	if !errors.As(err, &tu) || len(seen) != before {
		t.Fatalf("err = %v, provider calls %d -> %d", err, before, len(seen))
	}
}

func TestDeprecatedBasicFallbackDoesNotExist(t *testing.T) {
	// The header for a provider is only ever Bearer: make sure the client
	// credential cannot appear in it on any failure path.
	f := newFakeIntake(t)
	configureFor(t, f)
	f.setRespond(func(recordedCall) (int, any) { return 500, map[string]any{} })
	h, err := AuthorizationHeader(context.Background(), "https://api.example.com")
	if h != "" || err == nil || strings.Contains(err.Error(), providerSecret) {
		t.Fatalf("%q %v", h, err)
	}
}

// slowMints makes intake hold every access-token request for a base URL
// containing slow until release is called, and reports each one arriving.
func slowMints(t *testing.T, f *fakeIntake, slow string, status int) (arrived <-chan string, release func()) {
	t.Helper()
	gate := make(chan struct{})
	ch := make(chan string, 64)
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }
	t.Cleanup(func() {
		release()
		// Let a mint still running in the background land before the
		// next test resets the cache.
		deadline := time.Now().Add(5 * time.Second)
		for Tokens().inFlight() > 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
	})
	f.setRespond(func(call recordedCall) (int, any) {
		if call.Path != "/api/access_token" {
			return 201, map[string]any{}
		}
		base, _ := call.Body["base_url"].(string)
		if strings.Contains(base, slow) {
			ch <- base
			<-gate
			if status != 201 {
				return status, map[string]any{"error": "unavailable"}
			}
		}
		return 201, tokenAnswer("tok-"+base, base)
	})
	return ch, release
}

// A mint for one target must not hold up a caller minting for another, and a
// caller's ctx bounds its wait (S2).
func TestAMintForAnotherTargetDoesNotBlockACaller(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	arrived, _ := slowMints(t, f, "slow.example.com", 201)
	go func() { _, _ = Tokens().TokenResult(context.Background(), "https://slow.example.com/a") }()
	<-arrived

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	result, err := Tokens().TokenResult(ctx, "https://fast.example.com/b")
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("waited %v behind another target's mint", elapsed)
	}
	if err != nil || result.Outcome != TokenSuccess || result.Token() != "tok-https://fast.example.com/b" {
		t.Fatalf("result %+v, err %v", result, err)
	}
}

func TestACallersDeadlineBoundsItsWaitForAMintInFlight(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	arrived, release := slowMints(t, f, "slow.example.com", 201)
	first := make(chan TokenResult, 1)
	go func() {
		r, _ := Tokens().TokenResult(context.Background(), "https://slow.example.com/a")
		first <- r
	}()
	<-arrived

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	result, err := Tokens().TokenResult(ctx, "https://slow.example.com/a")
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("waited %v past its deadline", elapsed)
	}
	if err != nil || result.Outcome != TokenTransportError {
		t.Fatalf("result %+v, err %v", result, err)
	}
	if _, ok := Tokens().LastFailure("https://slow.example.com/a"); ok {
		t.Fatal("an abandoned wait was recorded as a failed mint")
	}
	// The mint itself carries on for the caller that started it.
	release()
	if r := <-first; r.Outcome != TokenSuccess {
		t.Fatalf("the first caller got %+v", r)
	}
	if !Tokens().Exists("https://slow.example.com/a") {
		t.Fatal("the mint did not land in the cache")
	}
}

// Callers that arrive while a mint for their URL is failing share its
// result instead of each running a mint of their own.
func TestConcurrentCallersShareOneFailedMint(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	arrived, release := slowMints(t, f, "down.example.com", 503)
	results := make(chan TokenResult, 10)
	call := func() {
		r, _ := Tokens().TokenResult(context.Background(), "https://down.example.com/x")
		results <- r
	}
	go call()
	<-arrived
	var wg sync.WaitGroup
	for i := 0; i < 9; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); call() }()
	}
	time.Sleep(100 * time.Millisecond) // let them reach the wait
	release()
	wg.Wait()
	for i := 0; i < 10; i++ {
		if r := <-results; r.Outcome != TokenServerError || r.Status != 503 {
			t.Fatalf("result %+v", r)
		}
	}
	if n := len(f.callsTo("/api/access_token")); n != 1 {
		t.Fatalf("%d mints for one failing target", n)
	}
}

// A mint detached from its callers must still end: with a client that has no
// Timeout (as WithHTTPClient allows) and an intake that never answers the
// first mint, the origin used to stay wedged on that flight for good, and
// every later caller failed even after intake recovered (R1).
func TestAStalledMintWithATimeoutlessClientDoesNotWedgeTheOrigin(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f, WithHTTPClient(&http.Client{}))
	prev := mintBudget
	mintBudget = 300 * time.Millisecond
	t.Cleanup(func() { mintBudget = prev })

	gate := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(gate) }) })
	var stalled sync.Once
	f.setRespond(func(call recordedCall) (int, any) {
		if call.Path != "/api/access_token" {
			return 201, map[string]any{}
		}
		first := false
		stalled.Do(func() { first = true })
		if first {
			<-gate // intake accepted the request and never answers it
		}
		base, _ := call.Body["base_url"].(string)
		return 201, tokenAnswer("tok-2", base)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if r, _ := Tokens().TokenResult(ctx, "https://wedge.example.com/a"); r.Outcome != TokenTransportError {
		t.Fatalf("first caller got %+v", r)
	}
	// Intake is healthy again; once the stalled mint gives up, the origin
	// is free.
	deadline := time.Now().Add(2 * time.Second)
	for Tokens().inFlight() > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	r, err := Tokens().TokenResult(ctx2, "https://wedge.example.com/a")
	if err != nil || r.Outcome != TokenSuccess {
		t.Fatalf("a caller after the stalled mint got %+v, %v (mints %d, in flight %d)",
			r, err, len(f.callsTo("/api/access_token")), Tokens().inFlight())
	}
}

// A caller whose ctx is already done gets TokenTransportError without
// starting a mint (R2).
func TestACallerWhoseContextIsDoneStartsNoMint(t *testing.T) {
	f := newFakeIntake(t)
	configureFor(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, err := Tokens().TokenResult(ctx, "https://done.example.com/a")
	if err != nil || r.Outcome != TokenTransportError {
		t.Fatalf("result %+v, err %v", r, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for Tokens().inFlight() > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := len(f.callsTo("/api/access_token")); n != 0 {
		t.Fatalf("%d mints started for a caller that had already gone", n)
	}
}
