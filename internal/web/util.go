package web

import (
	"context"
	"controller-v2/internal/auth"
	"controller-v2/internal/models"
	"controller-v2/internal/wideevent"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
)

// AuthResult describes the identity and access established by authentication.
// APIKeyID is the matched mc_network_passwords ID for password auth and empty for JWT auth.
type AuthResult struct {
	UserID       string
	APIKeyID     string
	AuthMethod   string
	Claims       *auth.Claims // Store claims for later authorization checks
	IsFullAccess bool         // True for password auth (skip permission checks)
}

func authResultFromNetworkCredential(result *auth.NetworkCredentialAuthResult) *AuthResult {
	return &AuthResult{
		UserID:       result.UserID,
		APIKeyID:     result.APIKeyID,
		AuthMethod:   string(result.Method),
		Claims:       result.Claims,
		IsFullAccess: result.IsFullAccess,
	}
}

const (
	// networkCredentialHeaderName carries either a network password or a JWT.
	networkCredentialHeaderName = "X-Network-Credential"
	// deprecatedNetworkCredentialHeaderName is the pre-rename spelling, still
	// accepted so clients written against the old API keep working.
	deprecatedNetworkCredentialHeaderName = "X-Network-Secret"
)

var errNetworkCredentialRequired = errors.New("authorization header or X-Network-Credential header is required")

const networkCredentialRequiredPublicMessage = "Authorization header or X-Network-Credential header is required"

// credentialCheckFailedPublicMessage is the error message for a request whose
// credentials could not be checked, as opposed to checked and rejected.
const credentialCheckFailedPublicMessage = "Failed to verify credentials"

const (
	wideEventErrorTypeInternal = "internal_error"
	wideEventErrorTypeService  = "service_error"
	wideEventErrorTypeTimeout  = "request_timeout"
)

// authenticateUser verifies the user has a valid token/credentials
// Supports JWT via Authorization Bearer header or X-Network-Credential header
// Supports network password via X-Network-Credential header
func (s *HTTPServer) authenticateUser(r *http.Request) (*AuthResult, error) {
	// First, check for JWT in Authorization Bearer header
	if token := extractBearerToken(r); token != "" {
		return s.authenticateWithJWT(r, token)
	}

	// Fall back to the network credential header
	networkCredential := networkCredentialHeader(r)
	if networkCredential == "" {
		return nil, errNetworkCredentialRequired
	}

	// Route credentials to JWT auth only when the value can be parsed as a signed JWT.
	// Otherwise treat it as a network password.
	if s.networkAuthenticator != nil && s.networkAuthenticator.HasJWTVerifier() {
		if _, err := auth.ParseSignedJWT(networkCredential); err == nil {
			return s.authenticateWithJWT(r, networkCredential)
		}
	}

	return s.authenticateWithPassword(r, networkCredential)
}

// networkCredentialHeader reads the network credential, preferring the current
// header over the deprecated X-Network-Secret one.
func networkCredentialHeader(r *http.Request) string {
	if credential := r.Header.Get(networkCredentialHeaderName); credential != "" {
		return credential
	}
	return r.Header.Get(deprecatedNetworkCredentialHeaderName)
}

// extractBearerToken extracts the JWT token from the Authorization header
// Returns empty string if not present or not a Bearer token
func extractBearerToken(r *http.Request) string {
	authHeader := r.Header.Get("Authorization")
	if authHeader == "" {
		return ""
	}

	parts := strings.SplitN(authHeader, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}

	return strings.TrimSpace(parts[1])
}

func (s *HTTPServer) authenticateWithJWT(r *http.Request, token string) (*AuthResult, error) {
	if s.networkAuthenticator == nil {
		return nil, fmt.Errorf("network credential authenticator not configured")
	}

	result, err := s.networkAuthenticator.AuthenticateJWT(r.Context(), token)
	if err != nil {
		return nil, err
	}

	return authResultFromNetworkCredential(result), nil
}

func (s *HTTPServer) authenticateWithPassword(r *http.Request, password string) (*AuthResult, error) {
	if s.networkAuthenticator == nil {
		return nil, fmt.Errorf("network credential authenticator not configured")
	}

	networkID := r.Header.Get("X-Network-ID")
	if networkID == "" {
		return nil, fmt.Errorf("X-Network-ID header is required for password authentication")
	}

	result, err := s.networkAuthenticator.AuthenticateNetworkCredential(r.Context(), networkID, password)
	if err != nil {
		return nil, err
	}

	return authResultFromNetworkCredential(result), nil
}

// authorizeAdminAccess verifies the authenticated user has admin privileges
func (s *HTTPServer) authorizeAdminAccess(authResult *AuthResult) error {
	if authResult.AuthMethod != "jwt" {
		return fmt.Errorf("admin access requires JWT authentication")
	}

	if authResult.Claims == nil {
		return fmt.Errorf("admin access requires valid claims")
	}

	if !auth.IsAdmin(authResult.Claims) {
		return fmt.Errorf("admin access required")
	}

	return nil
}

// authorizeNetworkAccess verifies the authenticated user has access to the specified network
// For JWT auth, checks claims for network access
// For password auth, validates the credentials were for this specific network
func (s *HTTPServer) authorizeNetworkAccess(authResult *AuthResult, networkID string, r *http.Request) error {
	if networkID == "" {
		return fmt.Errorf("network ID is required")
	}

	switch authResult.AuthMethod {
	case "jwt":
		if !auth.HasAccessToNetwork(authResult.Claims, networkID) {
			return fmt.Errorf("no access to network %s", networkID)
		}
		return nil

	case "password":
		// Password auth is tied to a specific network via X-Network-ID
		// Verify the requested network matches the one they authenticated against
		authenticatedNetworkID := r.Header.Get("X-Network-ID")
		if authenticatedNetworkID != networkID {
			return fmt.Errorf("password credentials not valid for network %s", networkID)
		}
		return nil

	default:
		return fmt.Errorf("unknown auth method: %s", authResult.AuthMethod)
	}
}

// authenticateAndAuthorize is a convenience method that performs both authentication and authorization.
// It also adds auth info to the wide event if present in context.
func (s *HTTPServer) authenticateAndAuthorize(w http.ResponseWriter, r *http.Request, networkID string) (*AuthResult, error) {
	authResult, err := s.authenticateUser(r)
	if err != nil {
		respondWithAuthenticationError(w, r, err, publicAuthenticationErrorMessage(err))
		return nil, err
	}

	err = s.authorizeNetworkAccess(authResult, networkID, r)
	if err != nil {
		respondWithError(w, http.StatusForbidden, err.Error())
		return nil, err
	}

	// Add auth info to wide event if present
	if event := wideevent.FromContext(r.Context()); event != nil {
		event.AuthMethod = authResult.AuthMethod
		event.UserID = authResult.UserID
		event.NetworkID = networkID
	}

	return authResult, nil
}

// respondWithAuthenticationError answers a failed authenticateUser call. When
// the credentials could not be checked, because the password lookup or the
// JWT key set fetch failed, it answers 5xx so the client retries: 504 if the
// request timed out, 500 otherwise. Any other error, such as a rejected or
// missing credential, answers 401 with rejectedMessage.
func respondWithAuthenticationError(w http.ResponseWriter, r *http.Request, err error, rejectedMessage string) {
	if errors.Is(err, auth.ErrNetworkCredentialValidation) {
		respondWithServiceError(w, r, err, credentialCheckFailedPublicMessage)
		return
	}
	respondWithError(w, http.StatusUnauthorized, rejectedMessage)
}

func publicAuthenticationErrorMessage(err error) string {
	if errors.Is(err, errNetworkCredentialRequired) {
		return networkCredentialRequiredPublicMessage
	}
	return err.Error()
}

func respondWithError(w http.ResponseWriter, status int, message string) {
	setHTTPWideEventError(w, status, message)

	response := models.ErrorResponse{
		Error: message,
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	err := json.NewEncoder(w).Encode(response)
	if err != nil {
		setWideEventError(w, "error_response_encode_failed", err)
	}
}

func responseWideEvent(w http.ResponseWriter) *wideevent.WideEvent {
	eventCarrier, ok := w.(interface{ WideEvent() *wideevent.WideEvent })
	if !ok {
		return nil
	}
	return eventCarrier.WideEvent()
}

func setHTTPWideEventError(w http.ResponseWriter, status int, message string) {
	if status < http.StatusBadRequest {
		return
	}

	event := responseWideEvent(w)
	if event == nil || event.ErrorType != "" || event.ErrorMessage != "" {
		return
	}

	if status >= http.StatusInternalServerError {
		event.SetError("http_server_error", message)
		return
	}
	event.SetClientError(message)
}

func writeJSONResponse(w http.ResponseWriter, status int, data []byte) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, err := w.Write(data)
	return err
}

func setWideEventError(w http.ResponseWriter, errorType string, err error) {
	if err == nil {
		return
	}

	event := responseWideEvent(w)
	if event == nil {
		return
	}
	event.SetError(errorType, err.Error())
}

func respondWithInternalError(
	w http.ResponseWriter,
	err error,
	internalMessage string,
) {
	setWideEventError(w, wideEventErrorTypeInternal, err)
	respondWithError(w, http.StatusInternalServerError, internalMessage)
}

func respondWithJSON(
	w http.ResponseWriter,
	status int,
	response interface{},
) {
	data, err := json.Marshal(response)
	if err != nil {
		setWideEventError(w, "json_response_write_failed", err)
		respondWithError(w, http.StatusInternalServerError, "Failed to encode response")
		return
	}

	if err := writeJSONResponse(w, status, data); err != nil {
		setWideEventError(w, "json_response_write_failed", err)
	}
}

func readJSONBody(
	w http.ResponseWriter,
	r *http.Request,
	dst interface{},
) bool {
	if err := decodeJSONBody(w, r, dst); err != nil {
		respondWithError(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

func readJSONBodyAllowUnknownFields(
	w http.ResponseWriter,
	r *http.Request,
	dst interface{},
) bool {
	if err := decodeJSONBodyAllowUnknownFields(w, r, dst); err != nil {
		respondWithError(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

func readOptionalJSONBody(
	w http.ResponseWriter,
	r *http.Request,
	dst interface{},
) bool {
	if err := decodeOptionalJSONBody(w, r, dst); err != nil {
		respondWithError(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

func requestTimedOut(r *http.Request, err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if r == nil {
		return false
	}
	return errors.Is(r.Context().Err(), context.DeadlineExceeded)
}

func respondWithServiceError(
	w http.ResponseWriter,
	r *http.Request,
	err error,
	internalMessage string,
) {
	if requestTimedOut(r, err) {
		setWideEventError(w, wideEventErrorTypeTimeout, err)
		respondWithError(w, http.StatusGatewayTimeout, "Request timed out")
		return
	}
	setWideEventError(w, wideEventErrorTypeService, err)
	respondWithError(w, http.StatusInternalServerError, internalMessage)
}

// MaxJSONBodyBytes is the maximum accepted JSON request body size.
const MaxJSONBodyBytes int64 = 1 << 20 // 1 MiB

// MaxPropertiesSize is the maximum accepted encoded properties size.
const MaxPropertiesSize = 4096 // 4 KB

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst interface{}) error {
	return decodeJSONBodyWithUnknownFieldPolicy(w, r, dst, true)
}

func decodeJSONBodyAllowUnknownFields(w http.ResponseWriter, r *http.Request, dst interface{}) error {
	return decodeJSONBodyWithUnknownFieldPolicy(w, r, dst, false)
}

func decodeJSONBodyWithUnknownFieldPolicy(w http.ResponseWriter, r *http.Request, dst interface{}, disallowUnknownFields bool) error {
	r.Body = http.MaxBytesReader(w, r.Body, MaxJSONBodyBytes)
	decoder := json.NewDecoder(r.Body)
	if disallowUnknownFields {
		decoder.DisallowUnknownFields()
	}

	if err := decoder.Decode(dst); err != nil {
		return normalizeJSONDecodeError(err)
	}

	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("request body must contain a single JSON object")
	}

	return nil
}

func decodeOptionalJSONBody(w http.ResponseWriter, r *http.Request, dst interface{}) error {
	r.Body = http.MaxBytesReader(w, r.Body, MaxJSONBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return normalizeJSONDecodeError(err)
	}

	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("request body must contain a single JSON object")
	}

	return nil
}

func normalizeJSONDecodeError(err error) error {
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError

	switch {
	case errors.Is(err, io.EOF):
		return fmt.Errorf("request body is required")
	case errors.As(err, &syntaxErr):
		return fmt.Errorf("invalid JSON at character %d", syntaxErr.Offset)
	case errors.As(err, &typeErr):
		if typeErr.Field != "" {
			return fmt.Errorf("invalid value for field %q", typeErr.Field)
		}
		return fmt.Errorf("invalid value in JSON body")
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		field := strings.TrimPrefix(err.Error(), "json: unknown field ")
		return fmt.Errorf("unknown field %s", field)
	case strings.Contains(err.Error(), "http: request body too large"):
		return fmt.Errorf("request body exceeds %d bytes", MaxJSONBodyBytes)
	default:
		return fmt.Errorf("invalid JSON")
	}
}

func mergeProperties(existing []byte, newProperties map[string]interface{}) ([]byte, error) {
	existingProps := make(map[string]interface{})
	if len(existing) > 0 {
		if err := json.Unmarshal(existing, &existingProps); err != nil {
			return nil, fmt.Errorf("failed to unmarshal existing properties: %w", err)
		}
	}
	for key, value := range newProperties {
		existingProps[key] = value
	}
	merged, err := json.Marshal(existingProps)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal merged properties: %w", err)
	}
	return merged, nil
}

func validatePropertiesSize(properties []byte) error {
	if len(properties) > MaxPropertiesSize {
		return fmt.Errorf("properties size exceeds maximum allowed size of %d bytes", MaxPropertiesSize)
	}
	return nil
}

func parseUUID(s string) (pgtype.UUID, error) {
	var uuid pgtype.UUID
	if err := uuid.Scan(s); err != nil {
		return uuid, err
	}
	return uuid, nil
}

func queryParamLabel(paramName string) string {
	trimmed := strings.TrimSpace(paramName)
	if trimmed == "" {
		return "ID"
	}

	hasIDSuffix := strings.HasSuffix(trimmed, "_id")
	base := strings.TrimSuffix(trimmed, "_id")
	parts := strings.Split(base, "_")
	words := make([]string, 0, len(parts)+1)

	for _, part := range parts {
		if part == "" {
			continue
		}
		words = append(words, strings.ToUpper(part[:1])+part[1:])
	}

	if hasIDSuffix {
		words = append(words, "ID")
	}
	if len(words) == 0 {
		return "ID"
	}

	return strings.Join(words, " ")
}

func getRequiredUUIDParam(
	w http.ResponseWriter,
	r *http.Request,
	paramName string,
) (pgtype.UUID, bool) {
	rawValue := strings.TrimSpace(r.URL.Query().Get(paramName))
	if rawValue == "" {
		respondWithError(w, http.StatusBadRequest, fmt.Sprintf("%s is required", queryParamLabel(paramName)))
		return pgtype.UUID{}, false
	}

	parsedUUID, err := parseUUID(rawValue)
	if err != nil {
		respondWithError(w, http.StatusBadRequest, fmt.Sprintf("Invalid %s format", queryParamLabel(paramName)))
		return pgtype.UUID{}, false
	}

	return parsedUUID, true
}

func getOptionalUUIDParam(
	w http.ResponseWriter,
	r *http.Request,
	paramName string,
) (pgtype.UUID, bool) {
	rawValue := strings.TrimSpace(r.URL.Query().Get(paramName))
	if rawValue == "" {
		return pgtype.UUID{}, true
	}

	parsedUUID, err := parseUUID(rawValue)
	if err != nil {
		respondWithError(w, http.StatusBadRequest, fmt.Sprintf("Invalid %s format", queryParamLabel(paramName)))
		return pgtype.UUID{}, false
	}

	return parsedUUID, true
}

// getRequiredUUIDParamWithAlias reads a required UUID query parameter, falling back
// to a deprecated parameter name when the current one is absent.
func getRequiredUUIDParamWithAlias(
	w http.ResponseWriter,
	r *http.Request,
	paramName string,
	deprecatedParamName string,
) (pgtype.UUID, bool) {
	if strings.TrimSpace(r.URL.Query().Get(paramName)) == "" &&
		strings.TrimSpace(r.URL.Query().Get(deprecatedParamName)) != "" {
		return getRequiredUUIDParam(w, r, deprecatedParamName)
	}
	return getRequiredUUIDParam(w, r, paramName)
}
