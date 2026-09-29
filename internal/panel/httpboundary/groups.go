package httpboundary

import (
	"net/http"

	"github.com/Ithildur/virtoka/internal/panel/control"
)

// DecodeGroupCommand decodes an idempotent group command and writes any boundary error.
func (server *Responder) DecodeGroupCommand(w http.ResponseWriter, request *http.Request, input any) (control.Command, bool) {
	if err := DecodeJSON(request, input); err != nil {
		server.WriteError(w, request, err)
		return control.Command{}, false
	}
	command, err := CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return control.Command{}, false
	}
	return command, true
}
