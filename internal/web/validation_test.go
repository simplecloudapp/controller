package web

import (
	"strings"
	"testing"
)

func TestIsValidUUID(t *testing.T) {
	tests := []struct {
		input    string
		expected bool
	}{
		{"550e8400-e29b-41d4-a716-446655440000", true},
		{"00000000-0000-0000-0000-000000000000", true},
		{"AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE", true},
		{"", false},
		{"not-a-uuid", false},
		{"550e8400e29b41d4a716446655440000", false},      // Missing hyphens
		{"550e8400-e29b-41d4-a716-44665544000", false},   // Too short
		{"550e8400-e29b-41d4-a716-4466554400000", false}, // Too long
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			if got := IsValidUUID(tt.input); got != tt.expected {
				t.Errorf("IsValidUUID(%q) = %v, want %v", tt.input, got, tt.expected)
			}
		})
	}
}

func TestIsValidPlayerName(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected bool
	}{
		{"valid short name", "Steve", true},
		{"valid max length", "1234567890123456", true}, // 16 chars
		{"valid with underscore", "Steve_123", true},
		{"empty", "", false},
		{"too long", "12345678901234567", false}, // 17 chars
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsValidPlayerName(tt.input); got != tt.expected {
				t.Errorf("IsValidPlayerName(%q) = %v, want %v", tt.input, got, tt.expected)
			}
		})
	}
}

func TestValidateServerName(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr string
	}{
		{
			name:  "letters numbers underscores and hyphens",
			input: "Lobby_01-EU",
		},
		{
			name:    "empty",
			input:   "",
			wantErr: "name is required",
		},
		{
			name:    "leading whitespace",
			input:   " lobby",
			wantErr: "name may only contain ASCII letters, numbers, underscores, and hyphens",
		},
		{
			name:    "trailing whitespace",
			input:   "lobby ",
			wantErr: "name may only contain ASCII letters, numbers, underscores, and hyphens",
		},
		{
			name:    "internal whitespace",
			input:   "main lobby",
			wantErr: "name may only contain ASCII letters, numbers, underscores, and hyphens",
		},
		{
			name:    "punctuation",
			input:   "lobby!",
			wantErr: "name may only contain ASCII letters, numbers, underscores, and hyphens",
		},
		{
			name:    "unicode",
			input:   "löbby",
			wantErr: "name may only contain ASCII letters, numbers, underscores, and hyphens",
		},
		{
			name:    "too long",
			input:   strings.Repeat("a", MaxServerNameLength+1),
			wantErr: "name must be 100 characters or less",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateServerName(tt.input)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("validateServerName(%q) returned error: %v", tt.input, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("validateServerName(%q) returned nil, want %q", tt.input, tt.wantErr)
			}
			if err.Error() != tt.wantErr {
				t.Fatalf("validateServerName(%q) error = %q, want %q", tt.input, err.Error(), tt.wantErr)
			}
		})
	}
}
