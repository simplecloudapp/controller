package cache

import (
	"errors"
	"fmt"
	"unicode/utf8"
)

// ErrOnlinePlayerFieldTooLong reports an online-player field over its limit.
var ErrOnlinePlayerFieldTooLong = errors.New("online player field too long")

// A customer's proxy reports these fields unverified, the broker accepts
// messages of up to 8 MiB, and the record stays in the cache for as long as
// the player is online. The limits bound the size of these fields and leave
// room for what proxies send for real players.
const (
	// The size of player_profiles.name, which counts characters.
	maxPlayerNameCharacters = 16
	// BungeeCord reports the display name a nickname plugin set. A 16-letter
	// name with one hex colour per letter has about 350 bytes.
	maxDisplayNameBytes = 1024
	// A proxy's own name is its group name and a number, and so is the default
	// name under which it registers a server. New group names have at most 100
	// bytes; older ones were not checked, and a network can configure a longer
	// pattern for the registered name.
	maxServerNameBytes = 256
	// Velocity and BungeeCord read at most 16 characters from the client and
	// report Java's Locale form of them, such as "en_US": at most 10 bytes for
	// the vanilla languages, and under 20 for any input.
	maxClientLanguageBytes = 32
)

// CheckFieldLengths reports the first proxy-reported field over its limit.
// The stores refuse such a record. A caller that writes elsewhere first checks
// before that write, so that a refused record leaves nothing behind.
func (data OnlinePlayerData) CheckFieldLengths() error {
	if utf8.RuneCountInString(data.Name) > maxPlayerNameCharacters {
		return fmt.Errorf("%w: name is longer than %d characters", ErrOnlinePlayerFieldTooLong, maxPlayerNameCharacters)
	}
	if len(data.DisplayName) > maxDisplayNameBytes {
		return fmt.Errorf("%w: display name is longer than %d bytes", ErrOnlinePlayerFieldTooLong, maxDisplayNameBytes)
	}
	if len(data.ConnectedProxyName) > maxServerNameBytes {
		return fmt.Errorf("%w: connected proxy name is longer than %d bytes", ErrOnlinePlayerFieldTooLong, maxServerNameBytes)
	}
	if err := checkConnectedServerNameLength(data.ConnectedServerName); err != nil {
		return err
	}
	if len(data.ClientLanguage) > maxClientLanguageBytes {
		return fmt.Errorf("%w: client language is longer than %d bytes", ErrOnlinePlayerFieldTooLong, maxClientLanguageBytes)
	}
	return nil
}

func checkConnectedServerNameLength(serverName string) error {
	if len(serverName) > maxServerNameBytes {
		return fmt.Errorf("%w: connected server name is longer than %d bytes", ErrOnlinePlayerFieldTooLong, maxServerNameBytes)
	}
	return nil
}
