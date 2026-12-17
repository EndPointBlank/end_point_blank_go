package endpointblank

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
)

// grant is what an authorization carries forward to the request it decided.
// It is the cached value, so a cache hit records exactly what a miss does.
type grant struct {
	sourceEnvID string
	sourceOrgID string
	deprecation map[string]any
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// endpointAuthorize asks intake (POST <base_url>/api/authorize) whether the
// caller may call this endpoint. It answers nil when intake did not answer,
// or the call could not be made. A granted (201) answer is cached for
// CacheTTL, and the grant -- the caller's source application environment, its
// organization and any deprecation block -- is recorded on the request.
func endpointAuthorize(ctx context.Context, st *requestState, r *http.Request, path, version string) *intakeResponse {
	// Cleared first, so an authorization that is refused or fails names no
	// caller rather than whoever was authorized before it.
	st.setGrant("", "", nil)

	c := CurrentConfiguration()
	clientAuth := r.Header.Get("Authorization")
	method := r.Method
	cacheKey := fmt.Sprintf("epb_auth:%s:%s:%s:%s:%s", clientAuth, path, method, c.AppName(), version)
	if cached, ok := AuthCache().Retrieve(cacheKey); ok {
		if c.logs(slog.LevelDebug) {
			c.log(slog.LevelDebug, "Authorization cache hit for "+method+" "+path)
		}
		g, _ := cached.(grant)
		st.setGrant(g.sourceEnvID, g.sourceOrgID, g.deprecation)
		return &intakeResponse{Status: http.StatusCreated}
	}

	body := map[string]any{
		"path":             path,
		"http_method":      method,
		"client_auth":      clientAuth,
		"target_hostname":  nullable(requestHostname(r)),
		"application":      nullable(c.AppName()),
		"endpoint_version": nullable(version),
		"source_ip":        nullable(sourceIP(r)),
		"uuid":             nullable(st.snapshot().uuid),
	}
	resp, err := sendToIntake(ctx, c, c.AuthorizeURL, body)
	if err != nil {
		logUnsent("Authorization", err)
		return nil
	}
	if c.logs(slog.LevelDebug) {
		c.log(slog.LevelDebug, fmt.Sprintf("Authorization response: %d", resp.Status))
	}
	switch {
	case resp.Status == http.StatusCreated:
		g := grantFrom(c, resp, "Authorization granted")
		st.setGrant(g.sourceEnvID, g.sourceOrgID, g.deprecation)
		AuthCache().Store(cacheKey, g)
	case resp.Status > 299:
		c.log(slog.LevelError, fmt.Sprintf("Authorization failed: %d - %s", resp.Status, string(resp.Body)))
	}
	return resp
}

// basicAuthenticate asks intake (the same POST <base_url>/api/authorize,
// with the same field names) whether the caller's credential is valid. It is
// never cached and records only the source application environment.
func basicAuthenticate(ctx context.Context, st *requestState, r *http.Request, path, version string) *intakeResponse {
	c := CurrentConfiguration()
	// Never log the caller's Authorization header.
	if c.logs(slog.LevelDebug) {
		c.log(slog.LevelDebug, "Authenticating request: "+r.Method+" "+r.URL.Path)
	}
	body := map[string]any{
		"path":             path,
		"http_method":      r.Method,
		"client_auth":      nullable(r.Header.Get("Authorization")),
		"application":      nullable(c.AppName()),
		"endpoint_version": nullable(version),
		"source_ip":        nullable(sourceIP(r)),
	}
	resp, err := sendToIntake(ctx, c, c.AuthorizeURL, body)
	if err != nil {
		logUnsent("Authentication", err)
		return nil
	}
	if c.logs(slog.LevelDebug) {
		c.log(slog.LevelDebug, fmt.Sprintf("Authentication response: %d", resp.Status))
	}
	if resp.Status == http.StatusCreated {
		g := grantFrom(c, resp, "Authenticated")
		st.mu.Lock()
		st.sourceEnvID = g.sourceEnvID
		st.mu.Unlock()
	}
	if resp.Status > 299 {
		c.log(slog.LevelError, fmt.Sprintf("Authentication failed: %d - %s", resp.Status, string(resp.Body)))
	}
	return resp
}

// sendToIntake posts body to the URL urlFn resolves, with this service's
// Basic credential.
func sendToIntake(ctx context.Context, c Configuration, urlFn func() (string, error), body any) (*intakeResponse, error) {
	auth, err := c.intakeHeader()
	if err != nil {
		return nil, err
	}
	url, err := urlFn()
	if err != nil {
		return nil, err
	}
	return c.post(ctx, url, auth, body)
}

// grantFrom reads data[0].source_application_environment_id,
// data[0].source_organization_id and deprecation from intake's 201. A 201
// with no environment id still lets the request through (refusing would turn
// a reporting defect into an outage), but is logged, once per uncached
// authorization.
func grantFrom(c Configuration, resp *intakeResponse, what string) grant {
	var payload map[string]any
	_ = json.Unmarshal(resp.Body, &payload)
	var first map[string]any
	if data, ok := payload["data"].([]any); ok && len(data) > 0 {
		first, _ = data[0].(map[string]any)
	}
	g := grant{}
	if id, ok := first["source_application_environment_id"].(string); ok && id != "" {
		g.sourceEnvID = id
	} else {
		c.log(slog.LevelError, what+" without data[0].source_application_environment_id, so this "+
			"request's responses, logs and errors will not name their caller: "+string(resp.Body))
	}
	if id, ok := first["source_organization_id"].(string); ok && id != "" {
		g.sourceOrgID = id
	}
	if block, ok := payload["deprecation"].(map[string]any); ok {
		g.deprecation = block
	}
	return g
}

// refusalFrom builds the UnauthorizedError for an answer other than 201.
// action is "Authentication" or "Authorization".
func refusalFrom(resp *intakeResponse, action string) *UnauthorizedError {
	if resp == nil {
		// Nothing judged this caller: the check could not be made.
		return NewUnauthorizedError(action+" failed: "+action+" service unavailable", http.StatusServiceUnavailable)
	}
	reason := string(resp.Body)
	var payload map[string]any
	if json.Unmarshal(resp.Body, &payload) == nil {
		if e, ok := payload["error"]; ok && e != nil {
			if s, ok := e.(string); ok {
				reason = s
			} else {
				reason = fmt.Sprint(e)
			}
		}
	}
	return NewUnauthorizedError(action+" failed: "+reason, resp.Status)
}

// Authorize asks EndPointBlank whether the caller of r may call this
// endpoint, as the Authorized middleware does, and returns r carrying the
// grant (read it with SourceApplicationEnvironmentID, SourceOrganizationID
// and Deprecation). On a refusal it returns a *UnauthorizedError whose
// StatusCode is intake's verdict (401, 403, ...), or 503 when intake did not
// answer. Use it from routers whose middleware is not an http.Handler
// wrapper (gin, echo, fiber adaptors).
//
// The path sent is the route pattern ("/students/{id}"), never the concrete
// URL: see WithRoutePattern, WithRoutePatternFunc and NormalizeRoutePattern.
// Granted results are cached for CacheTTL.
func Authorize(r *http.Request) (*http.Request, error) {
	r, st := ensureState(r)
	path := routePath(r)
	recordRoute(st, r)
	resp := endpointAuthorize(r.Context(), st, r, path, FindVersion(r))
	if resp == nil || resp.Status != http.StatusCreated {
		return r, refusalFrom(resp, "Authorization")
	}
	return r, nil
}

// Authenticate asks EndPointBlank whether the caller of r presented a valid
// credential, as the Authenticated middleware does. It is never cached. On a
// refusal it returns a *UnauthorizedError (see Authorize).
func Authenticate(r *http.Request) (*http.Request, error) {
	r, st := ensureState(r)
	path := routePath(r)
	recordRoute(st, r)
	resp := basicAuthenticate(r.Context(), st, r, path, FindVersion(r))
	if resp == nil || resp.Status != http.StatusCreated {
		return r, refusalFrom(resp, "Authentication")
	}
	return r, nil
}

// recordRoute keeps the matched pattern on the request state, so the
// response record can name the route even when the router's copy of the
// request is not the one Middleware holds.
func recordRoute(st *requestState, r *http.Request) {
	if p := routePattern(r); p != "" {
		st.mu.Lock()
		st.routePattern = p
		st.mu.Unlock()
	}
}

// RefusalHandler writes the response for a refused request.
type RefusalHandler func(w http.ResponseWriter, r *http.Request, err *UnauthorizedError)

// DefaultRefusalHandler writes err.StatusCode with a JSON body
// {"error": "<message>"}.
func DefaultRefusalHandler(w http.ResponseWriter, _ *http.Request, err *UnauthorizedError) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(err.StatusCode)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Message})
}

// AuthOption configures Authorized and Authenticated.
type AuthOption func(*authOptions)

type authOptions struct{ onRefusal RefusalHandler }

// OnRefusal sets how a refused request is answered (default
// DefaultRefusalHandler).
func OnRefusal(fn RefusalHandler) AuthOption { return func(o *authOptions) { o.onRefusal = fn } }

// Authorized is middleware that lets a request through only when
// EndPointBlank authorizes its caller for this endpoint (see Authorize). A
// refused request is answered by the RefusalHandler with intake's status.
// When the version called is deprecated, the response carries Deprecation
// and Sunset headers.
func Authorized(next http.Handler, opts ...AuthOption) http.Handler {
	return guard(next, Authorize, opts)
}

// Authenticated is middleware that lets a request through only when
// EndPointBlank accepts its caller's credential (see Authenticate).
func Authenticated(next http.Handler, opts ...AuthOption) http.Handler {
	return guard(next, Authenticate, opts)
}

func guard(next http.Handler, check func(*http.Request) (*http.Request, error), opts []AuthOption) http.Handler {
	o := authOptions{onRefusal: DefaultRefusalHandler}
	for _, opt := range opts {
		opt(&o)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r, st := ensureState(r)
		if !st.isReporting() {
			// Without Middleware around it, nothing else adds the
			// deprecation headers.
			rec := newResponseRecorder(w, st)
			defer func() {
				// On a panic, write nothing: an outer recovery
				// middleware (or net/http) must still be able to
				// answer 500, not find an implicit 200 already sent.
				if p := recover(); p != nil {
					panic(p)
				}
				rec.finish()
			}()
			w = rec
		}
		r, err := check(r)
		if err != nil {
			ue, _ := err.(*UnauthorizedError)
			o.onRefusal(w, r, ue)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (st *requestState) isReporting() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.reporting
}
