package util

import "testing"

func TestIsValidServerType(t *testing.T) {
	tests := []struct {
		serverType string
		want       bool
	}{
		{serverType: ServerTypeServer, want: true},
		{serverType: ServerTypeProxy, want: true},
		{serverType: ""},
		{serverType: "LOBBY"},
		{serverType: "server"},
	}

	for _, tt := range tests {
		t.Run(tt.serverType, func(t *testing.T) {
			if got := IsValidServerType(tt.serverType); got != tt.want {
				t.Fatalf("IsValidServerType(%q) = %t, want %t", tt.serverType, got, tt.want)
			}
		})
	}
}
