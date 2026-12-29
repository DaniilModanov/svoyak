// Package randhex makes random identifiers and secrets.
package randhex

import (
	"crypto/rand"
	"encoding/hex"
)

// String returns n random bytes from crypto/rand as 2n hex characters.
// crypto/rand.Read never fails since Go 1.24 (it crashes the program instead),
// so there is no error to return.
func String(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
