//go:build integration

package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/events"
	natspkg "controller-v2/internal/nats"
	"controller-v2/internal/networkstate"
	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5/pgtype"
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// jsonb sorts the keys, drops the escapes Go writes for <, > and &, and keeps
// numbers as numeric. The request decodes numbers to float64, so a large
// integer is stored exactly only when Go prints all its digits: 2^53 + 2 is,
// 2^60 would be stored as 1152921504606847000.
const jsonbRewrittenProperties = `{
	"zeta": "last",
	"alpha": {"list": [3, 1, {"b": null, "a": true}], "empty": {}, "flag": false},
	"text": "grüße \"quoted\" <tag> & \\ \n \u00e9 😀",
	"nothing": null,
	"count": 42,
	"debt": -17,
	"half": 0.5,
	"big_integer": 9007199254740994
}`

func TestServerPropertyWritesSkipOnlyUnchangedDocuments(t *testing.T) {
	replace := func(properties string) concurrentServerWrite {
		return concurrentServerWrite{http.MethodPut, `{"properties":` + properties + `}`, (*HTTPNetworkScopedRequest).handleUpdateServerProperties}
	}
	merge := func(properties string) concurrentServerWrite {
		return concurrentServerWrite{http.MethodPatch, `{"properties":` + properties + `}`, (*HTTPNetworkScopedRequest).handlePatchServerProperties}
	}
	remove := func(keys string) concurrentServerWrite {
		return concurrentServerWrite{http.MethodDelete, `{"keys":` + keys + `}`, (*HTTPNetworkScopedRequest).handleDeleteServerProperties}
	}
	replacedResponse := func(properties string) string {
		return `{"message":"Properties updated successfully","properties":` + properties + `}`
	}
	mergedResponse := func(properties string) string {
		return `{"message":"Properties patched successfully","properties":` + properties + `}`
	}
	removedResponse := func(properties, deletedKeys string) string {
		return `{"message":"Properties deleted successfully","properties":` + properties + `,"deleted_keys":` + deletedKeys + `}`
	}
	withNestedFlagFalse := strings.Replace(jsonbRewrittenProperties, `"a": true`, `"a": false`, 1)
	withAddedKey := strings.Replace(jsonbRewrittenProperties, `"zeta": "last",`, `"zeta": "last", "added": true,`, 1)
	withoutZeta := strings.Replace(jsonbRewrittenProperties, `"zeta": "last",`, ``, 1)
	const exponentNumber = `{"huge": 1e21}`

	for _, test := range []struct {
		name             string
		storedProperties string
		write            concurrentServerWrite
		wantResponse     string
		wantRowWritten   bool
	}{
		{"put of the stored document", jsonbRewrittenProperties, replace(jsonbRewrittenProperties), replacedResponse(jsonbRewrittenProperties), false},
		{"patch with an empty document", jsonbRewrittenProperties, merge(`{}`), mergedResponse(jsonbRewrittenProperties), false},
		{"patch with the stored document", jsonbRewrittenProperties, merge(jsonbRewrittenProperties), mergedResponse(jsonbRewrittenProperties), false},
		{"delete of a missing key", jsonbRewrittenProperties, remove(`["missing"]`), removedResponse(jsonbRewrittenProperties, `[]`), false},

		{"put that changes one nested value", jsonbRewrittenProperties, replace(withNestedFlagFalse), replacedResponse(withNestedFlagFalse), true},
		{"put of an empty document", jsonbRewrittenProperties, replace(`{}`), replacedResponse(`{}`), true},
		{"patch that adds a key", jsonbRewrittenProperties, merge(`{"added": true}`), mergedResponse(withAddedKey), true},
		{"delete of a present key", jsonbRewrittenProperties, remove(`["zeta","missing"]`), removedResponse(withoutZeta, `["zeta"]`), true},

		// Go prints 1e21 in exponent form and jsonb prints all its digits, so
		// the comparison sees two different numbers and the unchanged write still runs.
		{"put of a number go prints in exponent form still writes", exponentNumber, replace(exponentNumber), replacedResponse(exponentNumber), true},
	} {
		t.Run(test.name, func(t *testing.T) {
			database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, cleanup()) })
			fixture, err := seedPatchTimestampFixture(t.Context(), database.DB())
			require.NoError(t, err)
			scoped := newPatchTimestampRequest(t, database.Pool(), fixture.networkID, time.Now())
			natsManager := natspkg.NewConnectionManager(webIntegrationEnvironment.NATS())
			scoped.publisher = events.NewEventPublisher(natsManager, nil, networkstate.NewPrimaryCommitReporter(database.Pool(), natsManager))
			serverUpdatedEvents := subscribeServerUpdatedEvents(t, fixture.networkID.String())
			serverID := fixture.serverID.String()

			storeResponse := replace(test.storedProperties).serve(scoped, serverID)
			require.Equal(t, http.StatusOK, storeResponse.Code, storeResponse.Body.String())
			assertServerUpdatedEventCount(t, serverUpdatedEvents, 1)
			rowBefore := readServerPropertiesRow(t, database.Pool(), fixture.serverID)

			response := test.write.serve(scoped, serverID)

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			assert.JSONEq(t, test.wantResponse, response.Body.String())
			rowAfter := readServerPropertiesRow(t, database.Pool(), fixture.serverID)
			if test.wantRowWritten {
				assert.True(t, rowAfter.updatedAt.After(rowBefore.updatedAt), "updated_at moved")
				assertServerUpdatedEventCount(t, serverUpdatedEvents, 1)
			} else {
				assert.Equal(t, rowBefore, rowAfter)
				assertServerUpdatedEventCount(t, serverUpdatedEvents, 0)
			}
		})
	}
}

type serverPropertiesRow struct {
	properties string
	updatedAt  time.Time
}

func readServerPropertiesRow(t *testing.T, database testsupport.DBTX, serverID pgtype.UUID) serverPropertiesRow {
	t.Helper()

	var row serverPropertiesRow
	err := database.QueryRow(t.Context(),
		`SELECT properties::text, updated_at FROM servers WHERE id = $1`, serverID,
	).Scan(&row.properties, &row.updatedAt)
	require.NoError(t, err)
	return row
}

func subscribeServerUpdatedEvents(t *testing.T, networkID string) *natsgo.Subscription {
	t.Helper()

	subscription, err := webIntegrationEnvironment.NATS().SubscribeSync(networkID + ".event.server.updated")
	require.NoError(t, err)
	require.NoError(t, webIntegrationEnvironment.NATS().Flush())
	t.Cleanup(func() { require.NoError(t, subscription.Unsubscribe()) })
	return subscription
}

func assertServerUpdatedEventCount(t *testing.T, subscription *natsgo.Subscription, want int) {
	t.Helper()

	for range want {
		_, err := subscription.NextMsg(5 * time.Second)
		require.NoError(t, err, "server updated event")
	}
	require.NoError(t, webIntegrationEnvironment.NATS().Flush())
	_, err := subscription.NextMsg(200 * time.Millisecond)
	assert.ErrorIs(t, err, natsgo.ErrTimeout, "unexpected server updated event")
}
