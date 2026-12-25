package web

import (
	"errors"
	"fmt"
	"regexp"
)

const (
	// MaxPlayerNameLength is the maximum length of a Minecraft player name
	MaxPlayerNameLength = 16
	// MaxServerNameLength is the maximum length of a group or persistent server name.
	MaxServerNameLength = 100
	// MaxPaginationLimit is the maximum allowed limit for pagination
	MaxPaginationLimit = 1000
	// DefaultPaginationLimit is the default limit for pagination
	DefaultPaginationLimit = 50
)

var (
	uuidRegex       = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	serverNameRegex = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// IsValidUUID checks if a string is a valid UUID format
func IsValidUUID(s string) bool {
	return uuidRegex.MatchString(s)
}

// IsValidPlayerName checks if a player name is valid (non-empty and within length limit)
func IsValidPlayerName(name string) bool {
	return len(name) > 0 && len(name) <= MaxPlayerNameLength
}

func validateServerName(name string) error {
	if name == "" {
		return errors.New("name is required")
	}
	if len(name) > MaxServerNameLength {
		return fmt.Errorf("name must be %d characters or less", MaxServerNameLength)
	}
	if !serverNameRegex.MatchString(name) {
		return errors.New("name may only contain ASCII letters, numbers, underscores, and hyphens")
	}
	return nil
}

func validateServerNameForWrite(name string, existingName *string) error {
	// Existing records predate these rules, so only validate a newly chosen name.
	if existingName != nil && name == *existingName {
		return nil
	}
	return validateServerName(name)
}
