package endpointblank

import (
	"context"
	"crypto/tls"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

type namedAddr string

func (a namedAddr) Network() string { return "tcp" }
func (a namedAddr) String() string  { return string(a) }

// env builds a request the way the Python tests build a WSGI environ: https,
// server api.example.com:8443, Host API.Example.com:8443.
func env(mod func(r *http.Request)) *http.Request {
	r, _ := http.NewRequest(http.MethodGet, "/", nil)
	r.TLS = &tls.ConnectionState{}
	r.Host = "API.Example.com:8443"
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, namedAddr("api.example.com:8443")))
	if mod != nil {
		mod(r)
	}
	return r
}

func plain(r *http.Request) { r.TLS = nil }

func withServer(r *http.Request, addr string) *http.Request {
	if addr == "" {
		return r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, nil))
	}
	return r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, namedAddr(addr)))
}

func check(t *testing.T, name string, got, want map[string]any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: got %v, want %v", name, got, want)
	}
}

func TestReportedBaseURL(t *testing.T) {
	check(t, "direct", ReportedBaseURL(env(nil), true), map[string]any{"scheme": "https", "host": "api.example.com", "port": 8443})

	r := withServer(env(func(r *http.Request) { r.Host = "api.example.com" }), "api.example.com:443")
	check(t, "default port omitted", ReportedBaseURL(r, true), map[string]any{"scheme": "https", "host": "api.example.com"})

	proxied := withServer(env(func(r *http.Request) {
		plain(r)
		r.Host = "internal.svc:8080"
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-Host", "api.example.com")
		r.Header.Set("X-Forwarded-Port", "443")
	}), "internal.svc:8080")
	check(t, "what the caller used", ReportedBaseURL(proxied, true), map[string]any{"scheme": "https", "host": "api.example.com"})
	check(t, "untrusted proxy", ReportedBaseURL(proxied, false), map[string]any{"scheme": "http", "host": "internal.svc", "port": 8080})

	r = withServer(env(func(r *http.Request) {
		plain(r)
		r.Host = "api.example.com"
		r.Header.Set("X-Forwarded-Proto", "https")
	}), "x:8080")
	check(t, "connection port omitted behind a proxy", ReportedBaseURL(r, true), map[string]any{"scheme": "https", "host": "api.example.com"})

	r = env(func(r *http.Request) {
		r.Header.Set("X-Forwarded-Proto", "https, http")
		r.Header.Set("X-Forwarded-Host", "evil.example, api.example.com")
	})
	got := ReportedBaseURL(r, true)
	if got["scheme"] != "http" || got["host"] != "api.example.com" {
		t.Errorf("last hop: %v", got)
	}

	r = env(func(r *http.Request) {
		r.Header.Add("X-Forwarded-Host", "evil.example")
		r.Header.Add("X-Forwarded-Host", "api.example.com")
	})
	if ReportedBaseURL(r, true)["host"] != "api.example.com" {
		t.Error("last hop across repeated headers")
	}

	empty, _ := http.NewRequest(http.MethodGet, "/", nil)
	empty.Host = ""
	if got := ReportedBaseURL(empty, true); len(got) != 1 || got["scheme"] != "http" {
		t.Errorf("nothing to resolve: %v", got)
	}
	if len(ReportedBaseURL(nil, true)) != 0 {
		t.Error("nil request")
	}

	r = env(func(r *http.Request) { r.Host = "api.example.com/../evil?x=1" })
	check(t, "bad host", ReportedBaseURL(r, true), map[string]any{"scheme": "https", "port": 8443})

	for _, proto := range []string{"HTTPS", "https:"} {
		r = env(func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", proto) })
		if ReportedBaseURL(r, true)["scheme"] != "https" {
			t.Errorf("scheme %q", proto)
		}
	}
	r = env(func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https::") })
	if _, ok := ReportedBaseURL(r, true)["scheme"]; ok {
		// https:: is not a scheme, so the connection is still the evidence.
		if ReportedBaseURL(r, true)["scheme"] != "https" {
			t.Error("https:: accepted")
		}
	}

	r = env(func(r *http.Request) { r.Host = "[2001:DB8::1]:8443" })
	check(t, "ipv6", ReportedBaseURL(r, true), map[string]any{"scheme": "https", "host": "[2001:db8::1]", "port": 8443})

	r = env(func(r *http.Request) {
		r.Header.Set("X-Forwarded-Host", "api.example.com")
		r.Header.Set("X-Forwarded-Port", "443")
	})
	check(t, "only host and port forwarded", ReportedBaseURL(r, true), map[string]any{"host": "api.example.com"})

	r = withServer(env(func(r *http.Request) {
		r.Host = "api.example.com:9000"
		r.Header.Set("X-Forwarded-Port", "not-a-port")
	}), "x:8080")
	check(t, "malformed forwarded port", ReportedBaseURL(r, true), map[string]any{"scheme": "https", "host": "api.example.com", "port": 9000})

	r = withServer(env(func(r *http.Request) {
		r.Header.Set("X-Forwarded-Proto", "not a scheme")
		r.Header.Set("X-Forwarded-Host", "api.example.com")
	}), "x:443")
	check(t, "malformed forwarded proto", ReportedBaseURL(r, true), map[string]any{"scheme": "https", "host": "api.example.com"})

	r = env(func(r *http.Request) {
		r.Host = ""
		r.Header.Set("X-Forwarded-Host", strings.Repeat("a", 300))
	})
	r = withServer(r, "")
	check(t, "forwarded host over the DNS cap", ReportedBaseURL(r, true), map[string]any{"scheme": "https"})

	atCap, overCap := strings.Repeat("a", 253), strings.Repeat("a", 254)
	if ReportedBaseURL(env(func(r *http.Request) { r.Host = atCap }), true)["host"] != atCap {
		t.Error("at cap")
	}
	if _, ok := ReportedBaseURL(env(func(r *http.Request) { r.Host = overCap }), true)["host"]; ok {
		t.Error("over cap")
	}

	check(t, "empty Host falls through to the server", ReportedBaseURL(env(func(r *http.Request) { r.Host = "" }), true),
		map[string]any{"scheme": "https", "host": "api.example.com", "port": 8443})
	r = withServer(env(func(r *http.Request) { r.Host = "" }), "")
	check(t, "no host at all", ReportedBaseURL(r, true), map[string]any{"scheme": "https"})
}

func TestRequestHostname(t *testing.T) {
	cases := []struct {
		r    *http.Request
		want string
	}{
		{env(nil), "api.example.com"},
		{env(func(r *http.Request) { r.Host = "[2001:DB8::1]:8443" }), "[2001:db8::1]"},
		{env(func(r *http.Request) {
			r.Host = "internal.svc"
			r.Header.Set("X-Forwarded-Host", "api.example.com")
		}), "internal.svc"},
		{env(func(r *http.Request) { r.Host = "" }), "api.example.com"},
		{env(func(r *http.Request) { r.Host = "api.example.com/../evil" }), ""},
		{withServer(env(func(r *http.Request) { r.Host = strings.Repeat("a", 250) + ".example.com" }), ""), ""},
		{withServer(env(func(r *http.Request) { r.Host = "" }), ""), ""},
	}
	for i, tc := range cases {
		if got := requestHostname(tc.r); got != tc.want {
			t.Errorf("%d: %q, want %q", i, got, tc.want)
		}
	}
}

func TestSourceIP(t *testing.T) {
	r, _ := http.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "[::1]:4000"
	if sourceIP(r) != "::1" {
		t.Error(sourceIP(r))
	}
	r.Header.Set("X-Forwarded-For", " 203.0.113.9 , 10.0.0.1")
	if sourceIP(r) != "203.0.113.9" {
		t.Error(sourceIP(r))
	}
}
