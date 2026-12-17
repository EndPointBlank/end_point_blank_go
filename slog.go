package endpointblank

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"reflect"
	"time"
)

// SlogHandlerOptions configures NewSlogHandler.
type SlogHandlerOptions struct {
	// Level is the minimum level sent to EndPointBlank (default
	// slog.LevelInfo).
	Level slog.Leveler
	// Next, when set, also receives every record (subject to its own
	// Enabled), so the handler can sit in front of your existing one.
	//
	// Pass a concrete handler, such as slog.NewTextHandler(os.Stderr, nil).
	// slog.Default().Handler(), before any slog.SetDefault, is stdlib's
	// handler, which writes through the log package; once the SlogHandler is
	// installed with slog.SetDefault, the log package writes back into it, and
	// the loop would deadlock the first goroutine that logs. NewSlogHandler
	// therefore replaces that handler with a slog.TextHandler at Info level,
	// writing to the log package's output as it is when NewSlogHandler is
	// called (os.Stderr unless log.SetOutput changed it). Attributes added to
	// it with Logger.With before then are not kept.
	Next slog.Handler
}

// SlogHandler is a slog.Handler that sends log records to EndPointBlank (see
// Log). Levels map to EndPointBlank's: below Warn is "info", below Error is
// "warn", below Error+4 is "error", and anything higher is "fatal".
// Attributes become the entry's data, nested by group. Pass the request's
// context (logger.InfoContext(r.Context(), ...)) so the entry is correlated
// with the request and names its caller.
//
// The SDK's own diagnostics are never sent through it, so it is safe to
// install as slog's default handler. In LogDirect mode (the default) every
// record at or above Level is a synchronous POST on the logging goroutine;
// configure LogDelayed in a server.
type SlogHandler struct {
	level  slog.Leveler
	next   slog.Handler
	attrs  []groupedAttr
	groups []string
}

type groupedAttr struct {
	groups []string
	attr   slog.Attr
}

// NewSlogHandler returns a handler sending records to EndPointBlank.
func NewSlogHandler(opts *SlogHandlerOptions) *SlogHandler {
	h := &SlogHandler{level: slog.LevelInfo}
	if opts != nil {
		if opts.Level != nil {
			h.level = opts.Level
		}
		h.next = opts.Next
		if isStdDefaultHandler(h.next) {
			h.next = slog.NewTextHandler(log.Writer(), &slog.HandlerOptions{Level: slog.LevelInfo})
		}
	}
	return h
}

// isStdDefaultHandler reports whether h is the handler slog.Default() has
// until slog.SetDefault is called (an unexported stdlib type). It writes
// through the log package, which slog.SetDefault redirects into the new
// default handler: as Next of that handler it would loop.
func isStdDefaultHandler(h slog.Handler) bool {
	return h != nil && reflect.TypeOf(h).String() == "*slog.defaultHandler"
}

func (h *SlogHandler) sends(ctx context.Context, level slog.Level) bool {
	return !isInternal(ctx) && level >= h.level.Level()
}

// Enabled implements slog.Handler.
func (h *SlogHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.sends(ctx, level) || (h.next != nil && h.next.Enabled(ctx, level))
}

// Handle implements slog.Handler.
func (h *SlogHandler) Handle(ctx context.Context, rec slog.Record) error {
	if h.sends(ctx, rec.Level) {
		data := map[string]any{}
		for _, ga := range h.attrs {
			putAttr(data, ga.groups, ga.attr)
		}
		rec.Attrs(func(a slog.Attr) bool {
			putAttr(data, h.groups, a)
			return true
		})
		Log(ctx, slogLevel(rec.Level), rec.Message, data)
	}
	if h.next != nil && h.next.Enabled(ctx, rec.Level) {
		return h.next.Handle(ctx, rec)
	}
	return nil
}

// WithAttrs implements slog.Handler.
func (h *SlogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	c := h.clone()
	for _, a := range attrs {
		c.attrs = append(c.attrs, groupedAttr{groups: h.groups, attr: a})
	}
	if h.next != nil {
		c.next = h.next.WithAttrs(attrs)
	}
	return c
}

// WithGroup implements slog.Handler.
func (h *SlogHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	c := h.clone()
	c.groups = append(append([]string(nil), h.groups...), name)
	if h.next != nil {
		c.next = h.next.WithGroup(name)
	}
	return c
}

func (h *SlogHandler) clone() *SlogHandler {
	c := *h
	c.attrs = append([]groupedAttr(nil), h.attrs...)
	return &c
}

func slogLevel(l slog.Level) string {
	switch {
	case l < slog.LevelWarn:
		return LevelInfo
	case l < slog.LevelError:
		return LevelWarn
	case l < slog.LevelError+4:
		return LevelError
	}
	return LevelFatal
}

func putAttr(data map[string]any, groups []string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}
	target := data
	for _, g := range groups {
		next, ok := target[g].(map[string]any)
		if !ok {
			next = map[string]any{}
			target[g] = next
		}
		target = next
	}
	if a.Value.Kind() == slog.KindGroup {
		inner := a.Value.Group()
		if len(inner) == 0 {
			return
		}
		if a.Key == "" {
			for _, ia := range inner {
				putAttr(target, nil, ia)
			}
			return
		}
		for _, ia := range inner {
			putAttr(target, []string{a.Key}, ia)
		}
		return
	}
	target[a.Key] = slogValue(a.Value)
}

func slogValue(v slog.Value) any {
	switch v.Kind() {
	case slog.KindTime:
		return v.Time().UTC().Format(time.RFC3339Nano)
	case slog.KindDuration:
		return v.Duration().String()
	case slog.KindAny:
		x := v.Any()
		if err, ok := x.(error); ok {
			return err.Error()
		}
		if _, err := json.Marshal(x); err != nil {
			return fmt.Sprint(x)
		}
		return x
	}
	return v.Any()
}
