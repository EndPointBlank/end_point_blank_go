package endpointblank

import (
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// LogMode selects how reports reach EndPointBlank.
type LogMode string

const (
	// LogDirect sends each report synchronously, on the calling goroutine.
	LogDirect LogMode = "direct"
	// LogDelayed queues reports onto background workers (WorkerCount of
	// them), which send them in batches of up to four. Call Flush before the
	// process exits to deliver what is queued.
	LogDelayed LogMode = "delayed"
)

// Defaults.
const (
	DefaultBaseURL     = "https://in.endpointblank.com"
	DefaultLogBaseURL  = "https://log.endpointblank.com"
	DefaultCacheTTL    = 300 * time.Second
	DefaultWorkerCount = 4

	derivedBaseURLSuffix = ".in.endpointblank.com"
	apiSuffix            = "/api"
)

// Environment variables read when the matching setting is not configured.
const (
	EnvClientID     = "ENDPOINTBLANK_CLIENT_ID"
	EnvClientSecret = "ENDPOINTBLANK_CLIENT_SECRET"
	EnvBaseURL      = "ENDPOINTBLANK_BASE_URL"
	EnvLogBaseURL   = "ENDPOINTBLANK_LOG_BASE_URL"
	EnvAppName      = "ENDPOINTBLANK_APP_NAME"
	EnvEnvironment  = "ENDPOINTBLANK_ENV"
)

// MaskHook runs after the masking rules, as the last chance to transform a
// record before it is sent. recordType is "request", "response" or "error".
type MaskHook func(payload map[string]any, recordType string) map[string]any

// VersionFinderFunc detects the API version of an inbound request, overriding
// the built-in header/query/path lookup. "" means no version.
type VersionFinderFunc func(r *http.Request) string

// RoutePatternFunc returns the matched route pattern of an inbound request
// (for routers other than net/http's ServeMux), or "" when none matched.
type RoutePatternFunc func(r *http.Request) string

type settings struct {
	clientID           string
	clientSecret       string
	baseURL            string
	logBaseURL         string
	environment        string
	appName            string
	workerCount        int
	logMode            LogMode
	versionFinder      VersionFinderFunc
	routePattern       RoutePatternFunc
	applicationVersion string
	tokenTTL           time.Duration
	cacheTTL           time.Duration
	deriveBaseURL      bool
	trustProxyHeaders  bool
	maskingRules       []MaskingRule
	maskHook           MaskHook
	httpClient         *http.Client
	logger             *slog.Logger
}

func defaultSettings() settings {
	return settings{
		workerCount:       DefaultWorkerCount,
		logMode:           LogDirect,
		cacheTTL:          DefaultCacheTTL,
		trustProxyHeaders: true,
	}
}

var (
	cfgMu sync.RWMutex
	cfg   = defaultSettings()
)

// Option is one setting passed to Configure.
type Option func(*settings) error

// Configure updates the settings it is given and leaves every other one as
// it is. Every option is checked before any is applied, so a call that
// returns an error changes nothing; call it once at startup and treat an
// error as fatal.
//
// The client ID, client secret, base URLs, app name and environment fall
// back to ENDPOINTBLANK_* environment variables when not configured (or
// configured as ""). Precedence is resolved when the setting is read, not
// when Configure runs: explicit option > environment variable > default.
func Configure(opts ...Option) error {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	next := cfg
	next.maskingRules = append([]MaskingRule(nil), cfg.maskingRules...)
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(&next); err != nil {
			return err
		}
	}
	cfg = next
	return nil
}

// Reset restores every setting to its default and empties the authorization
// cache and the access-token cache. Meant for tests.
func Reset() {
	cfgMu.Lock()
	cfg = defaultSettings()
	cfgMu.Unlock()
	AuthCache().Clear()
	Tokens().Clear()
}

// WithClientID sets this service's EndPointBlank client ID.
func WithClientID(v string) Option { return func(s *settings) error { s.clientID = v; return nil } }

// WithClientSecret sets this service's EndPointBlank client secret.
func WithClientSecret(v string) Option {
	return func(s *settings) error { s.clientSecret = v; return nil }
}

// WithBaseURL sets the control-plane (intake) URL used for authorize,
// authenticate, access tokens and endpoint registration. A trailing slash is
// dropped; a URL that already ends in /api is refused, because the SDK
// appends /api/... itself, and so is one with userinfo (user:password@).
func WithBaseURL(v string) Option {
	return func(s *settings) error {
		if v != "" {
			if _, err := normalizeBaseURL(v, "base_url"); err != nil {
				return err
			}
		}
		s.baseURL = v
		return nil
	}
}

// WithLogBaseURL sets the log-plane URL used for request, response, log and
// error reports. It is never derived from the client ID. A trailing slash is
// dropped; a URL ending in /api, or with userinfo, is refused.
func WithLogBaseURL(v string) Option {
	return func(s *settings) error {
		if v != "" {
			if _, err := normalizeBaseURL(v, "log_base_url"); err != nil {
				return err
			}
		}
		s.logBaseURL = v
		return nil
	}
}

// WithEnvironment sets the runtime environment name (e.g. "production").
func WithEnvironment(v string) Option {
	return func(s *settings) error { s.environment = v; return nil }
}

// WithAppName sets the application name reported to EndPointBlank.
func WithAppName(v string) Option { return func(s *settings) error { s.appName = v; return nil } }

// WithWorkerCount sets how many background workers send reports in
// LogDelayed mode (default 4). It must be at least 1, and takes effect for a
// report stream when that stream first starts its workers.
func WithWorkerCount(n int) Option {
	return func(s *settings) error {
		if n < 1 {
			return fmt.Errorf("endpointblank: worker_count must be 1 or more, got %d", n)
		}
		s.workerCount = n
		return nil
	}
}

// WithLogMode selects LogDirect (the default) or LogDelayed. LogDirect sends
// each record synchronously on the caller's goroutine, so in a server the log
// plane's latency is added to every request; use LogDelayed there, and call
// Flush on shutdown.
func WithLogMode(m LogMode) Option {
	return func(s *settings) error {
		if m != LogDirect && m != LogDelayed {
			return fmt.Errorf("endpointblank: log_mode must be %q or %q, got %q", LogDirect, LogDelayed, m)
		}
		s.logMode = m
		return nil
	}
}

// WithVersionFinder overrides the built-in API-version detection.
func WithVersionFinder(fn VersionFinderFunc) Option {
	return func(s *settings) error { s.versionFinder = fn; return nil }
}

// WithRoutePatternFunc tells the SDK how to read the matched route pattern
// from a request served by a router other than net/http's ServeMux (chi,
// gorilla/mux, ...). It is consulted after a pattern set with
// WithRoutePattern and before Request.Pattern.
func WithRoutePatternFunc(fn RoutePatternFunc) Option {
	return func(s *settings) error { s.routePattern = fn; return nil }
}

// WithApplicationVersion overrides the app_version sent in endpoint
// registrations.
func WithApplicationVersion(v string) Option {
	return func(s *settings) error { s.applicationVersion = v; return nil }
}

// WithTokenTTL sets the access-token TTL requested from the token endpoint,
// sent as whole seconds. 0 (the default) leaves it to intake: token_ttl is
// then not sent at all (Python sends any value it was given, 0 included; Go
// has no unset value distinct from 0). A negative value or one that is not a
// whole number of seconds is refused.
func WithTokenTTL(d time.Duration) Option {
	return func(s *settings) error {
		if d < 0 || d%time.Second != 0 {
			return fmt.Errorf("endpointblank: token_ttl must be 0 or a whole number of seconds, got %v", d)
		}
		s.tokenTTL = d
		return nil
	}
}

// WithCacheTTL sets how long a successful authorization is cached (default
// 300 seconds). 0 disables the cache. A negative value is refused (use 0 to
// disable), and so is one that is not a whole number of seconds: every
// EndPointBlank SDK reads cache_ttl as an integer number of seconds. Leave
// the option out to keep the default.
func WithCacheTTL(d time.Duration) Option {
	return func(s *settings) error {
		if err := validateCacheTTL(d); err != nil {
			return err
		}
		s.cacheTTL = d
		return nil
	}
}

func validateCacheTTL(d time.Duration) error {
	if d < 0 {
		return fmt.Errorf("endpointblank: cache_ttl must be 0 or more seconds, got %v. Set it to 0 to "+
			"disable the authorization cache; a negative value is not accepted as another way of saying that", d)
	}
	if d%time.Second != 0 {
		return fmt.Errorf("endpointblank: cache_ttl must be a whole number of seconds, got %v. Leave the "+
			"option out to use the default of %d seconds, or set it to 0 to disable the authorization cache",
			d, int(DefaultCacheTTL/time.Second))
	}
	return nil
}

// WithTrustProxyHeaders sets whether the reported scheme, host and port
// honor X-Forwarded-Proto, -Host and -Port (default true). Turn it off for a
// service reachable directly, with no proxy in front of it.
func WithTrustProxyHeaders(v bool) Option {
	return func(s *settings) error { s.trustProxyHeaders = v; return nil }
}

// WithMaskingRules replaces the masking rules (see MaskingRule).
func WithMaskingRules(rules ...MaskingRule) Option {
	return func(s *settings) error {
		s.maskingRules = append([]MaskingRule(nil), rules...)
		return nil
	}
}

// WithMaskHook sets the hook run after rule-based masking.
func WithMaskHook(fn MaskHook) Option { return func(s *settings) error { s.maskHook = fn; return nil } }

// WithDeriveBaseURLFromClientID turns on deriving the intake hostname from a
// slug-prefixed client ID when no base URL is configured (default false).
// See ClientIDSlug.
func WithDeriveBaseURLFromClientID(v bool) Option {
	return func(s *settings) error { s.deriveBaseURL = v; return nil }
}

// WithHTTPClient sets the *http.Client used for calls to intake. The default
// has a 3 second connect timeout and a 5 second wait for response headers.
// Give yours a Timeout too: some intake calls (the log plane, for one) are
// not bound by a caller's context and wait as long as the client does. A
// background access-token mint is cut off after 50 seconds whatever the
// client.
//
// The SDK header is set under the exact name "x-epb-sdk", not the canonical
// "X-Epb-Sdk", so the wire matches the other SDKs; a RoundTripper of yours
// reads it with req.Header["x-epb-sdk"], not req.Header.Get.
func WithHTTPClient(c *http.Client) Option {
	return func(s *settings) error { s.httpClient = c; return nil }
}

// WithLogger sets the logger the SDK writes its own diagnostics to (default
// slog.Default()). The SDK never logs a credential.
//
// One exception to the default: when slog.Default() is stdlib's own handler
// and the log package's output leads to a slog handler (slog.SetDefault
// pointed it at one, and restoring stdlib's handler did not point it back),
// or the diagnostic arises inside a *log.Logger, it is written straight to
// os.Stderr instead. Going through the log package there would deadlock, or
// hand the diagnostic to a SlogHandler as an application log.
func WithLogger(l *slog.Logger) Option { return func(s *settings) error { s.logger = l; return nil } }

// Configuration is a snapshot of the settings, read with CurrentConfiguration.
// Settings with an environment-variable fallback resolve it when read.
type Configuration struct{ s settings }

// CurrentConfiguration returns a snapshot of the current settings.
func CurrentConfiguration() Configuration {
	cfgMu.RLock()
	defer cfgMu.RUnlock()
	return Configuration{s: cfg}
}

func orEnv(v, env string) string {
	if v != "" {
		return v
	}
	return os.Getenv(env)
}

// ClientID is the configured client ID, else ENDPOINTBLANK_CLIENT_ID.
func (c Configuration) ClientID() string { return orEnv(c.s.clientID, EnvClientID) }

// ClientSecret is the configured client secret, else ENDPOINTBLANK_CLIENT_SECRET.
func (c Configuration) ClientSecret() string { return orEnv(c.s.clientSecret, EnvClientSecret) }

// AppName is the configured app name, else ENDPOINTBLANK_APP_NAME.
func (c Configuration) AppName() string { return orEnv(c.s.appName, EnvAppName) }

// Environment is the configured environment, else ENDPOINTBLANK_ENV.
func (c Configuration) Environment() string { return orEnv(c.s.environment, EnvEnvironment) }

// WorkerCount is the number of LogDelayed workers per report stream.
func (c Configuration) WorkerCount() int { return c.s.workerCount }

// LogMode is LogDirect or LogDelayed.
func (c Configuration) LogMode() LogMode { return c.s.logMode }

// CacheTTL is how long a successful authorization is cached; 0 disables it.
func (c Configuration) CacheTTL() time.Duration { return c.s.cacheTTL }

// TokenTTL is the requested access-token TTL, or 0.
func (c Configuration) TokenTTL() time.Duration { return c.s.tokenTTL }

// TrustProxyHeaders reports whether X-Forwarded-* headers are honored.
func (c Configuration) TrustProxyHeaders() bool { return c.s.trustProxyHeaders }

// DeriveBaseURLFromClientID reports whether the intake hostname is derived
// from a slug-prefixed client ID.
func (c Configuration) DeriveBaseURLFromClientID() bool { return c.s.deriveBaseURL }

// ApplicationVersion is the app_version sent in endpoint registrations.
func (c Configuration) ApplicationVersion() string { return c.s.applicationVersion }

// MaskingRules returns a copy of the masking rules.
func (c Configuration) MaskingRules() []MaskingRule {
	return append([]MaskingRule(nil), c.s.maskingRules...)
}

// BaseURL is the intake URL: WithBaseURL, else ENDPOINTBLANK_BASE_URL, else
// (with WithDeriveBaseURLFromClientID) https://<slug>.in.endpointblank.com
// for a slug-prefixed client ID, else https://in.endpointblank.com. A
// trailing slash is dropped; a value ending in /api is an error.
func (c Configuration) BaseURL() (string, error) {
	v := orEnv(c.s.baseURL, EnvBaseURL)
	if v == "" && c.s.deriveBaseURL {
		if slug, ok := ClientIDSlug(c.ClientID()); ok {
			v = "https://" + slug + derivedBaseURLSuffix
		}
	}
	if v == "" {
		v = DefaultBaseURL
	}
	return normalizeBaseURL(v, "base_url")
}

// LogBaseURL is the log-plane URL: WithLogBaseURL, else
// ENDPOINTBLANK_LOG_BASE_URL, else https://log.endpointblank.com. It is
// never derived from the client ID.
func (c Configuration) LogBaseURL() (string, error) {
	v := orEnv(c.s.logBaseURL, EnvLogBaseURL)
	if v == "" {
		v = DefaultLogBaseURL
	}
	return normalizeBaseURL(v, "log_base_url")
}

func (c Configuration) intakeURL(path string) (string, error) {
	base, err := c.BaseURL()
	if err != nil {
		return "", err
	}
	return base + path, nil
}

func (c Configuration) logURL(path string) (string, error) {
	base, err := c.LogBaseURL()
	if err != nil {
		return "", err
	}
	return base + path, nil
}

// AuthorizeURL is <base_url>/api/authorize.
func (c Configuration) AuthorizeURL() (string, error) { return c.intakeURL("/api/authorize") }

// AccessTokenURL is <base_url>/api/access_token.
func (c Configuration) AccessTokenURL() (string, error) { return c.intakeURL("/api/access_token") }

// EndpointUpdateURL is <base_url>/api/application_updates.
func (c Configuration) EndpointUpdateURL() (string, error) {
	return c.intakeURL("/api/application_updates")
}

// LogURL is <log_base_url>/api/application_logs.
func (c Configuration) LogURL() (string, error) { return c.logURL("/api/application_logs") }

// ApplicationErrorsURL is <log_base_url>/api/application_errors.
func (c Configuration) ApplicationErrorsURL() (string, error) {
	return c.logURL("/api/application_errors")
}

// RequestsURL is <log_base_url>/api/application_requests.
func (c Configuration) RequestsURL() (string, error) { return c.logURL("/api/application_requests") }

// ResponsesURL is <log_base_url>/api/application_responses.
func (c Configuration) ResponsesURL() (string, error) {
	return c.logURL("/api/application_responses")
}

// logger returns the logger a diagnostic at level goes to, or nil when no
// logger would write it. The level is checked first, so a dropped diagnostic
// (the per-request Debug lines, with the default logger) costs neither the
// stack walk below nor the message.
func (c Configuration) logger(level slog.Level) *slog.Logger {
	l := c.configuredLogger()
	if !l.Enabled(internalCtx, level) {
		return nil
	}
	if c.s.logger != nil || !isStdDefaultHandler(l.Handler()) {
		return l
	}
	// stdlib's handler writes through the log package.
	if insideLogPackage() {
		// This goroutine is already inside it: log output was pointed at
		// a slog handler (slog.SetDefault to a SlogHandler, then back to
		// stdlib's handler, which does not undo the redirect), and that
		// handler is what failed. The log package's lock is held, so
		// going through it again would deadlock.
		return stderrDiagnostics
	}
	if logOutputIsSlog() {
		// Not inside it, but its output still leads to a slog handler
		// (the same redirect). That adapter logs with a fresh context,
		// so the SDK's marker is lost on the way: a SlogHandler there
		// would send the diagnostic to the log plane as an application
		// log, and in LogDelayed mode each failed send would raise the
		// next diagnostic, for as long as the log plane fails.
		return stderrDiagnostics
	}
	return l
}

// logOutputIsSlog reports whether the log package's output is slog's adapter
// to a slog handler, which slog.SetDefault installs for any handler but
// stdlib's own. Never call it inside the log package: log.Writer takes the
// lock the log package holds while it writes.
func logOutputIsSlog() bool {
	return reflect.TypeOf(log.Writer()).String() == "*slog.handlerWriter"
}

func (c Configuration) configuredLogger() *slog.Logger {
	if c.s.logger != nil {
		return c.s.logger
	}
	return slog.Default()
}

// logs reports whether a diagnostic at level may be written, so a caller can
// skip building its message. It is only the level check: no stack walk.
func (c Configuration) logs(level slog.Level) bool {
	return c.configuredLogger().Enabled(internalCtx, level)
}

// stderrDiagnostics is where the SDK's diagnostics go when the default
// logger would re-enter the log package; tests replace it.
var stderrDiagnostics = slog.New(slog.NewTextHandler(os.Stderr, nil))

// The choice of logger above relies on unexported stdlib names, matched by
// string: the type *slog.defaultHandler (isStdDefaultHandler), the type
// *slog.handlerWriter (logOutputIsSlog), and the functions log.(*Logger).*
// and log/slog.(*handlerWriter).Write (insideLogPackage). If a Go release
// renames any of them, nothing fails to build: the deadlock or the
// diagnostics loop comes back silently. The regression tests in
// slog_test.go (TestRestoringTheStdDefaultAfterTheSDKHandlerDoesNotDeadlock,
// TestAFailingLogPlaneDoesNotFeedSDKDiagnosticsBackInDelayedMode and
// TestNoSDKDiagnosticReachesTheLogPlaneInDirectMode) run against the real
// stdlib and are the guard: run them on every Go upgrade.

// insideLogPackage reports whether the calling goroutine is inside a
// *log.Logger's output (which holds that logger's lock while it writes) or
// slog's adapter from the log package to a slog handler. It cannot ask the
// log package: log.Writer takes the same lock.
func insideLogPackage() bool {
	pcs := make([]uintptr, 64)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs)])
	for {
		f, more := frames.Next()
		if strings.HasPrefix(f.Function, "log.(*Logger).") || f.Function == "log/slog.(*handlerWriter).Write" {
			return true
		}
		if !more {
			return false
		}
	}
}

// normalizeBaseURL drops trailing slashes (an unambiguous typo) and refuses a
// URL already ending in /api, which no stripping can fix: the SDK appends
// /api/... to it, and intake 404s on /api/api/.... It also refuses userinfo
// (user:password@), which the SDK never sends and would otherwise print
// wherever it logs the URL; that error does not repeat the value.
func normalizeBaseURL(value, name string) (string, error) {
	if hasUserinfo(value) {
		return "", fmt.Errorf("endpointblank: %s must not carry userinfo (user:password@); the SDK "+
			"authenticates to EndPointBlank with the client ID and secret", name)
	}
	stripped := strings.TrimRight(value, "/")
	if strings.HasSuffix(stripped, apiSuffix) {
		return "", fmt.Errorf("endpointblank: %s is set to %q, which already ends in %q. %s must be the "+
			"bare origin the API is served from (e.g. 'https://in.endpointblank.com'), not the API path "+
			"itself -- this SDK builds request URLs by appending '%s/...' to %s, so leaving the suffix in "+
			"would send requests to '%s%s/...'. Remove the trailing %q from %s",
			name, value, apiSuffix, name, apiSuffix, name, stripped, apiSuffix, apiSuffix, name)
	}
	return stripped, nil
}

// hasUserinfo reports whether a URL's authority (between "://" and the
// first "/", "?" or "#") has an "@".
func hasUserinfo(u string) bool {
	_, rest, ok := strings.Cut(u, "://")
	if !ok {
		return false
	}
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	return strings.Contains(rest, "@")
}

// app_portal's Organizations.Slug.valid?/1: a domain label of up to 20
// [a-z0-9-] characters that starts and ends alphanumeric, then "-" and 6
// random characters. Copied, not loosened.
var slugPattern = regexp.MustCompile(`\A[a-z0-9](?:[a-z0-9-]{0,18}[a-z0-9])?-[a-z0-9]{6}\z`)

// ClientIDSlug returns the organization slug a client ID names, and whether
// it names one. The part before the first "." must have the exact shape of
// an organization slug and something must follow the dot; a client ID issued
// before slugs, including one with a "." in it such as "my.client", names
// none and keeps calling https://in.endpointblank.com.
func ClientIDSlug(clientID string) (string, bool) {
	slug, rest, found := strings.Cut(clientID, ".")
	if !found || rest == "" || !slugPattern.MatchString(slug) {
		return "", false
	}
	return slug, true
}

// EnvName is the environment name: the configured environment, else the
// APP_ENV, ENVIRONMENT or GO_ENV environment variable, else "production".
func EnvName() string {
	if env := CurrentConfiguration().Environment(); env != "" {
		return env
	}
	for _, key := range []string{"APP_ENV", "ENVIRONMENT", "GO_ENV"} {
		if v := os.Getenv(key); v != "" {
			return v
		}
	}
	return "production"
}
