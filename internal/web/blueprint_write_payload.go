package web

import (
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"encoding/json"
	"net/http"
	"unicode/utf8"
)

type blueprintWritePayload struct {
	Name             string
	Configurator     string
	MinecraftVersion string
	ServerURL        string
	ServerSoftware   string
	SoftwareVersion  string
	RuntimeConfig    []byte
	WorkflowSteps    []string
}

func (s *HTTPNetworkScopedRequest) buildBlueprintWritePayload(
	writer http.ResponseWriter,
	req models.CreateBlueprintRequest,
) (*blueprintWritePayload, bool) {
	runtimeConfig, ok := s.marshalBlueprintRuntimeConfig(writer, req.RuntimeConfig)
	if !ok {
		return nil, false
	}

	payload := &blueprintWritePayload{
		Name:             req.Name,
		Configurator:     req.Configurator,
		MinecraftVersion: req.MinecraftVersion,
		ServerURL:        req.ServerURL,
		ServerSoftware:   req.ServerSoftware,
		SoftwareVersion:  req.SoftwareVersion,
		RuntimeConfig:    runtimeConfig,
		WorkflowSteps:    req.WorkflowSteps,
	}

	if !s.validateBlueprintWritePayload(writer, payload) {
		return nil, false
	}

	return payload, true
}

// blueprintPatchPayload merges a PATCH request into the existing blueprint.
// Invalid requests return an invalid operation error.
func blueprintPatchPayload(req models.PatchBlueprintRequest, existing db.Blueprint) (*blueprintWritePayload, error) {
	payload := &blueprintWritePayload{
		Name:             existing.Name,
		Configurator:     existing.Configurator,
		MinecraftVersion: existing.MinecraftVersion,
		ServerURL:        existing.ServerUrl,
		ServerSoftware:   existing.ServerSoftware,
		SoftwareVersion:  existing.SoftwareVersion,
		RuntimeConfig:    existing.RuntimeConfig,
		WorkflowSteps:    existing.WorkflowSteps,
	}

	if req.Name != nil {
		payload.Name = *req.Name
	}
	if req.Configurator != nil {
		payload.Configurator = *req.Configurator
	}
	if req.MinecraftVersion != nil {
		payload.MinecraftVersion = *req.MinecraftVersion
	}
	if req.ServerURL != nil {
		payload.ServerURL = *req.ServerURL
	}
	if req.ServerSoftware != nil {
		payload.ServerSoftware = *req.ServerSoftware
	}
	if req.SoftwareVersion != nil {
		payload.SoftwareVersion = *req.SoftwareVersion
	}
	if req.RuntimeConfig != nil {
		runtimeConfig, err := encodeBlueprintRuntimeConfig(*req.RuntimeConfig)
		if err != nil {
			return nil, err
		}
		payload.RuntimeConfig = runtimeConfig
	}
	if req.WorkflowSteps != nil {
		payload.WorkflowSteps = req.WorkflowSteps
	}

	if err := checkBlueprintWritePayload(payload); err != nil {
		return nil, err
	}

	return payload, nil
}

func (s *HTTPNetworkScopedRequest) validateBlueprintWritePayload(
	writer http.ResponseWriter,
	payload *blueprintWritePayload,
) bool {
	if err := checkBlueprintWritePayload(payload); err != nil {
		s.respondWithOperationError(writer, err)
		return false
	}
	return true
}

// checkBlueprintWritePayload returns an invalid operation error naming the
// first missing or invalid field.
func checkBlueprintWritePayload(payload *blueprintWritePayload) error {
	switch {
	case payload.Name == "":
		return invalidOperationError("Blueprint name is required")
	case utf8.RuneCountInString(payload.Name) > 100:
		return invalidOperationError("Blueprint name must be 100 characters or less")
	case payload.Configurator == "":
		return invalidOperationError("Configurator is required")
	case payload.MinecraftVersion == "":
		return invalidOperationError("Minecraft version is required")
	case payload.ServerURL == "":
		return invalidOperationError("Server URL is required")
	case payload.ServerSoftware == "":
		return invalidOperationError("Server software is required")
	case payload.SoftwareVersion == "":
		return invalidOperationError("Software version is required")
	default:
		return nil
	}
}

func (s *HTTPNetworkScopedRequest) marshalBlueprintRuntimeConfig(
	writer http.ResponseWriter,
	runtimeConfig models.RuntimeConfig,
) ([]byte, bool) {
	encoded, err := encodeBlueprintRuntimeConfig(runtimeConfig)
	if err != nil {
		s.respondWithOperationError(writer, err)
		return nil, false
	}
	return encoded, true
}

func encodeBlueprintRuntimeConfig(runtimeConfig models.RuntimeConfig) ([]byte, error) {
	encoded, err := json.Marshal(runtimeConfig)
	if err != nil {
		return nil, invalidOperationError("Invalid runtime config format")
	}
	return encoded, nil
}

func decodeBlueprintRuntimeConfig(raw []byte) (models.RuntimeConfig, error) {
	var runtimeConfig models.RuntimeConfig
	if err := json.Unmarshal(raw, &runtimeConfig); err != nil {
		return models.RuntimeConfig{}, err
	}
	return runtimeConfig, nil
}
