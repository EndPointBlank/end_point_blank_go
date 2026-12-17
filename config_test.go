package endpointblank

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func freshConfig(t *testing.T) {
	t.Helper()
	clearEnv(t)
	Reset()
	t.Cleanup(Reset)
}

func TestDefaults(t *testing.T) {
	freshConfig(t)
	c := CurrentConfiguration()
	base, err := c.BaseURL()
	if err != nil || base != "https://in.endpointblank.com" {
		t.Fatalf("BaseURL = %q, %v", base, err)
	}
	logBase, _ := c.LogBaseURL()
	if logBase != "https://log.endpointblank.com" {
		t.Fatalf("LogBaseURL = %q", logBase)
	}
	if c.CacheTTL() != 300*time.Second || c.WorkerCount() != 4 || c.LogMode() != LogDirect ||
		!c.TrustProxyHeaders() || c.DeriveBaseURLFromClientID() || c.TokenTTL() != 0 {
		t.Fatalf("unexpected defaults: %+v", c.s)
	}
	if c.ClientID() != "" || c.AppName() != "" || c.Environment() != "" {
		t.Fatal("unexpected credentials")
	}
}

func TestURLBuilders(t *testing.T) {
	freshConfig(t)
	must(t, Configure(WithBaseURL("https://in.example.com/"), WithLogBaseURL("https://log.example.com")))
	c := CurrentConfiguration()
	cases := []struct {
		fn   func() (string, error)
		want string
	}{
		{c.AuthorizeURL, "https://in.example.com/api/authorize"},
		{c.AccessTokenURL, "https://in.example.com/api/access_token"},
		{c.EndpointUpdateURL, "https://in.example.com/api/application_updates"},
		{c.LogURL, "https://log.example.com/api/application_logs"},
		{c.ApplicationErrorsURL, "https://log.example.com/api/application_errors"},
		{c.RequestsURL, "https://log.example.com/api/application_requests"},
		{c.ResponsesURL, "https://log.example.com/api/application_responses"},
	}
	for _, tc := range cases {
		got, err := tc.fn()
		if err != nil || got != tc.want {
			t.Errorf("got %q, %v; want %q", got, err, tc.want)
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestEnvironmentFallbackIsResolvedAtReadTime(t *testing.T) {
	freshConfig(t)
	c := CurrentConfiguration()
	t.Setenv(EnvClientID, "env-id")
	t.Setenv(EnvClientSecret, "env-secret")
	t.Setenv(EnvBaseURL, "https://env.example.com/")
	t.Setenv(EnvLogBaseURL, "https://envlog.example.com")
	t.Setenv(EnvAppName, "env-app")
	t.Setenv(EnvEnvironment, "staging")
	// The snapshot taken before the variables were set still sees them.
	if c.ClientID() != "env-id" || c.ClientSecret() != "env-secret" || c.AppName() != "env-app" || c.Environment() != "staging" {
		t.Fatalf("env fallback not read: %q %q %q", c.ClientID(), c.AppName(), c.Environment())
	}
	if base, _ := c.BaseURL(); base != "https://env.example.com" {
		t.Fatalf("BaseURL = %q", base)
	}
	if base, _ := c.LogBaseURL(); base != "https://envlog.example.com" {
		t.Fatalf("LogBaseURL = %q", base)
	}
}

func TestExplicitValueWinsOverEnvironment(t *testing.T) {
	freshConfig(t)
	t.Setenv(EnvClientID, "env-id")
	t.Setenv(EnvBaseURL, "https://env.example.com")
	must(t, Configure(WithClientID("explicit-id"), WithBaseURL("https://explicit.example.com")))
	c := CurrentConfiguration()
	if c.ClientID() != "explicit-id" {
		t.Fatal(c.ClientID())
	}
	if base, _ := c.BaseURL(); base != "https://explicit.example.com" {
		t.Fatal(base)
	}
}

func TestConfigureOnlyChangesWhatItIsGiven(t *testing.T) {
	freshConfig(t)
	must(t, Configure(WithAppName("a"), WithEnvironment("production")))
	must(t, Configure(WithClientID("id")))
	c := CurrentConfiguration()
	if c.AppName() != "a" || c.Environment() != "production" || c.ClientID() != "id" {
		t.Fatal("an earlier setting was lost")
	}
}

func TestCacheTTLRule(t *testing.T) {
	cases := []struct {
		name string
		ttl  time.Duration
		ok   bool
	}{
		{"zero disables", 0, true},
		{"positive seconds", 600 * time.Second, true},
		{"negative", -1 * time.Second, false},
		{"fractional", 3500 * time.Millisecond, false},
		{"sub-second", time.Millisecond, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			freshConfig(t)
			err := Configure(WithCacheTTL(tc.ttl))
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v", err)
			}
			if tc.ok && CurrentConfiguration().CacheTTL() != tc.ttl {
				t.Fatal("not applied")
			}
		})
	}
}

func TestANegativeCacheTTLSaysToUseZero(t *testing.T) {
	freshConfig(t)
	err := Configure(WithCacheTTL(-5 * time.Second))
	if err == nil || !strings.Contains(err.Error(), "Set it to 0") {
		t.Fatalf("err = %v", err)
	}
}

func TestARejectedConfigureChangesNothing(t *testing.T) {
	freshConfig(t)
	must(t, Configure(WithAppName("before"), WithCacheTTL(60*time.Second)))
	err := Configure(WithAppName("after"), WithClientID("x"), WithCacheTTL(-1*time.Second))
	if err == nil {
		t.Fatal("expected an error")
	}
	c := CurrentConfiguration()
	if c.AppName() != "before" || c.ClientID() != "" || c.CacheTTL() != 60*time.Second {
		t.Fatal("a rejected call applied some of its options")
	}
}

func TestOtherValidation(t *testing.T) {
	freshConfig(t)
	for name, opt := range map[string]Option{
		"worker count 0":     WithWorkerCount(0),
		"unknown log mode":   WithLogMode("sometimes"),
		"negative token ttl": WithTokenTTL(-time.Second),
		"fractional token":   WithTokenTTL(1500 * time.Millisecond),
		"base url with /api": WithBaseURL("https://in.example.com/api"),
		"log url with /api/": WithLogBaseURL("https://log.example.com/api/"),
	} {
		if err := Configure(opt); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	must(t, Configure(WithWorkerCount(8), WithLogMode(LogDelayed), WithTokenTTL(90*time.Second)))
	c := CurrentConfiguration()
	if c.WorkerCount() != 8 || c.LogMode() != LogDelayed || c.TokenTTL() != 90*time.Second {
		t.Fatal("not applied")
	}
}

func TestABaseURLFromTheEnvironmentEndingInAPIIsAnErrorWhenRead(t *testing.T) {
	freshConfig(t)
	t.Setenv(EnvBaseURL, "https://in.example.com/api")
	if _, err := CurrentConfiguration().AuthorizeURL(); err == nil || !strings.Contains(err.Error(), "/api") {
		t.Fatalf("err = %v", err)
	}
}

func TestClientIDSlug(t *testing.T) {
	cases := map[string]string{
		"acima-x7k2mq.ijXI+MVwmrC5xH/9ZuGiQlAbAyobTqMa": "acima-x7k2mq",
		"a-abcdef.x":                      "a-abcdef",
		"my-long-org-name-1234-abc123.zz": "",
		"my.client":                       "",
		"acima-x7k2mq.":                   "",
		"acima-x7k2mq":                    "",
		"Acima-x7k2mq.rest":               "",
		"-acima-x7k2mq.rest":              "",
		"acima--x7k2m.rest":               "",
		"":                                "",
		"acima-x7k2mq\n.rest":             "",
		"twentycharslabel1234-abcdef.r":   "twentycharslabel1234-abcdef",
		"twentyonecharslabel12-abcdef.r":  "",
	}
	for id, want := range cases {
		got, ok := ClientIDSlug(id)
		if got != want || ok != (want != "") {
			t.Errorf("ClientIDSlug(%q) = %q, %v; want %q", id, got, ok, want)
		}
	}
}

func TestDerivedBaseURL(t *testing.T) {
	freshConfig(t)
	must(t, Configure(WithClientID("acima-x7k2mq.secretpart")))
	if base, _ := CurrentConfiguration().BaseURL(); base != DefaultBaseURL {
		t.Fatalf("derived while off: %q", base)
	}
	must(t, Configure(WithDeriveBaseURLFromClientID(true)))
	if base, _ := CurrentConfiguration().BaseURL(); base != "https://acima-x7k2mq.in.endpointblank.com" {
		t.Fatalf("BaseURL = %q", base)
	}
	if logBase, _ := CurrentConfiguration().LogBaseURL(); logBase != DefaultLogBaseURL {
		t.Fatalf("log base url derived: %q", logBase)
	}
	t.Setenv(EnvBaseURL, "https://env.example.com")
	if base, _ := CurrentConfiguration().BaseURL(); base != "https://env.example.com" {
		t.Fatalf("environment did not win over derivation: %q", base)
	}
	t.Setenv(EnvBaseURL, "")
	must(t, Configure(WithClientID("my.client")))
	if base, _ := CurrentConfiguration().BaseURL(); base != DefaultBaseURL {
		t.Fatalf("legacy id derived: %q", base)
	}
}

func TestEnvName(t *testing.T) {
	freshConfig(t)
	for _, k := range []string{"APP_ENV", "ENVIRONMENT", "GO_ENV"} {
		t.Setenv(k, "")
	}
	if EnvName() != "production" {
		t.Fatal(EnvName())
	}
	t.Setenv("GO_ENV", "development")
	if EnvName() != "development" {
		t.Fatal(EnvName())
	}
	must(t, Configure(WithEnvironment("staging")))
	if EnvName() != "staging" {
		t.Fatal(EnvName())
	}
}

func TestSDKHeader(t *testing.T) {
	if SDKHeader() != "go/0.1.0" || Version != "0.1.0" {
		t.Fatal(SDKHeader())
	}
}

func TestConfigurationErrorWhenCredentialsAreMissing(t *testing.T) {
	freshConfig(t)
	_, err := CurrentConfiguration().intakeHeader()
	var ce *ConfigurationError
	if !errors.As(err, &ce) || !strings.Contains(ce.Message, "client_id and client_secret") {
		t.Fatalf("err = %v", err)
	}
	must(t, Configure(WithClientID("id")))
	_, err = CurrentConfiguration().intakeHeader()
	if !errors.As(err, &ce) || !strings.Contains(ce.Message, "missing client_secret") {
		t.Fatalf("err = %v", err)
	}
	must(t, Configure(WithClientSecret("s")))
	h, err := CurrentConfiguration().intakeHeader()
	if err != nil || h != "Basic aWQ6cw==" {
		t.Fatalf("%q %v", h, err)
	}
}

// A base URL with userinfo is refused, as management's is: the SDK logs the
// intake URL on a failed attempt, which would print the password (N12). The
// error does not repeat it.
func TestABaseURLWithUserinfoIsRefused(t *testing.T) {
	freshConfig(t)
	for _, opt := range []Option{
		WithBaseURL("https://user:hunter2@in.example.com"),
		WithLogBaseURL("https://user:hunter2@log.example.com/"),
		WithBaseURL("https://hunter2@in.example.com?x=1"),
	} {
		err := Configure(opt)
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Fatalf("err = %v", err)
		}
	}
	t.Setenv(EnvBaseURL, "https://user:hunter2@in.example.com")
	if _, err := CurrentConfiguration().BaseURL(); err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("env: err = %v", err)
	}
	t.Setenv(EnvBaseURL, "https://in.example.com/path@v1")
	if _, err := CurrentConfiguration().BaseURL(); err != nil {
		t.Fatalf("an @ in the path was refused: %v", err)
	}
}
