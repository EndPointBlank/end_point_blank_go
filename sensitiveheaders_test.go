package endpointblank

import (
	"sort"
	"testing"
)

var wantSensitive = []string{
	"api-key", "authorization", "cookie", "ocp-apim-subscription-key", "proxy-authorization",
	"set-cookie", "x-access-token", "x-amz-security-token", "x-api-key", "x-auth-token",
	"x-csrf-token", "x-goog-api-key", "x-refresh-token", "x-xsrf-token",
}

// The list is the shared contract (every SDK and intake drop the same 14).
// It is read-only from outside: a copy is handed out, so no importer can
// weaken it or race the request path that reads it (S4).
func TestSensitiveHeaderNamesIsASortedCopy(t *testing.T) {
	names := SensitiveHeaderNames()
	if !sort.StringsAreSorted(names) || len(names) != len(wantSensitive) {
		t.Fatalf("names %v", names)
	}
	for i, n := range wantSensitive {
		if names[i] != n {
			t.Fatalf("names %v", names)
		}
	}
	names[0] = "x-harmless"
	if !IsSensitiveHeader("API-Key") || IsSensitiveHeader("x-harmless") {
		t.Fatal("changing the returned slice changed the list")
	}
}
