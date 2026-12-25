package server

import "errors"

var (
	// ErrInvalidNetworkID reports an invalid network identifier.
	ErrInvalidNetworkID = errors.New("invalid network id")
	// ErrInvalidServerID reports an invalid server identifier.
	ErrInvalidServerID = errors.New("invalid server id")
	// ErrInvalidWorkflowID reports an invalid workflow identifier.
	ErrInvalidWorkflowID = errors.New("invalid workflow id")

	// ErrMissingServerGroup reports a missing server-group selector.
	ErrMissingServerGroup = errors.New("missing server group selector")
	// ErrInvalidServerGroupID reports an invalid server-group identifier.
	ErrInvalidServerGroupID = errors.New("invalid server group id")
	// ErrServerGroupNotFound reports that the requested server group does not exist.
	ErrServerGroupNotFound = errors.New("server group not found")
	// ErrNoCapacity reports that no serverhost can accept a server.
	ErrNoCapacity = errors.New("no capacity available")
	// ErrInvalidPersistentServerID reports an invalid persistent-server identifier.
	ErrInvalidPersistentServerID = errors.New("invalid persistent server id")
	// ErrPersistentServerNotFound reports that the requested persistent server does not exist.
	ErrPersistentServerNotFound = errors.New("persistent server not found")

	// ErrServerNotFound reports that the requested server does not exist.
	ErrServerNotFound = errors.New("server not found")
	// ErrServerAlreadyStopped reports that the requested server is already stopping or stopped.
	ErrServerAlreadyStopped = errors.New("server already stopped")

	// ErrWorkflowNotConfigured reports that a workflow cannot be run manually.
	ErrWorkflowNotConfigured = errors.New("workflow not configured for manual execution")
	// ErrServerNotRunning reports that a workflow target is not running.
	ErrServerNotRunning = errors.New("server not running")
	// ErrServerNotAssigned reports that a workflow target has no serverhost.
	ErrServerNotAssigned = errors.New("server not assigned to a serverhost")
	// ErrServerOwnership reports that a server has no group or persistent-server owner.
	ErrServerOwnership = errors.New("server has no server group or persistent server")
	// ErrWorkflowDispatchFailed reports that a workflow request could not be dispatched.
	ErrWorkflowDispatchFailed = errors.New("workflow dispatch failed")
	// ErrWorkflowExecutionFailed reports that a dispatched workflow did not complete successfully.
	ErrWorkflowExecutionFailed = errors.New("workflow execution failed")
)
