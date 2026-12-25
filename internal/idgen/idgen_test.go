package idgen

import (
	"bytes"
	"testing"
	"time"
)

func TestGeneratorProducesDeterministicSequence(t *testing.T) {
	t.Parallel()

	generator := New(bytes.NewReader(make([]byte, 128)))

	name, err := generator.ReadableName()
	if err != nil {
		t.Fatalf("generate readable name: %v", err)
	}
	if want := "autumn-brook-100"; name != want {
		t.Fatalf("ReadableName() = %q, want %q", name, want)
	}

	password, err := generator.PasswordWithoutSymbols(8)
	if err != nil {
		t.Fatalf("generate password: %v", err)
	}
	if want := "aaaaaaaa"; password != want {
		t.Fatalf("PasswordWithoutSymbols(8) = %q, want %q", password, want)
	}
}

func TestGeneratorUUIDOutputsAreRepeatable(t *testing.T) {
	t.Parallel()

	instant := time.Date(2026, time.July, 27, 8, 9, 10, 123456789, time.FixedZone("test", 2*60*60))
	type generatedIDs struct {
		uuid         string
		combinedUUID string
		combinedName string
		shortUUID    string
	}
	want := generatedIDs{
		uuid:         "019fa231-07eb-76f8-8000-000000000000",
		combinedUUID: "019fa231-07eb-76f9-8000-000000000000",
		combinedName: "autumn-brook-100",
		shortUUID:    "019fa231",
	}

	for run := 0; run < 2; run++ {
		generator := NewWithTimeSource(bytes.NewReader(make([]byte, 128)), func() time.Time {
			return instant
		})

		got := generatedIDs{}
		var err error
		got.uuid, err = generator.UUIDv7()
		if err != nil {
			t.Fatalf("run %d: generate UUIDv7: %v", run, err)
		}
		got.combinedUUID, got.combinedName, err = generator.CombinedID()
		if err != nil {
			t.Fatalf("run %d: generate combined ID: %v", run, err)
		}
		got.shortUUID, err = generator.ShortUUID()
		if err != nil {
			t.Fatalf("run %d: generate short UUID: %v", run, err)
		}

		if got != want {
			t.Fatalf("run %d: generated IDs = %#v, want %#v", run, got, want)
		}
	}
}
