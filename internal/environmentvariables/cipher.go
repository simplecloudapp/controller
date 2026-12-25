// Package environmentvariables encrypts network environment-variable values at rest.
package environmentvariables

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
)

const (
	envelopeVersion byte = 1
	keyBytes        int  = 32
)

// Cipher encrypts and decrypts environment-variable values with AES-256-GCM.
// Ciphertexts are authenticated against their network ID and variable key so
// moving a database value to a different row makes decryption fail.
type Cipher struct {
	aead       cipher.AEAD
	randomness io.Reader
}

// NewCipher constructs a cipher from a base64-encoded 32-byte key.
func NewCipher(encodedKey string) (*Cipher, error) {
	key, err := base64.StdEncoding.DecodeString(encodedKey)
	if err != nil {
		return nil, fmt.Errorf("decode base64 key: %w", err)
	}
	if len(key) != keyBytes {
		return nil, fmt.Errorf("encryption key must decode to exactly %d bytes", keyBytes)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create AES cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create GCM cipher: %w", err)
	}

	return &Cipher{aead: aead, randomness: rand.Reader}, nil
}

// Encrypt returns a versioned, base64-encoded ciphertext for value.
func (c *Cipher) Encrypt(networkID, key, value string) (string, error) {
	if c == nil || c.aead == nil || c.randomness == nil {
		return "", errors.New("environment-variable cipher is not configured")
	}

	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(c.randomness, nonce); err != nil {
		return "", fmt.Errorf("generate encryption nonce: %w", err)
	}

	envelope := make([]byte, 1, 1+len(nonce)+len(value)+c.aead.Overhead())
	envelope[0] = envelopeVersion
	envelope = append(envelope, nonce...)
	envelope = c.aead.Seal(envelope, nonce, []byte(value), associatedData(networkID, key))
	return base64.RawURLEncoding.EncodeToString(envelope), nil
}

// Decrypt authenticates and decrypts a value produced by Encrypt.
func (c *Cipher) Decrypt(networkID, key, encryptedValue string) (string, error) {
	if c == nil || c.aead == nil {
		return "", errors.New("environment-variable cipher is not configured")
	}

	envelope, err := base64.RawURLEncoding.DecodeString(encryptedValue)
	if err != nil {
		return "", fmt.Errorf("decode encrypted value: %w", err)
	}
	minimumLength := 1 + c.aead.NonceSize() + c.aead.Overhead()
	if len(envelope) < minimumLength {
		return "", errors.New("encrypted value is truncated")
	}
	if envelope[0] != envelopeVersion {
		return "", fmt.Errorf("unsupported encrypted value version %d", envelope[0])
	}

	nonceEnd := 1 + c.aead.NonceSize()
	nonce := envelope[1:nonceEnd]
	plaintext, err := c.aead.Open(nil, nonce, envelope[nonceEnd:], associatedData(networkID, key))
	if err != nil {
		return "", errors.New("encrypted value authentication failed")
	}
	return string(plaintext), nil
}

func associatedData(networkID, key string) []byte {
	data := make([]byte, 0, len(networkID)+1+len(key))
	data = append(data, networkID...)
	data = append(data, 0)
	return append(data, key...)
}
