package endpointblank

import (
	"net/http"
	"regexp"
	"strings"
)

var (
	vndVersion     = regexp.MustCompile(`application/vnd\.\w+\.v(\d+)`)
	xAPIVersion    = regexp.MustCompile(`v(\d+)`)
	pathVersion    = regexp.MustCompile(`/v(\d+)/`)
	paramPattern   = regexp.MustCompile(`<(?:[^:>]+:)?([^>]+)>`)
	braceParam     = regexp.MustCompile(`\{([^}:.]+)(?::[^}]*)?(?:\.\.\.)?\}`)
	colonParam     = regexp.MustCompile(`(^|/)[:*]([A-Za-z_][A-Za-z0-9_]*)`)
	exactEndMarker = "{$}"
)

// FindVersion detects the API version of an inbound request, checking in
// order: the configured version finder (WithVersionFinder), the Accept header
// (application/vnd.api.v1+json), the X-Api-Version header (v1), the
// Content-Type header, the "version" query parameter (?version=v1), and a
// /v1/ path segment. It returns the version number ("1"), or "".
func FindVersion(r *http.Request) string {
	if r == nil {
		return ""
	}
	if fn := CurrentConfiguration().s.versionFinder; fn != nil {
		return fn(r)
	}
	if v := extract(r.Header.Get("Accept"), vndVersion); v != "" {
		return v
	}
	if v := extract(r.Header.Get("X-Api-Version"), xAPIVersion); v != "" {
		return v
	}
	if v := extract(r.Header.Get("Content-Type"), vndVersion); v != "" {
		return v
	}
	for _, part := range strings.Split(r.URL.RawQuery, "&") {
		if value, ok := strings.CutPrefix(part, "version="); ok {
			if v := extract(value, xAPIVersion); v != "" {
				return v
			}
		}
	}
	return extract(r.URL.Path, pathVersion)
}

func extract(value string, pattern *regexp.Regexp) string {
	if value == "" {
		return ""
	}
	if m := pattern.FindStringSubmatch(value); m != nil {
		return m[1]
	}
	return ""
}

// NormalizeRoutePattern renders a router's route pattern the way an endpoint
// path is registered with EndPointBlank: every parameter as {name}, with a
// leading slash. It accepts the forms Go routers use:
//
//	"GET /students/{id}"        (net/http ServeMux: method and host dropped)
//	"/files/{path...}"          -> "/files/{path}"
//	"/posts/{$}"                -> "/posts/"
//	"/users/{id:[0-9]+}"        -> "/users/{id}"   (chi, gorilla/mux)
//	"/users/:id", "/static/*fp" -> "/users/{id}", "/static/{fp}" (gin, echo, httprouter)
//	"/students/<int:id>"        -> "/students/{id}"
//
// intake matches the path exactly against what was registered, so the
// authorize call and the registration must spell a route the same way; both
// go through this function. intake trims no trailing slash and folds no case,
// and neither does this.
func NormalizeRoutePattern(pattern string) string {
	p := strings.TrimSpace(pattern)
	// ServeMux: "[METHOD ][HOST]/PATH".
	if i := strings.IndexAny(p, " \t"); i >= 0 && !strings.Contains(p[:i], "/") {
		p = strings.TrimSpace(p[i+1:])
	}
	// A host ("example.com/path", "localhost/path"); a leading segment
	// without a dot ("students/<id>") is a path written without its slash.
	if i := strings.Index(p, "/"); i > 0 && !strings.ContainsAny(p[:i], "{<*") &&
		(strings.Contains(p[:i], ".") || p[:i] == "localhost" || strings.HasPrefix(p[:i], "localhost:")) {
		p = p[i:]
	}
	p = strings.ReplaceAll(p, exactEndMarker, "")
	p = paramPattern.ReplaceAllString(p, "{$1}")
	p = braceParam.ReplaceAllString(p, "{$1}")
	p = colonParam.ReplaceAllString(p, "$1{$2}")
	return "/" + strings.TrimLeft(p, "/")
}

// routePath is the path the authorize and authenticate calls send: the
// matched route pattern, normalized, or the concrete request path when no
// route matched (a 404), since sending that is better than nothing.
func routePath(r *http.Request) string {
	if pattern := routePattern(r); pattern != "" {
		return NormalizeRoutePattern(pattern)
	}
	return r.URL.Path
}

// routePattern is the raw matched pattern: one set with WithRoutePattern,
// else the configured RoutePatternFunc, else Request.Pattern (Go 1.23+).
func routePattern(r *http.Request) string {
	if st := stateFrom(r.Context()); st != nil {
		if p := st.snapshot().routePattern; p != "" {
			return p
		}
	}
	if fn := CurrentConfiguration().s.routePattern; fn != nil {
		if p := fn(r); p != "" {
			return p
		}
	}
	return requestPattern(r)
}
