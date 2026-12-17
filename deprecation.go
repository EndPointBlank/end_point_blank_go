package endpointblank

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// Deprecation response header names.
const (
	// DeprecationHeader is RFC 9745's Deprecation header, an Item
	// Structured Header Date: "@1688169599".
	DeprecationHeader = "Deprecation"
	// SunsetHeader is RFC 8594's Sunset header, an HTTP-date:
	// "Sat, 31 Dec 2018 23:59:59 GMT".
	SunsetHeader = "Sunset"
)

// DeprecationHeaders turns the deprecation block intake returns when
// authorizing a deprecated version (deprecated_at, sunset_at) into the
// Deprecation and Sunset header values. A missing or unusable timestamp is
// worth no header; the result is empty when there is nothing to say.
// Timestamps must be strings (or time.Time): a number is never read as a
// Unix time, since that would turn nonsense into a plausible header.
func DeprecationHeaders(block map[string]any) map[string]string {
	headers := map[string]string{}
	if block == nil {
		return headers
	}
	if t, ok := deprecationTime(block["deprecated_at"]); ok {
		headers[DeprecationHeader] = fmt.Sprintf("@%d", t.Unix())
	}
	if t, ok := deprecationTime(block["sunset_at"]); ok {
		// http.TimeFormat uses fixed English names and GMT, whatever the
		// locale.
		headers[SunsetHeader] = t.UTC().Format(http.TimeFormat)
	}
	return headers
}

func deprecationTime(v any) (time.Time, bool) {
	switch t := v.(type) {
	case time.Time:
		return t.UTC(), !t.IsZero()
	case string:
		if t == "" {
			return time.Time{}, false
		}
		return parseTimestamp(t)
	}
	return time.Time{}, false
}

// applyDeprecationHeaders adds the headers for block to h, leaving alone any
// the application already set: one that sets its own Sunset has said
// something more specific than the SDK knows.
func applyDeprecationHeaders(h http.Header, block map[string]any) {
	defer func() {
		if p := recover(); p != nil {
			logf(slog.LevelError, "Failed to build deprecation headers")
		}
	}()
	for name, value := range DeprecationHeaders(block) {
		if len(h.Values(name)) == 0 && !hasHeaderFold(h, name) {
			h.Set(name, value)
		}
	}
}

func hasHeaderFold(h http.Header, name string) bool {
	for k := range h {
		if strings.EqualFold(k, name) {
			return true
		}
	}
	return false
}
