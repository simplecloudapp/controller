package web

import (
	"net/http"

	"controller-v2/internal/auth"
	"controller-v2/internal/wideevent"

	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

const (
	protobufContentType = "application/x-protobuf"
	// StateLoadReasonHeader carries why a client loads the network state. It
	// feeds the request's wide event.
	StateLoadReasonHeader = "X-SC-State-Load-Reason"
)

// knownStateLoadReasons bounds the logged values, so that a client cannot
// write arbitrary text into the wide event.
var knownStateLoadReasons = map[string]bool{
	"start": true, "gap": true, "history": true, "interruption": true,
	"checksum": true, "refresh": true, "unreadable": true, "no-revision": true,
}

// chooseLoggedLoadReason returns the reason to log for the header's values,
// and false when the request sent no reason.
func chooseLoggedLoadReason(headerValues []string) (string, bool) {
	if len(headerValues) == 0 {
		return "", false
	}
	if len(headerValues) == 1 && knownStateLoadReasons[headerValues[0]] {
		return headerValues[0], true
	}
	return "unknown", true
}

// handleGetNetworkState godoc
// @Summary Get the network's copy mode and snapshot
// @Description Only the network's own credential can read the state. In off mode there is no snapshot. In sync and answer modes, the snapshot contains servers, groups and persistent servers at one revision. The Controller adds fresh server metrics separately. Only answer mode permits local reads.
// @Tags network-state
// @Produce application/x-protobuf,json
// @Param X-Network-ID header string true "Network ID"
// @Param X-SC-State-Load-Reason header string false "Why the client loads the state, for the controller's logs: start, gap, history, interruption, checksum, refresh, unreadable or no-revision"
// @Success 200 {string} string "Protobuf NetworkState with copy_mode set to sync or answer"
// @Success 204 "Copy mode off"
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 403 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security NetworkCredential
// @ID get_network_state
// @Router /v0/network-state [get]
func (s *HTTPNetworkScopedRequest) handleGetNetworkState(writer http.ResponseWriter, request *http.Request) {
	reason, sent := chooseLoggedLoadReason(request.Header.Values(StateLoadReasonHeader))
	if sent {
		if event := wideevent.FromContext(request.Context()); event != nil {
			event.Add(zap.String("state_load_reason", reason))
		}
	}
	// The state holds everything; a JWT may be limited to parts of the
	// network, and the controller does not filter the state for it.
	if s.authResult.AuthMethod != string(auth.NetworkCredentialMethodPassword) {
		respondWithError(writer, http.StatusForbidden, "Only the network credential may read the network state")
		return
	}
	state, err := s.networkStateLoader.Load(request.Context(), s.queries.NetworkID())
	if err != nil {
		respondWithInternalError(writer, err, "Failed to load the network state")
		return
	}
	if state == nil {
		writer.WriteHeader(http.StatusNoContent)
		return
	}
	data, err := proto.Marshal(state)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to encode the network state")
		return
	}

	writer.Header().Set("Content-Type", protobufContentType)
	writer.WriteHeader(http.StatusOK)
	if _, err := writer.Write(data); err != nil {
		setWideEventError(writer, "network_state_write_failed", err)
	}
}
