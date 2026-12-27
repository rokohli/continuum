package core

import (
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"

	"golang.org/x/crypto/argon2"
)

// RandomToken returns a 43-character URL-safe random bearer/session token.
func RandomToken() string { return base64.RawURLEncoding.EncodeToString(RandBytes(32)) }

// RandBytes returns n cryptographically random bytes.
func RandBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// Digest returns the lowercase hex SHA-256 digest of b.
func Digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// Seal encrypts value with AES-GCM using binding as domain-separated AAD.
func Seal(key cipher.AEAD, value []byte, binding string) []byte {
	nonce := RandBytes(key.NonceSize())
	return key.Seal(nonce, nonce, value, []byte(binding))
}

// Unseal decrypts value sealed with Seal and verifies binding as AAD.
func Unseal(key cipher.AEAD, value []byte, binding string) ([]byte, error) {
	n := key.NonceSize()
	if len(value) < n {
		return nil, errors.New("missing credential")
	}
	return key.Open(nil, value[:n], value[n:], []byte(binding))
}

// PasswordHash derives a 32-byte Argon2id key for password authentication.
func PasswordHash(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 3, 64*1024, 2, 32)
}
