package secrets

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"strings"
	"testing"
)

func generateTestKey(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	// 3072 bits keeps the test fast while satisfying MinPublicKeyBits.
	privateKey, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&privateKey.PublicKey)
	if err != nil {
		t.Fatalf("marshal public key: %v", err)
	}
	pemStr := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	return privateKey, pemStr
}

func encodeTestEnvelope(publicKey *rsa.PublicKey, plaintextBytes int, version byte) string {
	envelope := make([]byte, 1+publicKey.Size()+gcmNonceSize+gcmTagSize+plaintextBytes)
	envelope[0] = version
	return base64.StdEncoding.EncodeToString(envelope)
}

func TestValidateEnvelope(t *testing.T) {
	_, pemStr := generateTestKey(t)
	publicKey, err := ParsePublicKeyPEM(pemStr)
	if err != nil {
		t.Fatalf("parse public key: %v", err)
	}

	tests := []struct {
		name        string
		envelope    string
		maxBytes    int
		wantErrPart string
	}{
		{name: "valid", envelope: encodeTestEnvelope(publicKey, 5, envelopeVersion), maxBytes: 5},
		{name: "invalid base64", envelope: "%%%", maxBytes: 5, wantErrPart: "base64"},
		{name: "missing value", envelope: encodeTestEnvelope(publicKey, 0, envelopeVersion), maxBytes: 5, wantErrPart: "secret value"},
		{name: "wrong version", envelope: encodeTestEnvelope(publicKey, 5, envelopeVersion+1), maxBytes: 5, wantErrPart: "version"},
		{name: "too large", envelope: encodeTestEnvelope(publicKey, 6, envelopeVersion), maxBytes: 5, wantErrPart: "maximum size"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateEnvelope(publicKey, tt.envelope, tt.maxBytes)
			if tt.wantErrPart == "" {
				if err != nil {
					t.Fatalf("ValidateEnvelope() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErrPart) {
				t.Fatalf("ValidateEnvelope() error = %v, want containing %q", err, tt.wantErrPart)
			}
		})
	}
}

func TestParsePublicKeyPEMRejectsWeakKeys(t *testing.T) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&privateKey.PublicKey)
	if err != nil {
		t.Fatalf("marshal public key: %v", err)
	}
	pemStr := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))

	if _, err := ParsePublicKeyPEM(pemStr); err == nil || !strings.Contains(err.Error(), "bits") {
		t.Fatalf("expected key size error, got %v", err)
	}
}

func TestParsePublicKeyPEMRejectsGarbage(t *testing.T) {
	if _, err := ParsePublicKeyPEM("not a pem"); err == nil {
		t.Fatal("expected error for invalid PEM")
	}
}

// fingerprintTestPublicKey is a fixed 3072-bit public key. Its fingerprint was
// computed outside Go with
// `openssl pkey -pubin -outform DER | shasum -a 256`, which hashes the same
// SubjectPublicKeyInfo bytes that Java's PublicKey#getEncoded returns.
const fingerprintTestPublicKey = `-----BEGIN PUBLIC KEY-----
MIIBojANBgkqhkiG9w0BAQEFAAOCAY8AMIIBigKCAYEAvN3erSawMQYCvCXlvcKn
YldYC4Vb6INq8KmOONXH3ZcoBtQpq/wD4ZJmzx0YWbphyoq/tEZLnnvf6fzD/EH+
97roI67qyzFgPt+FYlWrQk0D881UhxqIQmj5iCw00LmqEv5uXKxn5EF3kcpAx7Sz
irDdQrFADtsWWcqLW54EnMWWGXqmLEBmDDWpXVonFPeASztetFokoHR/0l+jmx9d
agx8ZvKcbzuI/A5qJWbepSy+nqgj1Y3r6utl7XbliZDxJCYjtjOVRNFoKgxPdU/0
eNMrf4SohHr6N5zPPXUN5R5kmgixmmV7Eb/Y+6VKy8QYbO4ZkEiCmzNG7S124HIw
UmkoMpQGt50MDkrHT8p/8aUbo7JOunkijh3mvjw6eX2AzsxlMdJJcewaBOPVwURF
uUglol+pR8Beg9R1qW2ewVkAWCaCruhjYgmnRP0yFatO6eXYRKfa7YGJSyyu9cIX
XL3EgorIPNx4m+D1V8wqFP8Jy/uYAXJOWi4bZWueclK7AgMBAAE=
-----END PUBLIC KEY-----`

func TestFingerprintMatchesTheSHA256OfTheEncodedPublicKey(t *testing.T) {
	publicKey, err := ParsePublicKeyPEM(fingerprintTestPublicKey)
	if err != nil {
		t.Fatalf("parse public key: %v", err)
	}

	fingerprint, err := Fingerprint(publicKey)

	if err != nil {
		t.Fatalf("fingerprint: %v", err)
	}
	const want = "e7242a1eba2f43b4b8eb04adbcb9005e27e91ad730be50445fa25e2701998b1b"
	if fingerprint != want {
		t.Fatalf("fingerprint = %q, want %q", fingerprint, want)
	}
}
