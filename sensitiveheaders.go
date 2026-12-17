package endpointblank

import (
	"net/http"
	"sort"
	"strings"
)

// sensitiveHeaders are the lower-cased names of the headers left out of
// every request and response record, in any letter case. They are dropped
// before masking runs, not masked: no rule and no hook sees them. Every SDK
// and intake's ingest drop this same set. Unexported, and never handed out,
// so nothing can weaken it or race the request path reading it.
var sensitiveHeaders = map[string]struct{}{
	"authorization":             {},
	"proxy-authorization":       {},
	"cookie":                    {},
	"set-cookie":                {},
	"x-api-key":                 {},
	"api-key":                   {},
	"x-auth-token":              {},
	"x-access-token":            {},
	"x-refresh-token":           {},
	"x-amz-security-token":      {},
	"x-csrf-token":              {},
	"x-xsrf-token":              {},
	"x-goog-api-key":            {},
	"ocp-apim-subscription-key": {},
}

// IsSensitiveHeader reports whether a header called name, in any letter
// case, is never sent in a request or response record.
func IsSensitiveHeader(name string) bool {
	_, ok := sensitiveHeaders[strings.ToLower(name)]
	return ok
}

// SensitiveHeaderNames returns the lower-cased names of the headers never
// sent in a request or response record, sorted. It is a copy: changing it
// changes nothing.
func SensitiveHeaderNames() []string {
	names := make([]string, 0, len(sensitiveHeaders))
	for name := range sensitiveHeaders {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// recordHeaders is h as a record's headers: one string per name (several
// values joined with ", "), without any sensitive header.
func recordHeaders(h http.Header) map[string]any {
	out := map[string]any{}
	for name, values := range h {
		if IsSensitiveHeader(name) || len(values) == 0 {
			continue
		}
		out[http.CanonicalHeaderKey(name)] = strings.Join(values, ", ")
	}
	return out
}
