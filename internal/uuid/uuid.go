// Package uuid generates random (version 4) UUIDs for the SDK's request ids
// and Idempotency-Keys, so the module needs no third-party dependency.
package uuid

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"os"
	"sync/atomic"
	"time"
)

// randRead is crypto/rand.Read; tests replace it.
var randRead = rand.Read

var fallbackCounter atomic.Uint64

// New returns a random RFC 4122 version 4 UUID in its canonical
// 8-4-4-4-12 lowercase hex form.
func New() string {
	var b [16]byte
	if _, err := randRead(b[:]); err != nil {
		// crypto/rand does not fail on supported platforms; if it ever
		// does, a request id is not worth crashing the host application.
		// Fall back to an id unique within the process (time, process id
		// and a counter), still shaped as a version 4 UUID. It is not
		// unpredictable, so New is not used for secrets.
		binary.BigEndian.PutUint64(b[0:8], uint64(time.Now().UnixNano()))
		binary.BigEndian.PutUint64(b[8:16], uint64(os.Getpid())<<40^fallbackCounter.Add(1))
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// IsV4 reports whether s is a canonical version 4 UUID.
func IsV4(s string) bool {
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return false
	}
	for i, c := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			continue
		}
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return s[14] == '4' && (s[19] == '8' || s[19] == '9' || s[19] == 'a' || s[19] == 'b')
}
