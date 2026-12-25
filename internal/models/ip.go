package models

// ClientIPResponse contains the caller's IP address as observed by the controller.
type ClientIPResponse struct {
	IP string `json:"ip" example:"203.0.113.10"`
}
