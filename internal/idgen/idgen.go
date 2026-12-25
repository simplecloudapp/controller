// Package idgen generates random identifiers, readable names, and credentials.
package idgen

import (
	cryptorand "crypto/rand"
	"fmt"
	"io"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

var (
	adjectives = []string{
		"autumn", "blazing", "blossom", "bright", "calm", "cheerful", "crisp",
		"dazzling", "elegant", "emerald", "fierce", "gentle", "golden", "graceful",
		"happy", "icy", "jade", "kind", "lively", "misty", "noble", "peaceful",
		"quiet", "radiant", "serene", "swift", "tender", "vibrant", "warm", "wild",
		"azure", "bronze", "coral", "crimson", "crystal", "dawn", "dusk", "flame",
		"frost", "ivory", "lunar", "ocean", "pearl", "ruby", "silver", "storm",
		"sunset", "thunder", "twilight", "velvet", "whisper", "zephyr",
	}

	nouns = []string{
		"brook", "castle", "cloud", "creek", "field", "forest", "garden", "hill",
		"house", "lake", "meadow", "mountain", "ocean", "pond", "river", "stone",
		"stream", "tree", "valley", "wave", "wind", "wood", "bridge", "cave",
		"cliff", "desert", "dune", "falls", "glen", "grove", "harbor", "island",
		"marsh", "peak", "plain", "ridge", "shore", "spring", "summit", "trail",
		"canyon", "delta", "fjord", "glacier", "lagoon", "oasis", "plateau",
		"prairie", "reef", "tundra", "volcano", "waterfall", "wilderness",
	}

	lowercase = "abcdefghijklmnopqrstuvwxyz"
	uppercase = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	digits    = "0123456789"
	symbols   = "!@#$%^&*()_+-=[]{}|;:,.<>?"

	defaultGenerator = New(cryptorand.Reader)
)

// Generator creates identifiers and credentials from an entropy source.
type Generator struct {
	source     io.Reader
	now        func() time.Time
	timeMu     sync.Mutex
	lastV7Time int64
}

// New creates a Generator backed by source.
func New(source io.Reader) *Generator {
	return NewWithTimeSource(source, time.Now)
}

// NewWithTimeSource creates a Generator backed by source and now. It is
// intended for deterministic scenarios that need repeatable UUIDv7 values.
func NewWithTimeSource(source io.Reader, now func() time.Time) *Generator {
	if now == nil {
		now = time.Now
	}
	return &Generator{
		source: source,
		now:    now,
	}
}

// NewCrypto creates a Generator backed by the operating system's
// cryptographically secure random source.
func NewCrypto() *Generator {
	return New(cryptorand.Reader)
}

// UUIDv7 generates a version 7 UUID.
func (g *Generator) UUIDv7() (string, error) {
	var id uuid.UUID
	if _, err := io.ReadFull(g.source, id[:]); err != nil {
		return "", fmt.Errorf("failed to generate UUID v7: %w", err)
	}

	milliseconds, sequence := g.nextV7Time()
	id[0] = byte(milliseconds >> 40)
	id[1] = byte(milliseconds >> 32)
	id[2] = byte(milliseconds >> 24)
	id[3] = byte(milliseconds >> 16)
	id[4] = byte(milliseconds >> 8)
	id[5] = byte(milliseconds)
	id[6] = 0x70 | byte(sequence>>8)&0x0f
	id[7] = byte(sequence)
	id[8] = id[8]&0x3f | 0x80

	return id.String(), nil
}

func (g *Generator) nextV7Time() (milliseconds, sequence int64) {
	const nanosecondsPerMillisecond = int64(time.Millisecond)

	g.timeMu.Lock()
	defer g.timeMu.Unlock()

	nanoseconds := g.now().UnixNano()
	milliseconds = nanoseconds / nanosecondsPerMillisecond
	sequence = (nanoseconds - milliseconds*nanosecondsPerMillisecond) >> 8

	value := milliseconds<<12 + sequence
	if value <= g.lastV7Time {
		value = g.lastV7Time + 1
		milliseconds = value >> 12
		sequence = value & 0xfff
	}
	g.lastV7Time = value

	return milliseconds, sequence
}

// ReadableName generates a human-readable identifier.
func (g *Generator) ReadableName() (string, error) {
	adjective, err := g.randomChoice(adjectives)
	if err != nil {
		return "", fmt.Errorf("failed to select adjective: %w", err)
	}

	noun, err := g.randomChoice(nouns)
	if err != nil {
		return "", fmt.Errorf("failed to select noun: %w", err)
	}

	num, err := g.randomNumber(100, 999)
	if err != nil {
		return "", fmt.Errorf("failed to generate random number: %w", err)
	}

	return fmt.Sprintf("%s-%s-%d", adjective, noun, num), nil
}

// ReadableNameWithRange generates a human-readable identifier with a numeric
// suffix in the inclusive range.
func (g *Generator) ReadableNameWithRange(minNum, maxNum int) (string, error) {
	if minNum > maxNum {
		return "", fmt.Errorf("minNum (%d) cannot be greater than maxNum (%d)", minNum, maxNum)
	}

	adjective, err := g.randomChoice(adjectives)
	if err != nil {
		return "", fmt.Errorf("failed to select adjective: %w", err)
	}

	noun, err := g.randomChoice(nouns)
	if err != nil {
		return "", fmt.Errorf("failed to select noun: %w", err)
	}

	num, err := g.randomNumber(minNum, maxNum)
	if err != nil {
		return "", fmt.Errorf("failed to generate random number: %w", err)
	}

	return fmt.Sprintf("%s-%s-%d", adjective, noun, num), nil
}

// CombinedID generates a UUID and human-readable identifier.
func (g *Generator) CombinedID() (uuid string, readableName string, err error) {
	uuid, err = g.UUIDv7()
	if err != nil {
		return "", "", err
	}

	readableName, err = g.ReadableName()
	if err != nil {
		return "", "", err
	}

	return uuid, readableName, nil
}

// ShortUUID generates the first eight hexadecimal characters of a UUIDv7.
func (g *Generator) ShortUUID() (string, error) {
	fullUUID, err := g.UUIDv7()
	if err != nil {
		return "", err
	}

	shortID := strings.ReplaceAll(fullUUID, "-", "")[:8]
	return shortID, nil
}

// Password generates a password from the full supported character set.
func (g *Generator) Password(length int) (string, error) {
	if length < 4 {
		return "", fmt.Errorf("password length must be at least 4")
	}

	charset := lowercase + uppercase + digits + symbols
	password := make([]byte, length)

	for i := 0; i < length; i++ {
		n, err := cryptorand.Int(g.source, big.NewInt(int64(len(charset))))
		if err != nil {
			return "", fmt.Errorf("failed to generate random character: %w", err)
		}
		password[i] = charset[n.Int64()]
	}

	return string(password), nil
}

// PasswordWithoutSymbols generates an alphanumeric password.
func (g *Generator) PasswordWithoutSymbols(length int) (string, error) {
	if length < 4 {
		return "", fmt.Errorf("password length must be at least 4")
	}

	charset := lowercase + uppercase + digits
	password := make([]byte, length)

	for i := 0; i < length; i++ {
		n, err := cryptorand.Int(g.source, big.NewInt(int64(len(charset))))
		if err != nil {
			return "", fmt.Errorf("failed to generate random character: %w", err)
		}
		password[i] = charset[n.Int64()]
	}

	return string(password), nil
}

// SecurePassword generates a password containing every supported character
// category.
func (g *Generator) SecurePassword(length int) (string, error) {
	if length < 8 {
		return "", fmt.Errorf("secure password length must be at least 8")
	}

	password := make([]byte, length)

	password[0] = lowercase[g.mustRandomInt(len(lowercase))]
	password[1] = uppercase[g.mustRandomInt(len(uppercase))]
	password[2] = digits[g.mustRandomInt(len(digits))]
	password[3] = symbols[g.mustRandomInt(len(symbols))]

	charset := lowercase + uppercase + digits + symbols
	for i := 4; i < length; i++ {
		password[i] = charset[g.mustRandomInt(len(charset))]
	}

	for i := len(password) - 1; i > 0; i-- {
		j := g.mustRandomInt(i + 1)
		password[i], password[j] = password[j], password[i]
	}

	return string(password), nil
}

func (g *Generator) mustRandomInt(maxExclusive int) int {
	n, err := cryptorand.Int(g.source, big.NewInt(int64(maxExclusive)))
	if err != nil {
		panic(err)
	}
	return int(n.Int64())
}

func (g *Generator) randomChoice(choices []string) (string, error) {
	if len(choices) == 0 {
		return "", fmt.Errorf("choices slice is empty")
	}

	n, err := cryptorand.Int(g.source, big.NewInt(int64(len(choices))))
	if err != nil {
		return "", err
	}

	return choices[n.Int64()], nil
}

func (g *Generator) randomNumber(minValue, maxValue int) (int, error) {
	if minValue > maxValue {
		return 0, fmt.Errorf("min (%d) cannot be greater than max (%d)", minValue, maxValue)
	}

	diff := maxValue - minValue + 1
	n, err := cryptorand.Int(g.source, big.NewInt(int64(diff)))
	if err != nil {
		return 0, err
	}

	return minValue + int(n.Int64()), nil
}

// UUIDv7 generates a version 7 UUID using cryptographic randomness.
func UUIDv7() (string, error) {
	return defaultGenerator.UUIDv7()
}

// ReadableName generates a human-readable identifier using cryptographic
// randomness.
func ReadableName() (string, error) {
	return defaultGenerator.ReadableName()
}

// ReadableNameWithRange generates a human-readable identifier with a numeric
// suffix in the inclusive range using cryptographic randomness.
func ReadableNameWithRange(minNum, maxNum int) (string, error) {
	return defaultGenerator.ReadableNameWithRange(minNum, maxNum)
}

// CombinedID generates a UUID and human-readable identifier using
// cryptographic randomness.
func CombinedID() (uuid string, readableName string, err error) {
	return defaultGenerator.CombinedID()
}

// ShortUUID generates a shortened UUID using cryptographic randomness.
func ShortUUID() (string, error) {
	return defaultGenerator.ShortUUID()
}

// Password generates a password using cryptographic randomness.
func Password(length int) (string, error) {
	return defaultGenerator.Password(length)
}

// PasswordWithoutSymbols generates an alphanumeric password using
// cryptographic randomness.
func PasswordWithoutSymbols(length int) (string, error) {
	return defaultGenerator.PasswordWithoutSymbols(length)
}

// SecurePassword generates a password containing every supported character
// category using cryptographic randomness.
func SecurePassword(length int) (string, error) {
	return defaultGenerator.SecurePassword(length)
}
