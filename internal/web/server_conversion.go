package web

import (
	"context"
	"net/http"

	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"
	"controller-v2/internal/wideevent"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5/pgtype"
)

// handleConvertGroupToPersistent godoc
// @Summary Convert a stopped group to a persistent server
// @Description Requires an inactive source with no server records, queued starts or rolling restart. Copies shared settings and transfers plugin and collection assignments, then deletes the source atomically. Returns a new inactive resource with a new ID. Group scaling and deployment settings are discarded. World files and running instances are not migrated. Requires source read/delete and destination write permissions.
// @Tags server-groups
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_group_id query string true "Source group ID"
// @Param request body models.ConvertGroupToPersistentRequest true "Destination host"
// @Success 201 {object} models.CreatePersistentServerResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 403 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID convert_group_to_persistent
// @Router /v0/server-groups/convert-to-persistent [post]
func (s *HTTPNetworkScopedRequest) handleConvertGroupToPersistent(w http.ResponseWriter, r *http.Request) {
	id, ok := getRequiredUUIDParam(w, r, "server_group_id")
	if !ok {
		return
	}
	if !s.requireConversionPermissions(w, auth.ResourceServerGroups, auth.ResourcePersistentServers, id.String()) {
		return
	}
	var req models.ConvertGroupToPersistentRequest
	if !readJSONBody(w, r, &req) {
		return
	}
	var hostID pgtype.UUID
	if err := hostID.Scan(req.ServerhostID); err != nil || !hostID.Valid {
		respondWithError(w, http.StatusBadRequest, "A valid serverhost_id is required")
		return
	}
	result, err := s.executeGroupToPersistentConversion(r.Context(), id, hostID)
	if err != nil {
		s.respondWithConversionError(w, err, persistentServerNameResource)
		return
	}
	if event := wideevent.FromContext(r.Context()); event != nil {
		event.ServerGroupID = result.source.ID.String()
		event.PersistentServerID = result.target.ID.String()
	}
	s.publisher.ServerGroupDeleted(s.networkID, result.source.ID.String(), result.source.Name, result.sourceConfig)
	s.publisher.PersistentServerCreated(s.networkID, &result.target, result.targetConfig)
	respondWithJSON(w, http.StatusCreated, result.response)
}

// handleConvertPersistentToGroup godoc
// @Summary Convert a stopped persistent server to a group
// @Description Requires an inactive source with no server records. Copies shared settings and transfers plugin and collection assignments, then deletes the source atomically. Returns a new inactive group with a new ID. deployment.hosts must be supplied: [] allows all hosts (stored as an empty blacklist); a nonempty list is stored as a whitelist. Scaling must be supplied. World files and running instances are not migrated. Requires source read/delete and destination write permissions.
// @Tags persistent-servers
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param persistent_server_id query string true "Source persistent server ID"
// @Param request body models.ConvertPersistentToGroupRequest true "Destination deployment and scaling"
// @Success 201 {object} models.CreateServerGroupResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 403 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID convert_persistent_to_group
// @Router /v0/persistent-servers/convert-to-group [post]
func (s *HTTPNetworkScopedRequest) handleConvertPersistentToGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := getRequiredUUIDParam(w, r, "persistent_server_id")
	if !ok {
		return
	}
	if !s.requireConversionPermissions(w, auth.ResourcePersistentServers, auth.ResourceServerGroups, id.String()) {
		return
	}
	var req models.ConvertPersistentToGroupRequest
	if !readJSONBody(w, r, &req) {
		return
	}
	deployment, scaling, err := conversionGroupSettings(req)
	if err != nil {
		s.respondWithConversionError(w, err, serverGroupNameResource)
		return
	}
	result, err := s.executePersistentToGroupConversion(r.Context(), id, req, deployment, scaling)
	if err != nil {
		s.respondWithConversionError(w, err, serverGroupNameResource)
		return
	}
	if event := wideevent.FromContext(r.Context()); event != nil {
		event.PersistentServerID = result.source.ID.String()
		event.ServerGroupID = result.target.ID.String()
	}
	s.publisher.PersistentServerDeleted(s.networkID, &result.source, result.source.Name, result.sourceConfig)
	s.publisher.ServerGroupCreated(s.networkID, result.target.ID.String(), result.targetConfig)
	respondWithJSON(w, http.StatusCreated, result.response)
}

func (s *HTTPNetworkScopedRequest) requireConversionPermissions(w http.ResponseWriter, source, target auth.Resource, id string) bool {
	for _, action := range []auth.Action{auth.ActionRead, auth.ActionDelete} {
		if err := s.requirePermission(w, source, action, id); err != nil {
			return false
		}
	}
	return s.requirePermission(w, target, auth.ActionWrite, "") == nil
}

func validateConversionHosts(ctx context.Context, q dbscope.NetworkQueries, hosts []models.DeploymentHost) error {
	if len(hosts) == 0 {
		return nil
	}
	available, err := q.ListServerhosts(ctx)
	if err != nil {
		return err
	}
	names := make(map[string]bool, len(available))
	for _, host := range available {
		names[host.HostName] = true
	}
	for _, host := range hosts {
		if !names[host.Name] {
			return invalidOperationError("Deployment host not found in this network: " + host.Name)
		}
	}
	return nil
}

func (s *HTTPNetworkScopedRequest) respondWithConversionError(w http.ResponseWriter, err error, resource serverNameResource) {
	if s.respondWithOperationError(w, err) || s.respondWithServerNameConflict(w, err, resource) {
		return
	}
	respondWithInternalError(w, err, "Failed to convert server configuration")
}

type groupToPersistentResult struct {
	source       db.ServerGroup
	target       db.PersistentServer
	sourceConfig *pb.ServerGroupConfig
	targetConfig *pb.PersistentServerConfig
	response     models.CreatePersistentServerResponse
}

func (s *HTTPNetworkScopedRequest) executeGroupToPersistentConversion(ctx context.Context, id pgtype.UUID, hostID pgtype.UUID) (groupToPersistentResult, error) {
	var result groupToPersistentResult
	err := s.withNetworkTransaction(ctx, func(q dbscope.NetworkQueries) error {
		var err error
		result.source, err = q.GetServerGroupForConversion(ctx, id)
		if err != nil {
			return scopedLookupOperationError(err, "Server group not found", "Failed to load source group")
		}
		blockers, err := q.GetGroupConversionBlockers(ctx, id)
		if err != nil {
			return err
		}
		if err := validateConversionSource(result.source.Active, blockers.Servers, blockers.QueuedStarts, blockers.RollingRestart); err != nil {
			return err
		}
		if _, err := q.GetServerhost(ctx, hostID); err != nil {
			return scopedLookupOperationError(err, "Serverhost not found", "Failed to load destination host")
		}
		if err := ensurePersistentServerNameAvailable(ctx, q, result.source.Name, pgtype.UUID{}); err != nil {
			return err
		}
		result.sourceConfig, err = s.convertServerGroupToProtoConfig(result.source)
		if err != nil {
			return err
		}
		result.target, err = q.CreatePersistentServer(ctx, groupToPersistentParams(result.source, hostID))
		if err != nil {
			return err
		}
		if err := q.MoveGroupToPersistentAssignments(ctx, result.source.ID, result.target.ID); err != nil {
			return err
		}
		result.targetConfig, err = fetchPersistentServerEventConfig(ctx, q, &result.target)
		if err != nil {
			return err
		}
		result.response, err = s.convertPersistentServerToResponse(result.target, 0)
		if err != nil {
			return err
		}
		if err := q.DeleteServerGroup(ctx, result.source.ID); err != nil {
			return err
		}
		return s.recordGroupToPersistentAuditEvents(ctx, q, result.source, result.target)
	})
	return result, err
}

type persistentToGroupResult struct {
	source       db.PersistentServer
	target       db.ServerGroup
	sourceConfig *pb.PersistentServerConfig
	targetConfig *pb.ServerGroupConfig
	response     models.CreateServerGroupResponse
}

func (s *HTTPNetworkScopedRequest) executePersistentToGroupConversion(ctx context.Context, id pgtype.UUID, req models.ConvertPersistentToGroupRequest, deployment, scaling []byte) (persistentToGroupResult, error) {
	var result persistentToGroupResult
	err := s.withNetworkTransaction(ctx, func(q dbscope.NetworkQueries) error {
		var err error
		result.source, err = q.GetPersistentServerForUpdate(ctx, id)
		if err != nil {
			return scopedLookupOperationError(err, "Persistent server not found", "Failed to load source persistent server")
		}
		hasServers, err := q.HasPersistentConversionServers(ctx, id)
		if err != nil {
			return err
		}
		if err := validateConversionSource(result.source.Active, hasServers, false, false); err != nil {
			return err
		}
		if err := validateConversionHosts(ctx, q, req.Deployment.Hosts); err != nil {
			return err
		}
		if err := ensureServerGroupNameAvailable(ctx, q, result.source.Name, pgtype.UUID{}); err != nil {
			return err
		}
		result.sourceConfig, err = fetchPersistentServerEventConfig(ctx, q, &result.source)
		if err != nil {
			return err
		}
		result.target, err = q.CreateServerGroup(ctx, persistentToGroupParams(result.source, deployment, scaling, conversionDeploymentStrategy(req.Deployment.Hosts)))
		if err != nil {
			return err
		}
		if err := q.MovePersistentToGroupAssignments(ctx, result.source.ID, result.target.ID); err != nil {
			return err
		}
		result.targetConfig, err = s.convertServerGroupToProtoConfig(result.target)
		if err != nil {
			return err
		}
		result.response, err = s.convertServerGroupToResponse(result.target)
		if err != nil {
			return err
		}
		if _, err := q.DeletePersistentServer(ctx, result.source.ID); err != nil {
			return err
		}
		return s.recordPersistentToGroupAuditEvents(ctx, q, result.source, result.target)
	})
	return result, err
}
