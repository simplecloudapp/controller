package cache

import (
	"hash/fnv"
	"sort"
	"strings"
)

func computeProxyHashFromPlayers(players []OnlinePlayerData) uint32 {
	if len(players) == 0 {
		return 0
	}

	records := make([]string, 0, len(players))
	for _, player := range players {
		records = append(records, canonicalProxyHashRecord(player))
	}
	sort.Strings(records)

	hash := fnv.New32a()
	for _, record := range records {
		_, _ = hash.Write([]byte(record))
	}

	return hash.Sum32()
}

func canonicalProxyHashRecord(player OnlinePlayerData) string {
	return strings.Join([]string{
		player.PlayerID,
		player.ConnectedServerName,
	}, "\x1f")
}
