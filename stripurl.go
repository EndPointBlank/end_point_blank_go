package endpointblank

import (
	"net/url"
	"strconv"
	"strings"
)

var defaultPorts = map[string]int{"http": 80, "https": 443}

// StripURL reduces value to scheme, host (IPv6 in brackets), port when it is
// not the scheme's default, and path, and reports whether it could.
//
// The URL passed to AuthorizationHeader is the caller's, and its userinfo,
// query or fragment can carry a secret. intake needs none of them (it refuses
// a URL carrying any of them, even an empty "?" or "#"), so they are removed
// before the URL reaches the token request, a cache or failure key, a log line
// or an error. Scheme and host are lowercased and an empty or default port is
// dropped, so HTTPS://API.Example.com:443/orders becomes
// https://api.example.com/orders; the path keeps the caller's spelling.
//
// Only http and https are accepted. A value that does not parse, has no host,
// or has a port that is not a number in 1..65535 is refused. Surrounding
// whitespace is trimmed.
func StripURL(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", false
	}
	u, err := url.Parse(value)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	def, ok := defaultPorts[scheme]
	if !ok || u.Opaque != "" {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", false
	}
	port := 0
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return "", false
		}
		port = n
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != 0 && port != def {
		host += ":" + strconv.Itoa(port)
	}
	return scheme + "://" + host + rawPath(value), true
}

// rawPath is the path exactly as written: whatever follows the authority, up
// to the first "?" or "#". Taken from the string rather than url.URL so the
// caller's percent-encoding is kept as it was.
func rawPath(value string) string {
	rest := value
	if i := strings.Index(rest, "//"); i >= 0 {
		rest = rest[i+2:]
	}
	end := strings.IndexAny(rest, "/?#")
	if end < 0 || rest[end] != '/' {
		return ""
	}
	path := rest[end:]
	if q := strings.IndexAny(path, "?#"); q >= 0 {
		path = path[:q]
	}
	return path
}
