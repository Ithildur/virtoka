package httpboundary

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/auth"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/enrollment"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// Error describes a public HTTP failure while retaining a separate diagnostic cause.
type Error struct {
	Code    HTTPErrorCode
	Message string
	Status  int
	Cause   error
}

// Page is the common HTTP pagination envelope.
type Page[T any] = HTTPPage[T]

// The v1 JSON envelope adds a scope digest, timestamp and framing to the ID.
const maxListCursorBytes = store.MaxListCursorIDBytes + 128

type listCursorEnvelope struct {
	Version int    `json:"v"`
	Scope   string `json:"s"`
	At      string `json:"t"`
	ID      string `json:"i"`
}

// Error returns the public code and message.
func (err Error) Error() string { return string(err.Code) + ": " + err.Message }

// Unwrap returns the diagnostic cause without exposing it in the HTTP response.
func (err Error) Unwrap() error { return err.Cause }

// NotFoundHandler preserves the API error envelope for unavailable resources.
func (server *Responder) NotFoundHandler(w http.ResponseWriter, request *http.Request) {
	server.WriteError(w, request, Error{Code: HTTPErrorNotFound, Message: "resource not found", Status: http.StatusNotFound})
}

// WriteJSON writes the established JSON wire format and panics on encoding failure.
func WriteJSON(w http.ResponseWriter, status int, value any) {
	payload, err := json.Marshal(value)
	if err != nil {
		panic(fmt.Errorf("encode HTTP response: %w", err))
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

// DecodeJSON validates the JSON media type and strict request body contract.
func DecodeJSON(request *http.Request, output any) error {
	return DecodeJSONWithStringLimit(request, output, maximumJSONString)
}

// DecodeJSONWithStringLimit accepts bounded encoded assets while retaining all
// other strict JSON checks and the request's existing body limit.
func DecodeJSONWithStringLimit(request *http.Request, output any, stringLimit int) error {
	mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return Error{Code: HTTPErrorValidationFailed, Message: "Content-Type must be application/json", Status: http.StatusBadRequest}
	}
	raw, err := io.ReadAll(request.Body)
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return Error{Code: HTTPErrorValidationFailed, Message: "request body is too large", Status: http.StatusRequestEntityTooLarge}
		}
		return err
	}
	if len(raw) == 0 {
		return Error{Code: HTTPErrorValidationFailed, Message: "request body is required", Status: http.StatusBadRequest}
	}
	if err := decodeStrictJSON(raw, output, stringLimit); err != nil {
		return Error{Code: HTTPErrorValidationFailed, Message: "request JSON is invalid", Status: http.StatusBadRequest}
	}
	return nil
}

// WriteError records the failure and writes its stable public error envelope.
func (server *Responder) WriteError(w http.ResponseWriter, request *http.Request, err error) {
	classified := ClassifyError(err)
	if classified.Status == http.StatusForbidden {
		resource := request.Method + " " + request.URL.Path
		if len(resource) > 400 {
			resource = resource[:400]
		}
		server.AuditDenied(request, "http.authorization.denied", resource)
	}
	requestID := RequestID(request.Context())
	attributes := func() []any {
		return append([]any{
			"request_id", requestID,
			"method", request.Method,
			"path", request.URL.Path,
			"code", classified.Code,
			"error", diagnosticCause(err),
		}, RequestResourceAttributes(request.URL.Path)...)
	}
	switch {
	case classified.Status >= http.StatusInternalServerError:
		if request.Context().Err() != context.Canceled || !errors.Is(err, context.Canceled) {
			server.Logger.Error("HTTP request failed", attributes()...)
		}
	case classified.Code == HTTPErrorNodeReenrollmentRequired || classified.Code == HTTPErrorNodeStartFailed ||
		classified.Code == HTTPErrorNodeStateIncompatible:
		server.Logger.Warn("HTTP request requires Host recovery", attributes()...)
	}
	var envelope HTTPErrorEnvelope
	envelope.Error.Code = classified.Code
	envelope.Error.Message = classified.Message
	envelope.Error.RequestID = requestID
	WriteJSON(w, classified.Status, envelope)
}

// RequestResourceAttributes extracts bounded Host and Operation identifiers for request diagnostics.
func RequestResourceAttributes(requestPath string) []any {
	parts := strings.Split(strings.Trim(requestPath, "/"), "/")
	attributes := make([]any, 0, 4)
	for index := 0; index+1 < len(parts); index++ {
		if len(parts[index+1]) == 0 || len(parts[index+1]) > 128 {
			continue
		}
		switch parts[index] {
		case "operations":
			attributes = append(attributes, "operation_id", parts[index+1])
		case "hosts":
			attributes = append(attributes, "host_id", parts[index+1])
		}
	}
	return attributes
}

func diagnosticCause(err error) error {
	var classified Error
	if errors.As(err, &classified) && classified.Cause != nil {
		return classified.Cause
	}
	return err
}

// ClassifyError maps domain failures to stable HTTP status, code and public message.
func ClassifyError(err error) Error {
	if code := domain.VirtFusionImportErrorCode(err); code != "" {
		return Error{Code: HTTPErrorCode(code), Message: err.Error(), Status: http.StatusConflict}
	}
	var exact Error
	if errors.As(err, &exact) {
		return exact
	}
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		return Error{Code: HTTPErrorUnauthorized, Message: "invalid credentials", Status: http.StatusUnauthorized}
	case errors.Is(err, auth.ErrIncorrectCurrentPassword):
		return Error{Code: HTTPErrorIncorrectCurrentPassword, Message: auth.ErrIncorrectCurrentPassword.Error(), Status: http.StatusUnprocessableEntity}
	case errors.Is(err, auth.ErrMFAChoiceRequired):
		return Error{Code: HTTPErrorMFAChoiceRequired, Message: "choose MFA enrollment or explicitly continue without MFA", Status: http.StatusConflict}
	case errors.Is(err, control.ErrRecentAuthentication):
		return Error{Code: HTTPErrorRecentAuthenticationRequired, Message: "recent browser authentication is required", Status: http.StatusForbidden}
	case errors.Is(err, auth.ErrCSRF), errors.Is(err, control.ErrForbidden):
		return Error{Code: HTTPErrorForbidden, Message: "action is not permitted", Status: http.StatusForbidden}
	case errors.Is(err, control.ErrValidation):
		return Error{Code: HTTPErrorValidationFailed, Message: "request is invalid", Status: http.StatusBadRequest}
	case errors.Is(err, control.ErrCapabilityMissing):
		return Error{Code: HTTPErrorCapabilityMissing, Message: "Host backend capability is unavailable", Status: http.StatusConflict}
	case errors.Is(err, enrollment.ErrExperimentalSupportRequired), errors.Is(err, enrollment.ErrUnsupportedTarget):
		return Error{Code: HTTPErrorCapabilityMissing, Message: "Host enrollment target is unsupported", Status: http.StatusConflict}
	case errors.Is(err, enrollment.ErrPairingActive):
		return Error{Code: HTTPErrorConflict, Message: "manual pairing is active for this Host", Status: http.StatusConflict}
	case errors.Is(err, enrollment.ErrHostEnrolled):
		return Error{Code: HTTPErrorConflict, Message: "Host is already enrolled", Status: http.StatusConflict}
	case errors.Is(err, store.ErrHostAlreadyManaged):
		return Error{Code: HTTPErrorConflict, Message: "target machine is already managed", Status: http.StatusConflict}
	case errors.Is(err, enrollment.ErrHostRemoved):
		return Error{Code: HTTPErrorConflict, Message: "Host has been removed", Status: http.StatusConflict}
	case errors.Is(err, enrollment.ErrHostOffline):
		return Error{Code: HTTPErrorHostOfflineConfirmationRequired, Message: "Host is offline; confirm removal", Status: http.StatusConflict}
	case errors.Is(err, enrollment.ErrHostKeyUnconfirmed):
		return Error{Code: HTTPErrorConflict, Message: "Host SSH key is not confirmed", Status: http.StatusConflict}
	case errors.Is(err, enrollment.ErrNodeReenrollmentRequired):
		return Error{Code: HTTPErrorNodeReenrollmentRequired, Message: "target has a Node installation anchored to a different release trust", Status: http.StatusConflict}
	case errors.Is(err, enrollment.ErrNodeStartFailed):
		return Error{Code: HTTPErrorNodeStartFailed, Message: "installed Node service failed to start", Status: http.StatusConflict}
	case errors.Is(err, enrollment.ErrNodeStateIncompatible):
		return Error{Code: HTTPErrorNodeStateIncompatible, Message: "target has durable Node state incompatible with this release", Status: http.StatusConflict}
	case errors.Is(err, enrollment.ErrNodeReleaseIncompatible):
		return Error{Code: HTTPErrorNodeReleaseIncompatible, Message: "signed Node release capabilities are incompatible with the target", Status: http.StatusConflict}
	case errors.Is(err, enrollment.ErrNodeInitializationFailed):
		return Error{Code: HTTPErrorNodeInitializationFailed, Message: "Node connected but Host initialization failed", Status: http.StatusConflict}
	case errors.Is(err, enrollment.ErrSSHAuthenticationFailed):
		return Error{Code: HTTPErrorSSHAuthenticationFailed, Message: "SSH authentication failed", Status: http.StatusUnprocessableEntity}
	case errors.Is(err, enrollment.ErrSSHEndpointUnreachable):
		return Error{Code: HTTPErrorSSHEndpointUnreachable, Message: "SSH endpoint is unreachable", Status: http.StatusUnprocessableEntity}
	case errors.Is(err, enrollment.ErrSSHProtocolInvalid):
		return Error{Code: HTTPErrorSSHProtocolInvalid, Message: "endpoint does not provide a supported SSH service", Status: http.StatusUnprocessableEntity}
	case errors.Is(err, control.ErrConfigChanged):
		return Error{Code: HTTPErrorConfigChanged, Message: "server configuration changed", Status: http.StatusConflict}
	case errors.Is(err, control.ErrProviderUnavailable):
		return Error{Code: HTTPErrorProviderUnavailable, Message: "Host backend is unavailable", Status: http.StatusServiceUnavailable}
	case errors.Is(err, control.ErrHostUnreachable):
		return Error{Code: HTTPErrorHostUnreachable, Message: "Host control channel is unavailable", Status: http.StatusServiceUnavailable}
	case errors.Is(err, control.ErrOperationUncertain), errors.Is(err, store.ErrOperationUncertain):
		return Error{Code: HTTPErrorOperationUncertain, Message: "Operation outcome requires reconciliation", Status: http.StatusConflict}
	case errors.Is(err, control.ErrSecretExpired), errors.Is(err, store.ErrSecretExpired):
		return Error{Code: HTTPErrorSecretExpired, Message: "secret has expired", Status: http.StatusGone}
	case errors.Is(err, store.ErrMaintenance):
		return Error{Code: HTTPErrorMaintenanceMode, Message: "platform is in maintenance mode", Status: http.StatusServiceUnavailable}
	case errors.Is(err, store.ErrCapacity):
		return Error{Code: HTTPErrorCapacityExceeded, Message: "supported capacity has been reached", Status: http.StatusConflict}
	case errors.Is(err, store.ErrNotFound):
		return Error{Code: HTTPErrorNotFound, Message: "resource not found", Status: http.StatusNotFound}
	case errors.Is(err, store.ErrMeterLedgerMismatch):
		return Error{Code: HTTPErrorConflict, Message: "Node and Panel Meter ledgers differ", Status: http.StatusConflict}
	case errors.Is(err, store.ErrTenantFirewallRequiresNative):
		return Error{Code: HTTPErrorTenantFirewallRequiresNative, Message: store.ErrTenantFirewallRequiresNative.Error(), Status: http.StatusConflict}
	case errors.Is(err, store.ErrHostInterfaceInUse):
		return Error{Code: HTTPErrorHostInterfaceInUse, Message: "Host interface is still in use", Status: http.StatusConflict}
	case errors.Is(err, store.ErrPVEMigrationNetwork):
		return Error{Code: HTTPErrorPVEMigrationNetwork, Message: "The target Host needs one network matching the bridge, VLAN and address families", Status: http.StatusConflict}
	case errors.Is(err, store.ErrPVEMigrationNIC):
		return Error{Code: HTTPErrorPVEMigrationNIC, Message: "PVE cannot apply the NIC configuration. Rate limits must be symmetric whole kbps without peak or burst settings.", Status: http.StatusConflict}
	case errors.Is(err, store.ErrNativeMigrationIPChange):
		return Error{Code: HTTPErrorNativeMigrationIPChange, Message: "Confirm allocation of replacement IP addresses on the target Host", Status: http.StatusConflict}
	case errors.Is(err, store.ErrPVEMigrationIPChange):
		return Error{Code: HTTPErrorPVEMigrationIPChange, Message: "Confirm allocation of replacement IP addresses on the target Host", Status: http.StatusConflict}
	case errors.Is(err, store.ErrPVEMigrationIPChangeOffline):
		return Error{Code: HTTPErrorPVEMigrationIPChangeOffline, Message: "Shut down the Guest before migrating with replacement IP addresses", Status: http.StatusConflict}
	case errors.Is(err, store.ErrPVEMigrationIPChangeUnsupported):
		return Error{Code: HTTPErrorPVEMigrationIPChangeUnsupported, Message: "Managed Guest network changes are unavailable", Status: http.StatusConflict}
	case errors.Is(err, store.ErrConflict):
		return Error{Code: HTTPErrorConflict, Message: "resource state changed", Status: http.StatusConflict}
	case errors.Is(err, store.ErrInvalid):
		return Error{Code: HTTPErrorValidationFailed, Message: "request is invalid", Status: http.StatusBadRequest}
	default:
		return Error{Code: HTTPErrorInternal, Message: "internal server error", Status: http.StatusInternalServerError}
	}
}

// Pagination reads a cursor and validates the requested page size.
func Pagination(request *http.Request, fallback, maximum int) (string, int, error) {
	query := request.URL.Query()
	after := query.Get("cursor")
	if len(after) > base64.RawURLEncoding.EncodedLen(maxListCursorBytes) {
		return "", 0, Error{Code: HTTPErrorValidationFailed, Message: "cursor is too long", Status: http.StatusBadRequest}
	}
	limit := fallback
	if raw := query.Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > maximum {
			return "", 0, Error{Code: HTTPErrorValidationFailed, Message: "page limit is invalid", Status: http.StatusBadRequest}
		}
		limit = parsed
	}
	return after, limit, nil
}

// NumericPagination reads a numeric cursor and validates the requested page size.
func NumericPagination(request *http.Request, fallback, maximum int) (uint64, int, error) {
	cursor, limit, err := Pagination(request, fallback, maximum)
	if err != nil {
		return 0, 0, err
	}
	if cursor == "" {
		return 0, limit, nil
	}
	after, err := strconv.ParseUint(cursor, 10, 64)
	if err != nil || after == 0 {
		return 0, 0, invalidCursorError()
	}
	return after, limit, nil
}

// DecodeListCursor validates an opaque cursor against its query scope.
func DecodeListCursor(raw, scope string) (store.ListCursor, error) {
	if raw == "" {
		return store.ListCursor{}, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || len(decoded) > maxListCursorBytes {
		return store.ListCursor{}, invalidCursorError()
	}
	var envelope listCursorEnvelope
	if err := json.Unmarshal(decoded, &envelope); err != nil || envelope.Version != 1 ||
		envelope.Scope != listCursorScope(scope) || envelope.ID == "" || len(envelope.ID) > store.MaxListCursorIDBytes {
		return store.ListCursor{}, invalidCursorError()
	}
	at, err := time.Parse(time.RFC3339Nano, envelope.At)
	if err != nil {
		return store.ListCursor{}, invalidCursorError()
	}
	return store.ListCursor{At: at, ID: envelope.ID}, nil
}

// EncodeListCursor encodes a scoped timestamp and identity cursor.
func EncodeListCursor(scope string, at time.Time, id string) string {
	payload, err := jsonv1.Marshal(listCursorEnvelope{
		Version: 1,
		Scope:   listCursorScope(scope),
		At:      at.UTC().Format(time.RFC3339Nano),
		ID:      id,
	})
	if err != nil {
		panic("encode bounded list cursor: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(payload)
}

func listCursorScope(scope string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(scope)))
}

func invalidCursorError() error {
	return Error{Code: HTTPErrorValidationFailed, Message: "cursor is invalid for this query", Status: http.StatusBadRequest}
}

// RequireScope checks the API token scope required by an endpoint.
func RequireScope(request *http.Request, scope string) error {
	if !Principal(request).HasScope(scope) {
		return control.ErrForbidden
	}
	return nil
}

// RequireRole checks the effective HTTP principal against the allowed roles.
func RequireRole(request *http.Request, roles ...string) error {
	actual := string(Principal(request).Role)
	for _, role := range roles {
		if actual == role {
			return nil
		}
	}
	return control.ErrForbidden
}

// IdempotencyKey preserves explicit retry identities. An unkeyed submission is
// a new command; its internal identity never depends on the request contents.
func IdempotencyKey(request *http.Request) (string, error) {
	key := strings.TrimSpace(request.Header.Get("Idempotency-Key"))
	if len(key) > 256 {
		return "", Error{Code: HTTPErrorValidationFailed, Message: "Idempotency-Key exceeds 256 bytes", Status: http.StatusBadRequest}
	}
	if key == "" {
		return uuid.New().String(), nil
	}
	return key, nil
}
