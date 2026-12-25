package web

import (
	"testing"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"

	"github.com/stretchr/testify/require"
)

const (
	auditTestVariableKey = "MOTD_SUFFIX"
	// Values that must never reach an audit event, error, or wide event.
	auditTestOldVariableValue = "env-sentinel-old-value-9c2e"
	auditTestNewVariableValue = "env-sentinel-new-value-4b1d"
	// auditTestCorruptStoredValue is a stored ciphertext that cannot be
	// decrypted. It holds a sentinel and a literal that overflows a float64,
	// which decode errors could quote.
	auditTestCorruptStoredValue = "1e400-env-sentinel-corrupt-value-77aa"
)

var auditTestActor = audit.Actor{Type: audit.ActorUser, ID: "user-1"}

// auditTestStoredVariable returns the stored test variable holding value,
// encrypted the way the handlers store it.
func auditTestStoredVariable(t *testing.T, value string) db.NetworkEnvironmentVariable {
	t.Helper()
	encrypted, err := newEnvironmentVariableTestCipher(t).Encrypt(auditTestNetworkID, auditTestVariableKey, value)
	require.NoError(t, err)
	return db.NetworkEnvironmentVariable{
		ID:             mustScanUUID(t, "00000000-0000-0000-0000-0000000000c1"),
		McNetworkID:    mustScanUUID(t, auditTestNetworkID),
		VariableKey:    auditTestVariableKey,
		EncryptedValue: encrypted,
	}
}

// requireNoneOf checks that text contains none of values.
func requireNoneOf(t *testing.T, text string, values ...string) {
	t.Helper()
	for _, value := range values {
		require.NotContains(t, text, value)
	}
}

func TestEnvironmentVariableUpdateWriteComparesDecryptedValues(t *testing.T) {
	cipher := newEnvironmentVariableTestCipher(t)
	stored := auditTestStoredVariable(t, auditTestOldVariableValue)

	changed, unreadable := environmentVariableUpdateWrite(cipher, auditTestNetworkID, stored, auditTestNewVariableValue)
	require.NoError(t, unreadable)
	require.Equal(t, keyedValueWrite{key: auditTestVariableKey, existedBefore: true, existsAfter: true, valueChanged: true}, changed)

	// Re-encrypting the same value yields a new ciphertext; it is still no change.
	unchanged, unreadable := environmentVariableUpdateWrite(cipher, auditTestNetworkID, stored, auditTestOldVariableValue)
	require.NoError(t, unreadable)
	require.False(t, unchanged.valueChanged)
}

func TestEnvironmentVariableUpdateWriteSurvivesUndecryptableValues(t *testing.T) {
	corrupt := auditTestStoredVariable(t, auditTestOldVariableValue)
	corrupt.EncryptedValue = auditTestCorruptStoredValue
	rebound := auditTestStoredVariable(t, auditTestOldVariableValue)
	rebound.VariableKey = "OTHER_KEY"
	for _, test := range []struct {
		name   string
		cipher EnvironmentVariableCipher
		stored db.NetworkEnvironmentVariable
	}{
		{name: "corrupt ciphertext", cipher: newEnvironmentVariableTestCipher(t), stored: corrupt},
		{name: "ciphertext of another key", cipher: newEnvironmentVariableTestCipher(t), stored: rebound},
		{name: "no cipher", stored: auditTestStoredVariable(t, auditTestOldVariableValue)},
	} {
		t.Run(test.name, func(t *testing.T) {
			write, unreadable := environmentVariableUpdateWrite(test.cipher, auditTestNetworkID, test.stored, auditTestNewVariableValue)

			require.EqualError(t, unreadable,
				"audit before values are unreadable: stored environment variable value cannot be decrypted",
				"a fixed message, never the stored value or a decode error quoting it")
			event, err := audit.NewEvent(auditTestActor, environmentVariableAuditDraft(audit.ActionEnvironmentVariablesUpdate, write))
			require.NoError(t, err, "the draft is still recordable")
			require.JSONEq(t, `{"key": {"from": null, "to": "`+test.stored.VariableKey+`"}, "value": {"changed": true}}`,
				string(event.Changes), "unreadable before values record the new values from null")
		})
	}
}

func TestKeyedValueAuditDraftNeverHoldsValues(t *testing.T) {
	// The stand-ins are the only values a keyed-value draft can carry, so not
	// even a misconfigured field spec could record a real value.
	for _, write := range []keyedValueWrite{
		keyedValueCreated(auditTestVariableKey),
		keyedValueDeleted(auditTestVariableKey),
		{key: auditTestVariableKey, existedBefore: true, existsAfter: true, valueChanged: true},
	} {
		draft := environmentVariableAuditDraft(audit.ActionEnvironmentVariablesUpdate, write)
		for _, fields := range []audit.Fields{draft.Before, draft.After} {
			if fields == nil {
				continue
			}
			require.Equal(t, auditTestVariableKey, fields["key"])
			require.Contains(t, []any{auditStoredValue, auditReplacedValue}, fields["value"])
		}
	}
}
