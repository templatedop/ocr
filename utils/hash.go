// utils/hash.go
package utils

import (
	"crypto/sha256"
	"encoding/hex"
)

func HashValue(data string) string {
	h := sha256.Sum256([]byte(data))
	return hex.EncodeToString(h[:])
}
