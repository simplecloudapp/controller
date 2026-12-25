package events

import (
	"context"
	"errors"
	"testing"

	controllerpb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	playerpb "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	"controller-v2/internal/db"
	"controller-v2/internal/networkstate"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const stateEventNetworkID = "0e000000-0000-4000-8000-000000000001"

type recordingCommitReporter struct {
	head     networkstate.Head
	err      error
	reported []pgtype.UUID
}

func (r *recordingCommitReporter) ReportCommit(_ context.Context, networkID pgtype.UUID) (networkstate.Head, error) {
	r.reported = append(r.reported, networkID)
	return r.head, r.err
}

func newFailingCommitReporter() *recordingCommitReporter {
	return &recordingCommitReporter{err: errors.New("database down")}
}

func TestEventsAboutServersGroupsAndPersistentServersCarryTheNetworkHeadAndReportTheCommit(t *testing.T) {
	recorder := newRecordingEventNATS(t)
	commitReporter := &recordingCommitReporter{head: networkstate.Head{HistoryID: 18446744073709551614, Revision: 812}}
	publisher := NewEventPublisher(recorder.manager, nil, commitReporter)
	server := &db.Server{ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}}
	groupConfig := &controllerpb.ServerGroupConfig{BaseConfig: &controllerpb.BaseServerConfig{}}
	persistentConfig := &controllerpb.PersistentServerConfig{BaseConfig: &controllerpb.BaseServerConfig{}}

	publisher.ServerStarted(stateEventNetworkID, server, groupConfig)
	publisher.ServerGroupUpdated(stateEventNetworkID, "group-1", groupConfig)
	publisher.PersistentServerStarted(stateEventNetworkID, server, persistentConfig)

	publications := recorder.publicationsAfterFlush(t)
	require.Len(t, publications, 3)
	for _, publication := range publications {
		assert.Contains(t, publication.header, "X-SC-State-History: 18446744073709551614\r\n", publication.subject)
		assert.Contains(t, publication.header, "X-SC-State-Revision: 812\r\n", publication.subject)
	}
	networkID := pgtype.UUID{Bytes: uuid.MustParse(stateEventNetworkID), Valid: true}
	require.Equal(t, []pgtype.UUID{networkID, networkID, networkID}, commitReporter.reported)
}

func TestEventGoesOutWithoutRevisionHeadersWhenTheCommitReportFails(t *testing.T) {
	recorder := newRecordingEventNATS(t)
	publisher := NewEventPublisher(recorder.manager, nil, newFailingCommitReporter())

	publisher.ServerGroupUpdated(stateEventNetworkID, "group-1", &controllerpb.ServerGroupConfig{})

	publications := recorder.publicationsAfterFlush(t)
	require.Len(t, publications, 1, "the change committed, so its event still goes out")
	assert.Equal(t, stateEventNetworkID+".event.group.updated", publications[0].subject)
	assert.Empty(t, publications[0].header)
}

func TestPlayerAndBlueprintEventsCarryNoHeadAndReportNoCommit(t *testing.T) {
	recorder := newRecordingEventNATS(t)
	commitReporter := &recordingCommitReporter{head: networkstate.Head{HistoryID: 1, Revision: 2}}
	publisher := NewEventPublisher(recorder.manager, nil, commitReporter)

	publisher.PlayerLogin(stateEventNetworkID, "player-1", true, false, &playerpb.PlayerConfig{})
	publisher.BlueprintCreated(stateEventNetworkID, "blueprint-1", &controllerpb.BlueprintConfig{})

	publications := recorder.publicationsAfterFlush(t)
	require.Len(t, publications, 2)
	for _, publication := range publications {
		assert.Empty(t, publication.header, publication.subject)
	}
	require.Empty(t, commitReporter.reported)
}
