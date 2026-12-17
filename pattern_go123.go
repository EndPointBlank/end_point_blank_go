//go:build go1.23

package endpointblank

import "net/http"

// requestPattern is the ServeMux pattern that matched r (Request.Pattern,
// added in Go 1.23).
func requestPattern(r *http.Request) string { return r.Pattern }

const supportsRequestPattern = true
