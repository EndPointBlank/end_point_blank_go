package endpointblank

import "testing"

func TestStripURL(t *testing.T) {
	cases := map[string]string{
		"https://api.example.com/orders":          "https://api.example.com/orders",
		"HTTPS://API.Example.com:443/orders":      "https://api.example.com/orders",
		"http://h:80/x":                           "http://h/x",
		"https://h:/x":                            "https://h/x",
		"https://h:8443/x":                        "https://h:8443/x",
		"https://user:pass@h/x?token=secret#frag": "https://h/x",
		"https://h/x?":                            "https://h/x",
		"https://h/x#":                            "https://h/x",
		"https://h":                               "https://h",
		"https://h?q=1":                           "https://h",
		"  https://h/x  ":                         "https://h/x",
		"https://[2001:DB8::1]:8443/v1":           "https://[2001:db8::1]:8443/v1",
		"https://h/Orders/%2Fkeep":                "https://h/Orders/%2Fkeep",

		"https://api.example.com/orders/widgets/42?page=2": "https://api.example.com/orders/widgets/42",
	}
	for in, want := range cases {
		got, ok := StripURL(in)
		if !ok || got != want {
			t.Errorf("StripURL(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "   ", "ftp://h/x", "ws://h", "file:///etc/passwd", "mailto:a@b", "https:///x",
		"https://h:0/x", "https://h:65536/x", "https://h:abc/x", "/relative", "h/x", "https:h"} {
		if got, ok := StripURL(bad); ok {
			t.Errorf("StripURL(%q) = %q, want refusal", bad, got)
		}
	}
}
