package networkpassword

import (
	"crypto/sha256"
)

// Hash returns the SHA-256 that a network password is stored and checked by.
// The controller generates every network password as 32 random characters,
// so a fast hash protects it as well as a slow one would.
func Hash(password string) []byte {
	sum := sha256.Sum256([]byte(password))
	return sum[:]
}
