package metrics

import (
	"encoding/json"
	"testing"
	"time"
)

func TestSeriesFromMapOrdersGroupsAndPreservesPointOrder(t *testing.T) {
	t.Parallel()

	timestamp := time.Date(2026, time.July, 27, 12, 0, 0, 0, time.UTC)
	seriesMap := make(map[string]*Series)
	for _, group := range []string{"hotel", "charlie", "foxtrot", "alpha", "golf", "delta", "echo", "bravo"} {
		seriesMap[group] = &Series{
			Metric: "server.player_count",
			Labels: map[string]string{"server_group_name": group},
			Points: []DataPoint{{Timestamp: timestamp, Value: float64(len(group))}},
		}
	}
	seriesMap["alpha"].Points = append(seriesMap["alpha"].Points, DataPoint{
		Timestamp: timestamp,
		Value:     99,
	})

	got, err := json.Marshal(seriesFromMap(seriesMap))
	if err != nil {
		t.Fatalf("marshal series: %v", err)
	}

	const want = `[{"metric":"server.player_count","labels":{"server_group_name":"alpha"},"points":[{"timestamp":"2026-07-27T12:00:00Z","value":5},{"timestamp":"2026-07-27T12:00:00Z","value":99}]},{"metric":"server.player_count","labels":{"server_group_name":"bravo"},"points":[{"timestamp":"2026-07-27T12:00:00Z","value":5}]},{"metric":"server.player_count","labels":{"server_group_name":"charlie"},"points":[{"timestamp":"2026-07-27T12:00:00Z","value":7}]},{"metric":"server.player_count","labels":{"server_group_name":"delta"},"points":[{"timestamp":"2026-07-27T12:00:00Z","value":5}]},{"metric":"server.player_count","labels":{"server_group_name":"echo"},"points":[{"timestamp":"2026-07-27T12:00:00Z","value":4}]},{"metric":"server.player_count","labels":{"server_group_name":"foxtrot"},"points":[{"timestamp":"2026-07-27T12:00:00Z","value":7}]},{"metric":"server.player_count","labels":{"server_group_name":"golf"},"points":[{"timestamp":"2026-07-27T12:00:00Z","value":4}]},{"metric":"server.player_count","labels":{"server_group_name":"hotel"},"points":[{"timestamp":"2026-07-27T12:00:00Z","value":5}]}]`
	if string(got) != want {
		t.Fatalf("series JSON mismatch:\ngot:  %s\nwant: %s", got, want)
	}
}
