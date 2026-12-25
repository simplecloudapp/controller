package cache

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func onlinePlayerAtEveryFieldLimit() OnlinePlayerData {
	return OnlinePlayerData{
		// A two-byte character shows that the name limit counts characters.
		Name:                strings.Repeat("ä", maxPlayerNameCharacters),
		DisplayName:         strings.Repeat("d", maxDisplayNameBytes),
		ConnectedProxyName:  strings.Repeat("p", maxServerNameBytes),
		ConnectedServerName: strings.Repeat("s", maxServerNameBytes),
		ClientLanguage:      strings.Repeat("l", maxClientLanguageBytes),
	}
}

func TestCheckFieldLengthsAcceptsEveryFieldAtItsLimit(t *testing.T) {
	t.Parallel()

	require.NoError(t, onlinePlayerAtEveryFieldLimit().CheckFieldLengths())
}

func TestCheckFieldLengthsRefusesEachFieldOneOverItsLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		field    string
		lengthen func(player *OnlinePlayerData)
	}{
		{"name", func(player *OnlinePlayerData) { player.Name += "n" }},
		{"display name", func(player *OnlinePlayerData) { player.DisplayName += "d" }},
		{"connected proxy name", func(player *OnlinePlayerData) { player.ConnectedProxyName += "p" }},
		{"connected server name", func(player *OnlinePlayerData) { player.ConnectedServerName += "s" }},
		{"client language", func(player *OnlinePlayerData) { player.ClientLanguage += "l" }},
	}
	for _, test := range tests {
		t.Run(test.field, func(t *testing.T) {
			t.Parallel()

			player := onlinePlayerAtEveryFieldLimit()
			test.lengthen(&player)

			err := player.CheckFieldLengths()

			require.ErrorIs(t, err, ErrOnlinePlayerFieldTooLong)
			require.ErrorContains(t, err, test.field+" is longer")
		})
	}
}
