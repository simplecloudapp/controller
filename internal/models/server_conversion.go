package models

// ConvertGroupToPersistentRequest selects the host for the new inactive persistent server.
type ConvertGroupToPersistentRequest struct {
	ServerhostID string `json:"serverhost_id" binding:"required"`
}

// ConversionDeployment selects allowed hosts by name. An explicit empty list allows all hosts.
type ConversionDeployment struct {
	Hosts []DeploymentHost `json:"hosts" binding:"required"`
}

// ConvertPersistentToGroupRequest supplies the new group's deployment and scaling settings.
type ConvertPersistentToGroupRequest struct {
	Deployment *ConversionDeployment `json:"deployment" binding:"required"`
	Scaling    *ScalingConfig        `json:"scaling" binding:"required"`
}
