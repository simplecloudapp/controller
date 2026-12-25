package player

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
)

// Profile represents a player's name/skin profile.
type Profile struct {
	ID        string
	PlayerID  string
	Name      string
	Texture   string
	CreatedAt time.Time
}

type profileTexture struct {
	URL      string            `json:"url"`
	Metadata map[string]string `json:"metadata"`
}

// sameProfileTextures compares appearance without the per-request timestamp and
// profile metadata in Mojang's Base64 payload. Stored payloads remain untouched.
func sameProfileTextures(previous, current string) bool {
	if previous == current {
		return true
	}
	previousTextures, previousOK := decodeProfileTextures(previous)
	currentTextures, currentOK := decodeProfileTextures(current)
	if !previousOK || !currentOK {
		// Preserve exact comparison for opaque or malformed legacy values.
		return false
	}
	return maps.EqualFunc(previousTextures, currentTextures, func(a, b profileTexture) bool {
		return a.URL == b.URL && maps.Equal(a.Metadata, b.Metadata)
	})
}

func decodeProfileTextures(value string) (map[string]profileTexture, bool) {
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(value)
		if err != nil {
			return nil, false
		}
	}
	var payload struct {
		Textures map[string]profileTexture `json:"textures"`
	}
	if err := json.Unmarshal(decoded, &payload); err != nil || payload.Textures == nil {
		return nil, false
	}
	return payload.Textures, true
}

// GetPlayerProfiles retrieves a player's profile history as the network sees
// it. A player who never joined the network has no history there, exactly
// like a player who does not exist at all.
func (s *Service) GetPlayerProfiles(ctx context.Context, networkID, playerID string, limit, offset int32) ([]Profile, int64, error) {
	networkUUID, playerUUID, err := parseNetworkAndPlayerUUIDs(networkID, playerID)
	if err != nil {
		return nil, 0, err
	}

	count, err := s.database.ProfileHistory.CountNetworkPlayerProfiles(ctx, db.CountNetworkPlayerProfilesParams{
		NetworkID: networkUUID,
		PlayerID:  playerUUID,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("failed to count profiles: %w", err)
	}

	profiles, err := s.database.ProfileHistory.ListNetworkPlayerProfiles(ctx, db.ListNetworkPlayerProfilesParams{
		NetworkID:  networkUUID,
		PlayerID:   playerUUID,
		PageLimit:  limit,
		PageOffset: offset,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get profiles: %w", err)
	}

	result := make([]Profile, 0, len(profiles))
	for _, p := range profiles {
		result = append(result, Profile{
			ID:        p.ID.String(),
			PlayerID:  p.PlayerID.String(),
			Name:      p.Name,
			Texture:   p.Texture.String,
			CreatedAt: p.CreatedAt.Time,
		})
	}

	return result, count, nil
}

// GetLatestPlayerProfile retrieves the latest profile the network sees for a
// player. It returns ErrPlayerNotFound when the player never joined the network.
func (s *Service) GetLatestPlayerProfile(ctx context.Context, networkID, playerID string) (*Profile, error) {
	networkUUID, playerUUID, err := parseNetworkAndPlayerUUIDs(networkID, playerID)
	if err != nil {
		return nil, err
	}

	profile, err := s.database.ProfileHistory.GetLatestNetworkPlayerProfile(ctx, db.GetLatestNetworkPlayerProfileParams{
		NetworkID: networkUUID,
		PlayerID:  playerUUID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrPlayerNotFound
		}
		return nil, fmt.Errorf("get latest player profile: %w", err)
	}

	return &Profile{
		ID:        profile.ID.String(),
		PlayerID:  profile.PlayerID.String(),
		Name:      profile.Name,
		Texture:   profile.Texture.String,
		CreatedAt: profile.CreatedAt.Time,
	}, nil
}
