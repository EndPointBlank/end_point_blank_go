package endpointblank

import (
	"context"
	"maps"
	"net/http"
	"sync"

	"github.com/EndPointBlank/end_point_blank_go/internal/uuid"
)

// requestState is what the SDK knows about one inbound request. It lives in
// the request's context, so it is per-request by construction: nothing can
// outlive the request or leak into the next one served on the same
// goroutine, which is what Python's thread-local store had to guard against.
type requestState struct {
	mu           sync.Mutex
	uuid         string
	method       string
	path         string
	sourceEnvID  string
	sourceOrgID  string
	deprecation  map[string]any
	routePattern string
	// reporting is set by Middleware, whose response wrapper adds the
	// deprecation headers; Authorized adds them itself when it is not.
	reporting bool
}

type stateKey struct{}

func stateFrom(ctx context.Context) *requestState {
	if ctx == nil {
		return nil
	}
	st, _ := ctx.Value(stateKey{}).(*requestState)
	return st
}

// newState starts from nothing: no caller, no deprecation, and the request id
// from X-Request-Id or a new UUID.
func newState(r *http.Request) *requestState {
	id := r.Header.Get("X-Request-Id")
	if id == "" {
		id = uuid.New()
	}
	return &requestState{uuid: id, method: r.Method, path: r.URL.Path}
}

// ensureState returns r carrying a request state, creating one if r has none.
func ensureState(r *http.Request) (*http.Request, *requestState) {
	if st := stateFrom(r.Context()); st != nil {
		return r, st
	}
	st := newState(r)
	return r.WithContext(context.WithValue(r.Context(), stateKey{}, st)), st
}

func (st *requestState) setGrant(envID, orgID string, deprecation map[string]any) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.sourceEnvID, st.sourceOrgID, st.deprecation = envID, orgID, deprecation
}

func (st *requestState) snapshot() requestState {
	st.mu.Lock()
	defer st.mu.Unlock()
	return requestState{
		uuid: st.uuid, method: st.method, path: st.path, sourceEnvID: st.sourceEnvID,
		sourceOrgID: st.sourceOrgID, deprecation: st.deprecation, routePattern: st.routePattern,
	}
}

// RequestUUID is the id the SDK correlates a request's request, response,
// log and error records with: the inbound X-Request-Id, or a generated UUID.
// "" outside a request handled by Middleware, Authorized or Authenticated.
func RequestUUID(ctx context.Context) string {
	if st := stateFrom(ctx); st != nil {
		return st.snapshot().uuid
	}
	return ""
}

// SourceApplicationEnvironmentID is the calling service's application
// environment, from intake's grant (data[0].source_application_environment_id),
// or "". The response, log and error records written for the request carry
// it, which is how EndPointBlank shows which client an error came from.
func SourceApplicationEnvironmentID(ctx context.Context) string {
	if st := stateFrom(ctx); st != nil {
		return st.snapshot().sourceEnvID
	}
	return ""
}

// SourceOrganizationID is the calling organization's EndPointBlank id, from
// intake's grant (data[0].source_organization_id), or "" when intake is older
// than that field or the organization has no id there.
func SourceOrganizationID(ctx context.Context) string {
	if st := stateFrom(ctx); st != nil {
		return st.snapshot().sourceOrgID
	}
	return ""
}

// Deprecation is the deprecation block intake returned when authorizing the
// request (deprecated_at, sunset_at), or nil when the version being called is
// not deprecated. It is a copy; changing it changes nothing.
func Deprecation(ctx context.Context) map[string]any {
	if st := stateFrom(ctx); st != nil {
		return maps.Clone(st.snapshot().deprecation)
	}
	return nil
}

// WithRoutePattern records the matched route pattern of r (such as
// "/students/{id}") for routers whose pattern the SDK cannot read itself, and
// returns r carrying it. It takes precedence over WithRoutePatternFunc and
// Request.Pattern.
func WithRoutePattern(r *http.Request, pattern string) *http.Request {
	r, st := ensureState(r)
	st.mu.Lock()
	st.routePattern = pattern
	st.mu.Unlock()
	return r
}
