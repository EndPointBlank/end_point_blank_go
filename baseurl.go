package endpointblank

import (
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

var (
	hostnamePattern = regexp.MustCompile(`\A[a-z0-9._-]+\z`)
	ipv6Pattern     = regexp.MustCompile(`\A\[[0-9a-f:.]+\]\z`)
	schemePattern   = regexp.MustCompile(`\A[a-z][a-z0-9+.-]{0,31}\z`)
	digitsPattern   = regexp.MustCompile(`\A[0-9]+\z`)
)

const maxHostBytes = 253

// ReportedBaseURL resolves the base URL the caller used, as the scheme, host
// and port fields every request record carries. A field that cannot be
// resolved is absent, never empty, so the receiver can tell "not reported"
// from "empty".
//
// With trustProxyHeaders, X-Forwarded-Proto, -Host and -Port are honored,
// reading the last comma-separated hop (a proxy that appends writes its own
// observation last). A forwarded header that is blank or malformed counts as
// absent. Only a valid X-Forwarded-Proto or -Port marks the request as
// proxied, which stops the connection's own scheme and port being used; the
// host is resolved on its own track. A port equal to the scheme's default is
// omitted, and no port is reported without a scheme. Every EndPointBlank SDK
// resolves these the same way.
func ReportedBaseURL(r *http.Request, trustProxyHeaders bool) map[string]any {
	resolved := map[string]any{}
	if r == nil {
		return resolved
	}
	var fwdProto, fwdHost, fwdPort string
	if trustProxyHeaders {
		fwdProto = lastHop(r.Header.Values("X-Forwarded-Proto"))
		fwdHost = lastHop(r.Header.Values("X-Forwarded-Host"))
		fwdPort = lastHop(r.Header.Values("X-Forwarded-Port"))
	}

	forwardedScheme := cleanScheme(fwdProto)
	fwdHostPart, fwdAuthorityPort := splitAuthority(fwdHost)
	forwardedHost := cleanHost(fwdHostPart)
	forwardedPort := validPort(fwdPort)

	proxied := forwardedScheme != "" || forwardedPort != 0

	scheme := forwardedScheme
	if scheme == "" && !proxied {
		connScheme := "http"
		if r.TLS != nil {
			connScheme = "https"
		}
		scheme = cleanScheme(connScheme)
	}

	var host, authorityPort string
	if forwardedHost != "" {
		host, authorityPort = forwardedHost, fwdAuthorityPort
	} else {
		var part string
		part, authorityPort = splitAuthority(hostAuthority(r))
		host = cleanHost(part)
	}

	port := 0
	if scheme != "" {
		candidate := ""
		switch {
		case forwardedPort != 0:
			candidate = strconv.Itoa(forwardedPort)
		case authorityPort != "":
			candidate = authorityPort
		case !proxied:
			_, candidate = serverAddr(r)
		}
		port = validPort(candidate)
		if defaultPorts[scheme] == port {
			port = 0
		}
	}

	if scheme != "" {
		resolved["scheme"] = scheme
	}
	if host != "" {
		resolved["host"] = host
	}
	if port != 0 {
		resolved["port"] = port
	}
	return resolved
}

// requestHostname is the hostname alone, for the authorize call's
// target_hostname. It reads the Host header only (else the server's own
// address), never the forwarded chain, whatever trust_proxy_headers says:
// intake resolves an application environment from it, and a value matching no
// registered row is a hard refusal, so this takes the one view of the host
// that a proxy the deployment does not control cannot change.
func requestHostname(r *http.Request) string {
	part, _ := splitAuthority(hostAuthority(r))
	return cleanHost(part)
}

func lastHop(values []string) string {
	hop := ""
	for _, v := range values {
		for _, h := range strings.Split(v, ",") {
			if h = strings.TrimSpace(h); h != "" {
				hop = h
			}
		}
	}
	return hop
}

// hostAuthority is the Host header, else the server's own address. An empty
// Host header says nothing about which host was meant, so it is treated as
// absent.
func hostAuthority(r *http.Request) string {
	if r.Host != "" {
		return r.Host
	}
	host, _ := serverAddr(r)
	return host
}

// serverAddr is the local address the request arrived on (WSGI's
// SERVER_NAME and SERVER_PORT), when the server recorded it.
func serverAddr(r *http.Request) (host, port string) {
	addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok || addr == nil {
		return "", ""
	}
	h, p, err := net.SplitHostPort(addr.String())
	if err != nil {
		return "", ""
	}
	if strings.Contains(h, ":") {
		h = "[" + h + "]"
	}
	return h, p
}

func splitAuthority(value string) (host, port string) {
	authority := strings.TrimSpace(value)
	if authority == "" {
		return "", ""
	}
	if strings.HasPrefix(authority, "[") {
		end := strings.Index(authority, "]")
		if end < 0 {
			return "", ""
		}
		rest := authority[end+1:]
		if strings.HasPrefix(rest, ":") {
			return authority[:end+1], rest[1:]
		}
		return authority[:end+1], ""
	}
	if strings.Count(authority, ":") == 1 {
		h, p, _ := strings.Cut(authority, ":")
		return h, p
	}
	return authority, ""
}

// cleanScheme lowercases and drops one trailing colon, so "HTTPS" and
// "https:" both report as "https".
func cleanScheme(value string) string {
	scheme := strings.ToLower(strings.TrimSpace(value))
	scheme = strings.TrimSuffix(scheme, ":")
	if !schemePattern.MatchString(scheme) {
		return ""
	}
	return scheme
}

func cleanHost(value string) string {
	host := strings.ToLower(strings.TrimSpace(value))
	if host == "" || !(hostnamePattern.MatchString(host) || ipv6Pattern.MatchString(host)) {
		return ""
	}
	if len(host) > maxHostBytes {
		return ""
	}
	return host
}

func validPort(value string) int {
	raw := strings.TrimSpace(value)
	if !digitsPattern.MatchString(raw) {
		return 0
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 {
		return 0
	}
	return port
}

// sourceIP is the client address: the first X-Forwarded-For hop where
// present, else the connection's remote address. The first hop is read even
// with WithTrustProxyHeaders(false) (Python parity), so a caller can choose
// the source_ip it reports: it is informational, never an access control.
func sourceIP(r *http.Request) string {
	if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
		first, _, _ := strings.Cut(fwd, ",")
		return strings.TrimSpace(first)
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}
