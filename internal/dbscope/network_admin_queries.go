package dbscope

import (
	"context"
	"errors"
	"fmt"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
)

// GetNetworkForUpdate returns this network, locked like a delete would lock
// it until the current transaction ends: also against new rows referencing it.
func (s NetworkQueries) GetNetworkForUpdate(ctx context.Context) (db.McNetwork, error) {
	return db.New(s.executor).GetMcNetworkByIdForUpdate(ctx, s.networkID)
}

// GetNetworkForNoKeyUpdate returns this network, locked like an update of its
// name would lock it until the current transaction ends. Rows referencing the
// network can still be added.
func (s NetworkQueries) GetNetworkForNoKeyUpdate(ctx context.Context) (db.McNetwork, error) {
	return db.New(s.executor).GetMcNetworkByIdForNoKeyUpdate(ctx, s.networkID)
}

// RenameNetwork sets this network's name and, unless displayName is NULL, its
// display name. It returns the renamed network.
func (s NetworkQueries) RenameNetwork(ctx context.Context, name string, displayName pgtype.Text) (db.McNetwork, error) {
	return db.New(s.executor).RenameMCNetwork(ctx, db.RenameMCNetworkParams{
		ID:          s.networkID,
		Name:        name,
		DisplayName: displayName,
	})
}

// DeleteNetworkCascade deletes this network and everything in it. Audit
// events have no foreign key to the network and survive. Run it in a
// transaction.
//
// It deletes the network's rows before it locks the network. Writers lock a
// row of the network and then insert a row referencing the network, which
// takes a key share lock on the network row; holding the network row while
// waiting for their row would deadlock. Once the network is locked, no new
// rows can reference it, so a second sweep removes those added meanwhile.
// A network deleted concurrently returns pgx.ErrNoRows; errors of the sweeps
// match ErrNetworkRowsSweep.
func (s NetworkQueries) DeleteNetworkCascade(ctx context.Context) error {
	queries := db.New(s.executor)
	if err := queries.DeleteMCNetworkChildren(ctx, s.networkID); err != nil {
		return fmt.Errorf("%w: %w", ErrNetworkRowsSweep, err)
	}
	if _, err := s.GetNetworkForUpdate(ctx); err != nil {
		return err
	}
	if err := queries.DeleteMCNetworkChildren(ctx, s.networkID); err != nil {
		return fmt.Errorf("%w: %w", ErrNetworkRowsSweep, err)
	}
	return queries.DeleteMCNetwork(ctx, s.networkID)
}

// ErrNetworkRowsSweep marks a DeleteNetworkCascade error from deleting the
// network's rows. A row inserted concurrently that references a deleted row
// fails its foreign key there once its writer commits.
var ErrNetworkRowsSweep = errors.New("delete network rows")

// AddNetworkPassword stores a password (API key) for this network by its SHA-256.
func (s NetworkQueries) AddNetworkPassword(
	ctx context.Context,
	passwordSHA256 []byte,
	name pgtype.Text,
) (db.McNetworkPassword, error) {
	return db.New(s.executor).AddNetworkPassword(ctx, db.AddNetworkPasswordParams{
		McNetworkID:    s.networkID,
		PasswordSha256: passwordSHA256,
		Name:           name,
	})
}

// GetNetworkPasswordForUpdate locks this network's password (API key) with
// the given ID until the current transaction ends. Another network's key
// returns pgx.ErrNoRows.
func (s NetworkQueries) GetNetworkPasswordForUpdate(ctx context.Context, id pgtype.UUID) (db.McNetworkPassword, error) {
	return db.New(s.executor).GetNetworkPasswordByIdAndNetworkForUpdate(ctx, db.GetNetworkPasswordByIdAndNetworkForUpdateParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetServerhostPasswordsForUpdate locks this network's passwords (API keys)
// named for the serverhost with the given ID, until the current transaction
// ends.
func (s NetworkQueries) GetServerhostPasswordsForUpdate(ctx context.Context, serverhostID pgtype.UUID) ([]db.McNetworkPassword, error) {
	return db.New(s.executor).GetServerhostPasswordsByNetworkForUpdate(ctx, db.GetServerhostPasswordsByNetworkForUpdateParams{
		McNetworkID:  s.networkID,
		ServerhostID: serverhostID,
	})
}

// DeleteNetworkPassword deletes this network's password (API key) with the
// given ID. Deleting a missing key or another network's key does nothing.
func (s NetworkQueries) DeleteNetworkPassword(ctx context.Context, id pgtype.UUID) error {
	return db.New(s.executor).DeleteNetworkPasswordByNetwork(ctx, db.DeleteNetworkPasswordByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}
