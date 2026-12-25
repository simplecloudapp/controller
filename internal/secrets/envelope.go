// Package secrets validates keys and encrypted envelopes for the network secret store.
//
// Clients encrypt secret values with a hybrid envelope scheme against the
// network's shared public key (RSA, registered by a serverhost). Only
// serverhosts hold the matching private key, so the controller can neither
// encrypt nor decrypt secret values.
//
// Envelope layout (v1), base64 (std) encoded:
//
//	[0]                 version byte (0x01)
//	[1 : 1+modulusSize] RSA-OAEP-SHA256 encrypted AES-256 key
//	[.. +12]            AES-GCM nonce
//	[rest]              AES-256-GCM ciphertext (incl. tag), AAD-bound
//
// Clients use AAD to bind a ciphertext to its network and secret key so envelopes
// cannot be swapped between rows by tampering with the database.
package secrets

import (
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
)

const (
	envelopeVersion = 0x01
	gcmNonceSize    = 12
	gcmTagSize      = 16

	// MinPublicKeyBits is the smallest RSA modulus accepted for a shared key.
	MinPublicKeyBits = 3072
	// MaxPublicKeyBits guards against absurd keys inflating envelope size.
	MaxPublicKeyBits = 8192
)

// ParsePublicKeyPEM parses and validates a PEM encoded (PKIX "PUBLIC KEY")
// RSA shared public key.
func ParsePublicKeyPEM(pemData string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(pemData))
	if block == nil || block.Type != "PUBLIC KEY" {
		return nil, errors.New("expected a PEM encoded PUBLIC KEY block")
	}

	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("invalid public key: %w", err)
	}

	rsaKey, ok := parsed.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("public key must be an RSA key")
	}

	bits := rsaKey.N.BitLen()
	if bits < MinPublicKeyBits || bits > MaxPublicKeyBits {
		return nil, fmt.Errorf("RSA key must be between %d and %d bits, got %d", MinPublicKeyBits, MaxPublicKeyBits, bits)
	}

	return rsaKey, nil
}

// Fingerprint returns the lowercase hex SHA-256 digest of the key's DER
// encoded SubjectPublicKeyInfo. Serverhosts compute the identical value from
// java.security.PublicKey#getEncoded.
func Fingerprint(publicKey *rsa.PublicKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(publicKey)
	if err != nil {
		return "", fmt.Errorf("marshal public key: %w", err)
	}
	digest := sha256.Sum256(der)
	return hex.EncodeToString(digest[:]), nil
}

// ValidateEnvelope verifies that an encoded envelope has the expected version
// and size for publicKey. It cannot authenticate the wrapped key, ciphertext,
// or AAD because the controller intentionally does not hold the private key.
func ValidateEnvelope(publicKey *rsa.PublicKey, envelopeB64 string, maxPlaintextBytes int) error {
	if publicKey == nil {
		return errors.New("public key is required")
	}
	if maxPlaintextBytes < 1 {
		return errors.New("maximum plaintext size must be positive")
	}

	envelope, err := base64.StdEncoding.Strict().DecodeString(envelopeB64)
	if err != nil {
		return errors.New("envelope must be standard base64")
	}

	fixedSize := 1 + publicKey.Size() + gcmNonceSize + gcmTagSize
	if len(envelope) <= fixedSize {
		return errors.New("envelope does not contain a secret value")
	}
	if len(envelope) > fixedSize+maxPlaintextBytes {
		return fmt.Errorf("secret value exceeds the maximum size of %d bytes", maxPlaintextBytes)
	}
	if envelope[0] != envelopeVersion {
		return fmt.Errorf("unsupported envelope version %d", envelope[0])
	}

	return nil
}
