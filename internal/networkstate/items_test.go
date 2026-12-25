package networkstate

import (
	"crypto/sha256"
	"encoding/binary"
	"reflect"
	"testing"
	"time"

	"controller-v2/internal/db"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestServerGroupConfigColumnWithMissingKeysArrivesWithTheirDefaults(t *testing.T) {
	row := newServerGroupRowWithEveryColumnSet()
	row.DeploymentConfig = []byte(`{}`)
	row.ScalingConfig = []byte(`{"min_servers":2}`)
	row.WorkflowsConfig = []byte(`null`)

	item, err := buildStateServerGroup(row)

	require.NoError(t, err)
	require.JSONEq(t, `{"strategy":"","hosts":null}`, string(item.GetDeploymentJson()))
	require.JSONEq(t, `{"min_servers":2,"max_servers":0,"scaling_mode":"","available_slots":0,`+
		`"player_threshold":0,"scale_down":{"idle_time":"","ignore_players":false}}`, string(item.GetScalingJson()))
	require.JSONEq(t, `{"when":{"start":null,"stop":null},"manual":null}`, string(item.GetWorkflowsJson()))
}

func TestServerGroupConfigColumnThatIsNotJSONFailsTheItem(t *testing.T) {
	row := newServerGroupRowWithEveryColumnSet()
	row.ScalingConfig = []byte(`{"min_servers":`)

	_, err := buildStateServerGroup(row)

	require.ErrorContains(t, err, "server group scaling config")
}

func TestContentHashIsTheFirstEightBytesOfTheSHA256OfTheItemWithoutItsHash(t *testing.T) {
	server, err := buildStateServer(newServerRowWithEveryColumnSet())
	require.NoError(t, err)
	withoutHash := proto.CloneOf(server)
	withoutHash.ContentHash = 0
	encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(withoutHash)
	require.NoError(t, err)
	digest := sha256.Sum256(encoded)

	require.Equal(t, binary.BigEndian.Uint64(digest[:8]), server.GetContentHash())
}

func TestChecksumIsTheXOROfTheContentHashesOfEveryKind(t *testing.T) {
	server, err := buildStateServer(newServerRowWithEveryColumnSet())
	require.NoError(t, err)
	serverGroup, err := buildStateServerGroup(newServerGroupRowWithEveryColumnSet())
	require.NoError(t, err)
	persistentServer, err := buildStatePersistentServer(newPersistentServerRowWithEveryColumnSet())
	require.NoError(t, err)
	items := networkItems{
		Servers:           []*pb.StateServer{server},
		ServerGroups:      []*pb.StateServerGroup{serverGroup},
		PersistentServers: []*pb.StatePersistentServer{persistentServer},
	}

	checksum := items.checksum()

	require.Equal(t, server.GetContentHash()^serverGroup.GetContentHash()^persistentServer.GetContentHash(), checksum)
}

func TestChecksumOfAnEmptyNetworkIsZero(t *testing.T) {
	require.Zero(t, networkItems{}.checksum())
}

// Every column of the three tables must change the built item, or be on
// this list. A new column fails the test until someone decides whether
// clients need it.
var networkStateIgnoredColumns = map[string][]string{
	"Server": {
		"McNetworkID",     // the copy is per network
		"LastActivity",    // clients get it from the pulse
		"CloudApiVersion", // no client reads it
	},
	"ServerGroup":      {"McNetworkID"},
	"PersistentServer": {"McNetworkID"},
}

func TestEveryColumnChangesTheBuiltItemOrIsIgnored(t *testing.T) {
	tests := []struct {
		name  string
		row   any
		build func(row any) (proto.Message, error)
	}{
		{name: "Server", row: newServerRowWithEveryColumnSet(), build: func(row any) (proto.Message, error) {
			return buildStateServer(row.(db.Server))
		}},
		{name: "ServerGroup", row: newServerGroupRowWithEveryColumnSet(), build: func(row any) (proto.Message, error) {
			return buildStateServerGroup(row.(db.ServerGroup))
		}},
		{name: "PersistentServer", row: newPersistentServerRowWithEveryColumnSet(), build: func(row any) (proto.Message, error) {
			return buildStatePersistentServer(row.(db.PersistentServer))
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ignored := map[string]bool{}
			for _, column := range networkStateIgnoredColumns[test.name] {
				ignored[column] = true
			}
			builtItem := encodeBuiltItem(t, test.build, test.row)
			rowType := reflect.TypeOf(test.row)
			for fieldIndex := range rowType.NumField() {
				column := rowType.Field(fieldIndex).Name
				changedRow := reflect.New(rowType).Elem()
				changedRow.Set(reflect.ValueOf(test.row))
				changeField(t, changedRow.Field(fieldIndex))

				builtChangedItem := encodeBuiltItem(t, test.build, changedRow.Interface())

				if ignored[column] {
					require.Equal(t, builtItem, builtChangedItem, "%s.%s is ignored but changes the item", test.name, column)
					continue
				}
				require.NotEqual(t, builtItem, builtChangedItem, "%s.%s is neither built nor ignored", test.name, column)
			}
		})
	}
}

func encodeBuiltItem(t *testing.T, build func(any) (proto.Message, error), row any) []byte {
	t.Helper()
	item, err := build(row)
	require.NoError(t, err)
	encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(item)
	require.NoError(t, err)
	return encoded
}

func changeField(t *testing.T, field reflect.Value) {
	t.Helper()
	switch value := field.Interface().(type) {
	case pgtype.UUID:
		value.Bytes[15]++
		value.Valid = true
		field.Set(reflect.ValueOf(value))
	case pgtype.Text:
		field.Set(reflect.ValueOf(pgtype.Text{String: value.String + "-changed", Valid: true}))
	case pgtype.Int8:
		field.Set(reflect.ValueOf(pgtype.Int8{Int64: value.Int64 + 1, Valid: true}))
	case pgtype.Timestamptz:
		field.Set(reflect.ValueOf(pgtype.Timestamptz{Time: value.Time.Add(time.Microsecond), Valid: true}))
	case string:
		field.SetString(value + "-changed")
	case int32:
		field.SetInt(int64(value) + 1)
	case int64:
		field.SetInt(value + 1)
	case bool:
		field.SetBool(!value)
	case []string:
		field.Set(reflect.ValueOf(append(append([]string{}, value...), "changed")))
	case []byte:
		field.SetBytes([]byte(`{"changed":true}`))
	default:
		t.Fatalf("no way to change a %T; extend changeField", value)
	}
}

var rowTimestamp = time.Date(2026, 11, 17, 12, 30, 45, 123456000, time.UTC)

func newUUIDEndingIn(last byte) pgtype.UUID {
	return pgtype.UUID{Bytes: [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, last}, Valid: true}
}

func newServerRowWithEveryColumnSet() db.Server {
	return db.Server{
		ID:            newUUIDEndingIn(1),
		McNetworkID:   newUUIDEndingIn(2),
		ServerGroupID: newUUIDEndingIn(3),
		ServerhostID:  newUUIDEndingIn(4),
		NumericalID:   7,
		Ip:            pgtype.Text{String: "10.0.0.7", Valid: true},
		Port:          pgtype.Int8{Int64: 30007, Valid: true},
		MinMemory:     512,
		MaxMemory:     1024,
		MaxPlayers:    20,
		Properties:    []byte(`{"motd":"hi"}`),
		State:         "AVAILABLE",
		CreatedAt:     pgtype.Timestamptz{Time: rowTimestamp, Valid: true},
		UpdatedAt:     pgtype.Timestamptz{Time: rowTimestamp, Valid: true},
		LastActivity:  pgtype.Timestamptz{Time: rowTimestamp, Valid: true},
		// PersistentServerID stays NULL, as the parent check requires; the
		// test changes it to a value, which the item shows.
	}
}

func newServerGroupRowWithEveryColumnSet() db.ServerGroup {
	return db.ServerGroup{
		ID:                 newUUIDEndingIn(11),
		McNetworkID:        newUUIDEndingIn(2),
		Name:               "lobby",
		Type:               "SERVER",
		MinMemory:          512,
		MaxMemory:          1024,
		MaxPlayers:         20,
		Tags:               []string{"public"},
		Properties:         []byte(`{"motd":"hi"}`),
		DeploymentStrategy: "RECREATE",
		DeploymentConfig:   []byte(`{"strategy":"whitelist"}`),
		ScalingConfig:      []byte(`{"min_servers":1}`),
		WorkflowsConfig:    []byte(`{"manual":["restart"]}`),
		SourceType:         "blueprint",
		BlueprintID:        newUUIDEndingIn(12),
		Image:              pgtype.Text{String: "lobby:latest", Valid: true},
		CreatedAt:          pgtype.Timestamptz{Time: rowTimestamp, Valid: true},
		UpdatedAt:          pgtype.Timestamptz{Time: rowTimestamp, Valid: true},
		Active:             true,
		Priority:           3,
	}
}

func newPersistentServerRowWithEveryColumnSet() db.PersistentServer {
	return db.PersistentServer{
		ID:              newUUIDEndingIn(21),
		McNetworkID:     newUUIDEndingIn(2),
		Name:            "survival",
		Type:            "SERVER",
		MinMemory:       1024,
		MaxMemory:       2048,
		MaxPlayers:      50,
		Tags:            []string{"main"},
		Properties:      []byte(`{"seed":1}`),
		ServerhostID:    newUUIDEndingIn(4),
		WorkflowsConfig: []byte(`{"manual":["backup"]}`),
		SourceType:      "image",
		BlueprintID:     newUUIDEndingIn(12),
		Image:           pgtype.Text{String: "survival:latest", Valid: true},
		Active:          true,
		CreatedAt:       pgtype.Timestamptz{Time: rowTimestamp, Valid: true},
		UpdatedAt:       pgtype.Timestamptz{Time: rowTimestamp, Valid: true},
		Priority:        2,
	}
}
