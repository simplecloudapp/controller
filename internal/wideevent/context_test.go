package wideevent

import (
	"context"
	"testing"
)

func TestFromContext_NoEvent(t *testing.T) {
	ctx := context.Background()

	retrieved := FromContext(ctx)
	if retrieved != nil {
		t.Error("expected nil when no event in context")
	}
}
