package models

import (
	"reflect"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
)

// swag cannot read Go constants, so the OpenAPI maximum tags repeat the limits by hand.
func TestScalingConfigMaximumTagsMatchLimits(t *testing.T) {
	t.Parallel()

	tests := []struct {
		field string
		limit int
	}{
		{field: "MinServers", limit: MaxServerGroupServers},
		{field: "MaxServers", limit: MaxServerGroupServers},
		{field: "AvailableSlots", limit: MaxServerGroupAvailableSlots},
	}
	scalingConfigType := reflect.TypeFor[ScalingConfig]()
	for _, tt := range tests {
		t.Run(tt.field, func(t *testing.T) {
			t.Parallel()

			field, found := scalingConfigType.FieldByName(tt.field)
			maximumTag := field.Tag.Get("maximum")

			assert.True(t, found)
			assert.Equal(t, strconv.Itoa(tt.limit), maximumTag)
		})
	}
}
