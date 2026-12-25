package networkpassword

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/crypto/bcrypt"
)

const (
	testNetworkID = "123e4567-e89b-12d3-a456-426614174000"
	testKeyID     = "0f8fad5b-d9cb-469f-a165-70867728950e"
)

type validationContextKey struct{}

type recordingQuerier struct {
	passwords   []db.McNetworkPassword
	err         error
	calls       int
	contextMark string
	networkID   pgtype.UUID
}

func (q *recordingQuerier) GetActiveNetworkPasswords(
	ctx context.Context,
	networkID pgtype.UUID,
) ([]db.McNetworkPassword, error) {
	q.calls++
	q.contextMark, _ = ctx.Value(validationContextKey{}).(string)
	q.networkID = networkID
	return q.passwords, q.err
}

func TestValidatePasswordMatching(t *testing.T) {
	firstHash := Hash("first-password")
	currentHash := Hash("current-password")
	emptyHash := Hash("")

	tests := []struct {
		name       string
		credential string
		hashes     [][]byte
		wantValid  bool
		wantKeyID  string
	}{
		{
			name:       "matches first active hash",
			credential: "first-password",
			hashes:     [][]byte{firstHash, currentHash},
			wantValid:  true,
			wantKeyID:  networkPasswordTestID(0),
		},
		{
			name:       "matches later active hash during rotation",
			credential: "current-password",
			hashes:     [][]byte{firstHash, currentHash},
			wantValid:  true,
			wantKeyID:  networkPasswordTestID(1),
		},
		{
			name:       "does not match any active hash",
			credential: "unknown-password",
			hashes:     [][]byte{firstHash, currentHash},
			wantValid:  false,
		},
		{
			name:       "empty credential does not enable no-auth",
			credential: "",
			hashes:     nil,
			wantValid:  false,
		},
		{
			name:       "empty credential still matches its SHA-256",
			credential: "",
			hashes:     [][]byte{firstHash, emptyHash},
			wantValid:  true,
			wantKeyID:  networkPasswordTestID(1),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.WithValue(context.Background(), validationContextKey{}, "validation")
			queries := &recordingQuerier{
				passwords: networkPasswords(tt.hashes),
			}

			keyID, valid, err := NewChecker(queries, nil).Validate(ctx, testNetworkID, tt.credential)
			if err != nil {
				t.Fatalf("Validate() error = %v", err)
			}
			if valid != tt.wantValid {
				t.Fatalf("Validate() valid = %t, want %t", valid, tt.wantValid)
			}
			if keyID != tt.wantKeyID {
				t.Fatalf("Validate() keyID = %q, want %q", keyID, tt.wantKeyID)
			}
			if queries.calls != 1 {
				t.Fatalf("GetActiveNetworkPasswords() calls = %d, want 1", queries.calls)
			}
			if queries.contextMark != "validation" {
				t.Fatal("GetActiveNetworkPasswords() did not receive the validation context")
			}

			wantNetworkID := pgtype.UUID{Bytes: uuid.MustParse(testNetworkID), Valid: true}
			if queries.networkID != wantNetworkID {
				t.Fatalf("GetActiveNetworkPasswords() network ID = %+v, want %+v", queries.networkID, wantNetworkID)
			}
		})
	}
}

func TestValidateErrors(t *testing.T) {
	queryErr := errors.New("query failed")

	tests := []struct {
		name        string
		nilContext  bool
		networkID   string
		queries     Querier
		wantError   string
		wantIs      error
		wantQueries int
	}{
		{
			name:        "nil context",
			nilContext:  true,
			networkID:   testNetworkID,
			queries:     &recordingQuerier{},
			wantError:   "nil context",
			wantQueries: 0,
		},
		{
			name:      "nil querier",
			networkID: testNetworkID,
			wantError: "network password querier is required",
		},
		{
			name:        "invalid network ID",
			networkID:   "invalid",
			queries:     &recordingQuerier{},
			wantError:   "invalid network ID format: invalid UUID length: 7",
			wantQueries: 0,
		},
		{
			name:        "password query failure",
			networkID:   testNetworkID,
			queries:     &recordingQuerier{err: queryErr},
			wantError:   "failed to get network passwords: query failed",
			wantIs:      queryErr,
			wantQueries: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := testContext(tt.nilContext)
			keyID, valid, err := NewChecker(tt.queries, nil).Validate(ctx, tt.networkID, "password")
			if valid || keyID != "" {
				t.Fatalf("Validate() = %q, %t; want \"\", false", keyID, valid)
			}
			if err == nil || err.Error() != tt.wantError {
				t.Fatalf("Validate() error = %v, want %q", err, tt.wantError)
			}
			if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
				t.Fatalf("Validate() error = %v, want errors.Is(_, %v)", err, tt.wantIs)
			}

			queries, ok := tt.queries.(*recordingQuerier)
			if ok && queries.calls != tt.wantQueries {
				t.Fatalf("GetActiveNetworkPasswords() calls = %d, want %d", queries.calls, tt.wantQueries)
			}
		})
	}
}

func testContext(nilContext bool) context.Context {
	if nilContext {
		return nil
	}
	return context.Background()
}

// networkPasswordTestID is the row ID networkPasswords assigns at index i.
func networkPasswordTestID(i int) string {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte{byte(i)}).String()
}

func networkPasswords(hashes [][]byte) []db.McNetworkPassword {
	passwords := make([]db.McNetworkPassword, len(hashes))
	for i, hash := range hashes {
		passwords[i] = db.McNetworkPassword{
			ID:             pgtype.UUID{Bytes: uuid.MustParse(networkPasswordTestID(i)), Valid: true},
			PasswordSha256: hash,
		}
	}
	return passwords
}

func networkPasswordWithID(id, password string) db.McNetworkPassword {
	return db.McNetworkPassword{
		ID:             pgtype.UUID{Bytes: uuid.MustParse(id), Valid: true},
		PasswordSha256: Hash(password),
	}
}

func TestValidateRefusesPasswordWithOnlyABcryptHash(t *testing.T) {
	bcryptHash, err := bcrypt.GenerateFromPassword([]byte("password"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("GenerateFromPassword: %v", err)
	}
	queries := &recordingQuerier{
		passwords: []db.McNetworkPassword{{
			ID:           pgtype.UUID{Bytes: uuid.MustParse(testKeyID), Valid: true},
			PasswordHash: string(bcryptHash),
		}},
	}

	keyID, valid, err := NewChecker(queries, nil).Validate(t.Context(), testNetworkID, "password")
	if err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if valid || keyID != "" {
		t.Fatalf("Validate() = %q, %t; want \"\", false", keyID, valid)
	}
}

// singleEntryStore holds one raw cache value, as ValkeyStore returns it, for
// whichever credential the test validates.
type singleEntryStore struct {
	value   string
	present bool
}

func (s *singleEntryStore) Set(_ context.Context, _ string, value interface{}, _ time.Duration) error {
	s.value = value.(string)
	s.present = true
	return nil
}

func (s *singleEntryStore) Get(_ context.Context, _ string, dest interface{}) error {
	if !s.present {
		return cache.ErrKeyNotFound
	}
	*dest.(*string) = s.value
	return nil
}

func (s *singleEntryStore) Delete(_ context.Context, _ string) error {
	s.present = false
	return nil
}

func (s *singleEntryStore) Exists(_ context.Context, _ string) bool { return s.present }

func (s *singleEntryStore) Close() error { return nil }

func TestValidateRevalidatesLegacyCacheEntry(t *testing.T) {
	store := &singleEntryStore{value: "1", present: true}
	queries := &recordingQuerier{
		passwords: []db.McNetworkPassword{networkPasswordWithID(testKeyID, "password")},
	}

	keyID, valid, err := NewChecker(queries, cache.NewAuthCache(store, time.Minute)).Validate(t.Context(), testNetworkID, "password")
	if err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if !valid {
		t.Fatal("Validate() valid = false, want true")
	}
	if keyID != testKeyID {
		t.Fatalf("Validate() keyID = %q, want %q", keyID, testKeyID)
	}
	if queries.calls != 1 {
		t.Fatalf("GetActiveNetworkPasswords() calls = %d, want 1", queries.calls)
	}
	if store.value != testKeyID {
		t.Fatalf("cached value = %q, want matched key ID %q", store.value, testKeyID)
	}
}

func TestValidateSkipsDatabaseOnCachedKeyID(t *testing.T) {
	store := &singleEntryStore{value: testKeyID, present: true}
	queries := &recordingQuerier{}

	keyID, valid, err := NewChecker(queries, cache.NewAuthCache(store, time.Minute)).Validate(t.Context(), testNetworkID, "password")
	if err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if !valid {
		t.Fatal("Validate() valid = false, want true")
	}
	if keyID != testKeyID {
		t.Fatalf("Validate() keyID = %q, want %q", keyID, testKeyID)
	}
	if queries.calls != 0 {
		t.Fatalf("GetActiveNetworkPasswords() calls = %d, want 0", queries.calls)
	}
}

func TestValidateCachesPasswordMatchedBySHA256(t *testing.T) {
	store := &singleEntryStore{}
	queries := &recordingQuerier{
		passwords: []db.McNetworkPassword{{
			ID:             pgtype.UUID{Bytes: uuid.MustParse(testKeyID), Valid: true},
			PasswordSha256: Hash("password"),
		}},
	}
	checker := NewChecker(queries, cache.NewAuthCache(store, time.Minute))

	_, valid, err := checker.Validate(t.Context(), testNetworkID, "password")
	if err != nil || !valid {
		t.Fatalf("Validate() valid, error = %t, %v; want true, nil", valid, err)
	}
	if !store.present || store.value != testKeyID {
		t.Fatalf("cached value = %q (present %t), want key ID %q", store.value, store.present, testKeyID)
	}
}

func TestForgetEndsTheUseOfADeletedPassword(t *testing.T) {
	queries := &recordingQuerier{
		passwords: []db.McNetworkPassword{networkPasswordWithID(testKeyID, "password")},
	}
	checker := NewChecker(queries, cache.NewAuthCache(cache.NewMemoryStore(time.Minute, 10), time.Minute))
	spellings := []string{testNetworkID, strings.ToUpper(testNetworkID)}
	for _, networkID := range spellings {
		if _, valid, err := checker.Validate(t.Context(), networkID, "password"); err != nil || !valid {
			t.Fatalf("Validate(%q) before the delete = %t, %v; want true, nil", networkID, valid, err)
		}
	}

	queries.passwords = nil
	if err := checker.Forget(t.Context(), uuid.MustParse(testNetworkID), Hash("password")); err != nil {
		t.Fatalf("Forget() error = %v", err)
	}

	for _, networkID := range spellings {
		if _, valid, err := checker.Validate(t.Context(), networkID, "password"); err != nil || valid {
			t.Fatalf("Validate(%q) after the delete = %t, %v; want false, nil", networkID, valid, err)
		}
	}
}
