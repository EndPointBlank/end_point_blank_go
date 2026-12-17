// Package logctx marks the contexts the SDK logs its own diagnostics with,
// so the SDK's slog Handler never reports them back to EndPointBlank.
package logctx

import "context"

type key struct{}

var marked = context.WithValue(context.Background(), key{}, true)

// Context is the context every SDK diagnostic is logged with.
func Context() context.Context { return marked }

// IsInternal reports whether ctx carries the SDK's marker.
func IsInternal(ctx context.Context) bool {
	return ctx != nil && ctx.Value(key{}) != nil
}
