package util

import "testing"

func TestFormatServerName(t *testing.T) {
	tests := []struct {
		name                 string
		groupName            string
		persistentServerName string
		want                 string
	}{
		{name: "group server", groupName: "lobby", want: "lobby-3"},
		{name: "persistent server", persistentServerName: "survival", want: "survival"},
		{name: "server whose owner is gone", want: "server-3"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FormatServerName(tt.groupName, tt.persistentServerName, 3); got != tt.want {
				t.Fatalf("FormatServerName() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFormatGroupServerName(t *testing.T) {
	got := FormatGroupServerName("bed-wars", 12)
	if got != "bed-wars-12" {
		t.Fatalf("FormatGroupServerName() = %q, want bed-wars-12", got)
	}
}

func TestParseGroupServerName(t *testing.T) {
	tests := []struct {
		name            string
		serverName      string
		wantGroupName   string
		wantNumericalID int32
		wantOK          bool
	}{
		{name: "group server", serverName: "lobby-1", wantGroupName: "lobby", wantNumericalID: 1, wantOK: true},
		{name: "group name containing a dash", serverName: "bed-wars-12", wantGroupName: "bed-wars", wantNumericalID: 12, wantOK: true},
		{name: "group name ending in a number", serverName: "skywars-2-3", wantGroupName: "skywars-2", wantNumericalID: 3, wantOK: true},
		{name: "keeps the group name's case", serverName: "Lobby-2", wantGroupName: "Lobby", wantNumericalID: 2, wantOK: true},
		{name: "no dash", serverName: "survival"},
		{name: "suffix is not a number", serverName: "bed-wars"},
		{name: "empty suffix", serverName: "lobby-"},
		{name: "empty group name", serverName: "-1"},
		{name: "leading zero", serverName: "lobby-01"},
		{name: "plus sign", serverName: "lobby-+1"},
		{name: "suffix overflows int32", serverName: "lobby-2147483648"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			groupName, numericalID, ok := ParseGroupServerName(tt.serverName)
			if ok != tt.wantOK {
				t.Fatalf("ParseGroupServerName(%q) ok = %t, want %t", tt.serverName, ok, tt.wantOK)
			}
			if groupName != tt.wantGroupName {
				t.Fatalf("ParseGroupServerName(%q) group = %q, want %q", tt.serverName, groupName, tt.wantGroupName)
			}
			if numericalID != tt.wantNumericalID {
				t.Fatalf("ParseGroupServerName(%q) numerical ID = %d, want %d", tt.serverName, numericalID, tt.wantNumericalID)
			}
		})
	}
}
