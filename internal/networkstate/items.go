package networkstate

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"iter"

	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/pgutil"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/protobuf/proto"
)

// networkItems are the items of one network as clients hold them, each kind
// in id order.
type networkItems struct {
	Servers           []*pb.StateServer
	ServerGroups      []*pb.StateServerGroup
	PersistentServers []*pb.StatePersistentServer
}

// contentHashes yields each item's entity and content hash, kind by kind.
func (items networkItems) contentHashes() iter.Seq2[entityKey, uint64] {
	return func(yield func(entityKey, uint64) bool) {
		for _, server := range items.Servers {
			if !yield(entityKey{kind: entityServer, id: [16]byte(server.GetId())}, server.GetContentHash()) {
				return
			}
		}
		for _, serverGroup := range items.ServerGroups {
			if !yield(entityKey{kind: entityServerGroup, id: [16]byte(serverGroup.GetId())}, serverGroup.GetContentHash()) {
				return
			}
		}
		for _, persistentServer := range items.PersistentServers {
			if !yield(entityKey{kind: entityPersistentServer, id: [16]byte(persistentServer.GetId())}, persistentServer.GetContentHash()) {
				return
			}
		}
	}
}

func (items networkItems) presentEntities() map[entityKey]bool {
	present := make(map[entityKey]bool, len(items.Servers)+len(items.ServerGroups)+len(items.PersistentServers))
	for entity := range items.contentHashes() {
		present[entity] = true
	}
	return present
}

// checksum returns the XOR of the content hashes of every item. A client
// compares it with the XOR of the hashes it stored, so it finds a copy that
// went wrong without holding the network's rows.
func (items networkItems) checksum() uint64 {
	var checksum uint64
	for _, contentHash := range items.contentHashes() {
		checksum ^= contentHash
	}
	return checksum
}

func (items networkItems) serverIDs() []pgtype.UUID {
	serverIDs := make([]pgtype.UUID, 0, len(items.Servers))
	for _, server := range items.Servers {
		serverIDs = append(serverIDs, pgtype.UUID{Bytes: [16]byte(server.GetId()), Valid: true})
	}
	return serverIDs
}

// networkRows are the rows of one network's servers, server groups and
// persistent servers, each in id order.
type networkRows struct {
	servers           []db.Server
	serverGroups      []db.ServerGroup
	persistentServers []db.PersistentServer
}

// listNetworkRows reads the rows of networkIDs with one query per table. It
// reads nothing when networkIDs is empty.
func listNetworkRows(ctx context.Context, database db.DBTX, networkIDs []pgtype.UUID) (map[[16]byte]networkRows, error) {
	rowsByNetwork := make(map[[16]byte]networkRows, len(networkIDs))
	if len(networkIDs) == 0 {
		return rowsByNetwork, nil
	}
	queries := db.New(database)
	servers, err := queries.ListNetworkStateServers(ctx, networkIDs)
	if err != nil {
		return nil, fmt.Errorf("list servers: %w", err)
	}
	serverGroups, err := queries.ListNetworkStateServerGroups(ctx, networkIDs)
	if err != nil {
		return nil, fmt.Errorf("list server groups: %w", err)
	}
	persistentServers, err := queries.ListNetworkStatePersistentServers(ctx, networkIDs)
	if err != nil {
		return nil, fmt.Errorf("list persistent servers: %w", err)
	}
	for _, server := range servers {
		rows := rowsByNetwork[server.McNetworkID.Bytes]
		rows.servers = append(rows.servers, server)
		rowsByNetwork[server.McNetworkID.Bytes] = rows
	}
	for _, serverGroup := range serverGroups {
		rows := rowsByNetwork[serverGroup.McNetworkID.Bytes]
		rows.serverGroups = append(rows.serverGroups, serverGroup)
		rowsByNetwork[serverGroup.McNetworkID.Bytes] = rows
	}
	for _, persistentServer := range persistentServers {
		rows := rowsByNetwork[persistentServer.McNetworkID.Bytes]
		rows.persistentServers = append(rows.persistentServers, persistentServer)
		rowsByNetwork[persistentServer.McNetworkID.Bytes] = rows
	}
	return rowsByNetwork, nil
}

// buildNetworkItems fails on the first row that cannot be built.
func buildNetworkItems(rows networkRows) (networkItems, error) {
	var items networkItems
	for _, server := range rows.servers {
		item, err := buildStateServer(server)
		if err != nil {
			return networkItems{}, fmt.Errorf("build server %s: %w", server.ID, err)
		}
		items.Servers = append(items.Servers, item)
	}
	for _, serverGroup := range rows.serverGroups {
		item, err := buildStateServerGroup(serverGroup)
		if err != nil {
			return networkItems{}, fmt.Errorf("build server group %s: %w", serverGroup.ID, err)
		}
		items.ServerGroups = append(items.ServerGroups, item)
	}
	for _, persistentServer := range rows.persistentServers {
		item, err := buildStatePersistentServer(persistentServer)
		if err != nil {
			return networkItems{}, fmt.Errorf("build persistent server %s: %w", persistentServer.ID, err)
		}
		items.PersistentServers = append(items.PersistentServers, item)
	}
	return items, nil
}

// Each item holds its row's columns and, set last, its content hash. The JSON
// columns are encoded as the HTTP API encodes them.

func buildStateServer(row db.Server) (*pb.StateServer, error) {
	propertiesJSON, err := buildPropertiesJSON(row.Properties, "server properties")
	if err != nil {
		return nil, err
	}
	server := &pb.StateServer{
		Id:                 encodeUUID(row.ID),
		ServerGroupId:      encodeOptionalUUID(row.ServerGroupID),
		PersistentServerId: encodeOptionalUUID(row.PersistentServerID),
		ServerhostId:       encodeOptionalUUID(row.ServerhostID),
		NumericalId:        row.NumericalID,
		State:              row.State,
		Ip:                 pgutil.TextPtr(row.Ip),
		Port:               pgutil.Int8Ptr(row.Port),
		MinMemory:          row.MinMemory,
		MaxMemory:          row.MaxMemory,
		MaxPlayers:         row.MaxPlayers,
		PropertiesJson:     propertiesJSON,
		CreatedAtMicros:    row.CreatedAt.Time.UnixMicro(),
		UpdatedAtMicros:    row.UpdatedAt.Time.UnixMicro(),
	}
	server.ContentHash = hashContent(server)
	return server, nil
}

func buildStateServerGroup(row db.ServerGroup) (*pb.StateServerGroup, error) {
	propertiesJSON, err := buildPropertiesJSON(row.Properties, "server group properties")
	if err != nil {
		return nil, err
	}
	deploymentJSON, err := buildConfigJSON[models.DeploymentConfig](row.DeploymentConfig, "server group deployment config")
	if err != nil {
		return nil, err
	}
	scalingJSON, err := buildConfigJSON[models.ScalingConfig](row.ScalingConfig, "server group scaling config")
	if err != nil {
		return nil, err
	}
	workflowsJSON, err := buildConfigJSON[models.WorkflowsConfig](row.WorkflowsConfig, "server group workflows config")
	if err != nil {
		return nil, err
	}
	serverGroup := &pb.StateServerGroup{
		Id:                 encodeUUID(row.ID),
		Name:               row.Name,
		Type:               row.Type,
		MinMemory:          row.MinMemory,
		MaxMemory:          row.MaxMemory,
		MaxPlayers:         row.MaxPlayers,
		Priority:           row.Priority,
		Active:             row.Active,
		Tags:               row.Tags,
		DeploymentStrategy: row.DeploymentStrategy,
		SourceType:         row.SourceType,
		BlueprintId:        encodeOptionalUUID(row.BlueprintID),
		Image:              pgutil.TextPtr(row.Image),
		PropertiesJson:     propertiesJSON,
		DeploymentJson:     deploymentJSON,
		ScalingJson:        scalingJSON,
		WorkflowsJson:      workflowsJSON,
		CreatedAtMicros:    row.CreatedAt.Time.UnixMicro(),
		UpdatedAtMicros:    row.UpdatedAt.Time.UnixMicro(),
	}
	serverGroup.ContentHash = hashContent(serverGroup)
	return serverGroup, nil
}

func buildStatePersistentServer(row db.PersistentServer) (*pb.StatePersistentServer, error) {
	propertiesJSON, err := buildPropertiesJSON(row.Properties, "persistent server properties")
	if err != nil {
		return nil, err
	}
	workflowsJSON, err := buildConfigJSON[models.WorkflowsConfig](row.WorkflowsConfig, "persistent server workflows config")
	if err != nil {
		return nil, err
	}
	persistentServer := &pb.StatePersistentServer{
		Id:              encodeUUID(row.ID),
		Name:            row.Name,
		Type:            row.Type,
		MinMemory:       row.MinMemory,
		MaxMemory:       row.MaxMemory,
		MaxPlayers:      row.MaxPlayers,
		Priority:        row.Priority,
		Active:          row.Active,
		Tags:            row.Tags,
		ServerhostId:    encodeOptionalUUID(row.ServerhostID),
		SourceType:      row.SourceType,
		BlueprintId:     encodeOptionalUUID(row.BlueprintID),
		Image:           pgutil.TextPtr(row.Image),
		PropertiesJson:  propertiesJSON,
		WorkflowsJson:   workflowsJSON,
		CreatedAtMicros: row.CreatedAt.Time.UnixMicro(),
		UpdatedAtMicros: row.UpdatedAt.Time.UnixMicro(),
	}
	persistentServer.ContentHash = hashContent(persistentServer)
	return persistentServer, nil
}

// Decoded and encoded again, so the bytes equal the HTTP API's.
func buildPropertiesJSON(column []byte, columnName string) ([]byte, error) {
	properties, err := pgutil.DecodeJSONObject(column, columnName)
	if err != nil {
		return nil, err
	}
	propertiesJSON, err := json.Marshal(properties)
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", columnName, err)
	}
	return propertiesJSON, nil
}

// buildConfigJSON goes through the type that the HTTP lists decode the column
// into, so a key the column lacks arrives with that type's zero value, as the
// lists show it.
func buildConfigJSON[Config any](column []byte, columnName string) ([]byte, error) {
	var config Config
	if err := json.Unmarshal(column, &config); err != nil {
		return nil, fmt.Errorf("decode %s: %w", columnName, err)
	}
	configJSON, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", columnName, err)
	}
	return configJSON, nil
}

func encodeUUID(id pgtype.UUID) []byte {
	return id.Bytes[:]
}

// encodeOptionalUUID returns nil, an absent proto field, for NULL.
func encodeOptionalUUID(id pgtype.UUID) []byte {
	if !id.Valid {
		return nil
	}
	return id.Bytes[:]
}

// hashContent returns the first 8 bytes, big endian, of the SHA-256 of item
// in the deterministic encoding. A build function calls it before it sets the
// item's content hash, so the hash covers everything else. An item that
// cannot be encoded gets the hash of no bytes; it cannot be sent either,
// because the batch or snapshot that holds it fails to encode.
func hashContent(item proto.Message) uint64 {
	encoded, _ := proto.MarshalOptions{Deterministic: true}.Marshal(item)
	digest := sha256.Sum256(encoded)
	return binary.BigEndian.Uint64(digest[:8])
}
