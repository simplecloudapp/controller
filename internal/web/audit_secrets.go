package web

import (
	"context"
	"errors"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
)

// environmentVariableAuditFields is what environment variable events record.
// The value is redacted, so events record only that it changed.
var environmentVariableAuditFields = audit.FieldSpec{
	"key":   audit.Record,
	"value": audit.Redact,
}

// secretAuditFields is what secret events record. The encrypted value is
// redacted, so events record only that it changed.
var secretAuditFields = audit.FieldSpec{
	"key":             audit.Record,
	"encrypted_value": audit.Redact,
}

// Stand-ins for a stored value in the audit fields of a keyed value. The real
// value, plaintext or ciphertext, never enters an audit draft.
const (
	auditStoredValue   = "stored"
	auditReplacedValue = "replaced"
)

// keyedValueWrite describes a write of a key's value, an environment variable
// or a secret, without holding the value: whether the key existed before and
// after the write, and whether an update stored a different value.
type keyedValueWrite struct {
	key           string
	existedBefore bool
	existsAfter   bool
	valueChanged  bool
}

func keyedValueCreated(key string) keyedValueWrite {
	return keyedValueWrite{key: key, existsAfter: true}
}

func keyedValueDeleted(key string) keyedValueWrite {
	return keyedValueWrite{key: key, existedBefore: true}
}

// keyedValueAuditDraft describes write. The key is the resource's ID and name
// and is recorded as the "key" field. valueField gets a stand-in on each side
// where the key exists, so it records {"changed": true} on create and delete,
// and on update exactly when the value changed.
func keyedValueAuditDraft(
	action audit.Action,
	fields audit.FieldSpec,
	valueField string,
	write keyedValueWrite,
) audit.Draft {
	draft := audit.Draft{
		Action:   action,
		Resource: audit.Resource{ID: write.key, Name: write.key},
		Fields:   fields,
	}
	if write.existedBefore {
		draft.Before = audit.Fields{"key": write.key, valueField: auditStoredValue}
	}
	if write.existsAfter {
		value := auditStoredValue
		if write.existedBefore && write.valueChanged {
			value = auditReplacedValue
		}
		draft.After = audit.Fields{"key": write.key, valueField: value}
	}
	return draft
}

func environmentVariableAuditDraft(action audit.Action, write keyedValueWrite) audit.Draft {
	return keyedValueAuditDraft(action, environmentVariableAuditFields, "value", write)
}

func secretAuditDraft(action audit.Action, write keyedValueWrite) audit.Draft {
	return keyedValueAuditDraft(action, secretAuditFields, "encrypted_value", write)
}

// secretUpdateWrite compares stored's ciphertext with newEncryptedValue. The
// controller cannot decrypt secrets, so it records whether the stored
// ciphertext changed: re-encrypting an unchanged value records a change, and
// only resending the identical envelope records none.
func secretUpdateWrite(stored db.NetworkSecret, newEncryptedValue string) keyedValueWrite {
	return keyedValueWrite{
		key:           stored.SecretKey,
		existedBefore: true,
		existsAfter:   true,
		valueChanged:  stored.EncryptedValue != newEncryptedValue,
	}
}

// errEnvironmentVariableUndecryptable reports a stored value that cannot be
// decrypted. It deliberately carries no cause, which could quote the stored
// value.
var errEnvironmentVariableUndecryptable = errors.New("stored environment variable value cannot be decrypted")

// environmentVariableUpdateWrite compares stored's value with newValue.
//
// A stored value that cannot be decrypted never blocks the write. It is left
// out like an unreadable before value, so the event records the key and value
// from null, and unreadable says so without quoting anything stored.
func environmentVariableUpdateWrite(
	cipher EnvironmentVariableCipher,
	networkID string,
	stored db.NetworkEnvironmentVariable,
	newValue string,
) (write keyedValueWrite, unreadable error) {
	write = keyedValueWrite{key: stored.VariableKey, existedBefore: true, existsAfter: true}
	if cipher == nil {
		write.existedBefore = false
		return write, unreadableAuditValues("before", errEnvironmentVariableUndecryptable)
	}
	storedValue, err := cipher.Decrypt(networkID, stored.VariableKey, stored.EncryptedValue)
	if err != nil {
		write.existedBefore = false
		return write, unreadableAuditValues("before", errEnvironmentVariableUndecryptable)
	}
	write.valueChanged = storedValue != newValue
	return write, nil
}

// recordEnvironmentVariableAuditEvent records an environment variable create
// or delete.
func (s *HTTPNetworkScopedRequest) recordEnvironmentVariableAuditEvent(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	action audit.Action,
	write keyedValueWrite,
) error {
	return s.recordAuditEvent(ctx, queries, environmentVariableAuditDraft(action, write))
}

// recordEnvironmentVariableUpdateAuditEvent records an environment variable
// update from stored, the row before the write, to newValue. Only a failure
// to record the event returns an error.
func (s *HTTPNetworkScopedRequest) recordEnvironmentVariableUpdateAuditEvent(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	stored db.NetworkEnvironmentVariable,
	newValue string,
) error {
	write, unreadable := environmentVariableUpdateWrite(s.environmentVariableCipher, s.networkID, stored, newValue)
	noteUnreadableAuditValues(ctx, unreadable)
	return s.recordEnvironmentVariableAuditEvent(ctx, queries, audit.ActionEnvironmentVariablesUpdate, write)
}

// recordSecretAuditEvent records a secret create, update, or delete.
func (s *HTTPNetworkScopedRequest) recordSecretAuditEvent(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	action audit.Action,
	write keyedValueWrite,
) error {
	return s.recordAuditEvent(ctx, queries, secretAuditDraft(action, write))
}

// encryptionKeyDeleteAuditFields is what deleting the network encryption key
// records: the fingerprint of the deleted key, which is public, and only that
// a public key was removed, never the key.
var encryptionKeyDeleteAuditFields = audit.FieldSpec{
	"key_fingerprint": audit.Record,
	"public_key_pem":  audit.Redact,
}

// encryptionKeyDeleteAuditDraft describes deleting key, the network's
// encryption key. The key belongs to the network, so the network ID is the
// resource ID.
func encryptionKeyDeleteAuditDraft(networkID string, key db.NetworkEncryptionKey) audit.Draft {
	return audit.Draft{
		Action:   audit.ActionSecretsDeleteEncryptionKey,
		Resource: audit.Resource{ID: networkID},
		// A stand-in, so the key never enters the draft.
		Before: audit.Fields{"key_fingerprint": key.KeyFingerprint, "public_key_pem": auditStoredValue},
		Fields: encryptionKeyDeleteAuditFields,
	}
}

// recordEncryptionKeyDeleteAuditEvent records that key, the network's
// encryption key, was deleted.
func (s *HTTPNetworkScopedRequest) recordEncryptionKeyDeleteAuditEvent(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	key db.NetworkEncryptionKey,
) error {
	return s.recordAuditEvent(ctx, queries, encryptionKeyDeleteAuditDraft(s.networkID, key))
}
