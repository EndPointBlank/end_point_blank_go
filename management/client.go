// Package management is a client for the EndPointBlank organization
// management API: API packages, clients (invited and managed), package
// assignments, direct grants, applications, environments and runtime
// credentials of the organization a management API key belongs to.
//
//	mgmt, err := management.New(os.Getenv("EPB_MANAGEMENT_KEY"))
//	if err != nil { ... }
//	org, err := mgmt.GetOrganization(ctx)
//
// Every call takes a context (give it a deadline: the default HTTP client
// has none for reading a response body), returns an *Error (match it with errors.Is
// against ErrNotFound, ErrConflict, ...) when the API refuses it, and never
// puts the key in an error, a log line or a formatted value.
package management

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	endpointblank "github.com/EndPointBlank/end_point_blank_go"
)

const (
	// DefaultBaseURL is the portal the management API is served from.
	DefaultBaseURL = "https://app.endpointblank.com"
	// KeyPrefix starts every management API key.
	KeyPrefix = "epb_mk_"
	// MaxPageSize is the largest page a list call may ask for.
	MaxPageSize = 100
	// DefaultMaxRetries is how many times one call is retried by default.
	DefaultMaxRetries = 2
	// DefaultMaxRetryWait is the longest Retry-After waited out by default.
	DefaultMaxRetryWait = 60 * time.Second
)

// The portal mints keys as "epb_mk_" + URL-safe base64 without padding.
var keyFormat = regexp.MustCompile(`\Aepb_mk_[A-Za-z0-9_-]+\z`)

const keyRefused = "management.New needs a management API key: 'epb_mk_' followed by " +
	"letters, digits, '-' and '_' only (create one in the EndPointBlank " +
	"portal; check for a line break or space pasted into it). Runtime " +
	"client_id/client_secret credentials can't be used for the management API."

// UserAgent is the User-Agent every management request carries.
func UserAgent() string {
	return "end-point-blank-go/" + endpointblank.Version + " (management; go)"
}

type settings struct {
	baseURL      string
	maxRetries   int
	maxRetryWait time.Duration
	httpClient   *http.Client
	sleep        func(context.Context, time.Duration) error
	logger       *slog.Logger
}

// Option configures New.
type Option func(*settings) error

// WithBaseURL sets the portal's URL (default https://app.endpointblank.com).
// Requests go to <base URL>/api/v1/.... It must be http or https with a host,
// and carry no userinfo, query or fragment; a trailing slash is dropped.
func WithBaseURL(baseURL string) Option {
	return func(s *settings) error {
		checked, err := checkBaseURL(baseURL)
		if err != nil {
			return err
		}
		s.baseURL = checked
		return nil
	}
}

// WithMaxRetries sets how many times one call is retried (default 2; 0 turns
// retries off). A 429 is retried after its Retry-After; a 5xx or a request
// that never got an answer is retried with backoff (0.5s, 1s, 2s ... capped
// at 8s) for GET, DELETE and POST (every POST carries an Idempotency-Key,
// the same one on each retry), never for PATCH; a POST answered
// idempotency_request_in_progress is retried with the same key. A DELETE
// whose first attempt took effect but whose answer was lost comes back from
// its retry as ErrNotFound: the resource is gone either way.
func WithMaxRetries(n int) Option {
	return func(s *settings) error {
		if n < 0 {
			return argError("max retries must be >= 0")
		}
		s.maxRetries = n
		return nil
	}
}

// WithMaxRetryWait sets the longest Retry-After waited out before retrying
// (default 60s). A longer one returns ErrRateLimited at once.
func WithMaxRetryWait(d time.Duration) Option {
	return func(s *settings) error {
		if d < 0 {
			return argError("max retry wait must be >= 0")
		}
		s.maxRetryWait = d
		return nil
	}
}

// WithHTTPClient sets the http.Client requests are sent with. The default
// allows 3 seconds to connect and 30 to the first response byte, and sets no
// overall timeout: a response body that stalls is read until the call's
// context ends, so pass a context with a deadline.
func WithHTTPClient(c *http.Client) Option {
	return func(s *settings) error {
		if c == nil {
			return argError("http client must not be nil")
		}
		s.httpClient = c
		return nil
	}
}

// WithSleep sets the function used to wait between retries; it returns
// early with the context's error when ctx is done. Tests pass a stub.
func WithSleep(sleep func(ctx context.Context, d time.Duration) error) Option {
	return func(s *settings) error {
		if sleep == nil {
			return argError("sleep must not be nil")
		}
		s.sleep = sleep
		return nil
	}
}

// WithLogger sets where retry warnings go (default slog.Default()). They
// carry the SDK's own marker, so endpointblank's slog Handler never reports
// them to EndPointBlank.
func WithLogger(l *slog.Logger) Option {
	return func(s *settings) error {
		if l == nil {
			return argError("logger must not be nil")
		}
		s.logger = l
		return nil
	}
}

func defaultHTTPClient() *http.Client {
	base, _ := http.DefaultTransport.(*http.Transport)
	var rt *http.Transport
	if base != nil {
		rt = base.Clone()
	} else {
		rt = &http.Transport{Proxy: http.ProxyFromEnvironment}
	}
	rt.DialContext = (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	rt.TLSHandshakeTimeout = 3 * time.Second
	rt.ResponseHeaderTimeout = 30 * time.Second
	return &http.Client{Transport: rt}
}

func checkBaseURL(baseURL string) (string, error) {
	trimmed := strings.TrimSpace(baseURL)
	parts, err := url.Parse(trimmed)
	if err != nil || (parts.Scheme != "http" && parts.Scheme != "https") || parts.Hostname() == "" {
		return "", argError("base URL must be an http or https URL")
	}
	if parts.User != nil || parts.RawQuery != "" || parts.ForceQuery || parts.Fragment != "" ||
		strings.Contains(trimmed, "#") {
		return "", argError("base URL must not carry userinfo, a query or a fragment")
	}
	return strings.TrimRight(trimmed, "/"), nil
}

// Client is a management API client for the organization its key belongs
// to. It is safe for concurrent use.
type Client struct {
	orgResources
}

// New returns a client for the management API key (epb_mk_...), created in
// the portal. The key is sent only as Authorization: Bearer <key>. A value
// that is not a management key (a runtime client secret, say) is refused
// with an *endpointblank.ConfigurationError that does not repeat it.
func New(key string, opts ...Option) (*Client, error) {
	key = strings.TrimSpace(key)
	if !keyFormat.MatchString(key) {
		return nil, &endpointblank.ConfigurationError{Message: keyRefused}
	}
	s := settings{
		baseURL:      DefaultBaseURL,
		maxRetries:   DefaultMaxRetries,
		maxRetryWait: DefaultMaxRetryWait,
		sleep:        defaultSleep,
	}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(&s); err != nil {
			return nil, err
		}
	}
	if s.httpClient == nil {
		s.httpClient = defaultHTTPClient()
	}
	if s.logger == nil {
		s.logger = slog.Default()
	}
	t := &transport{
		key:          key,
		baseURL:      s.baseURL,
		maxRetries:   s.maxRetries,
		maxRetryWait: s.maxRetryWait,
		httpClient:   s.httpClient,
		sleep:        s.sleep,
		logger:       s.logger,
		userAgent:    UserAgent(),
	}
	return &Client{orgResources{t: t}}, nil
}

// BaseURL is the portal URL requests go to.
func (c *Client) BaseURL() string { return c.t.baseURL }

// MaxRetries is how many times one call is retried.
func (c *Client) MaxRetries() int { return c.t.maxRetries }

// String names the client without its key.
func (c *Client) String() string {
	return fmt.Sprintf("management.Client{BaseURL: %q, Key: %s…redacted}", c.t.baseURL, KeyPrefix)
}

// GoString is String, so %#v does not print the key either.
func (c *Client) GoString() string { return c.String() }

// LogValue keeps the key out of slog output.
func (c *Client) LogValue() slog.Value {
	return slog.GroupValue(slog.String("base_url", c.t.baseURL), slog.String("key", KeyPrefix+"…redacted"))
}

// ManagedClient is a provider's view of one of its managed clients: the same
// application, environment, application environment and credential calls as
// Client, sent under /api/v1/clients/<client_id>/... and acting on the
// client's organization. Every call answers not_found once the customer has
// claimed the client. Get one with Client.ForManagedClient.
type ManagedClient struct {
	orgResources
	// ClientID is the managed client's id.
	ClientID string
}

// ForManagedClient returns the applications, environments and credentials
// of one of your managed clients, under /clients/<clientID>/....
func (c *Client) ForManagedClient(clientID string) (*ManagedClient, error) {
	id, err := seg(clientID, "client id")
	if err != nil {
		return nil, err
	}
	return &ManagedClient{orgResources: orgResources{t: c.t, prefix: "/clients/" + id}, ClientID: clientID}, nil
}

// String names the managed client.
func (m *ManagedClient) String() string {
	return fmt.Sprintf("management.ManagedClient{ClientID: %q}", m.ClientID)
}

// GoString is String.
func (m *ManagedClient) GoString() string { return m.String() }

// CallOption configures one POST call.
type CallOption func(*callSettings)

type callSettings struct {
	idempotencyKey *string
}

// WithIdempotencyKey sends key as the call's Idempotency-Key (1 to 255
// bytes, not blank) instead of a new random one. Every retry of the call
// sends the same key.
func WithIdempotencyKey(key string) CallOption {
	return func(c *callSettings) { c.idempotencyKey = &key }
}

func idempotencyKey(opts []CallOption) (string, error) {
	var s callSettings
	for _, opt := range opts {
		if opt != nil {
			opt(&s)
		}
	}
	if s.idempotencyKey == nil {
		return "", nil
	}
	key := *s.idempotencyKey
	// The API counts bytes, not characters.
	if strings.TrimSpace(key) == "" || len(key) > 255 {
		return "", argError("idempotency key must be 1 to 255 bytes")
	}
	if strings.ContainsAny(key, "\r\n\x00") {
		return "", argError("idempotency key must not contain a line break or NUL")
	}
	return key, nil
}

// ListOptions selects one page: Limit items (0 leaves it to the API; else
// 1 to 100), after the cursor After ("" for the first page).
type ListOptions struct {
	Limit int
	After string
}

// ListCredentialsOptions is ListOptions with a filter.
type ListCredentialsOptions struct {
	// ApplicationEnvironmentID, when set, lists only that application
	// environment's credentials.
	ApplicationEnvironmentID string
	Limit                    int
	After                    string
}

// ListEndpointsOptions is ListOptions with filters.
type ListEndpointsOptions struct {
	// ApplicationID, when set, lists only that application's endpoints.
	ApplicationID string
	// Version, when set, lists only the endpoints of that deployed version.
	Version string
	Limit   int
	After   string
}

func argError(message string) error {
	return fmt.Errorf("%w: %s", ErrInvalidArgument, message)
}

// seg returns an id for a path segment, escaped so it cannot change the
// path. An id made only of dots is refused: it would be resolved as a
// dot-segment (DeleteClientGrant("c1", "..") would send DELETE /clients/c1/),
// and percent-encoding is not enough, since a server may decode %2E before
// routing.
func seg(value, name string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", argError(name + " must be a non-empty id")
	}
	if strings.Trim(value, ".") == "" {
		return "", argError(name + " must be an id, not a dot path segment")
	}
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		if ('A' <= c && c <= 'Z') || ('a' <= c && c <= 'z') || ('0' <= c && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String(), nil
}

// pathPart is a literal path piece (lit) or an id (id), which buildPath
// escapes with seg and puts after a slash.
type pathPart struct {
	literal string
	id      *string
	name    string
}

func lit(s string) pathPart          { return pathPart{literal: s} }
func id(value, name string) pathPart { return pathPart{id: &value, name: name} }
func buildPath(parts ...pathPart) (string, error) {
	var b strings.Builder
	for _, p := range parts {
		if p.id == nil {
			b.WriteString(p.literal)
			continue
		}
		escaped, err := seg(*p.id, p.name)
		if err != nil {
			return "", err
		}
		b.WriteString("/")
		b.WriteString(escaped)
	}
	return b.String(), nil
}

func checkLimit(limit int) error {
	if limit != 0 && (limit < 1 || limit > MaxPageSize) {
		return argError(fmt.Sprintf("limit must be from 1 to %d", MaxPageSize))
	}
	return nil
}

// orgResources holds the calls on one organization's applications,
// environments, application environments and credentials: the key's own on
// Client, or a managed client's on ManagedClient. The two differ only by
// path prefix.
type orgResources struct {
	t      *transport
	prefix string
}

func (o *orgResources) call(ctx context.Context, method, path string, query url.Values, body any, opts []CallOption) (*response, error) {
	key, err := idempotencyKey(opts)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return o.t.do(ctx, request{method: method, path: o.prefix + path, query: query, body: body, idempotencyKey: key})
}

func (o *orgResources) invalid(method, path string) *Error {
	return invalidResponse("The API answered without the expected data.", request{method: method, path: o.prefix + path}, 0)
}

func (o *orgResources) data(resp *response, method, path string) (json.RawMessage, error) {
	raw, ok := resp.payload["data"]
	if resp.payload == nil || !ok {
		return nil, o.invalid(method, path)
	}
	return raw, nil
}

func one[T any](ctx context.Context, o *orgResources, method, path string, body any, opts ...CallOption) (*T, error) {
	resp, err := o.call(ctx, method, path, nil, body, opts)
	if err != nil {
		return nil, err
	}
	raw, err := o.data(resp, method, path)
	if err != nil {
		return nil, err
	}
	var item T
	if string(raw) == "null" || json.Unmarshal(raw, &item) != nil || !isObject(raw) {
		return nil, o.invalid(method, path)
	}
	return &item, nil
}

func isObject(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return strings.HasPrefix(trimmed, "{")
}

func page[T any](ctx context.Context, o *orgResources, path string, limit int, after string, filters ...string) (*Page[T], error) {
	if err := checkLimit(limit); err != nil {
		return nil, err
	}
	query := url.Values{}
	if limit != 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	if after != "" {
		query.Set("after", after)
	}
	for i := 0; i+1 < len(filters); i += 2 {
		if filters[i+1] != "" {
			query.Set(filters[i], filters[i+1])
		}
	}
	resp, err := o.call(ctx, http.MethodGet, path, query, nil, nil)
	if err != nil {
		return nil, err
	}
	raw, err := o.data(resp, http.MethodGet, path)
	if err != nil {
		return nil, err
	}
	var items []T
	trimmed := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(trimmed, "[") || json.Unmarshal(raw, &items) != nil {
		return nil, o.invalid(http.MethodGet, path)
	}
	if items == nil {
		items = []T{}
	}
	p := &Page[T]{Items: items}
	if next, ok := resp.payload["next_cursor"]; ok {
		var cursor string
		if json.Unmarshal(next, &cursor) == nil {
			p.NextCursor = cursor
		}
	}
	return p, nil
}

func warnings(resp *response) []APIWarning {
	raw, ok := resp.payload["warnings"]
	if !ok {
		return nil
	}
	var list []APIWarning
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	return list
}

func (o *orgResources) deleted(ctx context.Context, path string) (*Deleted, error) {
	resp, err := o.call(ctx, http.MethodDelete, path, nil, nil, nil)
	if err != nil {
		return nil, err
	}
	raw, err := o.data(resp, http.MethodDelete, path)
	if err != nil {
		return nil, err
	}
	var d Deleted
	if !isObject(raw) || json.Unmarshal(raw, &d) != nil {
		return nil, o.invalid(http.MethodDelete, path)
	}
	d.Warnings = warnings(resp)
	return &d, nil
}

// compact drops nil values (and nil pointers) from a body.
func compact(values map[string]any) map[string]any {
	out := make(map[string]any, len(values))
	for k, v := range values {
		switch x := v.(type) {
		case nil:
			continue
		case *bool:
			if x == nil {
				continue
			}
			out[k] = *x
		case *string:
			if x == nil {
				continue
			}
			out[k] = *x
		default:
			out[k] = v
		}
	}
	return out
}

// optional is s, or nil for "" (left out of the body).
func optional(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ---------------------------------------------------------------------------
// Applications

// ListApplications returns one page of applications (GET /applications).
func (o *orgResources) ListApplications(ctx context.Context, opts ListOptions) (*Page[Application], error) {
	return page[Application](ctx, o, "/applications", opts.Limit, opts.After)
}

// IterApplications returns every application, fetching pages of limit (0:
// the API's default) as it goes.
func (o *orgResources) IterApplications(ctx context.Context, limit int) *Iterator[Application] {
	return newIterator(ctx, limit, "", func(ctx context.Context, after string) (*Page[Application], error) {
		return o.ListApplications(ctx, ListOptions{Limit: limit, After: after})
	})
}

// GetApplication returns one application.
func (o *orgResources) GetApplication(ctx context.Context, applicationID string) (*Application, error) {
	path, err := buildPath(lit("/applications"), id(applicationID, "application id"))
	if err != nil {
		return nil, err
	}
	return one[Application](ctx, o, http.MethodGet, path, nil)
}

// CreateApplicationParams is the body of CreateApplication.
type CreateApplicationParams struct {
	Name string
	// EnvironmentBaseURLs maps an environment id to the application's base
	// URL there; the application is placed in each (at least one).
	EnvironmentBaseURLs map[string]string
	// Public, when set, says whether the application is public.
	Public *bool
	// OrganizationGroupID, when set, puts the application in a group.
	OrganizationGroupID string
}

// CreateApplication creates an application (POST /applications).
func (o *orgResources) CreateApplication(ctx context.Context, params CreateApplicationParams, opts ...CallOption) (*Application, error) {
	urls := params.EnvironmentBaseURLs
	if urls == nil {
		urls = map[string]string{}
	}
	body := compact(map[string]any{
		"name":                  params.Name,
		"environment_base_urls": urls,
		"public":                params.Public,
		"organization_group_id": optional(params.OrganizationGroupID),
	})
	return one[Application](ctx, o, http.MethodPost, "/applications", body, opts...)
}

// UpdateApplicationParams is the body of UpdateApplication; nil fields are
// left as they are.
type UpdateApplicationParams struct {
	Name   *string
	Public *bool
}

// UpdateApplication renames an application or changes whether it is public
// (PATCH). Not retried after a 5xx or a lost connection (a PATCH has no
// Idempotency-Key).
func (o *orgResources) UpdateApplication(ctx context.Context, applicationID string, params UpdateApplicationParams) (*Application, error) {
	path, err := buildPath(lit("/applications"), id(applicationID, "application id"))
	if err != nil {
		return nil, err
	}
	body := compact(map[string]any{"name": params.Name, "public": params.Public})
	return one[Application](ctx, o, http.MethodPatch, path, body)
}

// DeleteApplication deletes an application. Refused with has_dependents
// while grants or credentials depend on it.
func (o *orgResources) DeleteApplication(ctx context.Context, applicationID string) (*Deleted, error) {
	path, err := buildPath(lit("/applications"), id(applicationID, "application id"))
	if err != nil {
		return nil, err
	}
	return o.deleted(ctx, path)
}

// ---------------------------------------------------------------------------
// Application environments

// ListApplicationEnvironments returns one page of the environments an
// application is placed in.
func (o *orgResources) ListApplicationEnvironments(ctx context.Context, applicationID string, opts ListOptions) (*Page[ApplicationEnvironment], error) {
	path, err := buildPath(lit("/applications"), id(applicationID, "application id"), lit("/environments"))
	if err != nil {
		return nil, err
	}
	return page[ApplicationEnvironment](ctx, o, path, opts.Limit, opts.After)
}

// IterApplicationEnvironments returns every environment an application is
// placed in.
func (o *orgResources) IterApplicationEnvironments(ctx context.Context, applicationID string, limit int) *Iterator[ApplicationEnvironment] {
	if _, err := seg(applicationID, "application id"); err != nil {
		return failedIterator[ApplicationEnvironment](err)
	}
	return newIterator(ctx, limit, "", func(ctx context.Context, after string) (*Page[ApplicationEnvironment], error) {
		return o.ListApplicationEnvironments(ctx, applicationID, ListOptions{Limit: limit, After: after})
	})
}

// CreateApplicationEnvironment places an application in an environment at a
// base URL.
func (o *orgResources) CreateApplicationEnvironment(ctx context.Context, applicationID, environmentID, baseURL string, opts ...CallOption) (*ApplicationEnvironment, error) {
	path, err := buildPath(lit("/applications"), id(applicationID, "application id"), lit("/environments"))
	if err != nil {
		return nil, err
	}
	body := map[string]any{"environment_id": environmentID, "base_url": baseURL}
	return one[ApplicationEnvironment](ctx, o, http.MethodPost, path, body, opts...)
}

// DeleteApplicationEnvironment removes an application from an environment.
func (o *orgResources) DeleteApplicationEnvironment(ctx context.Context, applicationID, applicationEnvironmentID string) (*Deleted, error) {
	path, err := buildPath(lit("/applications"), id(applicationID, "application id"),
		lit("/environments"), id(applicationEnvironmentID, "application environment id"))
	if err != nil {
		return nil, err
	}
	return o.deleted(ctx, path)
}

// ---------------------------------------------------------------------------
// Environments

// ListEnvironments returns one page of environments.
func (o *orgResources) ListEnvironments(ctx context.Context, opts ListOptions) (*Page[Environment], error) {
	return page[Environment](ctx, o, "/environments", opts.Limit, opts.After)
}

// IterEnvironments returns every environment.
func (o *orgResources) IterEnvironments(ctx context.Context, limit int) *Iterator[Environment] {
	return newIterator(ctx, limit, "", func(ctx context.Context, after string) (*Page[Environment], error) {
		return o.ListEnvironments(ctx, ListOptions{Limit: limit, After: after})
	})
}

// GetEnvironment returns one environment.
func (o *orgResources) GetEnvironment(ctx context.Context, environmentID string) (*Environment, error) {
	path, err := buildPath(lit("/environments"), id(environmentID, "environment id"))
	if err != nil {
		return nil, err
	}
	return one[Environment](ctx, o, http.MethodGet, path, nil)
}

// CreateEnvironmentParams is the body of CreateEnvironment.
type CreateEnvironmentParams struct {
	Name      string
	Domain    string
	IsDefault *bool
}

// CreateEnvironment creates an environment.
func (o *orgResources) CreateEnvironment(ctx context.Context, params CreateEnvironmentParams, opts ...CallOption) (*Environment, error) {
	body := compact(map[string]any{"name": params.Name, "domain": params.Domain, "is_default": params.IsDefault})
	return one[Environment](ctx, o, http.MethodPost, "/environments", body, opts...)
}

// UpdateEnvironmentParams is the body of UpdateEnvironment; nil fields are
// left as they are.
type UpdateEnvironmentParams struct {
	Name      *string
	Domain    *string
	IsDefault *bool
}

// UpdateEnvironment changes an environment (PATCH). Not retried after a 5xx
// or a lost connection. The production environment is refused with
// protected.
func (o *orgResources) UpdateEnvironment(ctx context.Context, environmentID string, params UpdateEnvironmentParams) (*Environment, error) {
	path, err := buildPath(lit("/environments"), id(environmentID, "environment id"))
	if err != nil {
		return nil, err
	}
	body := compact(map[string]any{"name": params.Name, "domain": params.Domain, "is_default": params.IsDefault})
	return one[Environment](ctx, o, http.MethodPatch, path, body)
}

// DeleteEnvironment deletes an environment.
func (o *orgResources) DeleteEnvironment(ctx context.Context, environmentID string) (*Deleted, error) {
	path, err := buildPath(lit("/environments"), id(environmentID, "environment id"))
	if err != nil {
		return nil, err
	}
	return o.deleted(ctx, path)
}

// ---------------------------------------------------------------------------
// Credentials

// ListCredentials returns one page of runtime credentials: metadata only,
// never a secret.
func (o *orgResources) ListCredentials(ctx context.Context, opts ListCredentialsOptions) (*Page[Credential], error) {
	return page[Credential](ctx, o, "/credentials", opts.Limit, opts.After,
		"application_environment_id", opts.ApplicationEnvironmentID)
}

// IterCredentials returns every runtime credential (starting after
// opts.After, when set).
func (o *orgResources) IterCredentials(ctx context.Context, opts ListCredentialsOptions) *Iterator[Credential] {
	return newIterator(ctx, opts.Limit, opts.After, func(ctx context.Context, after string) (*Page[Credential], error) {
		next := opts
		next.After = after
		return o.ListCredentials(ctx, next)
	})
}

// GetCredential returns a credential's metadata; ClientSecret is "".
func (o *orgResources) GetCredential(ctx context.Context, credentialID string) (*Credential, error) {
	path, err := buildPath(lit("/credentials"), id(credentialID, "credential id"))
	if err != nil {
		return nil, err
	}
	return one[Credential](ctx, o, http.MethodGet, path, nil)
}

// CreateCredential issues a runtime credential for an application
// environment. The returned ClientSecret is shown this once. A retry of a
// request that already succeeded returns ErrIdempotencyReplayUnavailable
// rather than the secret again.
func (o *orgResources) CreateCredential(ctx context.Context, applicationEnvironmentID string, opts ...CallOption) (*Credential, error) {
	body := map[string]any{"application_environment_id": applicationEnvironmentID}
	return one[Credential](ctx, o, http.MethodPost, "/credentials", body, opts...)
}

// RotateCredential issues a new secret (returned once, as ClientSecret); the
// old one keeps working for the grace window. The request has no body.
func (o *orgResources) RotateCredential(ctx context.Context, credentialID string, opts ...CallOption) (*Credential, error) {
	path, err := buildPath(lit("/credentials"), id(credentialID, "credential id"), lit("/rotate"))
	if err != nil {
		return nil, err
	}
	return one[Credential](ctx, o, http.MethodPost, path, nil, opts...)
}

// RevokeCredential revokes a credential (DELETE /credentials/:id): removed
// from intake, then deleted. Like every delete, one retried after a lost
// connection whose first attempt succeeded returns ErrNotFound.
func (o *orgResources) RevokeCredential(ctx context.Context, credentialID string) (*Deleted, error) {
	path, err := buildPath(lit("/credentials"), id(credentialID, "credential id"))
	if err != nil {
		return nil, err
	}
	return o.deleted(ctx, path)
}

// ---------------------------------------------------------------------------
// Organization

// GetOrganization returns the organization the key belongs to, and the
// key's name and scope.
func (c *Client) GetOrganization(ctx context.Context) (*Organization, error) {
	return one[Organization](ctx, &c.orgResources, http.MethodGet, "/organization", nil)
}

// ---------------------------------------------------------------------------
// API packages

// ListAPIPackages returns one page of API packages.
func (c *Client) ListAPIPackages(ctx context.Context, opts ListOptions) (*Page[APIPackage], error) {
	return page[APIPackage](ctx, &c.orgResources, "/api_packages", opts.Limit, opts.After)
}

// IterAPIPackages returns every API package.
func (c *Client) IterAPIPackages(ctx context.Context, limit int) *Iterator[APIPackage] {
	return newIterator(ctx, limit, "", func(ctx context.Context, after string) (*Page[APIPackage], error) {
		return c.ListAPIPackages(ctx, ListOptions{Limit: limit, After: after})
	})
}

// GetAPIPackage returns one API package.
func (c *Client) GetAPIPackage(ctx context.Context, apiPackageID string) (*APIPackage, error) {
	path, err := buildPath(lit("/api_packages"), id(apiPackageID, "api package id"))
	if err != nil {
		return nil, err
	}
	return one[APIPackage](ctx, &c.orgResources, http.MethodGet, path, nil)
}

// CreateAPIPackage creates an API package.
func (c *Client) CreateAPIPackage(ctx context.Context, name string, opts ...CallOption) (*APIPackage, error) {
	return one[APIPackage](ctx, &c.orgResources, http.MethodPost, "/api_packages", map[string]any{"name": name}, opts...)
}

// UpdateAPIPackage renames a package (PATCH). Not retried after a 5xx or a
// lost connection.
func (c *Client) UpdateAPIPackage(ctx context.Context, apiPackageID, name string) (*APIPackage, error) {
	path, err := buildPath(lit("/api_packages"), id(apiPackageID, "api package id"))
	if err != nil {
		return nil, err
	}
	return one[APIPackage](ctx, &c.orgResources, http.MethodPatch, path, map[string]any{"name": name})
}

// DeleteAPIPackage deletes a package. Refused with api_package_assigned
// while a client holds it.
func (c *Client) DeleteAPIPackage(ctx context.Context, apiPackageID string) (*Deleted, error) {
	path, err := buildPath(lit("/api_packages"), id(apiPackageID, "api package id"))
	if err != nil {
		return nil, err
	}
	return c.deleted(ctx, path)
}

// ListPackageEndpoints returns one page of what a package publishes.
func (c *Client) ListPackageEndpoints(ctx context.Context, apiPackageID string, opts ListOptions) (*Page[PackageEndpoint], error) {
	path, err := buildPath(lit("/api_packages"), id(apiPackageID, "api package id"), lit("/endpoints"))
	if err != nil {
		return nil, err
	}
	return page[PackageEndpoint](ctx, &c.orgResources, path, opts.Limit, opts.After)
}

// IterPackageEndpoints returns everything a package publishes.
func (c *Client) IterPackageEndpoints(ctx context.Context, apiPackageID string, limit int) *Iterator[PackageEndpoint] {
	if _, err := seg(apiPackageID, "api package id"); err != nil {
		return failedIterator[PackageEndpoint](err)
	}
	return newIterator(ctx, limit, "", func(ctx context.Context, after string) (*Page[PackageEndpoint], error) {
		return c.ListPackageEndpoints(ctx, apiPackageID, ListOptions{Limit: limit, After: after})
	})
}

// AddPackageEndpointParams is the body of AddPackageEndpoint.
type AddPackageEndpointParams struct {
	ApplicationID string
	EnvironmentID string
	// EndpointID, when set, adds that one endpoint; left empty, every
	// endpoint of the application.
	EndpointID string
}

// AddPackageEndpoint adds one endpoint of an application (or every endpoint
// of it) in one environment to a package. The answer's Warnings lists
// client assignments of the package that now derive no grant.
func (c *Client) AddPackageEndpoint(ctx context.Context, apiPackageID string, params AddPackageEndpointParams, opts ...CallOption) (*PackageEndpointAdded, error) {
	path, err := buildPath(lit("/api_packages"), id(apiPackageID, "api package id"), lit("/endpoints"))
	if err != nil {
		return nil, err
	}
	body := compact(map[string]any{
		"application_id": params.ApplicationID,
		"environment_id": params.EnvironmentID,
		"endpoint_id":    optional(params.EndpointID),
	})
	resp, err := c.call(ctx, http.MethodPost, path, nil, body, opts)
	if err != nil {
		return nil, err
	}
	raw, err := c.data(resp, http.MethodPost, path)
	if err != nil {
		return nil, err
	}
	var endpoint PackageEndpoint
	if !isObject(raw) || json.Unmarshal(raw, &endpoint) != nil {
		return nil, c.invalid(http.MethodPost, path)
	}
	w := warnings(resp)
	if w == nil {
		w = []APIWarning{}
	}
	return &PackageEndpointAdded{Endpoint: endpoint, Warnings: w}, nil
}

// RemovePackageEndpoint removes a package entry (its ID from
// ListPackageEndpoints).
func (c *Client) RemovePackageEndpoint(ctx context.Context, apiPackageID, accessID string) (*Deleted, error) {
	path, err := buildPath(lit("/api_packages"), id(apiPackageID, "api package id"),
		lit("/endpoints"), id(accessID, "access id"))
	if err != nil {
		return nil, err
	}
	return c.deleted(ctx, path)
}

// ---------------------------------------------------------------------------
// Endpoint lookup

// ListEndpoints returns one page of the endpoints of your applications,
// optionally of one application and/or one deployed version name.
func (c *Client) ListEndpoints(ctx context.Context, opts ListEndpointsOptions) (*Page[Endpoint], error) {
	return page[Endpoint](ctx, &c.orgResources, "/endpoints", opts.Limit, opts.After,
		"application_id", opts.ApplicationID, "version", opts.Version)
}

// IterEndpoints returns every endpoint matching opts (starting after
// opts.After, when set).
func (c *Client) IterEndpoints(ctx context.Context, opts ListEndpointsOptions) *Iterator[Endpoint] {
	return newIterator(ctx, opts.Limit, opts.After, func(ctx context.Context, after string) (*Page[Endpoint], error) {
		next := opts
		next.After = after
		return c.ListEndpoints(ctx, next)
	})
}

// ---------------------------------------------------------------------------
// Clients

// ListClients returns one page of clients (client invites, pending and
// accepted, and managed clients).
func (c *Client) ListClients(ctx context.Context, opts ListOptions) (*Page[ClientRecord], error) {
	return page[ClientRecord](ctx, &c.orgResources, "/clients", opts.Limit, opts.After)
}

// IterClients returns every client.
func (c *Client) IterClients(ctx context.Context, limit int) *Iterator[ClientRecord] {
	return newIterator(ctx, limit, "", func(ctx context.Context, after string) (*Page[ClientRecord], error) {
		return c.ListClients(ctx, ListOptions{Limit: limit, After: after})
	})
}

// GetClient returns a client, with its contacts and pre-assignments.
func (c *Client) GetClient(ctx context.Context, clientID string) (*ClientRecord, error) {
	path, err := buildPath(lit("/clients"), id(clientID, "client id"))
	if err != nil {
		return nil, err
	}
	return one[ClientRecord](ctx, &c.orgResources, http.MethodGet, path, nil)
}

// ContactParams is one of your contacts to share with a client.
type ContactParams struct {
	Email       string `json:"email"`
	FirstName   string `json:"first_name"`
	LastName    string `json:"last_name"`
	Title       string `json:"title,omitempty"`
	PhoneNumber string `json:"phone_number,omitempty"`
}

// PackageParams is an API package to assign when the client accepts.
type PackageParams struct {
	APIPackageID  string `json:"api_package_id"`
	EnvironmentID string `json:"environment_id"`
}

// GrantParams is a grant to make when the client accepts.
type GrantParams struct {
	TargetApplicationID string `json:"target_application_id"`
	EnvironmentID       string `json:"environment_id"`
	TargetEndpointID    string `json:"target_endpoint_id,omitempty"`
}

// CreateClientParams is the body of CreateClient. A nil slice is left out
// of the request; a non-nil empty one is sent as [].
type CreateClientParams struct {
	Name     string
	Contacts []ContactParams
	Packages []PackageParams
	Grants   []GrantParams
	// Managed, when true, creates a managed client instead (see
	// CreateManagedClient); it can't come with packages or grants.
	Managed *bool
	// OwnerEmail, with Managed, is the email address of the person at your
	// customer who will own the managed client. Change it later with
	// UpdateClient.
	OwnerEmail string
}

// CreateClient invites a client (POST /clients). Share the returned
// InviteCode with it.
func (c *Client) CreateClient(ctx context.Context, params CreateClientParams, opts ...CallOption) (*ClientRecord, error) {
	body := map[string]any{"name": params.Name}
	if params.Contacts != nil {
		body["contacts"] = params.Contacts
	}
	if params.Packages != nil {
		body["packages"] = params.Packages
	}
	if params.Grants != nil {
		body["grants"] = params.Grants
	}
	if params.Managed != nil {
		body["managed"] = *params.Managed
	}
	if params.OwnerEmail != "" {
		body["owner_email"] = params.OwnerEmail
	}
	return one[ClientRecord](ctx, &c.orgResources, http.MethodPost, "/clients", body, opts...)
}

// CreateManagedClientParams is the body of CreateManagedClient.
type CreateManagedClientParams struct {
	Name     string
	Contacts []ContactParams
	// OwnerEmail, when set, names the person at your customer who will own
	// the managed client.
	OwnerEmail string
}

// CreateManagedClient creates a managed client (POST /clients with
// managed: true): its organization is created now and run by you until your
// customer claims it. Set it up with ForManagedClient, assign it packages
// and grants like any accepted client, and invite the customer with
// SendClaimInvite.
func (c *Client) CreateManagedClient(ctx context.Context, params CreateManagedClientParams, opts ...CallOption) (*ClientRecord, error) {
	managed := true
	return c.CreateClient(ctx, CreateClientParams{
		Name: params.Name, Contacts: params.Contacts, Managed: &managed, OwnerEmail: params.OwnerEmail,
	}, opts...)
}

// UpdateClientParams is the body of UpdateClient; nil fields are left as
// they are.
type UpdateClientParams struct {
	// OwnerEmail is the email address of the person at your customer who
	// will own a managed client.
	OwnerEmail *string
}

// UpdateClient updates a client (PATCH /clients/:id). Not retried after a
// 5xx or a lost connection.
func (c *Client) UpdateClient(ctx context.Context, clientID string, params UpdateClientParams) (*ClientRecord, error) {
	path, err := buildPath(lit("/clients"), id(clientID, "client id"))
	if err != nil {
		return nil, err
	}
	body := compact(map[string]any{"owner_email": params.OwnerEmail})
	return one[ClientRecord](ctx, &c.orgResources, http.MethodPatch, path, body)
}

// DeleteClient removes a client.
func (c *Client) DeleteClient(ctx context.Context, clientID string) (*Deleted, error) {
	path, err := buildPath(lit("/clients"), id(clientID, "client id"))
	if err != nil {
		return nil, err
	}
	return c.deleted(ctx, path)
}

// ClaimInviteParams is the body of SendClaimInvite.
type ClaimInviteParams struct {
	Email string
	// ReturnTo, when set, is where EndPointBlank sends the customer's
	// browser once they have claimed the client. It must equal, byte for
	// byte, a claim return URL your organization registered; anything else
	// is refused with 422 return_to_not_registered. Left out when "".
	ReturnTo string
}

// SendClaimInvite emails your customer an invite to claim a managed client.
func (c *Client) SendClaimInvite(ctx context.Context, clientID string, params ClaimInviteParams, opts ...CallOption) (*ClaimInvite, error) {
	path, err := buildPath(lit("/clients"), id(clientID, "client id"), lit("/claim_invites"))
	if err != nil {
		return nil, err
	}
	body := compact(map[string]any{"email": params.Email, "return_to": optional(params.ReturnTo)})
	return one[ClaimInvite](ctx, &c.orgResources, http.MethodPost, path, body, opts...)
}

// PortalSessionParams is the body of CreatePortalSession.
type PortalSessionParams struct {
	// ReturnURL, when set, must equal, byte for byte, a claim return URL
	// your organization registered; the portal links back to it. The request
	// has no body without it (an empty string is sent, and refused).
	ReturnURL *string
}

// CreatePortalSession mints a single-use link that signs the owner of
// managed client clientID in to its EndPointBlank portal
// (POST /clients/:client_id/portal_sessions).
//
// The link expires 60 seconds after it is minted and works once, so mint it
// when the user clicks and redirect their browser to it; never render it
// into a page, log it or send it in an email. Each call sends a new
// Idempotency-Key unless you pass one: the answer is never replayed, so a
// key used before returns ErrIdempotencyReplayUnavailable. Never reuse a key
// across clicks.
//
// Refused with not_found for a client that is not yours, and with
// client_not_managed, client_being_removed, owner_email_missing (set one
// with UpdateClient) or return_url_not_registered.
func (c *Client) CreatePortalSession(ctx context.Context, clientID string, params PortalSessionParams, opts ...CallOption) (*PortalSession, error) {
	path, err := buildPath(lit("/clients"), id(clientID, "client id"), lit("/portal_sessions"))
	if err != nil {
		return nil, err
	}
	var body any
	if params.ReturnURL != nil {
		body = map[string]any{"return_url": *params.ReturnURL}
	}
	return one[PortalSession](ctx, &c.orgResources, http.MethodPost, path, body, opts...)
}

// ---------------------------------------------------------------------------
// Package assignments

// ListClientPackages returns one page of a client's package assignments.
func (c *Client) ListClientPackages(ctx context.Context, clientID string, opts ListOptions) (*Page[PackageAssignment], error) {
	path, err := buildPath(lit("/clients"), id(clientID, "client id"), lit("/packages"))
	if err != nil {
		return nil, err
	}
	return page[PackageAssignment](ctx, &c.orgResources, path, opts.Limit, opts.After)
}

// IterClientPackages returns every package assignment of a client.
func (c *Client) IterClientPackages(ctx context.Context, clientID string, limit int) *Iterator[PackageAssignment] {
	if _, err := seg(clientID, "client id"); err != nil {
		return failedIterator[PackageAssignment](err)
	}
	return newIterator(ctx, limit, "", func(ctx context.Context, after string) (*Page[PackageAssignment], error) {
		return c.ListClientPackages(ctx, clientID, ListOptions{Limit: limit, After: after})
	})
}

// AssignPackage assigns an API package to a client in one of your
// environments (Status "pending" for a client that has not accepted yet).
func (c *Client) AssignPackage(ctx context.Context, clientID, apiPackageID, environmentID string, opts ...CallOption) (*PackageAssignment, error) {
	path, err := buildPath(lit("/clients"), id(clientID, "client id"), lit("/packages"))
	if err != nil {
		return nil, err
	}
	body := map[string]any{"api_package_id": apiPackageID, "environment_id": environmentID}
	return one[PackageAssignment](ctx, &c.orgResources, http.MethodPost, path, body, opts...)
}

// UpdateClientPackage moves an assignment to another environment (PATCH).
// Not retried after a 5xx or a lost connection.
func (c *Client) UpdateClientPackage(ctx context.Context, clientID, assignmentID, environmentID string) (*PackageAssignment, error) {
	path, err := buildPath(lit("/clients"), id(clientID, "client id"), lit("/packages"), id(assignmentID, "assignment id"))
	if err != nil {
		return nil, err
	}
	return one[PackageAssignment](ctx, &c.orgResources, http.MethodPatch, path, map[string]any{"environment_id": environmentID})
}

// UnassignPackage removes a package assignment.
func (c *Client) UnassignPackage(ctx context.Context, clientID, assignmentID string) (*Deleted, error) {
	path, err := buildPath(lit("/clients"), id(clientID, "client id"), lit("/packages"), id(assignmentID, "assignment id"))
	if err != nil {
		return nil, err
	}
	return c.deleted(ctx, path)
}

// ---------------------------------------------------------------------------
// Direct grants

// ListClientGrants returns one page of a client's direct grants.
func (c *Client) ListClientGrants(ctx context.Context, clientID string, opts ListOptions) (*Page[Grant], error) {
	path, err := buildPath(lit("/clients"), id(clientID, "client id"), lit("/grants"))
	if err != nil {
		return nil, err
	}
	return page[Grant](ctx, &c.orgResources, path, opts.Limit, opts.After)
}

// IterClientGrants returns every direct grant of a client.
func (c *Client) IterClientGrants(ctx context.Context, clientID string, limit int) *Iterator[Grant] {
	if _, err := seg(clientID, "client id"); err != nil {
		return failedIterator[Grant](err)
	}
	return newIterator(ctx, limit, "", func(ctx context.Context, after string) (*Page[Grant], error) {
		return c.ListClientGrants(ctx, clientID, ListOptions{Limit: limit, After: after})
	})
}

// CreateClientGrantParams is the body of CreateClientGrant.
type CreateClientGrantParams struct {
	TargetApplicationID string
	EnvironmentID       string
	// TargetEndpointID, when set, grants that one endpoint; left empty, the
	// whole application.
	TargetEndpointID string
}

// CreateClientGrant grants the client (the source) access to one of your
// applications (the target), or one endpoint of it, in one environment.
func (c *Client) CreateClientGrant(ctx context.Context, clientID string, params CreateClientGrantParams, opts ...CallOption) (*Grant, error) {
	path, err := buildPath(lit("/clients"), id(clientID, "client id"), lit("/grants"))
	if err != nil {
		return nil, err
	}
	body := compact(map[string]any{
		"target_application_id": params.TargetApplicationID,
		"environment_id":        params.EnvironmentID,
		"target_endpoint_id":    optional(params.TargetEndpointID),
	})
	return one[Grant](ctx, &c.orgResources, http.MethodPost, path, body, opts...)
}

// DeleteClientGrant revokes a direct grant; StillGrantedByPackage says
// whether a package the client holds keeps it granted.
func (c *Client) DeleteClientGrant(ctx context.Context, clientID, grantID string) (*Deleted, error) {
	path, err := buildPath(lit("/clients"), id(clientID, "client id"), lit("/grants"), id(grantID, "grant id"))
	if err != nil {
		return nil, err
	}
	return c.deleted(ctx, path)
}
