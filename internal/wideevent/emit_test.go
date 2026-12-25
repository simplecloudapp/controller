package wideevent

import "testing"

func TestSuccessfulHeapUsageReportsAreSampled(t *testing.T) {
	event := &WideEvent{Operation: "server_heap_usage"}

	if !shouldSampleSuccessType(event) {
		t.Fatal("successful heap usage reports are logged in full, want them sampled")
	}
}
