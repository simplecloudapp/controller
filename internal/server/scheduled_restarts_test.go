package server

import (
	"testing"
	"time"

	"controller-v2/internal/cache"
)

func TestScheduledRestartsRequireARecentZeroPlayerCount(t *testing.T) {
	now := time.Date(2026, time.December, 12, 1, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		metrics cache.ServerMetrics
		want    bool
	}{
		{
			name:    "recent ping without players",
			metrics: cache.ServerMetrics{PlayerCount: 0, PlayerCountReceivedAt: now.Add(-5 * time.Second)},
			want:    true,
		},
		{
			name:    "ping without players exactly at the age limit",
			metrics: cache.ServerMetrics{PlayerCount: 0, PlayerCountReceivedAt: now.Add(-maxPlayerCountReceiptAge)},
			want:    true,
		},
		{
			name:    "recent ping with a player",
			metrics: cache.ServerMetrics{PlayerCount: 1, PlayerCountReceivedAt: now.Add(-5 * time.Second)},
			want:    false,
		},
		{
			name:    "ping without players older than the age limit",
			metrics: cache.ServerMetrics{PlayerCount: 0, PlayerCountReceivedAt: now.Add(-maxPlayerCountReceiptAge - time.Second)},
			want:    false,
		},
		{
			name:    "ping without players in the future",
			metrics: cache.ServerMetrics{PlayerCount: 0, PlayerCountReceivedAt: now.Add(time.Second)},
			want:    false,
		},
		{
			name:    "player count never observed",
			metrics: cache.ServerMetrics{PlayerCount: 0, UpdatedAt: now},
			want:    false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := hasRecentZeroPlayerCount(test.metrics, now); got != test.want {
				t.Errorf("hasRecentZeroPlayerCount() = %v, want %v", got, test.want)
			}
		})
	}
}
