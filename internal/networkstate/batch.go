package networkstate

import (
	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5/pgtype"
)

// entityKind is the kind of row a change log entry names, as the revision
// trigger writes it.
type entityKind string

const (
	entityServer           entityKind = "server"
	entityServerGroup      entityKind = "server_group"
	entityPersistentServer entityKind = "persistent_server"
)

// entityKey names one item of a network. Items of different kinds may share
// an id.
type entityKey struct {
	kind entityKind
	id   [16]byte
}

// changeEntry is one change log entry above the relayed revision.
type changeEntry struct {
	Revision uint64
	Kind     entityKind
	EntityID pgtype.UUID
}

// buildBatch returns the batch that takes a client from network's relayed
// revision to its head revision: every changed entity once, as its item, or
// as its id when items no longer hold it. When changes lack a revision of
// that range, it returns the gap batch.
func buildBatch(network ownedNetwork, items networkItems, changes []changeEntry, historyID uint64) *pb.StateBatch {
	if !coversEveryRevision(network, changes) {
		return buildGapBatch(network, historyID)
	}

	changedEntities := collectChangedEntities(changes)
	changed := make(map[entityKey]bool, len(changedEntities))
	for _, entity := range changedEntities {
		changed[entity] = true
	}
	batch := &pb.StateBatch{
		HistoryId:         historyID,
		BaseRevision:      network.RelayedRevision,
		Revision:          network.HeadRevision,
		Servers:           selectChangedItems(items.Servers, entityServer, changed),
		ServerGroups:      selectChangedItems(items.ServerGroups, entityServerGroup, changed),
		PersistentServers: selectChangedItems(items.PersistentServers, entityPersistentServer, changed),
	}
	presentEntities := items.presentEntities()
	for _, entity := range changedEntities {
		if presentEntities[entity] {
			continue
		}
		deletedID := entity.id[:]
		switch entity.kind {
		case entityServer:
			batch.DeletedServerIds = append(batch.DeletedServerIds, deletedID)
		case entityServerGroup:
			batch.DeletedServerGroupIds = append(batch.DeletedServerGroupIds, deletedID)
		case entityPersistentServer:
			batch.DeletedPersistentServerIds = append(batch.DeletedPersistentServerIds, deletedID)
		}
	}
	return batch
}

// buildGapBatch returns a batch that holds no items and starts at network's
// head revision, so that every client behind it reloads.
func buildGapBatch(network ownedNetwork, historyID uint64) *pb.StateBatch {
	return &pb.StateBatch{
		HistoryId:    historyID,
		BaseRevision: network.HeadRevision,
		Revision:     network.HeadRevision,
	}
}

// coversEveryRevision reports whether every revision above network's relayed
// revision, up to its head revision, has an entry in changes. A transaction
// that takes a revision writes at least one, unless its network was
// inactive.
func coversEveryRevision(network ownedNetwork, changes []changeEntry) bool {
	covered := make(map[uint64]bool, len(changes))
	for _, change := range changes {
		if change.Revision > network.RelayedRevision && change.Revision <= network.HeadRevision {
			covered[change.Revision] = true
		}
	}
	return uint64(len(covered)) == network.HeadRevision-network.RelayedRevision
}

// collectChangedEntities returns each changed entity once, in the order of
// its first entry.
func collectChangedEntities(changes []changeEntry) []entityKey {
	seen := make(map[entityKey]bool, len(changes))
	entities := make([]entityKey, 0, len(changes))
	for _, change := range changes {
		entity := entityKey{kind: change.Kind, id: change.EntityID.Bytes}
		if seen[entity] {
			continue
		}
		seen[entity] = true
		entities = append(entities, entity)
	}
	return entities
}

type identifiedItem interface {
	GetId() []byte
}

func selectChangedItems[Item identifiedItem](items []Item, kind entityKind, changed map[entityKey]bool) []Item {
	var selected []Item
	for _, item := range items {
		if changed[entityKey{kind: kind, id: [16]byte(item.GetId())}] {
			selected = append(selected, item)
		}
	}
	return selected
}
