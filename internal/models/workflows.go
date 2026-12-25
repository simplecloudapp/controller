package models

// ExecuteManualWorkflowRequest represents a request to execute a manual workflow.
// @Description Request to execute a manual workflow.
type ExecuteManualWorkflowRequest struct {
	WorkflowID string `json:"workflow_id" example:"internal.cleanup"`
}

// ExecuteManualWorkflowFailure represents a failed workflow execution for a server.
// @Description Failed workflow execution details for one server.
type ExecuteManualWorkflowFailure struct {
	ServerID     string `json:"server_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	ErrorMessage string `json:"error_message" example:"workflow execution was rejected by serverhost"`
}

// ExecuteServerWorkflowResponse represents the response for a server manual workflow execution.
// @Description Response for executing a manual workflow on a single server.
type ExecuteServerWorkflowResponse struct {
	ServerID     string  `json:"server_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	WorkflowID   string  `json:"workflow_id" example:"internal.cleanup"`
	Success      bool    `json:"success" example:"true"`
	ErrorMessage *string `json:"error_message,omitempty" example:"workflow execution was rejected by serverhost"`
	Message      string  `json:"message" example:"Manual workflow execution completed"`
}

// ExecuteServerGroupWorkflowResponse represents the response for a server group manual workflow execution.
// @Description Response for executing a manual workflow on all eligible servers in a server group.
type ExecuteServerGroupWorkflowResponse struct {
	ServerGroupID      string                         `json:"server_group_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	WorkflowID         string                         `json:"workflow_id" example:"internal.cleanup"`
	TotalServers       int                            `json:"total_servers" example:"3"`
	SucceededServerIDs []string                       `json:"succeeded_server_ids"`
	FailedServers      []ExecuteManualWorkflowFailure `json:"failed_servers"`
	SkippedServerIDs   []string                       `json:"skipped_server_ids"`
	Message            string                         `json:"message" example:"Manual workflow execution completed"`
}

// ExecutePersistentServerWorkflowResponse represents the response for a persistent server manual workflow execution.
// @Description Response for executing a manual workflow on all eligible servers of a persistent server.
type ExecutePersistentServerWorkflowResponse struct {
	PersistentServerID string                         `json:"persistent_server_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	WorkflowID         string                         `json:"workflow_id" example:"internal.cleanup"`
	TotalServers       int                            `json:"total_servers" example:"1"`
	SucceededServerIDs []string                       `json:"succeeded_server_ids"`
	FailedServers      []ExecuteManualWorkflowFailure `json:"failed_servers"`
	SkippedServerIDs   []string                       `json:"skipped_server_ids"`
	Message            string                         `json:"message" example:"Manual workflow execution completed"`
}
