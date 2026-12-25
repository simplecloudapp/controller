package models

// UpdatePropertiesRequest represents the request to replace properties
// @Description Request to replace entire properties object
type UpdatePropertiesRequest struct {
	Properties map[string]interface{} `json:"properties"`
}

// PatchPropertiesRequest represents the request to merge/update specific property keys
// @Description Request to merge/update specific property keys (deep merge)
type PatchPropertiesRequest struct {
	Properties map[string]interface{} `json:"properties"`
}

// DeletePropertiesRequest represents the request to delete specific property keys
// @Description Request to delete specific property keys
type DeletePropertiesRequest struct {
	Keys []string `json:"keys" example:"key1,key2"`
}

// UpdatePropertiesResponse represents the response for updating properties
// @Description Response for updating properties
type UpdatePropertiesResponse struct {
	Properties map[string]interface{} `json:"properties"`
	Message    string                 `json:"message" example:"Properties updated successfully"`
}

// PatchPropertiesResponse represents the response for patching properties
// @Description Response for patching properties
type PatchPropertiesResponse struct {
	Properties map[string]interface{} `json:"properties"`
	Message    string                 `json:"message" example:"Properties patched successfully"`
}

// DeletePropertiesResponse represents the response for deleting properties
// @Description Response for deleting properties
type DeletePropertiesResponse struct {
	Properties  map[string]interface{} `json:"properties"`
	Message     string                 `json:"message" example:"Properties deleted successfully"`
	DeletedKeys []string               `json:"deleted_keys" example:"key1,key2"`
}
