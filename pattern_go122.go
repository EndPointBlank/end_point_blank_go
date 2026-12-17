//go:build !go1.23

package endpointblank

import "net/http"

// requestPattern: Go 1.22's ServeMux does not expose the matched pattern, so
// use WithRoutePattern or WithRoutePatternFunc there.
func requestPattern(r *http.Request) string { return "" }

const supportsRequestPattern = false
