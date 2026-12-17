//go:build go1.23

package management

import "iter"

// All returns the rest of the list as a range-over-func sequence (Go 1.23+):
//
//	for client, err := range mgmt.IterClients(ctx, 50).All() {
//		if err != nil { ... }
//	}
//
// A walk that stops on an error yields one last (zero value, error) pair.
func (it *Iterator[T]) All() iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		for it.Next() {
			if !yield(it.Item(), nil) {
				return
			}
		}
		if err := it.Err(); err != nil {
			var zero T
			yield(zero, err)
		}
	}
}
