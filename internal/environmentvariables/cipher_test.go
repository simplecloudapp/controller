package environmentvariables

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestCipherRoundTripAndRandomNonce(t *testing.T) {
	cipher := newTestCipher(t, 7)

	first, err := cipher.Encrypt("network-1", "JAVA_TOOL_OPTIONS", "-Xmx2G")
	if err != nil {
		t.Fatalf("encrypt first value: %v", err)
	}
	second, err := cipher.Encrypt("network-1", "JAVA_TOOL_OPTIONS", "-Xmx2G")
	if err != nil {
		t.Fatalf("encrypt second value: %v", err)
	}
	if first == second {
		t.Fatal("equal plaintexts produced equal ciphertexts")
	}

	plaintext, err := cipher.Decrypt("network-1", "JAVA_TOOL_OPTIONS", first)
	if err != nil {
		t.Fatalf("decrypt value: %v", err)
	}
	if plaintext != "-Xmx2G" {
		t.Fatalf("plaintext = %q, want %q", plaintext, "-Xmx2G")
	}
}

func TestCipherAcceptsEmptyValue(t *testing.T) {
	cipher := newTestCipher(t, 11)

	encrypted, err := cipher.Encrypt("network-1", "EMPTY", "")
	if err != nil {
		t.Fatalf("encrypt empty value: %v", err)
	}
	plaintext, err := cipher.Decrypt("network-1", "EMPTY", encrypted)
	if err != nil {
		t.Fatalf("decrypt empty value: %v", err)
	}
	if plaintext != "" {
		t.Fatalf("plaintext = %q, want empty", plaintext)
	}
}

func TestCipherRejectsDifferentContextAndTampering(t *testing.T) {
	cipher := newTestCipher(t, 19)
	encrypted, err := cipher.Encrypt("network-1", "TOKEN", "readable-value")
	if err != nil {
		t.Fatal(err)
	}
	tamperedEnvelope, err := base64.RawURLEncoding.DecodeString(encrypted)
	if err != nil {
		t.Fatal(err)
	}
	tamperedEnvelope[len(tamperedEnvelope)-1] ^= 1
	tampered := base64.RawURLEncoding.EncodeToString(tamperedEnvelope)

	tests := []struct {
		name      string
		networkID string
		key       string
		value     string
	}{
		{name: "different network", networkID: "network-2", key: "TOKEN", value: encrypted},
		{name: "different key", networkID: "network-1", key: "OTHER", value: encrypted},
		{name: "tampered ciphertext", networkID: "network-1", key: "TOKEN", value: tampered},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := cipher.Decrypt(tt.networkID, tt.key, tt.value); err == nil {
				t.Fatal("Decrypt() error = nil, want authentication failure")
			}
		})
	}
}

func TestNewCipherValidatesEncodedKey(t *testing.T) {
	for _, encodedKey := range []string{"not-base64", base64.StdEncoding.EncodeToString(make([]byte, 31))} {
		if _, err := NewCipher(encodedKey); err == nil {
			t.Fatalf("NewCipher(%q) error = nil", encodedKey)
		}
	}
}

func newTestCipher(t *testing.T, keyByte byte) *Cipher {
	t.Helper()
	encodedKey := base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string([]byte{keyByte}), keyBytes)))
	cipher, err := NewCipher(encodedKey)
	if err != nil {
		t.Fatalf("NewCipher(): %v", err)
	}
	return cipher
}
