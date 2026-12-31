package endpointblank

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
)

// Endpoint is one route as registered with EndPointBlank.
type Endpoint struct {
	// Path is the route pattern, parameters as {name}: "/students/{id}".
	Path string `json:"path"`
	// HTTPMethod is the method, upper case.
	HTTPMethod string `json:"http_method"`
	// EndpointVersions are the API versions the route serves, spelled the way
	// FindVersion returns them: "1", not "v1". They are compared exactly.
	// Lifecycle state (current, deprecated, ...) is not declared here: it is
	// managed in the EndPointBlank portal.
	EndpointVersions []string `json:"endpoint_versions"`
}

// RegisterEndpoints publishes the application's routes (POST
// <base_url>/api/application_updates) so EndPointBlank can associate traffic
// with known endpoints, along with the app name, hostname, environment,
// application version and this library's version. Call it once at startup.
//
// Its error is for logging: a failed registration should not stop the
// application starting. It is a *ConfigurationError when the client ID or
// secret is missing.
func RegisterEndpoints(ctx context.Context, endpoints []Endpoint) error {
	c := CurrentConfiguration()
	// A copy, so the caller's slice is not written to.
	endpoints = append([]Endpoint{}, endpoints...)
	for i := range endpoints {
		if endpoints[i].EndpointVersions == nil {
			endpoints[i].EndpointVersions = []string{}
		}
	}
	hostname, err := os.Hostname()
	if err != nil || hostname == "" {
		hostname = "localhost"
	}
	data := map[string]any{
		"application": nullable(c.AppName()),
		"hostname":    hostname,
		"lib_version": Version,
		"environment": nullable(c.Environment()),
		"endpoints":   endpoints,
		"app_version": nullable(c.ApplicationVersion()),
	}
	c.log(slog.LevelDebug, fmt.Sprintf("Sending application update: application=%s environment=%s app_version=%s",
		c.AppName(), c.Environment(), c.ApplicationVersion()))
	resp, err := sendToIntake(ctx, c, c.EndpointUpdateURL, data)
	if err != nil {
		logUnsent("Endpoint update", err)
		return err
	}
	if resp.Status > 299 {
		c.log(slog.LevelError, fmt.Sprintf("Failed to update endpoints: %d - %s", resp.Status, string(resp.Body)))
		return fmt.Errorf("endpointblank: endpoint registration answered HTTP %d", resp.Status)
	}
	c.log(slog.LevelDebug, fmt.Sprintf("Endpoints updated successfully: %d (%d endpoints)", resp.Status, len(endpoints)))
	return nil
}

// EndpointsForPattern describes the route a ServeMux-style pattern
// ("GET /students/{id}") registers, serving versions. A pattern without a
// method is registered as GET; HEAD and OPTIONS are not registered.
func EndpointsForPattern(pattern string, versions ...string) []Endpoint {
	method := http.MethodGet
	p := strings.TrimSpace(pattern)
	if i := strings.IndexAny(p, " \t"); i >= 0 && !strings.Contains(p[:i], "/") {
		method = strings.ToUpper(p[:i])
	}
	if method == http.MethodHead || method == http.MethodOptions {
		return nil
	}
	return []Endpoint{{Path: NormalizeRoutePattern(p), HTTPMethod: method, EndpointVersions: dedupe(versions)}}
}

func dedupe(values []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, v := range values {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// Router wraps an *http.ServeMux and remembers every route registered
// through it, with the API versions it serves, so they can be published with
// Register. It is the Go counterpart of the Python SDK's @versioned
// decorator and route scanners.
//
//	mux := http.NewServeMux()
//	router := endpointblank.NewRouter(mux)
//	router.HandleFunc("GET /api/v1/users", listUsers, "1", "2")
//	go router.Register(context.Background())
type Router struct {
	mux       *http.ServeMux
	mu        sync.Mutex
	endpoints []Endpoint
}

// NewRouter returns a Router registering routes on mux (a new ServeMux when
// nil).
func NewRouter(mux *http.ServeMux) *Router {
	if mux == nil {
		mux = http.NewServeMux()
	}
	return &Router{mux: mux}
}

// Mux is the underlying ServeMux.
func (rt *Router) Mux() *http.ServeMux { return rt.mux }

// ServeHTTP implements http.Handler.
func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) { rt.mux.ServeHTTP(w, r) }

// Handle registers handler for pattern on the mux, serving versions.
func (rt *Router) Handle(pattern string, handler http.Handler, versions ...string) {
	rt.mux.Handle(pattern, handler)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.endpoints = append(rt.endpoints, EndpointsForPattern(pattern, versions...)...)
}

// HandleFunc registers handler for pattern on the mux, serving versions.
func (rt *Router) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request), versions ...string) {
	rt.Handle(pattern, http.HandlerFunc(handler), versions...)
}

// Endpoints returns the routes registered so far.
func (rt *Router) Endpoints() []Endpoint {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return append([]Endpoint(nil), rt.endpoints...)
}

// Register publishes the routes registered so far (see RegisterEndpoints).
func (rt *Router) Register(ctx context.Context) error {
	return RegisterEndpoints(ctx, rt.Endpoints())
}
