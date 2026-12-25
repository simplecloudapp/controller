package web

import (
	"context"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/pgutil"
	"net/http"
	"sort"

	"github.com/jackc/pgx/v5/pgtype"
)

const (
	pluginTargetTypeServerGroup      = "server_group"
	pluginTargetTypePersistentServer = "persistent_server"
)

type pluginInstallationTarget struct {
	targetType string
	id         pgtype.UUID
}

type singlePluginTargetKind uint8

const (
	singlePluginTargetMissing singlePluginTargetKind = iota
	singlePluginTargetServerGroup
	singlePluginTargetPersistentServer
	singlePluginTargetAmbiguous
)

type parsedSinglePluginTarget struct {
	target             pluginInstallationTarget
	serverGroupID      pgtype.UUID
	persistentServerID pgtype.UUID
}

type resolvedPluginReference struct {
	plugin   db.Plugin
	version  pgtype.Text
	required bool
	// created reports that resolving the reference created the plugin.
	created bool
}

// installedPluginAssignment is a plugin assignment an installation created.
type installedPluginAssignment struct {
	assignment db.PluginAssignment
	pluginName string
}

// installedCollectionAssignment is a collection assignment an installation
// created.
type installedCollectionAssignment struct {
	assignment     db.PluginCollectionAssignment
	collectionName string
}

type pluginInstallationCounts struct {
	created int
	skipped int
	// createdAssignments, createdPlugins, and createdCollectionAssignments
	// list what the installation inserted, in order.
	createdAssignments           []installedPluginAssignment
	createdPlugins               []db.Plugin
	createdCollectionAssignments []installedCollectionAssignment
}

type pluginCollectionAssignmentCounts struct {
	created int
	skipped int
	// createdAssignments lists the collection assignments inserted, in order.
	createdAssignments []db.PluginCollectionAssignment
}

type pluginCollectionBulkInstallationCounts struct {
	collectionAssignments pluginCollectionAssignmentCounts
	pluginAssignments     pluginInstallationCounts
}

type pluginCollectionAssignmentRef struct {
	id                 pgtype.UUID
	pluginCollectionID pgtype.UUID
	collectionName     string
	target             pluginInstallationTarget
}

type pluginCollectionInstallation struct {
	assignment db.PluginCollectionAssignment
	counts     pluginInstallationCounts
}

type pluginReferenceKind uint8

const (
	pluginReferenceByID pluginReferenceKind = iota
	pluginReferenceByDetails
)

type validatedPluginReferenceInput struct {
	kind        pluginReferenceKind
	pluginID    pgtype.UUID
	name        string
	sourceType  string
	sourceValue string
	version     pgtype.Text
	required    bool
}

type pluginInstallationQueries interface {
	GetPlugin(ctx context.Context, id pgtype.UUID) (db.Plugin, error)
	GetPluginByDetails(ctx context.Context, name string, sourceType string, sourceValue string) (db.Plugin, error)
	CreatePlugin(ctx context.Context, arg db.CreatePluginParams) (db.Plugin, error)
	AcquirePluginTargetLock(ctx context.Context, targetType string, targetID pgtype.UUID) error
	CreatePluginAssignmentIfNotExists(ctx context.Context, arg db.CreatePluginAssignmentIfNotExistsParams) ([]db.PluginAssignment, error)
	GetPluginCollection(ctx context.Context, id pgtype.UUID) (db.PluginCollection, error)
	CreatePluginCollectionAssignment(ctx context.Context, arg db.CreatePluginCollectionAssignmentParams) (db.PluginCollectionAssignment, error)
	CreatePluginCollectionAssignmentIfNotExists(ctx context.Context, arg db.CreatePluginCollectionAssignmentIfNotExistsParams) ([]db.PluginCollectionAssignment, error)
	ListPluginCollectionPlugins(ctx context.Context, pluginCollectionID pgtype.UUID) ([]db.ListPluginCollectionPluginsWithDetailsForCollectionByNetworkRow, error)
}

func serverGroupPluginTarget(serverGroupID pgtype.UUID) pluginInstallationTarget {
	return pluginInstallationTarget{targetType: pluginTargetTypeServerGroup, id: serverGroupID}
}

func persistentServerPluginTarget(persistentServerID pgtype.UUID) pluginInstallationTarget {
	return pluginInstallationTarget{targetType: pluginTargetTypePersistentServer, id: persistentServerID}
}

func classifySinglePluginTarget(serverGroupID, persistentServerID *string) singlePluginTargetKind {
	switch {
	case serverGroupID == nil && persistentServerID == nil:
		return singlePluginTargetMissing
	case serverGroupID != nil && persistentServerID != nil:
		return singlePluginTargetAmbiguous
	case serverGroupID != nil:
		return singlePluginTargetServerGroup
	default:
		return singlePluginTargetPersistentServer
	}
}

func (s *HTTPNetworkScopedRequest) parseSinglePluginTarget(
	ctx context.Context,
	writer http.ResponseWriter,
	serverGroupID, persistentServerID *string,
	ambiguousTargetMessage string,
) (parsedSinglePluginTarget, bool) {
	switch classifySinglePluginTarget(serverGroupID, persistentServerID) {
	case singlePluginTargetMissing:
		respondWithError(writer, http.StatusBadRequest, "Either server_group_id or persistent_server_id must be provided")
		return parsedSinglePluginTarget{}, false
	case singlePluginTargetAmbiguous:
		respondWithError(writer, http.StatusBadRequest, ambiguousTargetMessage)
		return parsedSinglePluginTarget{}, false
	case singlePluginTargetServerGroup:
		targetID := pgtype.UUID{}
		if err := targetID.Scan(*serverGroupID); err != nil {
			respondWithError(writer, http.StatusBadRequest, "Invalid server group ID format")
			return parsedSinglePluginTarget{}, false
		}
		if _, ok := s.loadServerGroupForNetwork(ctx, writer, targetID); !ok {
			return parsedSinglePluginTarget{}, false
		}
		return parsedSinglePluginTarget{
			target:        serverGroupPluginTarget(targetID),
			serverGroupID: targetID,
		}, true
	case singlePluginTargetPersistentServer:
		targetID := pgtype.UUID{}
		if err := targetID.Scan(*persistentServerID); err != nil {
			respondWithError(writer, http.StatusBadRequest, "Invalid persistent server ID format")
			return parsedSinglePluginTarget{}, false
		}
		if _, ok := s.loadPersistentServerForNetwork(ctx, writer, targetID); !ok {
			return parsedSinglePluginTarget{}, false
		}
		return parsedSinglePluginTarget{
			target:             persistentServerPluginTarget(targetID),
			persistentServerID: targetID,
		}, true
	default:
		panic("unreachable plugin target classification")
	}
}

func pluginTargetFromAssignment(assignment db.PluginAssignment) (pluginInstallationTarget, error) {
	if assignment.ServerGroupID.Valid && !assignment.PersistentServerID.Valid {
		return serverGroupPluginTarget(assignment.ServerGroupID), nil
	}
	if assignment.PersistentServerID.Valid && !assignment.ServerGroupID.Valid {
		return persistentServerPluginTarget(assignment.PersistentServerID), nil
	}
	return pluginInstallationTarget{}, invalidOperationError("Plugin assignment has invalid target state")
}

func pluginTargetFromCollectionAssignment(assignment db.PluginCollectionAssignment) (pluginInstallationTarget, error) {
	if assignment.ServerGroupID.Valid && !assignment.PersistentServerID.Valid {
		return serverGroupPluginTarget(assignment.ServerGroupID), nil
	}
	if assignment.PersistentServerID.Valid && !assignment.ServerGroupID.Valid {
		return persistentServerPluginTarget(assignment.PersistentServerID), nil
	}
	return pluginInstallationTarget{}, invalidOperationError("Plugin collection assignment has invalid target state")
}

func (t pluginInstallationTarget) key() string {
	return t.targetType + ":" + t.id.String()
}

func (s *HTTPNetworkScopedRequest) lockPluginTargets(
	ctx context.Context,
	queries pluginInstallationQueries,
	targets []pluginInstallationTarget,
) error {
	uniqueTargets := make(map[string]pluginInstallationTarget, len(targets))
	for _, target := range targets {
		if !target.id.Valid {
			return invalidOperationError("Plugin target ID is invalid")
		}
		uniqueTargets[target.key()] = target
	}

	orderedTargets := make([]pluginInstallationTarget, 0, len(uniqueTargets))
	for _, target := range uniqueTargets {
		orderedTargets = append(orderedTargets, target)
	}
	sort.Slice(orderedTargets, func(i, j int) bool {
		return orderedTargets[i].key() < orderedTargets[j].key()
	})

	for _, target := range orderedTargets {
		if err := queries.AcquirePluginTargetLock(ctx, target.targetType, target.id); err != nil {
			return internalOperationError(err, "Failed to lock plugin target")
		}
	}
	return nil
}

func (s *HTTPNetworkScopedRequest) resolvePluginReferenceInput(
	ctx context.Context,
	queries pluginInstallationQueries,
	input models.PluginReferenceInput,
) (*resolvedPluginReference, error) {
	validated, err := validatePluginReferenceInput(input)
	if err != nil {
		return nil, err
	}

	if validated.kind == pluginReferenceByID {
		plugin, err := queries.GetPlugin(ctx, validated.pluginID)
		if err != nil {
			return nil, scopedLookupOperationError(err, "Plugin not found", "Failed to retrieve plugin")
		}

		return resolvedPluginReferenceFromValidated(plugin, validated), nil
	}

	plugin, err := queries.GetPluginByDetails(ctx, validated.name, validated.sourceType, validated.sourceValue)
	if err != nil {
		if !isNoRows(err) {
			return nil, internalOperationError(err, "Failed to lookup plugin")
		}

		plugin, err = queries.CreatePlugin(ctx, db.CreatePluginParams{
			Name:        validated.name,
			SourceType:  validated.sourceType,
			SourceValue: validated.sourceValue,
		})
		if err != nil {
			if isUniqueViolation(err) {
				return nil, conflictOperationError("Plugin with this name already exists")
			}
			return nil, internalOperationError(err, "Failed to create plugin")
		}
		resolved := resolvedPluginReferenceFromValidated(plugin, validated)
		resolved.created = true
		return resolved, nil
	}

	return resolvedPluginReferenceFromValidated(plugin, validated), nil
}

func validatePluginReferenceInput(input models.PluginReferenceInput) (validatedPluginReferenceInput, error) {
	hasPluginID := input.PluginID != nil && *input.PluginID != ""
	hasPluginDetails := input.PluginName != nil && *input.PluginName != "" &&
		input.SourceType != nil && *input.SourceType != "" &&
		input.SourceValue != nil && *input.SourceValue != ""

	if !hasPluginID && !hasPluginDetails {
		return validatedPluginReferenceInput{}, invalidOperationError("Either plugin_id OR (plugin_name, source_type, source_value) must be provided")
	}

	if hasPluginID && hasPluginDetails {
		return validatedPluginReferenceInput{}, invalidOperationError("Cannot provide both plugin_id and plugin details (plugin_name, source_type, source_value)")
	}

	if hasPluginID {
		pluginUUID := pgtype.UUID{}
		if err := pluginUUID.Scan(*input.PluginID); err != nil {
			return validatedPluginReferenceInput{}, invalidOperationError("Invalid plugin ID format")
		}

		return validatedPluginReferenceInput{
			kind:     pluginReferenceByID,
			pluginID: pluginUUID,
			version:  pgutil.NormalizeOptionalText(input.Version),
			required: input.Required,
		}, nil
	}

	if len(*input.PluginName) > 100 {
		return validatedPluginReferenceInput{}, invalidOperationError("Plugin name must be 100 characters or less")
	}

	if !validSourceTypes[*input.SourceType] {
		return validatedPluginReferenceInput{}, invalidOperationError("Source type is invalid. Must be one of: URL, MODRINTH, SPIGOT, HANGAR")
	}

	return validatedPluginReferenceInput{
		kind:        pluginReferenceByDetails,
		name:        *input.PluginName,
		sourceType:  *input.SourceType,
		sourceValue: *input.SourceValue,
		version:     pgutil.NormalizeOptionalText(input.Version),
		required:    input.Required,
	}, nil
}

func resolvedPluginReferenceFromValidated(
	plugin db.Plugin,
	input validatedPluginReferenceInput,
) *resolvedPluginReference {
	return &resolvedPluginReference{
		plugin:   plugin,
		version:  input.version,
		required: input.required,
	}
}

func (s *HTTPNetworkScopedRequest) ensurePluginAssignmentForTarget(
	ctx context.Context,
	queries pluginInstallationQueries,
	resolved *resolvedPluginReference,
	serverGroupID pgtype.UUID,
	persistentServerID pgtype.UUID,
) (*db.PluginAssignment, error) {
	created, err := queries.CreatePluginAssignmentIfNotExists(ctx, db.CreatePluginAssignmentIfNotExistsParams{
		PluginID:           resolved.plugin.ID,
		ServerGroupID:      serverGroupID,
		PersistentServerID: persistentServerID,
		Version:            resolved.version,
		Required:           resolved.required,
	})
	if err != nil {
		return nil, internalOperationError(err, "Failed to create plugin assignment")
	}
	if len(created) == 0 {
		return nil, nil
	}
	return &created[0], nil
}

func (s *HTTPNetworkScopedRequest) ensurePluginReferencesForServerGroup(
	ctx context.Context,
	queries pluginInstallationQueries,
	serverGroupID pgtype.UUID,
	inputs []models.PluginReferenceInput,
) (pluginInstallationCounts, error) {
	return s.ensurePluginReferencesForInstallationTarget(ctx, queries, serverGroupPluginTarget(serverGroupID), inputs)
}

func (s *HTTPNetworkScopedRequest) ensurePluginReferencesForPersistentServer(
	ctx context.Context,
	queries pluginInstallationQueries,
	persistentServerID pgtype.UUID,
	inputs []models.PluginReferenceInput,
) (pluginInstallationCounts, error) {
	return s.ensurePluginReferencesForInstallationTarget(ctx, queries, persistentServerPluginTarget(persistentServerID), inputs)
}

func (s *HTTPNetworkScopedRequest) ensurePluginReferencesForInstallationTarget(
	ctx context.Context,
	queries pluginInstallationQueries,
	target pluginInstallationTarget,
	inputs []models.PluginReferenceInput,
) (pluginInstallationCounts, error) {
	counts := pluginInstallationCounts{}
	for _, input := range inputs {
		resolved, err := s.resolvePluginReferenceInput(ctx, queries, input)
		if err != nil {
			return counts, err
		}
		if resolved.created {
			counts.createdPlugins = append(counts.createdPlugins, resolved.plugin)
		}
		created, err := s.ensurePluginAssignmentForInstallationTarget(ctx, queries, resolved, target)
		if err != nil {
			return counts, err
		}
		counts.addAssignment(created, resolved.plugin.Name)
	}
	return counts, nil
}

func (s *HTTPNetworkScopedRequest) ensurePluginAssignmentForInstallationTarget(
	ctx context.Context,
	queries pluginInstallationQueries,
	resolved *resolvedPluginReference,
	target pluginInstallationTarget,
) (*db.PluginAssignment, error) {
	switch target.targetType {
	case pluginTargetTypeServerGroup:
		return s.ensurePluginAssignmentForTarget(ctx, queries, resolved, target.id, pgtype.UUID{})
	case pluginTargetTypePersistentServer:
		return s.ensurePluginAssignmentForTarget(ctx, queries, resolved, pgtype.UUID{}, target.id)
	default:
		return nil, invalidOperationError("Plugin target type is invalid")
	}
}

func (s *HTTPNetworkScopedRequest) ensurePluginReferencesForTargets(
	ctx context.Context,
	queries pluginInstallationQueries,
	targets []pluginInstallationTarget,
	inputs []models.PluginReferenceInput,
) (pluginInstallationCounts, error) {
	counts := pluginInstallationCounts{}
	for _, target := range targets {
		targetCounts, err := s.ensurePluginReferencesForInstallationTarget(ctx, queries, target, inputs)
		if err != nil {
			return counts, err
		}
		counts.merge(targetCounts)
	}
	return counts, nil
}

func (s *HTTPNetworkScopedRequest) installPluginCollectionOnServerGroup(
	ctx context.Context,
	queries pluginInstallationQueries,
	pluginCollectionID pgtype.UUID,
	serverGroupID pgtype.UUID,
) (pluginCollectionInstallation, error) {
	if err := s.lockPluginTargets(ctx, queries, []pluginInstallationTarget{serverGroupPluginTarget(serverGroupID)}); err != nil {
		return pluginCollectionInstallation{}, err
	}

	assignment, err := queries.CreatePluginCollectionAssignment(ctx, db.CreatePluginCollectionAssignmentParams{
		PluginCollectionID: pluginCollectionID,
		ServerGroupID:      serverGroupID,
	})
	if err != nil {
		if isUniqueViolation(err) {
			return pluginCollectionInstallation{}, conflictOperationError("Plugin collection is already installed on this server group")
		}
		return pluginCollectionInstallation{}, internalOperationError(err, "Failed to install plugin collection")
	}

	counts, err := s.materializePluginCollectionForServerGroup(ctx, queries, pluginCollectionID, serverGroupID)
	if err != nil {
		return pluginCollectionInstallation{}, err
	}

	return pluginCollectionInstallation{assignment: assignment, counts: counts}, nil
}

func (s *HTTPNetworkScopedRequest) installPluginCollectionOnTarget(
	ctx context.Context,
	queries pluginInstallationQueries,
	pluginCollectionID pgtype.UUID,
	target pluginInstallationTarget,
) (pluginCollectionInstallation, error) {
	switch target.targetType {
	case pluginTargetTypeServerGroup:
		return s.installPluginCollectionOnServerGroup(ctx, queries, pluginCollectionID, target.id)
	case pluginTargetTypePersistentServer:
		return s.installPluginCollectionOnPersistentServer(ctx, queries, pluginCollectionID, target.id)
	default:
		return pluginCollectionInstallation{}, invalidOperationError("Plugin target type is invalid")
	}
}

func (s *HTTPNetworkScopedRequest) installPluginCollectionOnPersistentServer(
	ctx context.Context,
	queries pluginInstallationQueries,
	pluginCollectionID pgtype.UUID,
	persistentServerID pgtype.UUID,
) (pluginCollectionInstallation, error) {
	if err := s.lockPluginTargets(ctx, queries, []pluginInstallationTarget{persistentServerPluginTarget(persistentServerID)}); err != nil {
		return pluginCollectionInstallation{}, err
	}

	assignment, err := queries.CreatePluginCollectionAssignment(ctx, db.CreatePluginCollectionAssignmentParams{
		PluginCollectionID: pluginCollectionID,
		PersistentServerID: persistentServerID,
	})
	if err != nil {
		if isUniqueViolation(err) {
			return pluginCollectionInstallation{}, conflictOperationError("Plugin collection is already installed on this persistent server")
		}
		return pluginCollectionInstallation{}, internalOperationError(err, "Failed to install plugin collection")
	}

	counts, err := s.materializePluginCollectionForPersistentServer(ctx, queries, pluginCollectionID, persistentServerID)
	if err != nil {
		return pluginCollectionInstallation{}, err
	}

	return pluginCollectionInstallation{assignment: assignment, counts: counts}, nil
}

func (s *HTTPNetworkScopedRequest) materializePluginCollectionForServerGroup(
	ctx context.Context,
	queries pluginInstallationQueries,
	pluginCollectionID pgtype.UUID,
	serverGroupID pgtype.UUID,
) (pluginInstallationCounts, error) {
	counts := pluginInstallationCounts{}
	items, err := queries.ListPluginCollectionPlugins(ctx, pluginCollectionID)
	if err != nil {
		return counts, internalOperationError(err, "Failed to load plugin collection plugins")
	}

	for _, item := range items {
		created, err := s.ensurePluginAssignmentForTarget(ctx, queries, resolvedPluginFromCollectionPlugin(item), serverGroupID, pgtype.UUID{})
		if err != nil {
			return counts, err
		}
		counts.addAssignment(created, item.PluginName)
	}

	return counts, nil
}

func (s *HTTPNetworkScopedRequest) materializePluginCollectionForPersistentServer(
	ctx context.Context,
	queries pluginInstallationQueries,
	pluginCollectionID pgtype.UUID,
	persistentServerID pgtype.UUID,
) (pluginInstallationCounts, error) {
	counts := pluginInstallationCounts{}
	items, err := queries.ListPluginCollectionPlugins(ctx, pluginCollectionID)
	if err != nil {
		return counts, internalOperationError(err, "Failed to load plugin collection plugins")
	}

	for _, item := range items {
		created, err := s.ensurePluginAssignmentForTarget(ctx, queries, resolvedPluginFromCollectionPlugin(item), pgtype.UUID{}, persistentServerID)
		if err != nil {
			return counts, err
		}
		counts.addAssignment(created, item.PluginName)
	}

	return counts, nil
}

func (s *HTTPNetworkScopedRequest) materializePluginCollectionForInstallationTarget(
	ctx context.Context,
	queries pluginInstallationQueries,
	pluginCollectionID pgtype.UUID,
	target pluginInstallationTarget,
) (pluginInstallationCounts, error) {
	switch target.targetType {
	case pluginTargetTypeServerGroup:
		return s.materializePluginCollectionForServerGroup(ctx, queries, pluginCollectionID, target.id)
	case pluginTargetTypePersistentServer:
		return s.materializePluginCollectionForPersistentServer(ctx, queries, pluginCollectionID, target.id)
	default:
		return pluginInstallationCounts{}, invalidOperationError("Plugin target type is invalid")
	}
}

func (s *HTTPNetworkScopedRequest) ensurePluginCollectionAssignmentForTarget(
	ctx context.Context,
	queries pluginInstallationQueries,
	pluginCollectionID pgtype.UUID,
	target pluginInstallationTarget,
) (*db.PluginCollectionAssignment, error) {
	params := db.CreatePluginCollectionAssignmentIfNotExistsParams{
		PluginCollectionID: pluginCollectionID,
	}
	switch target.targetType {
	case pluginTargetTypeServerGroup:
		params.ServerGroupID = target.id
	case pluginTargetTypePersistentServer:
		params.PersistentServerID = target.id
	default:
		return nil, invalidOperationError("Plugin target type is invalid")
	}

	created, err := queries.CreatePluginCollectionAssignmentIfNotExists(ctx, params)
	if err != nil {
		return nil, internalOperationError(err, "Failed to install plugin collection")
	}
	if len(created) == 0 {
		return nil, nil
	}
	return &created[0], nil
}

func (s *HTTPNetworkScopedRequest) ensurePluginCollectionInstalledOnServerGroup(
	ctx context.Context,
	queries pluginInstallationQueries,
	collection db.PluginCollection,
	serverGroupID pgtype.UUID,
) (pluginInstallationCounts, error) {
	created, err := s.ensurePluginCollectionAssignmentForTarget(ctx, queries, collection.ID, serverGroupPluginTarget(serverGroupID))
	if err != nil {
		return pluginInstallationCounts{}, err
	}

	counts, err := s.materializePluginCollectionForServerGroup(ctx, queries, collection.ID, serverGroupID)
	if created != nil {
		counts.createdCollectionAssignments = append(counts.createdCollectionAssignments,
			installedCollectionAssignment{assignment: *created, collectionName: collection.Name})
	}
	return counts, err
}

func (s *HTTPNetworkScopedRequest) ensurePluginCollectionInstalledOnPersistentServer(
	ctx context.Context,
	queries pluginInstallationQueries,
	collection db.PluginCollection,
	persistentServerID pgtype.UUID,
) (pluginInstallationCounts, error) {
	created, err := s.ensurePluginCollectionAssignmentForTarget(ctx, queries, collection.ID, persistentServerPluginTarget(persistentServerID))
	if err != nil {
		return pluginInstallationCounts{}, err
	}

	counts, err := s.materializePluginCollectionForPersistentServer(ctx, queries, collection.ID, persistentServerID)
	if created != nil {
		counts.createdCollectionAssignments = append(counts.createdCollectionAssignments,
			installedCollectionAssignment{assignment: *created, collectionName: collection.Name})
	}
	return counts, err
}

func (s *HTTPNetworkScopedRequest) installPluginCollectionOnTargets(
	ctx context.Context,
	queries pluginInstallationQueries,
	pluginCollectionID pgtype.UUID,
	targets []pluginInstallationTarget,
) (pluginCollectionBulkInstallationCounts, error) {
	counts := pluginCollectionBulkInstallationCounts{}
	if err := s.lockPluginTargets(ctx, queries, targets); err != nil {
		return counts, err
	}

	for _, target := range targets {
		created, err := s.ensurePluginCollectionAssignmentForTarget(ctx, queries, pluginCollectionID, target)
		if err != nil {
			return counts, err
		}
		counts.collectionAssignments.addAssignment(created)

		pluginCounts, err := s.materializePluginCollectionForInstallationTarget(ctx, queries, pluginCollectionID, target)
		if err != nil {
			return counts, err
		}
		counts.pluginAssignments.merge(pluginCounts)
	}

	return counts, nil
}

// reapplyPluginCollectionAssignments materializes the missing plugin
// assignments of each collection assignment. changed lists the collection
// assignments that created at least one.
func (s *HTTPNetworkScopedRequest) reapplyPluginCollectionAssignments(
	ctx context.Context,
	queries pluginInstallationQueries,
	assignments []pluginCollectionAssignmentRef,
) (counts pluginInstallationCounts, changed []pluginCollectionAssignmentRef, err error) {
	targets := make([]pluginInstallationTarget, 0, len(assignments))
	for _, assignment := range assignments {
		targets = append(targets, assignment.target)
	}
	if err := s.lockPluginTargets(ctx, queries, targets); err != nil {
		return counts, nil, err
	}

	for _, assignment := range assignments {
		pluginCounts, err := s.materializePluginCollectionForInstallationTarget(ctx, queries, assignment.pluginCollectionID, assignment.target)
		if err != nil {
			return counts, changed, err
		}
		if pluginCounts.created > 0 {
			changed = append(changed, assignment)
		}
		counts.merge(pluginCounts)
	}

	return counts, changed, nil
}

func filterPluginCollectionAssignments(
	rows []db.ListPluginCollectionAssignmentsWithDetailsForNetworkRow,
	hasCollectionFilter bool,
	collectionFilter pgtype.UUID,
	targetFilterSet map[string]struct{},
) ([]pluginCollectionAssignmentRef, error) {
	assignments := make([]pluginCollectionAssignmentRef, 0, len(rows))
	for _, row := range rows {
		if hasCollectionFilter && row.PluginCollectionID != collectionFilter {
			continue
		}
		ref, err := pluginCollectionAssignmentRefFromNetworkRow(row)
		if err != nil {
			return nil, err
		}
		if !pluginTargetMatchesFilter(ref.target, targetFilterSet) {
			continue
		}
		assignments = append(assignments, ref)
	}
	return assignments, nil
}

func pluginTargetMatchesFilter(target pluginInstallationTarget, targetFilterSet map[string]struct{}) bool {
	if targetFilterSet == nil {
		return true
	}
	_, ok := targetFilterSet[target.key()]
	return ok
}

func (s *HTTPNetworkScopedRequest) installPluginCollectionsForServerGroup(
	ctx context.Context,
	queries pluginInstallationQueries,
	serverGroupID pgtype.UUID,
	pluginCollectionIDs []string,
) (pluginInstallationCounts, error) {
	counts := pluginInstallationCounts{}
	for _, rawID := range pluginCollectionIDs {
		pluginCollectionID, err := parsePluginCollectionID(rawID)
		if err != nil {
			return counts, err
		}
		collection, err := queries.GetPluginCollection(ctx, pluginCollectionID)
		if err != nil {
			return counts, scopedLookupOperationError(err, "Plugin collection not found", "Failed to retrieve plugin collection")
		}
		result, err := s.ensurePluginCollectionInstalledOnServerGroup(ctx, queries, collection, serverGroupID)
		if err != nil {
			return counts, err
		}
		counts.merge(result)
	}
	return counts, nil
}

func (s *HTTPNetworkScopedRequest) installPluginCollectionsForPersistentServer(
	ctx context.Context,
	queries pluginInstallationQueries,
	persistentServerID pgtype.UUID,
	pluginCollectionIDs []string,
) (pluginInstallationCounts, error) {
	counts := pluginInstallationCounts{}
	for _, rawID := range pluginCollectionIDs {
		pluginCollectionID, err := parsePluginCollectionID(rawID)
		if err != nil {
			return counts, err
		}
		collection, err := queries.GetPluginCollection(ctx, pluginCollectionID)
		if err != nil {
			return counts, scopedLookupOperationError(err, "Plugin collection not found", "Failed to retrieve plugin collection")
		}
		result, err := s.ensurePluginCollectionInstalledOnPersistentServer(ctx, queries, collection, persistentServerID)
		if err != nil {
			return counts, err
		}
		counts.merge(result)
	}
	return counts, nil
}

func (s *HTTPNetworkScopedRequest) installDirectPluginsBeforeCollectionsForServerGroup(
	ctx context.Context,
	queries pluginInstallationQueries,
	serverGroupID pgtype.UUID,
	inputs []models.PluginReferenceInput,
	pluginCollectionIDs []string,
) (pluginInstallationCounts, error) {
	counts := pluginInstallationCounts{}
	directCounts, err := s.ensurePluginReferencesForServerGroup(ctx, queries, serverGroupID, inputs)
	if err != nil {
		return counts, err
	}
	counts.merge(directCounts)

	collectionCounts, err := s.installPluginCollectionsForServerGroup(ctx, queries, serverGroupID, pluginCollectionIDs)
	if err != nil {
		return counts, err
	}
	counts.merge(collectionCounts)
	return counts, nil
}

func (s *HTTPNetworkScopedRequest) installDirectPluginsBeforeCollectionsForPersistentServer(
	ctx context.Context,
	queries pluginInstallationQueries,
	persistentServerID pgtype.UUID,
	inputs []models.PluginReferenceInput,
	pluginCollectionIDs []string,
) (pluginInstallationCounts, error) {
	counts := pluginInstallationCounts{}
	directCounts, err := s.ensurePluginReferencesForPersistentServer(ctx, queries, persistentServerID, inputs)
	if err != nil {
		return counts, err
	}
	counts.merge(directCounts)

	collectionCounts, err := s.installPluginCollectionsForPersistentServer(ctx, queries, persistentServerID, pluginCollectionIDs)
	if err != nil {
		return counts, err
	}
	counts.merge(collectionCounts)
	return counts, nil
}

func resolvedPluginFromCollectionPlugin(item db.ListPluginCollectionPluginsWithDetailsForCollectionByNetworkRow) *resolvedPluginReference {
	return &resolvedPluginReference{
		plugin: db.Plugin{
			ID:          item.PluginID,
			McNetworkID: item.McNetworkID,
			Name:        item.PluginName,
			SourceType:  item.SourceType,
			SourceValue: item.SourceValue,
		},
		version:  item.Version,
		required: item.Required,
	}
}

func parsePluginCollectionID(rawID string) (pgtype.UUID, error) {
	pluginCollectionID := pgtype.UUID{}
	if err := pluginCollectionID.Scan(rawID); err != nil {
		return pgtype.UUID{}, invalidOperationError("Invalid plugin collection ID format")
	}
	return pluginCollectionID, nil
}

// addAssignment counts an assignment install: created is the inserted row,
// or nil if the assignment already existed.
func (c *pluginInstallationCounts) addAssignment(created *db.PluginAssignment, pluginName string) {
	if created == nil {
		c.skipped++
		return
	}
	c.created++
	c.createdAssignments = append(c.createdAssignments, installedPluginAssignment{assignment: *created, pluginName: pluginName})
}

func (c *pluginInstallationCounts) merge(other pluginInstallationCounts) {
	c.created += other.created
	c.skipped += other.skipped
	c.createdAssignments = append(c.createdAssignments, other.createdAssignments...)
	c.createdPlugins = append(c.createdPlugins, other.createdPlugins...)
	c.createdCollectionAssignments = append(c.createdCollectionAssignments, other.createdCollectionAssignments...)
}

// addAssignment counts a collection install: created is the inserted row, or
// nil if the collection was already installed.
func (c *pluginCollectionAssignmentCounts) addAssignment(created *db.PluginCollectionAssignment) {
	if created == nil {
		c.skipped++
		return
	}
	c.created++
	c.createdAssignments = append(c.createdAssignments, *created)
}
