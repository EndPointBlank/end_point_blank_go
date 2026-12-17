package management

import (
	"context"
)

// Iterator walks every item of every page of a list, fetching the next page
// as it goes:
//
//	it := mgmt.IterClients(ctx, 50)
//	for it.Next() {
//		client := it.Item()
//	}
//	if err := it.Err(); err != nil { ... }
//
// A limit outside 1..100 or a bad id is reported by Err before any request.
// A server answering the same next_cursor twice stops the walk, after that
// page's items, with an ErrInvalidResponse error rather than looping
// forever. An Iterator is not safe for concurrent use.
type Iterator[T any] struct {
	ctx     context.Context
	fetch   func(context.Context, string) (*Page[T], error)
	after   string
	items   []T
	index   int
	item    T
	err     error
	pending error
	more    bool
}

func newIterator[T any](ctx context.Context, limit int, after string, fetch func(context.Context, string) (*Page[T], error)) *Iterator[T] {
	if err := checkLimit(limit); err != nil {
		return failedIterator[T](err)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return &Iterator[T]{ctx: ctx, fetch: fetch, after: after, more: true}
}

func failedIterator[T any](err error) *Iterator[T] {
	return &Iterator[T]{err: err}
}

// Next moves to the next item, fetching a page when needed. It returns false
// at the end or on an error (see Err).
func (it *Iterator[T]) Next() bool {
	if it.err != nil {
		return false
	}
	for it.index >= len(it.items) {
		if it.pending != nil {
			it.err = it.pending
			return false
		}
		if !it.more {
			return false
		}
		page, err := it.fetch(it.ctx, it.after)
		if err != nil {
			it.err = err
			return false
		}
		it.items, it.index = page.Items, 0
		switch {
		case page.NextCursor == "":
			it.more = false
		case page.NextCursor == it.after:
			// A server answering the same cursor again would loop forever;
			// stopping quietly would hide the missing rows.
			it.more = false
			it.pending = &Error{Code: CodeInvalidResponse, class: ErrInvalidResponse,
				Message: "The API answered the same next_cursor twice, so paging stopped."}
		default:
			it.after = page.NextCursor
		}
	}
	it.item = it.items[it.index]
	it.index++
	return true
}

// Item is the item Next moved to.
func (it *Iterator[T]) Item() T { return it.item }

// Err is the error that stopped the walk, or nil at its end.
func (it *Iterator[T]) Err() error { return it.err }

// Collect walks the rest of the list and returns its items. On an error it
// returns the items read so far with the error.
func (it *Iterator[T]) Collect() ([]T, error) {
	items := []T{}
	for it.Next() {
		items = append(items, it.Item())
	}
	return items, it.Err()
}
