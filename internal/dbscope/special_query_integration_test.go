//go:build integration

package dbscope

import (
	"testing"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNetworkScopeIdentityAndExecutorRebindingPreserveTenant(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		assert.Equal(t, f.ownerNetwork, f.owner.NetworkID(), "scope exposes its bound network ID")
		network, err := f.owner.GetNetwork(t.Context())
		require.NoError(t, err, "get bound network")
		assert.Equal(t, "owner", network.Name, "bound network row")

		rebound := f.owner.WithExecutor(f.database)
		assert.Equal(t, f.ownerNetwork, rebound.NetworkID(), "executor rebinding must preserve tenant")
		reloaded, err := rebound.GetNetwork(t.Context())
		require.NoError(t, err, "get network through rebound executor")
		assert.Equal(t, f.ownerNetwork, reloaded.ID, "rebound executor uses same scope")
	})
}

func TestServerhostQueriesCoverScopedLifecycleNullTextAndArrays(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		host, err := f.owner.GetServerhost(ctx, f.ownerHost)
		require.NoError(t, err, "get own serverhost")
		assert.Equal(t, "owner-host", host.ServerhostGatewaySlug, "seed gateway slug")
		bySlug, err := f.owner.GetServerhostByGatewaySlug(ctx, "owner-host")
		require.NoError(t, err, "get own host by gateway slug")
		assert.Equal(t, f.ownerHost, bySlug.ID, "gateway slug lookup")
		_, err = f.owner.GetServerhost(ctx, f.otherHost)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network host must be invisible")
		_, err = f.owner.GetServerhostByGatewaySlug(ctx, "other-host")
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network gateway slug must be invisible")
		hosts, err := f.owner.ListServerhosts(ctx)
		require.NoError(t, err, "list hosts")
		assert.Equal(t, []pgtype.UUID{f.ownerHost}, hostIDs(hosts), "host list stays scoped")

		deactivated, err := f.owner.DeactivateServerhost(ctx, f.ownerHost)
		require.NoError(t, err, "deactivate own host")
		assert.True(t, deactivated.DeactivatedAt.Valid, "deactivation timestamp")
		active, err := f.owner.ListActiveServerhosts(ctx)
		require.NoError(t, err, "list active hosts after deactivation")
		assert.Empty(t, active, "deactivated host is absent")
		reactivated, err := f.owner.ReactivateServerhost(ctx, f.ownerHost)
		require.NoError(t, err, "reactivate own host")
		assert.False(t, reactivated.DeactivatedAt.Valid, "reactivation clears nullable timestamp")
		_, err = f.owner.DeactivateServerhost(ctx, f.otherHost)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network lifecycle update must expose no row")
	})
}

func TestServerhostUpdatesDistinguishEmptyTextAndArrayValues(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		updated, err := f.owner.UpdateServerhost(ctx, db.UpdateServerhostByNetworkParams{
			ID:                   f.ownerHost,
			HostName:             "updated-host",
			MaximumMemory:        12288,
			ServerhostAccessMode: "MANAGED_GATEWAY",
			ServerhostCustomUrl:  "https://lists.example.test/owner.json",
		})
		require.NoError(t, err, "update own serverhost")
		assert.Equal(t, "updated-host", updated.HostName, "update result must contain the deliberate host name")
		assert.Equal(t, int32(12288), updated.MaximumMemory, "update result must contain the deliberate memory")
		assert.Equal(t, "MANAGED_GATEWAY", updated.ServerhostAccessMode, "update result must contain access mode")
		assert.Equal(t, pgtype.Text{String: "https://lists.example.test/owner.json", Valid: true},
			updated.ServerhostCustomUrl, "update result must contain the deliberate non-null custom server list URL")
		reloaded, err := f.owner.GetServerhost(ctx, f.ownerHost)
		require.NoError(t, err, "reload updated owner serverhost")
		assert.Equal(t, "updated-host", reloaded.HostName, "updated host name must persist in PostgreSQL")
		assert.Equal(t, int32(12288), reloaded.MaximumMemory, "updated memory must persist in PostgreSQL")
		assert.Equal(t, "MANAGED_GATEWAY", reloaded.ServerhostAccessMode, "updated access mode must persist")
		assert.Equal(t, updated.ServerhostCustomUrl, reloaded.ServerhostCustomUrl,
			"non-null custom server list URL must persist in PostgreSQL")
		assert.Equal(t, f.ownerNetwork, reloaded.McNetworkID, "updated serverhost must retain its owner")
		_, err = f.owner.UpdateServerhost(ctx, db.UpdateServerhostByNetworkParams{
			ID: f.otherHost, HostName: "stolen", MaximumMemory: 1,
			ServerhostAccessMode: "MANAGED_GATEWAY", ServerhostCustomUrl: "https://lists.example.test/stolen.json",
		})
		assert.ErrorIs(t, err, pgx.ErrNoRows, "cross-network host update must expose no row")
		other, err := f.other.GetServerhost(ctx, f.otherHost)
		require.NoError(t, err, "reload cross-network serverhost")
		assert.Equal(t, "shared-host", other.HostName, "cross-network serverhost must remain unchanged")
		assert.Equal(t, int32(16384), other.MaximumMemory, "cross-network serverhost memory must remain unchanged")
		assert.False(t, other.ServerhostCustomUrl.Valid, "cross-network serverhost custom URL must remain null")
		assert.Equal(t, f.otherNetwork, other.McNetworkID, "cross-network serverhost must retain its owner")

		keptAlive, err := f.owner.UpdateServerhostKeepAlive(
			ctx,
			f.ownerHost,
			pgtype.Timestamptz{Time: fixedFixtureTime().AddDate(0, 0, 1), Valid: true},
			"",
			[]int32{},
			ServerhostResourceSpecs{
				Reported:                true,
				TotalMemoryBytes:        pgtype.Int8{Int64: 34_359_738_368, Valid: true},
				TotalDiskSpaceBytes:     pgtype.Int8{Int64: 1_000_204_886_016, Valid: true},
				AvailableDiskSpaceBytes: pgtype.Int8{Int64: 750_153_664_512, Valid: true},
				OperatingSystem:         pgtype.Text{String: "Linux", Valid: true},
				OperatingSystemVersion:  pgtype.Text{String: "6.8.0-40-generic", Valid: true},
				Architecture:            pgtype.Text{String: "amd64", Valid: true},
			},
		)
		require.NoError(t, err, "update keepalive with present empty values")
		assert.False(t, keptAlive.Version.Valid, "empty version is normalized to SQL NULL")
		assert.Empty(t, keptAlive.InstalledJavaVersions, "empty Java array is stored as empty")
		assert.Equal(t, int64(34_359_738_368), keptAlive.TotalMemoryBytes.Int64, "total memory persists")
		assert.Equal(t, int64(1_000_204_886_016), keptAlive.TotalDiskSpaceBytes.Int64, "total disk persists")
		assert.Equal(t, int64(750_153_664_512), keptAlive.AvailableDiskSpaceBytes.Int64, "available disk persists")
		assert.Equal(t, "Linux", keptAlive.OperatingSystem.String, "operating system persists")
		assert.Equal(t, "6.8.0-40-generic", keptAlive.OperatingSystemVersion.String, "operating system version persists")
		assert.Equal(t, "amd64", keptAlive.Architecture.String, "architecture persists")

		keptAlive, err = f.owner.UpdateServerhostKeepAlive(
			ctx,
			f.ownerHost,
			pgtype.Timestamptz{Time: fixedFixtureTime().AddDate(0, 0, 1), Valid: true},
			"",
			[]int32{},
			ServerhostResourceSpecs{},
		)
		require.NoError(t, err, "update keepalive from a legacy client")
		assert.Equal(t, int64(34_359_738_368), keptAlive.TotalMemoryBytes.Int64, "legacy keepalive preserves resource specs")
		assert.Equal(t, "Linux", keptAlive.OperatingSystem.String, "legacy keepalive preserves operating system")
		gateway, err := f.owner.UpdateServerhostGatewayLastConnected(ctx, f.ownerHost)
		require.NoError(t, err, "update gateway last-connected timestamp")
		assert.True(t, gateway.ServerhostGatewayLastConnectedAt.Valid, "gateway timestamp must be present")
		assertConstraintCode(t, f.database, "23502", func() error {
			_, keepAliveErr := f.owner.UpdateServerhostKeepAlive(
				ctx,
				f.ownerHost,
				pgtype.Timestamptz{Time: fixedFixtureTime(), Valid: true},
				"1.0.0",
				nil,
				ServerhostResourceSpecs{},
			)
			return keepAliveErr
		})

		usage, err := f.owner.GetServerhostUsageCount(ctx, f.ownerHost)
		require.NoError(t, err, "get host usage")
		assert.Equal(t, int64(2), usage, "stopped server excluded from owner host usage")
		crossUsage, err := f.owner.GetServerhostUsageCount(ctx, f.otherHost)
		require.NoError(t, err, "cross-network host usage")
		assert.Zero(t, crossUsage, "other tenant host usage must not leak")
		require.NoError(t, f.owner.DeleteServerhost(ctx, f.otherHost), "cross-network host delete")
		_, err = f.other.GetServerhost(ctx, f.otherHost)
		assert.NoError(t, err, "other tenant host must remain")
		created, err := f.owner.RegisterServerhost(ctx, db.RegisterServerhostParams{
			HostName: "delete-host", MaximumMemory: 4096,
		})
		require.NoError(t, err, "register owner host to delete")
		assert.Equal(t, f.ownerNetwork, created.McNetworkID, "delete fixture host network")
		require.NoError(t, f.owner.DeleteServerhost(ctx, created.ID), "delete owner host")
		_, err = f.owner.GetServerhost(ctx, created.ID)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "owner host delete must remove the exact row")
	})
}

func TestManualServerStartsScopeCreationListingAndRelationshipDeletion(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		ownerStart, err := f.owner.CreateManualServerStart(ctx, db.CreateManualServerStartParams{
			McNetworkID: f.otherNetwork, ServerGroupID: f.ownerGroup,
		})
		require.NoError(t, err, "create owner manual start")
		assert.Equal(t, f.ownerNetwork, ownerStart.McNetworkID, "scope overrides caller network")
		otherStart, err := f.other.CreateManualServerStart(ctx, db.CreateManualServerStartParams{
			ServerGroupID: f.otherGroup,
		})
		require.NoError(t, err, "create other-network manual start")

		starts, err := f.owner.GetManualServerStarts(ctx)
		require.NoError(t, err, "list owner manual starts")
		require.Len(t, starts, 1, "manual start list must exclude other network")
		assert.Equal(t, ownerStart.ID, starts[0].ID, "owner manual start")
		require.NoError(t, f.owner.DeleteManualServerStartsForGroup(ctx, f.otherGroup),
			"cross-network relationship delete")
		otherStarts, err := f.other.GetManualServerStarts(ctx)
		require.NoError(t, err, "list other manual starts")
		assert.Equal(t, otherStart.ID, otherStarts[0].ID, "cross-network delete must not remove other row")
		require.NoError(t, f.owner.DeleteManualServerStartsForGroup(ctx, f.ownerGroup),
			"delete own relationship")
		starts, err = f.owner.GetManualServerStarts(ctx)
		require.NoError(t, err, "list owner starts after delete")
		assert.Empty(t, starts, "own manual starts deleted")
	})
}

func TestNetworkSecretsAndEncryptionKeysNeverCrossNetworkBoundaries(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		key, err := f.owner.ClaimNetworkEncryptionKey(ctx, "owner-public", "owner-fingerprint", f.ownerHost)
		require.NoError(t, err, "claim owner encryption key")
		assert.Equal(t, f.ownerNetwork, key.McNetworkID, "owner encryption key scope")
		_, err = f.owner.ClaimNetworkEncryptionKey(ctx, "replacement", "replacement", f.ownerHost)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "second claim must not replace existing key")
		_, err = f.other.ClaimNetworkEncryptionKey(ctx, "other-public", "other-fingerprint", f.otherHost)
		require.NoError(t, err, "other network claims independent key")
		reloaded, err := f.owner.GetNetworkEncryptionKey(ctx)
		require.NoError(t, err, "get owner encryption key")
		assert.Equal(t, "owner-fingerprint", reloaded.KeyFingerprint, "other claim must not affect owner")

		first, err := f.owner.CreateNetworkSecret(ctx, "shared-key", "owner-ciphertext")
		require.NoError(t, err, "create owner secret")
		updated, err := f.owner.UpdateNetworkSecret(ctx, "shared-key", "")
		require.NoError(t, err, "update present empty ciphertext")
		assert.Equal(t, first.ID, updated.ID, "update must preserve secret identity")
		assert.Empty(t, updated.EncryptedValue, "empty ciphertext is present, not absent")
		_, err = f.owner.UpdateNetworkSecret(ctx, "missing", "must-not-create")
		assert.ErrorIs(t, err, pgx.ErrNoRows, "update must not create a missing secret")
		_, err = f.other.CreateNetworkSecret(ctx, "shared-key", "other-ciphertext")
		require.NoError(t, err, "other network may use same secret key")

		keys, err := f.owner.ListNetworkSecretKeys(ctx)
		require.NoError(t, err, "list owner secret metadata")
		require.Len(t, keys, 1, "key list excludes other network")
		assert.Equal(t, "shared-key", keys[0].SecretKey, "metadata key")
		values, err := f.owner.ListNetworkSecretsWithValues(ctx)
		require.NoError(t, err, "list owner secret values")
		require.Len(t, values, 1, "value list excludes other network")
		assert.Empty(t, values[0].EncryptedValue, "owner value must not leak other ciphertext")

		_, err = f.owner.DeleteNetworkSecretByKey(ctx, "missing")
		assert.ErrorIs(t, err, pgx.ErrNoRows, "missing secret delete follows no-row contract")
		deletedID, err := f.owner.DeleteNetworkSecretByKey(ctx, "shared-key")
		require.NoError(t, err, "delete owner secret")
		assert.Equal(t, first.ID, deletedID, "delete returns owner secret ID")
		otherValues, err := f.other.ListNetworkSecretsWithValues(ctx)
		require.NoError(t, err, "list other secrets after owner delete")
		assert.Equal(t, "other-ciphertext", otherValues[0].EncryptedValue, "other secret must remain")
		_, err = f.other.CreateNetworkSecret(ctx, "shared-key", "replacement")
		require.Error(t, err, "create must reject an existing network/key")
	})
}

func TestNetworkEncryptionKeyDeletesAndSecretChecksNeverCrossNetworkBoundaries(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		_, err := f.owner.GetNetworkEncryptionKeyForShare(ctx)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "missing key share lock follows no-row contract")
		_, err = f.owner.DeleteNetworkEncryptionKey(ctx)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "missing key delete follows no-row contract")
		hasSecrets, err := f.owner.NetworkHasSecrets(ctx)
		require.NoError(t, err, "check owner secrets before any exist")
		assert.False(t, hasSecrets, "owner network starts without secrets")

		ownerKey, err := f.owner.ClaimNetworkEncryptionKey(ctx, "owner-public", "owner-fingerprint", f.ownerHost)
		require.NoError(t, err, "claim owner encryption key")
		otherKey, err := f.other.ClaimNetworkEncryptionKey(ctx, "other-public", "other-fingerprint", f.otherHost)
		require.NoError(t, err, "claim other encryption key")
		_, err = f.other.CreateNetworkSecret(ctx, "OTHER_KEY", "other-ciphertext")
		require.NoError(t, err, "create other secret")

		locked, err := f.owner.GetNetworkEncryptionKeyForShare(ctx)
		require.NoError(t, err, "share-lock owner key")
		assert.Equal(t, ownerKey, locked, "share lock returns the owner key")
		hasSecrets, err = f.owner.NetworkHasSecrets(ctx)
		require.NoError(t, err, "check owner secrets")
		assert.False(t, hasSecrets, "other network secrets must not count for owner")
		hasSecrets, err = f.other.NetworkHasSecrets(ctx)
		require.NoError(t, err, "check other secrets")
		assert.True(t, hasSecrets, "other network sees its own secret")

		deleted, err := f.owner.DeleteNetworkEncryptionKey(ctx)
		require.NoError(t, err, "delete owner key")
		assert.Equal(t, ownerKey, deleted, "delete returns the owner key")
		_, err = f.owner.GetNetworkEncryptionKey(ctx)
		assert.ErrorIs(t, err, pgx.ErrNoRows, "owner key is gone")
		remaining, err := f.other.GetNetworkEncryptionKey(ctx)
		require.NoError(t, err, "other key survives owner delete")
		assert.Equal(t, otherKey, remaining, "owner delete must not touch other key")
		_, err = f.owner.ClaimNetworkEncryptionKey(ctx, "replacement", "replacement", f.ownerHost)
		require.NoError(t, err, "a deleted key can be claimed again")
	})
}

func TestNetworkSecretListingWithKeyFingerprintNeverCrossesNetworkBoundaries(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		_, err := f.other.ClaimNetworkEncryptionKey(ctx, "other-public", "other-fingerprint", f.otherHost)
		require.NoError(t, err, "claim other encryption key")
		_, err = f.other.CreateNetworkSecret(ctx, "OTHER_KEY", "other-ciphertext")
		require.NoError(t, err, "create other secret")

		rows, err := f.owner.ListNetworkSecretsWithKeyFingerprint(ctx)
		require.NoError(t, err, "list owner secrets without key or secrets")
		assert.Equal(t, []db.ListNetworkSecretsWithKeyFingerprintRow{{}}, rows,
			"without key or secrets, one all-NULL row must not show the other network's")

		_, err = f.owner.ClaimNetworkEncryptionKey(ctx, "owner-public", "owner-fingerprint", f.ownerHost)
		require.NoError(t, err, "claim owner encryption key")
		rows, err = f.owner.ListNetworkSecretsWithKeyFingerprint(ctx)
		require.NoError(t, err, "list owner secrets with key but no secrets")
		assert.Equal(t, []db.ListNetworkSecretsWithKeyFingerprintRow{
			{KeyFingerprint: pgtype.Text{String: "owner-fingerprint", Valid: true}},
		}, rows, "a key without secrets lists one row carrying its fingerprint")

		_, err = f.owner.CreateNetworkSecret(ctx, "B_KEY", "owner-b")
		require.NoError(t, err, "create owner secret B")
		_, err = f.owner.CreateNetworkSecret(ctx, "A_KEY", "owner-a")
		require.NoError(t, err, "create owner secret A")
		rows, err = f.owner.ListNetworkSecretsWithKeyFingerprint(ctx)
		require.NoError(t, err, "list owner secrets")
		ownerFingerprint := pgtype.Text{String: "owner-fingerprint", Valid: true}
		assert.Equal(t, []db.ListNetworkSecretsWithKeyFingerprintRow{
			{KeyFingerprint: ownerFingerprint, SecretKey: pgtype.Text{String: "A_KEY", Valid: true}, EncryptedValue: pgtype.Text{String: "owner-a", Valid: true}},
			{KeyFingerprint: ownerFingerprint, SecretKey: pgtype.Text{String: "B_KEY", Valid: true}, EncryptedValue: pgtype.Text{String: "owner-b", Valid: true}},
		}, rows, "owner secrets in key order, each with the owner fingerprint")
	})
}

func TestNetworkEnvironmentVariablesNeverCrossNetworkBoundaries(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		first, err := f.owner.CreateNetworkEnvironmentVariable(ctx, "SHARED_KEY", "owner-ciphertext")
		require.NoError(t, err, "create owner environment variable")
		updated, err := f.owner.UpdateNetworkEnvironmentVariable(ctx, "SHARED_KEY", "updated-owner-ciphertext")
		require.NoError(t, err, "update owner environment variable")
		assert.Equal(t, first.ID, updated.ID, "update must preserve environment-variable identity")
		assert.Equal(t, "updated-owner-ciphertext", updated.EncryptedValue)
		_, err = f.owner.UpdateNetworkEnvironmentVariable(ctx, "MISSING", "must-not-create")
		assert.ErrorIs(t, err, pgx.ErrNoRows, "update must not create a missing environment variable")

		other, err := f.other.CreateNetworkEnvironmentVariable(ctx, "SHARED_KEY", "other-ciphertext")
		require.NoError(t, err, "other network may use the same environment-variable key")
		values, err := f.owner.ListNetworkEnvironmentVariables(ctx)
		require.NoError(t, err, "list owner environment variables")
		require.Len(t, values, 1, "list excludes other network")
		assert.Equal(t, first.ID, values[0].ID)
		assert.Equal(t, "updated-owner-ciphertext", values[0].EncryptedValue)

		_, err = f.owner.DeleteNetworkEnvironmentVariableByKey(ctx, "MISSING")
		assert.ErrorIs(t, err, pgx.ErrNoRows, "missing delete follows no-row contract")
		deletedID, err := f.owner.DeleteNetworkEnvironmentVariableByKey(ctx, "SHARED_KEY")
		require.NoError(t, err, "delete owner environment variable")
		assert.Equal(t, first.ID, deletedID)
		otherValues, err := f.other.ListNetworkEnvironmentVariables(ctx)
		require.NoError(t, err, "list other environment variables after owner delete")
		require.Len(t, otherValues, 1)
		assert.Equal(t, other.ID, otherValues[0].ID, "owner delete must not remove other value")
		_, err = f.other.CreateNetworkEnvironmentVariable(ctx, "SHARED_KEY", "replacement")
		require.Error(t, err, "create must reject an existing network/key")
	})
}

func TestScopedCreateQueriesOverrideCallerNetworkAndSurfaceConstraints(t *testing.T) {
	withQueryFixture(t, func(f *queryFixture) {
		ctx := t.Context()
		blueprint, err := f.owner.CreateBlueprint(ctx, db.CreateBlueprintParams{
			McNetworkID: f.otherNetwork, Name: "created-blueprint", Configurator: "TEST",
			MinecraftVersion: "1.21", ServerUrl: "url", ServerSoftware: "PAPER",
			SoftwareVersion: "1", RuntimeConfig: []byte(`{}`), WorkflowSteps: []string{},
		})
		require.NoError(t, err, "create scoped blueprint")
		assert.Equal(t, f.ownerNetwork, blueprint.McNetworkID, "blueprint create scope")
		group, err := f.owner.CreateServerGroup(ctx, createGroupParams("created-group"))
		require.NoError(t, err, "create scoped group")
		assert.Equal(t, f.ownerNetwork, group.McNetworkID, "group create scope")
		persistent, err := f.owner.CreatePersistentServer(ctx, createPersistentParams("created-persistent"))
		require.NoError(t, err, "create scoped persistent server")
		assert.Equal(t, f.ownerNetwork, persistent.McNetworkID, "persistent create scope")
		host, err := f.owner.RegisterServerhost(ctx, db.RegisterServerhostParams{
			McNetworkID: f.otherNetwork, HostName: "created-host", MaximumMemory: 4096,
		})
		require.NoError(t, err, "register scoped host")
		assert.Equal(t, f.ownerNetwork, host.McNetworkID, "host create scope")

		assertConstraintCode(t, f.database, "23505", func() error {
			_, createErr := f.owner.CreateServerGroup(ctx, createGroupParams("SHARED-GROUP"))
			return createErr
		})
		invalidSource := createGroupParams("invalid-source")
		invalidSource.Image = pgtype.Text{}
		assertConstraintCode(t, f.database, "23514", func() error {
			_, createErr := f.owner.CreateServerGroup(ctx, invalidSource)
			return createErr
		})
		crossBlueprint := createPersistentParams("cross-blueprint")
		crossBlueprint.SourceType = "blueprint"
		crossBlueprint.BlueprintID = f.otherBlueprint
		crossBlueprint.Image = pgtype.Text{}
		assertConstraintCode(t, f.database, "23503", func() error {
			_, createErr := f.owner.CreatePersistentServer(ctx, crossBlueprint)
			return createErr
		})
	})
}

func createGroupParams(name string) db.CreateServerGroupParams {
	return db.CreateServerGroupParams{
		McNetworkID: fixtureUUIDForParams(), Name: name, Type: "GAME", MinMemory: 512,
		MaxMemory: 1024, MaxPlayers: 20, Priority: 0, Tags: []string{},
		Properties: []byte(`{}`), DeploymentStrategy: "RECREATE", DeploymentConfig: []byte(`{}`),
		ScalingConfig: []byte(`{}`), WorkflowsConfig: []byte(`{}`), SourceType: "image",
		Image: pgtype.Text{String: "test:image", Valid: true}, Active: true,
	}
}

func createPersistentParams(name string) db.CreatePersistentServerParams {
	return db.CreatePersistentServerParams{
		McNetworkID: fixtureUUIDForParams(), Name: name, Type: "GAME", MinMemory: 512,
		MaxMemory: 1024, MaxPlayers: 20, Priority: 0, Tags: []string{}, Properties: []byte(`{}`),
		WorkflowsConfig: []byte(`{}`), SourceType: "image",
		Image: pgtype.Text{String: "test:image", Valid: true}, Active: true,
	}
}

func fixtureUUIDForParams() pgtype.UUID {
	return pgtype.UUID{Bytes: [16]byte{0xff}, Valid: true}
}

func hostIDs(rows []db.Serverhost) []pgtype.UUID {
	ids := make([]pgtype.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}
