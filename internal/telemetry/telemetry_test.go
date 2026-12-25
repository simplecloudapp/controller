package telemetry

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestServerLifecycleDelta(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		event      string
		wantDelta  int64
		wantRecord bool
	}{
		{name: "start", event: "start", wantDelta: 1, wantRecord: true},
		{name: "stop", event: "stop", wantDelta: -1, wantRecord: true},
		{name: "unknown", event: "restart", wantDelta: 0, wantRecord: false},
		{name: "empty", event: "", wantDelta: 0, wantRecord: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			delta, record := serverLifecycleDelta(test.event)

			require.Equal(t, test.wantDelta, delta)
			require.Equal(t, test.wantRecord, record)
		})
	}
}
