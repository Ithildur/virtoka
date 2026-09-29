package httpresource

import (
	"net/http"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/enrollment"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

// DecodeEmptyObject accepts only an empty JSON command object.
func DecodeEmptyObject(request *http.Request) error {
	var input map[string]any
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		return err
	}
	if len(input) != 0 {
		return httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "request accepts an empty object", Status: http.StatusBadRequest}
	}
	return nil
}

// EnrollmentAudit extracts trusted actor and request facts for Host enrollment auditing.
func EnrollmentAudit(request *http.Request) enrollment.AuditContext {
	actor := httpboundary.Principal(request)
	return enrollment.AuditContext{
		RequestID: httpboundary.RequestID(request.Context()),
		Actor:     domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role},
	}
}
