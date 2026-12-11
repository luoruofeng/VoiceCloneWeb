package domain

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"
)

const ulidAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewID returns a lexicographically sortable ULID string (26 chars).
// ULIDs keep index locality for time-ordered primary keys.
func NewID() string {
	var entropy [10]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		panic("domain: crypto/rand unavailable: " + err.Error())
	}
	return newULID(time.Now(), entropy)
}

func newULID(t time.Time, entropy [10]byte) string {
	ms := uint64(t.UnixMilli())
	return encodeUint(ms, 10) + encodeBits(entropy[:])
}

func encodeUint(v uint64, chars int) string {
	out := make([]byte, chars)
	for i := chars - 1; i >= 0; i-- {
		out[i] = ulidAlphabet[v&31]
		v >>= 5
	}
	return string(out)
}

func encodeBits(src []byte) string {
	out := make([]byte, 0, len(src)*8/5+1)
	var acc uint64
	var n uint
	for _, b := range src {
		acc = acc<<8 | uint64(b)
		n += 8
		for n >= 5 {
			n -= 5
			out = append(out, ulidAlphabet[(acc>>n)&31])
		}
	}
	if n > 0 {
		out = append(out, ulidAlphabet[(acc<<(5-n))&31])
	}
	return string(out)
}

// NewToken returns a hex encoded 256-bit random token, used for callback secrets
// and ownership verification challenges.
func NewToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("domain: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// NewShortToken returns a shorter random token for verification challenges.
func NewShortToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("domain: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// Mask returns a stable, non-reversible looking prefix used in logs so that
// identifiers stay traceable without exposing the full value.
func Mask(s string) string {
	if len(s) <= 8 {
		return strings.Repeat("*", len(s))
	}
	return s[:8] + "…"
}
