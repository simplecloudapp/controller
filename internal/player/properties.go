package player

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// GetPlayerProperties retrieves player properties.
func (s *Service) GetPlayerProperties(ctx context.Context, networkID, playerID string) (map[string]string, error) {
	var networkUUID pgtype.UUID
	if err := networkUUID.Scan(networkID); err != nil {
		return nil, fmt.Errorf("invalid network ID format: %w", err)
	}

	var playerUUID pgtype.UUID
	if err := playerUUID.Scan(playerID); err != nil {
		return nil, fmt.Errorf("invalid player UUID format: %w", err)
	}

	propertiesBytes, err := s.database.PropertyReader.GetNetworkPlayerProperties(ctx, db.GetNetworkPlayerPropertiesParams{
		NetworkID: networkUUID,
		PlayerID:  playerUUID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrPlayerNotFound
		}
		return nil, fmt.Errorf("get player properties: %w", err)
	}

	return propertiesMapFromJSON(propertiesBytes), nil
}

// PatchPlayerParams specifies the player fields to update.
type PatchPlayerParams struct {
	OnlineTimeSeconds *int64
	ResetFirstSeen    bool
	ResetLastSeen     bool
}

// PatchPlayer partially updates admin-managed player fields on the network player record.
func (s *Service) PatchPlayer(ctx context.Context, networkID, playerID string, params PatchPlayerParams) (*WithOnlineStatus, error) {
	var networkUUID pgtype.UUID
	if err := networkUUID.Scan(networkID); err != nil {
		return nil, fmt.Errorf("invalid network ID format: %w", err)
	}

	var playerUUID pgtype.UUID
	if err := playerUUID.Scan(playerID); err != nil {
		return nil, fmt.Errorf("invalid player UUID format: %w", err)
	}

	if params.OnlineTimeSeconds == nil && !params.ResetFirstSeen && !params.ResetLastSeen {
		return nil, ErrPlayerPatchNoChanges
	}
	if params.OnlineTimeSeconds != nil && *params.OnlineTimeSeconds < 0 {
		return nil, ErrPlayerOnlineTimeBounds
	}

	var onlineTimeSeconds int64
	if params.OnlineTimeSeconds != nil {
		onlineTimeSeconds = *params.OnlineTimeSeconds
	}

	_, err := s.database.Stats.PatchNetworkPlayer(ctx, db.PatchNetworkPlayerParams{
		NetworkID:         networkUUID,
		PlayerID:          playerUUID,
		UpdateOnlineTime:  params.OnlineTimeSeconds != nil,
		OnlineTimeSeconds: onlineTimeSeconds,
		ResetFirstSeen:    params.ResetFirstSeen,
		ResetLastSeen:     params.ResetLastSeen,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrPlayerNotFound
		}
		return nil, fmt.Errorf("patch player: %w", err)
	}

	updatedPlayer, err := s.GetPlayer(ctx, networkID, playerID)
	if err != nil {
		return nil, fmt.Errorf("load updated player: %w", err)
	}
	s.syncCachedOnlinePlayerFromStatus(ctx, networkID, *updatedPlayer)

	return updatedPlayer, nil
}

// UpdatePlayerProperties replaces all player properties.
func (s *Service) UpdatePlayerProperties(ctx context.Context, networkID, playerID string, properties map[string]string) error {
	var networkUUID pgtype.UUID
	if err := networkUUID.Scan(networkID); err != nil {
		return fmt.Errorf("invalid network ID format: %w", err)
	}

	var playerUUID pgtype.UUID
	if err := playerUUID.Scan(playerID); err != nil {
		return fmt.Errorf("invalid player UUID format: %w", err)
	}

	propertiesJSON, err := json.Marshal(properties)
	if err != nil {
		return fmt.Errorf("failed to marshal properties: %w", err)
	}

	if len(propertiesJSON) > MaxPropertiesSize {
		return ErrPropertiesTooLarge
	}

	updated, err := s.database.PropertyWriter.UpdateNetworkPlayerProperties(ctx, db.UpdateNetworkPlayerPropertiesParams{
		NetworkID:  networkUUID,
		PlayerID:   playerUUID,
		Properties: propertiesJSON,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPlayerNotFound
		}
		return fmt.Errorf("update player properties: %w", err)
	}

	s.syncCachedOnlinePlayerFromNetworkPlayer(ctx, updated.NetworkPlayer)
	s.publishPropertiesUpdatedEvent(ctx, updated.NetworkPlayer, updated.OldProperties)
	return nil
}

// PatchPlayerProperties merges properties with existing ones.
func (s *Service) PatchPlayerProperties(ctx context.Context, networkID, playerID string, properties map[string]string) error {
	var networkUUID pgtype.UUID
	if err := networkUUID.Scan(networkID); err != nil {
		return fmt.Errorf("invalid network ID format: %w", err)
	}

	var playerUUID pgtype.UUID
	if err := playerUUID.Scan(playerID); err != nil {
		return fmt.Errorf("invalid player UUID format: %w", err)
	}

	propertiesJSON, err := json.Marshal(properties)
	if err != nil {
		return fmt.Errorf("failed to marshal properties: %w", err)
	}

	currentProps, err := s.database.PropertyReader.GetNetworkPlayerProperties(ctx, db.GetNetworkPlayerPropertiesParams{
		NetworkID: networkUUID,
		PlayerID:  playerUUID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPlayerNotFound
		}
		return fmt.Errorf("get player properties: %w", err)
	}

	current := propertiesMapFromJSON(currentProps)
	for k, v := range properties {
		current[k] = v
	}

	mergedJSON, _ := json.Marshal(current)
	if len(mergedJSON) > MaxPropertiesSize {
		return ErrPropertiesTooLarge
	}

	updated, err := s.database.PropertyWriter.PatchNetworkPlayerProperties(ctx, db.PatchNetworkPlayerPropertiesParams{
		NetworkID:  networkUUID,
		PlayerID:   playerUUID,
		Properties: propertiesJSON,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPlayerNotFound
		}
		return fmt.Errorf("patch player properties: %w", err)
	}

	s.syncCachedOnlinePlayerFromNetworkPlayer(ctx, updated.NetworkPlayer)
	s.publishPropertiesUpdatedEvent(ctx, updated.NetworkPlayer, updated.OldProperties)
	return nil
}

// DeletePlayerProperties removes specific property keys.
func (s *Service) DeletePlayerProperties(ctx context.Context, networkID, playerID string, keys []string) error {
	var networkUUID pgtype.UUID
	if err := networkUUID.Scan(networkID); err != nil {
		return fmt.Errorf("invalid network ID format: %w", err)
	}

	var playerUUID pgtype.UUID
	if err := playerUUID.Scan(playerID); err != nil {
		return fmt.Errorf("invalid player UUID format: %w", err)
	}

	updated, err := s.database.PropertyWriter.DeleteNetworkPlayerProperties(ctx, db.DeleteNetworkPlayerPropertiesParams{
		NetworkID: networkUUID,
		PlayerID:  playerUUID,
		Column3:   keys,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPlayerNotFound
		}
		return fmt.Errorf("delete player properties: %w", err)
	}

	s.syncCachedOnlinePlayerFromNetworkPlayer(ctx, updated.NetworkPlayer)
	s.publishPropertiesUpdatedEvent(ctx, updated.NetworkPlayer, updated.OldProperties)
	return nil
}

// GetPlayerOnlineTime retrieves the total online time for a player on a network.
func (s *Service) GetPlayerOnlineTime(ctx context.Context, networkID, playerID string) (int64, error) {
	var networkUUID pgtype.UUID
	if err := networkUUID.Scan(networkID); err != nil {
		return 0, fmt.Errorf("invalid network ID format: %w", err)
	}

	var playerUUID pgtype.UUID
	if err := playerUUID.Scan(playerID); err != nil {
		return 0, fmt.Errorf("invalid player UUID format: %w", err)
	}

	onlineTime, err := s.database.Stats.GetPlayerOnlineTime(ctx, db.GetPlayerOnlineTimeParams{
		NetworkID: networkUUID,
		PlayerID:  playerUUID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrPlayerNotFound
		}
		return 0, fmt.Errorf("get player online time: %w", err)
	}

	return onlineTime, nil
}
