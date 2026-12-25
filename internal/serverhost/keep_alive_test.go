package serverhost

import (
	"testing"

	controllerv2 "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestCheckForUpdate(t *testing.T) {
	testCases := []struct {
		name           string
		targeted       pgtype.Text
		currentVersion string
		wantNeeds      bool
		wantVersion    string
	}{
		{
			name:           "no targeted version",
			targeted:       pgtype.Text{},
			currentVersion: "1.0.0",
			wantNeeds:      false,
			wantVersion:    "",
		},
		{
			name: "empty current version",
			targeted: pgtype.Text{
				String: "2.0.0",
				Valid:  true,
			},
			currentVersion: "",
			wantNeeds:      false,
			wantVersion:    "",
		},
		{
			name: "current matches targeted",
			targeted: pgtype.Text{
				String: "2.0.0",
				Valid:  true,
			},
			currentVersion: "2.0.0",
			wantNeeds:      false,
			wantVersion:    "2.0.0",
		},
		{
			name: "current differs from targeted",
			targeted: pgtype.Text{
				String: "2.1.0",
				Valid:  true,
			},
			currentVersion: "2.0.0",
			wantNeeds:      true,
			wantVersion:    "2.1.0",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gotNeeds, gotVersion := checkForUpdate(tc.targeted, tc.currentVersion)
			if gotNeeds != tc.wantNeeds {
				t.Fatalf("checkForUpdate() needs = %v, want %v", gotNeeds, tc.wantNeeds)
			}
			if gotVersion != tc.wantVersion {
				t.Fatalf("checkForUpdate() version = %q, want %q", gotVersion, tc.wantVersion)
			}
		})
	}
}

func TestNormalizedJavaVersions(t *testing.T) {
	testCases := []struct {
		name string
		in   []int32
		want []int32
	}{
		{
			name: "empty",
			in:   nil,
			want: []int32{},
		},
		{
			name: "sorts and deduplicates",
			in:   []int32{21, 8, 21, 17},
			want: []int32{8, 17, 21},
		},
		{
			name: "drops invalid versions",
			in:   []int32{0, -1, 25, 8},
			want: []int32{8, 25},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizedJavaVersions(tc.in)
			if len(got) != len(tc.want) {
				t.Fatalf("normalizedJavaVersions() len = %d, want %d (%v)", len(got), len(tc.want), got)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("normalizedJavaVersions()[%d] = %d, want %d (%v)", i, got[i], tc.want[i], got)
				}
			}
		})
	}
}

func TestNormalizedResourceSpecs(t *testing.T) {
	t.Run("absent specs preserve values reported by newer clients", func(t *testing.T) {
		got := normalizedResourceSpecs(nil)
		if got.Reported {
			t.Fatal("Reported = true, want false")
		}
	})

	t.Run("valid specs are normalized for persistence", func(t *testing.T) {
		got := normalizedResourceSpecs(&controllerv2.ServerhostResourceSpecs{
			TotalMemoryBytes:        34_359_738_368,
			TotalDiskSpaceBytes:     1_000_204_886_016,
			AvailableDiskSpaceBytes: 750_153_664_512,
			OperatingSystem:         "  Linux ",
			OperatingSystemVersion:  " 6.8.0-40-generic ",
			Architecture:            " amd64 ",
		})

		if !got.Reported {
			t.Fatal("Reported = false, want true")
		}
		assertInt8(t, "TotalMemoryBytes", got.TotalMemoryBytes, 34_359_738_368, true)
		assertInt8(t, "TotalDiskSpaceBytes", got.TotalDiskSpaceBytes, 1_000_204_886_016, true)
		assertInt8(t, "AvailableDiskSpaceBytes", got.AvailableDiskSpaceBytes, 750_153_664_512, true)
		assertText(t, "OperatingSystem", got.OperatingSystem, "Linux", true)
		assertText(t, "OperatingSystemVersion", got.OperatingSystemVersion, "6.8.0-40-generic", true)
		assertText(t, "Architecture", got.Architecture, "amd64", true)
	})

	t.Run("invalid numbers and blank text become null", func(t *testing.T) {
		got := normalizedResourceSpecs(&controllerv2.ServerhostResourceSpecs{
			TotalMemoryBytes:        -1,
			TotalDiskSpaceBytes:     100,
			AvailableDiskSpaceBytes: 101,
			OperatingSystem:         " ",
			OperatingSystemVersion:  "\t",
			Architecture:            "\n",
		})

		assertInt8(t, "TotalMemoryBytes", got.TotalMemoryBytes, 0, false)
		assertInt8(t, "AvailableDiskSpaceBytes", got.AvailableDiskSpaceBytes, 0, false)
		assertText(t, "OperatingSystem", got.OperatingSystem, "", false)
		assertText(t, "OperatingSystemVersion", got.OperatingSystemVersion, "", false)
		assertText(t, "Architecture", got.Architecture, "", false)
	})

	t.Run("zero available disk space is retained", func(t *testing.T) {
		got := normalizedResourceSpecs(&controllerv2.ServerhostResourceSpecs{
			TotalDiskSpaceBytes:     100,
			AvailableDiskSpaceBytes: 0,
		})
		assertInt8(t, "AvailableDiskSpaceBytes", got.AvailableDiskSpaceBytes, 0, true)
	})
}

func assertInt8(t *testing.T, name string, got pgtype.Int8, want int64, wantValid bool) {
	t.Helper()
	if got.Valid != wantValid || got.Int64 != want {
		t.Fatalf("%s = %+v, want value %d valid %t", name, got, want, wantValid)
	}
}

func assertText(t *testing.T, name string, got pgtype.Text, want string, wantValid bool) {
	t.Helper()
	if got.Valid != wantValid || got.String != want {
		t.Fatalf("%s = %+v, want value %q valid %t", name, got, want, wantValid)
	}
}
