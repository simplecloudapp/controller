package web

import (
	"context"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"errors"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestPluginInstallHelpersReturnTypedHandlerErrors(t *testing.T) {
	s := &HTTPNetworkScopedRequest{}
	counts, err := s.installPluginCollectionsForServerGroup(
		t.Context(),
		&pluginInstallationTestQueries{},
		mustUUID(t, "00000000-0000-0000-0000-000000000001"),
		[]string{"not-a-uuid"},
	)
	if err == nil {
		t.Fatalf("expected invalid collection id error")
	}
	if counts.created != 0 || counts.skipped != 0 {
		t.Fatalf("expected no installation counts, got created=%d skipped=%d", counts.created, counts.skipped)
	}

	var opErr *operationError
	if !errors.As(err, &opErr) {
		t.Fatalf("expected operationError, got %T", err)
	}
	if opErr.kind != operationErrorInvalid {
		t.Fatalf("expected invalid operation error, got %v", opErr.kind)
	}
}

func TestClassifySinglePluginTarget(t *testing.T) {
	serverGroupID := "server-group"
	persistentServerID := "persistent-server"
	tests := []struct {
		name               string
		serverGroupID      *string
		persistentServerID *string
		want               singlePluginTargetKind
	}{
		{name: "missing", want: singlePluginTargetMissing},
		{name: "server group", serverGroupID: &serverGroupID, want: singlePluginTargetServerGroup},
		{name: "persistent server", persistentServerID: &persistentServerID, want: singlePluginTargetPersistentServer},
		{
			name:               "ambiguous",
			serverGroupID:      &serverGroupID,
			persistentServerID: &persistentServerID,
			want:               singlePluginTargetAmbiguous,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := classifySinglePluginTarget(test.serverGroupID, test.persistentServerID); got != test.want {
				t.Fatalf("expected classification %d, got %d", test.want, got)
			}
		})
	}
}

func TestValidatePluginReferenceInputPreservesBranchSemantics(t *testing.T) {
	validPluginID := "00000000-0000-0000-0000-000000000001"
	invalidPluginID := "not-a-uuid"
	name := "LuckPerms"
	longName := string(make([]byte, 101))
	sourceType := "MODRINTH"
	invalidSourceType := "UNKNOWN"
	sourceValue := "luckperms"
	version := "1.2.3"
	tests := []struct {
		name        string
		input       models.PluginReferenceInput
		wantKind    pluginReferenceKind
		wantMessage string
	}{
		{
			name:     "plugin id",
			input:    models.PluginReferenceInput{PluginID: &validPluginID, Version: &version, Required: true},
			wantKind: pluginReferenceByID,
		},
		{
			name: "plugin id ignores partial details",
			input: models.PluginReferenceInput{
				PluginID:   &validPluginID,
				PluginName: &name,
			},
			wantKind: pluginReferenceByID,
		},
		{
			name: "plugin details",
			input: models.PluginReferenceInput{
				PluginName:  &name,
				SourceType:  &sourceType,
				SourceValue: &sourceValue,
				Version:     &version,
				Required:    true,
			},
			wantKind: pluginReferenceByDetails,
		},
		{
			name:        "missing reference",
			input:       models.PluginReferenceInput{},
			wantMessage: "Either plugin_id OR (plugin_name, source_type, source_value) must be provided",
		},
		{
			name:        "partial details count as missing",
			input:       models.PluginReferenceInput{PluginName: &name},
			wantMessage: "Either plugin_id OR (plugin_name, source_type, source_value) must be provided",
		},
		{
			name: "complete details conflict before plugin id format validation",
			input: models.PluginReferenceInput{
				PluginID:    &invalidPluginID,
				PluginName:  &name,
				SourceType:  &sourceType,
				SourceValue: &sourceValue,
			},
			wantMessage: "Cannot provide both plugin_id and plugin details (plugin_name, source_type, source_value)",
		},
		{
			name:        "invalid plugin id",
			input:       models.PluginReferenceInput{PluginID: &invalidPluginID},
			wantMessage: "Invalid plugin ID format",
		},
		{
			name: "long name before source type",
			input: models.PluginReferenceInput{
				PluginName:  &longName,
				SourceType:  &invalidSourceType,
				SourceValue: &sourceValue,
			},
			wantMessage: "Plugin name must be 100 characters or less",
		},
		{
			name: "invalid source type",
			input: models.PluginReferenceInput{
				PluginName:  &name,
				SourceType:  &invalidSourceType,
				SourceValue: &sourceValue,
			},
			wantMessage: "Source type is invalid. Must be one of: URL, MODRINTH, SPIGOT, HANGAR",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			validated, err := validatePluginReferenceInput(test.input)
			if test.wantMessage != "" {
				if err == nil || err.Error() != test.wantMessage {
					t.Fatalf("expected error %q, got %v", test.wantMessage, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected no error, got %v", err)
			}
			if validated.kind != test.wantKind {
				t.Fatalf("expected reference kind %d, got %d", test.wantKind, validated.kind)
			}
			if test.input.Version != nil && (!validated.version.Valid || validated.version.String != *test.input.Version) {
				t.Fatalf("expected normalized version %q, got %#v", *test.input.Version, validated.version)
			}
			if validated.required != test.input.Required {
				t.Fatalf("expected required=%t, got %t", test.input.Required, validated.required)
			}
		})
	}
}

func TestFilterPluginCollectionAssignmentsPreservesFilterOrder(t *testing.T) {
	collectionID := mustUUID(t, "00000000-0000-0000-0000-000000000010")
	otherCollectionID := mustUUID(t, "00000000-0000-0000-0000-000000000011")
	groupID := mustUUID(t, "00000000-0000-0000-0000-000000000012")
	persistentServerID := mustUUID(t, "00000000-0000-0000-0000-000000000013")
	rows := []db.ListPluginCollectionAssignmentsWithDetailsForNetworkRow{
		{
			PluginCollectionID: otherCollectionID,
			ServerGroupID:      groupID,
			PersistentServerID: persistentServerID,
		},
		{
			PluginCollectionID: collectionID,
			ServerGroupID:      groupID,
		},
		{
			PluginCollectionID: collectionID,
			PersistentServerID: persistentServerID,
		},
	}

	assignments, err := filterPluginCollectionAssignments(
		rows,
		true,
		collectionID,
		pluginTargetSet([]pluginInstallationTarget{persistentServerPluginTarget(persistentServerID)}),
	)
	if err != nil {
		t.Fatalf("expected invalid row outside collection filter to be ignored, got %v", err)
	}
	if len(assignments) != 1 {
		t.Fatalf("expected one matching assignment, got %d", len(assignments))
	}
	if assignments[0].pluginCollectionID != collectionID ||
		assignments[0].target.key() != persistentServerPluginTarget(persistentServerID).key() {
		t.Fatalf("unexpected filtered assignment: %#v", assignments[0])
	}
}

func TestResolvePluginReferenceAllowsExistingNameWithDifferentSource(t *testing.T) {
	s := &HTTPNetworkScopedRequest{}
	modrinthSourceType := "MODRINTH"
	modrinthSourceValue := "luckperms"
	queries := &pluginInstallationTestQueries{
		pluginsByDetails: map[string]db.Plugin{
			pluginDetailsKey("LuckPerms", modrinthSourceType, modrinthSourceValue): {
				ID:          mustUUID(t, "00000000-0000-0000-0000-000000000001"),
				Name:        "LuckPerms",
				SourceType:  modrinthSourceType,
				SourceValue: modrinthSourceValue,
			},
		},
	}
	name := "LuckPerms"
	sourceType := "URL"
	sourceValue := "https://example.test/luckperms.jar"

	resolved, err := s.resolvePluginReferenceInput(t.Context(), queries, models.PluginReferenceInput{
		PluginName:  &name,
		SourceType:  &sourceType,
		SourceValue: &sourceValue,
	})
	if err != nil {
		t.Fatalf("expected provider variant to resolve, got %v", err)
	}
	if resolved.plugin.SourceType != sourceType || resolved.plugin.SourceValue != sourceValue {
		t.Fatalf("expected %s plugin source %q, got %s %q", sourceType, sourceValue, resolved.plugin.SourceType, resolved.plugin.SourceValue)
	}
	if len(queries.pluginsByDetails) != 2 {
		t.Fatalf("expected both provider variants to exist, got %d", len(queries.pluginsByDetails))
	}
	if !resolved.created {
		t.Fatalf("expected the new provider variant to be reported as created")
	}

	existing, err := s.resolvePluginReferenceInput(t.Context(), queries, models.PluginReferenceInput{
		PluginName:  &name,
		SourceType:  &modrinthSourceType,
		SourceValue: &modrinthSourceValue,
	})
	if err != nil {
		t.Fatalf("expected existing plugin to resolve, got %v", err)
	}
	if existing.created {
		t.Fatalf("expected an existing plugin not to be reported as created")
	}
}

func TestDirectPluginMetadataWinsOverCollectionPluginMetadata(t *testing.T) {
	s := &HTTPNetworkScopedRequest{}
	groupID := mustUUID(t, "00000000-0000-0000-0000-000000000010")
	pluginID := mustUUID(t, "00000000-0000-0000-0000-000000000011")
	collectionID := mustUUID(t, "00000000-0000-0000-0000-000000000012")
	directVersion := "direct-version"
	collectionVersion := pgtype.Text{String: "collection-version", Valid: true}
	name := "LuckPerms"
	sourceType := "MODRINTH"
	sourceValue := "luckperms"

	queries := &pluginInstallationTestQueries{
		pluginsByDetails: map[string]db.Plugin{
			pluginDetailsKey(name, sourceType, sourceValue): {
				ID:          pluginID,
				Name:        name,
				SourceType:  sourceType,
				SourceValue: sourceValue,
			},
		},
		collections: map[string]db.PluginCollection{
			collectionID.String(): {ID: collectionID, Name: "Base"},
		},
		collectionPlugins: map[string][]db.ListPluginCollectionPluginsWithDetailsForCollectionByNetworkRow{
			collectionID.String(): {
				{
					PluginID:    pluginID,
					PluginName:  name,
					SourceType:  sourceType,
					SourceValue: sourceValue,
					Version:     collectionVersion,
					Required:    false,
				},
			},
		},
		assignments: map[string]db.CreatePluginAssignmentParams{},
	}

	counts, err := s.installDirectPluginsBeforeCollectionsForServerGroup(t.Context(), queries, groupID, []models.PluginReferenceInput{
		{
			PluginName:  &name,
			SourceType:  &sourceType,
			SourceValue: &sourceValue,
			Version:     &directVersion,
			Required:    true,
		},
	}, []string{collectionID.String()})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if counts.created != 1 || counts.skipped != 1 {
		t.Fatalf("expected 1 created and 1 skipped, got created=%d skipped=%d", counts.created, counts.skipped)
	}

	assignment := queries.assignments[pluginAssignmentKey(pluginID, groupID, pgtype.UUID{})]
	if !assignment.Version.Valid || assignment.Version.String != directVersion {
		t.Fatalf("expected direct version %q, got %#v", directVersion, assignment.Version)
	}
	if !assignment.Required {
		t.Fatalf("expected direct required flag to win")
	}
}

func TestEnsureExistingCollectionAssignmentStillMaterializesPlugins(t *testing.T) {
	s := &HTTPNetworkScopedRequest{}
	groupID := mustUUID(t, "00000000-0000-0000-0000-000000000030")
	pluginID := mustUUID(t, "00000000-0000-0000-0000-000000000031")
	collectionID := mustUUID(t, "00000000-0000-0000-0000-000000000032")
	queries := &pluginInstallationTestQueries{
		collectionAssignments: map[string]struct{}{
			pluginCollectionAssignmentKey(collectionID, groupID, pgtype.UUID{}): {},
		},
		collectionPlugins: map[string][]db.ListPluginCollectionPluginsWithDetailsForCollectionByNetworkRow{
			collectionID.String(): {
				{
					PluginID:    pluginID,
					PluginName:  "LuckPerms",
					SourceType:  "MODRINTH",
					SourceValue: "luckperms",
					Version:     pgtype.Text{String: "collection-version", Valid: true},
					Required:    true,
				},
			},
		},
		assignments: map[string]db.CreatePluginAssignmentParams{},
	}

	counts, err := s.ensurePluginCollectionInstalledOnServerGroup(t.Context(), queries, db.PluginCollection{ID: collectionID, Name: "essentials"}, groupID)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if counts.created != 1 || counts.skipped != 0 {
		t.Fatalf("expected 1 created and 0 skipped, got created=%d skipped=%d", counts.created, counts.skipped)
	}
	if _, ok := queries.assignments[pluginAssignmentKey(pluginID, groupID, pgtype.UUID{})]; !ok {
		t.Fatalf("expected collection plugin to be materialized")
	}
	if len(counts.createdCollectionAssignments) != 0 {
		t.Fatalf("expected the existing collection assignment not to be listed, got %#v", counts.createdCollectionAssignments)
	}
	if len(counts.createdAssignments) != 1 || counts.createdAssignments[0].pluginName != "LuckPerms" {
		t.Fatalf("expected the materialized assignment to be listed, got %#v", counts.createdAssignments)
	}
}

func TestEnsureNewCollectionAssignmentIsListed(t *testing.T) {
	s := &HTTPNetworkScopedRequest{}
	groupID := mustUUID(t, "00000000-0000-0000-0000-000000000033")
	collectionID := mustUUID(t, "00000000-0000-0000-0000-000000000034")
	queries := &pluginInstallationTestQueries{}

	counts, err := s.ensurePluginCollectionInstalledOnServerGroup(t.Context(), queries, db.PluginCollection{ID: collectionID, Name: "essentials"}, groupID)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if len(counts.createdCollectionAssignments) != 1 || counts.createdCollectionAssignments[0].collectionName != "essentials" ||
		counts.createdCollectionAssignments[0].assignment.ServerGroupID != groupID {
		t.Fatalf("expected the created collection assignment to be listed, got %#v", counts.createdCollectionAssignments)
	}
}

func TestPluginTargetLocksAreDeduplicatedAndSorted(t *testing.T) {
	s := &HTTPNetworkScopedRequest{}
	groupID := mustUUID(t, "00000000-0000-0000-0000-000000000040")
	persistentServerID := mustUUID(t, "00000000-0000-0000-0000-000000000041")
	queries := &pluginInstallationTestQueries{}

	err := s.lockPluginTargets(t.Context(), queries, []pluginInstallationTarget{
		persistentServerPluginTarget(persistentServerID),
		serverGroupPluginTarget(groupID),
		serverGroupPluginTarget(groupID),
	})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	want := []string{
		"persistent_server:00000000-0000-0000-0000-000000000041",
		"server_group:00000000-0000-0000-0000-000000000040",
	}
	if len(queries.lockKeys) != len(want) {
		t.Fatalf("expected %d locks, got %d: %#v", len(want), len(queries.lockKeys), queries.lockKeys)
	}
	for i := range want {
		if queries.lockKeys[i] != want[i] {
			t.Fatalf("lock %d: expected %q, got %q", i, want[i], queries.lockKeys[i])
		}
	}
}

func TestInstallPluginCollectionOnTargetsIsIdempotent(t *testing.T) {
	s := &HTTPNetworkScopedRequest{}
	groupID := mustUUID(t, "00000000-0000-0000-0000-000000000050")
	persistentServerID := mustUUID(t, "00000000-0000-0000-0000-000000000051")
	pluginID := mustUUID(t, "00000000-0000-0000-0000-000000000052")
	collectionID := mustUUID(t, "00000000-0000-0000-0000-000000000053")
	queries := &pluginInstallationTestQueries{
		collectionPlugins: map[string][]db.ListPluginCollectionPluginsWithDetailsForCollectionByNetworkRow{
			collectionID.String(): {
				{
					PluginID:    pluginID,
					PluginName:  "LuckPerms",
					SourceType:  "MODRINTH",
					SourceValue: "luckperms",
					Required:    true,
				},
			},
		},
		assignments: map[string]db.CreatePluginAssignmentParams{},
	}
	targets := []pluginInstallationTarget{
		serverGroupPluginTarget(groupID),
		persistentServerPluginTarget(persistentServerID),
	}

	counts, err := s.installPluginCollectionOnTargets(t.Context(), queries, collectionID, targets)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if counts.collectionAssignments.created != 2 || counts.collectionAssignments.skipped != 0 {
		t.Fatalf("expected 2 collection assignments created, got created=%d skipped=%d", counts.collectionAssignments.created, counts.collectionAssignments.skipped)
	}
	if counts.pluginAssignments.created != 2 || counts.pluginAssignments.skipped != 0 {
		t.Fatalf("expected 2 plugin assignments created, got created=%d skipped=%d", counts.pluginAssignments.created, counts.pluginAssignments.skipped)
	}

	counts, err = s.installPluginCollectionOnTargets(t.Context(), queries, collectionID, targets)
	if err != nil {
		t.Fatalf("expected no error on re-install, got %v", err)
	}
	if counts.collectionAssignments.created != 0 || counts.collectionAssignments.skipped != 2 {
		t.Fatalf("expected 2 collection assignments skipped, got created=%d skipped=%d", counts.collectionAssignments.created, counts.collectionAssignments.skipped)
	}
	if counts.pluginAssignments.created != 0 || counts.pluginAssignments.skipped != 2 {
		t.Fatalf("expected 2 plugin assignments skipped, got created=%d skipped=%d", counts.pluginAssignments.created, counts.pluginAssignments.skipped)
	}
}

func TestReapplyPluginCollectionAssignmentsMaterializesMissingPlugins(t *testing.T) {
	s := &HTTPNetworkScopedRequest{}
	groupID := mustUUID(t, "00000000-0000-0000-0000-000000000060")
	pluginID := mustUUID(t, "00000000-0000-0000-0000-000000000061")
	collectionID := mustUUID(t, "00000000-0000-0000-0000-000000000062")
	queries := &pluginInstallationTestQueries{
		collectionPlugins: map[string][]db.ListPluginCollectionPluginsWithDetailsForCollectionByNetworkRow{
			collectionID.String(): {
				{
					PluginID:    pluginID,
					PluginName:  "LuckPerms",
					SourceType:  "MODRINTH",
					SourceValue: "luckperms",
					Required:    true,
				},
			},
		},
		assignments: map[string]db.CreatePluginAssignmentParams{},
	}

	ref := pluginCollectionAssignmentRef{
		pluginCollectionID: collectionID,
		target:             serverGroupPluginTarget(groupID),
	}
	counts, changed, err := s.reapplyPluginCollectionAssignments(t.Context(), queries, []pluginCollectionAssignmentRef{ref})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if counts.created != 1 || counts.skipped != 0 {
		t.Fatalf("expected 1 plugin assignment created, got created=%d skipped=%d", counts.created, counts.skipped)
	}
	if _, ok := queries.assignments[pluginAssignmentKey(pluginID, groupID, pgtype.UUID{})]; !ok {
		t.Fatalf("expected missing plugin assignment to be materialized")
	}
	if len(counts.createdAssignments) != 1 || counts.createdAssignments[0].pluginName != "LuckPerms" ||
		counts.createdAssignments[0].assignment.PluginID != pluginID {
		t.Fatalf("expected the materialized assignment to be listed, got %#v", counts.createdAssignments)
	}
	if !reflect.DeepEqual(changed, []pluginCollectionAssignmentRef{ref}) {
		t.Fatalf("expected the reapplied collection assignment to be listed as changed, got %#v", changed)
	}

	again, unchanged, err := s.reapplyPluginCollectionAssignments(t.Context(), queries, []pluginCollectionAssignmentRef{ref})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if again.created != 0 || len(unchanged) != 0 {
		t.Fatalf("expected a second reapply to change nothing, got created=%d changed=%#v", again.created, unchanged)
	}
}

type pluginInstallationTestQueries struct {
	pluginsByDetails      map[string]db.Plugin
	collections           map[string]db.PluginCollection
	collectionPlugins     map[string][]db.ListPluginCollectionPluginsWithDetailsForCollectionByNetworkRow
	collectionAssignments map[string]struct{}
	assignments           map[string]db.CreatePluginAssignmentParams
	lockKeys              []string
}

func (q *pluginInstallationTestQueries) GetPlugin(_ context.Context, id pgtype.UUID) (db.Plugin, error) {
	for _, plugin := range q.pluginsByDetails {
		if plugin.ID == id {
			return plugin, nil
		}
	}
	return db.Plugin{}, pgx.ErrNoRows
}

func (q *pluginInstallationTestQueries) GetPluginByDetails(_ context.Context, name string, sourceType string, sourceValue string) (db.Plugin, error) {
	if q.pluginsByDetails == nil {
		return db.Plugin{}, pgx.ErrNoRows
	}
	plugin, ok := q.pluginsByDetails[pluginDetailsKey(name, sourceType, sourceValue)]
	if !ok {
		return db.Plugin{}, pgx.ErrNoRows
	}
	return plugin, nil
}

func (q *pluginInstallationTestQueries) CreatePlugin(_ context.Context, arg db.CreatePluginParams) (db.Plugin, error) {
	plugin := db.Plugin{
		ID:          mustUUIDNoT("00000000-0000-0000-0000-000000000099"),
		Name:        arg.Name,
		SourceType:  arg.SourceType,
		SourceValue: arg.SourceValue,
	}
	if q.pluginsByDetails == nil {
		q.pluginsByDetails = map[string]db.Plugin{}
	}
	q.pluginsByDetails[pluginDetailsKey(arg.Name, arg.SourceType, arg.SourceValue)] = plugin
	return plugin, nil
}

func pluginDetailsKey(name string, sourceType string, sourceValue string) string {
	return name + "\x00" + sourceType + "\x00" + sourceValue
}

func (q *pluginInstallationTestQueries) AcquirePluginTargetLock(_ context.Context, targetType string, targetID pgtype.UUID) error {
	q.lockKeys = append(q.lockKeys, targetType+":"+targetID.String())
	return nil
}

func (q *pluginInstallationTestQueries) CreatePluginAssignment(_ context.Context, arg db.CreatePluginAssignmentParams) (db.PluginAssignment, error) {
	if q.assignments == nil {
		q.assignments = map[string]db.CreatePluginAssignmentParams{}
	}
	key := pluginAssignmentKey(arg.PluginID, arg.ServerGroupID, arg.PersistentServerID)
	if _, ok := q.assignments[key]; ok {
		return db.PluginAssignment{}, &pgconn.PgError{Code: uniqueViolationCode}
	}
	q.assignments[key] = arg
	return db.PluginAssignment{PluginID: arg.PluginID, ServerGroupID: arg.ServerGroupID, PersistentServerID: arg.PersistentServerID, Version: arg.Version, Required: arg.Required}, nil
}

func (q *pluginInstallationTestQueries) CreatePluginAssignmentIfNotExists(_ context.Context, arg db.CreatePluginAssignmentIfNotExistsParams) ([]db.PluginAssignment, error) {
	if q.assignments == nil {
		q.assignments = map[string]db.CreatePluginAssignmentParams{}
	}
	key := pluginAssignmentKey(arg.PluginID, arg.ServerGroupID, arg.PersistentServerID)
	if _, ok := q.assignments[key]; ok {
		return nil, nil
	}
	q.assignments[key] = db.CreatePluginAssignmentParams(arg)
	return []db.PluginAssignment{{PluginID: arg.PluginID, ServerGroupID: arg.ServerGroupID, PersistentServerID: arg.PersistentServerID, Version: arg.Version, Required: arg.Required}}, nil
}

func (q *pluginInstallationTestQueries) GetPluginCollection(_ context.Context, id pgtype.UUID) (db.PluginCollection, error) {
	collection, ok := q.collections[id.String()]
	if !ok {
		return db.PluginCollection{}, pgx.ErrNoRows
	}
	return collection, nil
}

func (q *pluginInstallationTestQueries) CreatePluginCollectionAssignment(_ context.Context, arg db.CreatePluginCollectionAssignmentParams) (db.PluginCollectionAssignment, error) {
	if q.collectionAssignments == nil {
		q.collectionAssignments = map[string]struct{}{}
	}
	key := pluginCollectionAssignmentKey(arg.PluginCollectionID, arg.ServerGroupID, arg.PersistentServerID)
	if _, ok := q.collectionAssignments[key]; ok {
		return db.PluginCollectionAssignment{}, &pgconn.PgError{Code: uniqueViolationCode}
	}
	q.collectionAssignments[key] = struct{}{}
	return db.PluginCollectionAssignment{
		PluginCollectionID: arg.PluginCollectionID,
		ServerGroupID:      arg.ServerGroupID,
		PersistentServerID: arg.PersistentServerID,
	}, nil
}

func (q *pluginInstallationTestQueries) CreatePluginCollectionAssignmentIfNotExists(_ context.Context, arg db.CreatePluginCollectionAssignmentIfNotExistsParams) ([]db.PluginCollectionAssignment, error) {
	if q.collectionAssignments == nil {
		q.collectionAssignments = map[string]struct{}{}
	}
	key := pluginCollectionAssignmentKey(arg.PluginCollectionID, arg.ServerGroupID, arg.PersistentServerID)
	if _, ok := q.collectionAssignments[key]; ok {
		return nil, nil
	}
	q.collectionAssignments[key] = struct{}{}
	return []db.PluginCollectionAssignment{{PluginCollectionID: arg.PluginCollectionID, ServerGroupID: arg.ServerGroupID, PersistentServerID: arg.PersistentServerID}}, nil
}

func (q *pluginInstallationTestQueries) ListPluginCollectionPlugins(_ context.Context, pluginCollectionID pgtype.UUID) ([]db.ListPluginCollectionPluginsWithDetailsForCollectionByNetworkRow, error) {
	return q.collectionPlugins[pluginCollectionID.String()], nil
}

func pluginAssignmentKey(pluginID, serverGroupID, persistentServerID pgtype.UUID) string {
	return pluginID.String() + "|" + serverGroupID.String() + "|" + persistentServerID.String()
}

func pluginCollectionAssignmentKey(collectionID, serverGroupID, persistentServerID pgtype.UUID) string {
	return collectionID.String() + "|" + serverGroupID.String() + "|" + persistentServerID.String()
}

func mustUUIDNoT(raw string) pgtype.UUID {
	id := pgtype.UUID{}
	if err := id.Scan(raw); err != nil {
		panic(err)
	}
	return id
}
