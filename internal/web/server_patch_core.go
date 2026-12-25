package web

import (
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
)

// serverPatchPayload contains the deterministic columns written by a server
// patch. The imperative shell supplies the server ID and current timestamp.
type serverPatchPayload struct {
	MinMemory  int64
	MaxMemory  int64
	MaxPlayers int64
	Properties []byte
	State      string
}

func buildServerPatchPayload(
	existing db.Server,
	req models.PatchServerRequest,
) (serverPatchPayload, error) {
	payload := serverPatchPayload{
		MinMemory:  existing.MinMemory,
		MaxMemory:  existing.MaxMemory,
		MaxPlayers: existing.MaxPlayers,
		Properties: existing.Properties,
		State:      existing.State,
	}

	if err := patchServerMemory(&payload, req.MinMemory, req.MaxMemory); err != nil {
		return serverPatchPayload{}, err
	}
	if err := patchServerMaxPlayers(&payload, req.MaxPlayers); err != nil {
		return serverPatchPayload{}, err
	}

	properties, err := patchServerProperties(existing.Properties, req.Properties)
	if err != nil {
		return serverPatchPayload{}, err
	}
	payload.Properties = properties

	if err := patchServerState(&payload, req.State); err != nil {
		return serverPatchPayload{}, err
	}

	return payload, nil
}

func patchServerMemory(payload *serverPatchPayload, minMemory, maxMemory *int) error {
	if minMemory != nil {
		payload.MinMemory = int64(*minMemory)
		if payload.MinMemory <= 0 {
			return invalidOperationError("Min memory must be greater than 0")
		}
	}
	if maxMemory != nil {
		payload.MaxMemory = int64(*maxMemory)
		if payload.MaxMemory <= 0 {
			return invalidOperationError("Max memory must be greater than 0")
		}
	}
	if payload.MinMemory > payload.MaxMemory {
		return invalidOperationError("Min memory cannot be greater than max memory")
	}
	return nil
}

func patchServerMaxPlayers(payload *serverPatchPayload, requested *int) error {
	if requested == nil {
		return nil
	}
	payload.MaxPlayers = int64(*requested)
	if payload.MaxPlayers <= 0 {
		return invalidOperationError("Max players must be greater than 0")
	}
	return nil
}

func patchServerProperties(existing []byte, requested map[string]interface{}) ([]byte, error) {
	if requested == nil {
		return existing, nil
	}
	merged, err := mergeProperties(existing, requested)
	if err != nil {
		return nil, invalidOperationError("Invalid properties format: " + err.Error())
	}
	if err := validatePropertiesSize(merged); err != nil {
		return nil, invalidOperationError(err.Error())
	}
	return merged, nil
}

func patchServerState(payload *serverPatchPayload, requested *string) error {
	if requested == nil {
		return nil
	}
	payload.State = *requested
	if !util.IsValidServerState(payload.State) {
		return invalidOperationError("Invalid state")
	}
	return nil
}
