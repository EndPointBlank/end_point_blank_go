//go:build go1.23

package management

import (
	"errors"
	"testing"
)

func TestAllRangesOverEveryItemThenTheError(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/clients",
		jsonReply(200, map[string]any{"data": []any{map[string]any{"id": "c1"}}, "next_cursor": "n"}),
		jsonReply(500, errorBody("internal_server_error", "boom", nil)))
	var ids []string
	var last error
	for client, err := range h.client.IterClients(ctx(), 0).All() {
		if err != nil {
			last = err
			break
		}
		ids = append(ids, client.ID)
	}
	if len(ids) != 1 || ids[0] != "c1" || !errors.Is(last, ErrServer) {
		t.Fatal(ids, last)
	}
}

func TestAllStopsWhenTheLoopBreaks(t *testing.T) {
	h := newHarness(t)
	h.api.on("GET", "/clients", jsonReply(200, map[string]any{"data": []any{map[string]any{"id": "c1"}, map[string]any{"id": "c2"}}, "next_cursor": "n"}))
	for range h.client.IterClients(ctx(), 0).All() {
		break
	}
	if len(h.api.requests()) != 1 {
		t.Fatal(len(h.api.requests()))
	}
}
