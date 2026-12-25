package util

import "testing"

func TestIsValidSourceType(t *testing.T) {
	tests := []struct {
		sourceType string
		want       bool
	}{
		{sourceType: SourceTypeBlueprint, want: true},
		{sourceType: SourceTypeImage, want: true},
		{sourceType: ""},
		{sourceType: "archive"},
		{sourceType: "BLUEPRINT"},
	}

	for _, tt := range tests {
		t.Run(tt.sourceType, func(t *testing.T) {
			if got := IsValidSourceType(tt.sourceType); got != tt.want {
				t.Fatalf("IsValidSourceType(%q) = %t, want %t", tt.sourceType, got, tt.want)
			}
		})
	}
}
