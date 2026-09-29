package routing

import (
	"net/http"
	"strconv"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/invopop/jsonschema"
)

// Body declares the strict JSON object accepted by an endpoint.
func Body[T any]() routes.RouteOption { return routes.JSONBody(routes.SchemaOf[T](""), true) }

// JSON declares the same response representation at one or more success statuses.
func JSON[T any](statuses ...int) routes.RouteOption {
	return func(route *routes.Route) {
		for _, status := range statuses {
			routes.JSONResponse(status, http.StatusText(status), routes.SchemaOf[T](""))(route)
		}
	}
}

// Empty declares a successful response without a body.
func Empty(status int) routes.RouteOption {
	return routes.EmptyResponse(status, http.StatusText(status))
}

// Query declares optional string query parameters; validation remains in the handler.
func Query(names ...string) routes.RouteOption {
	return func(route *routes.Route) {
		for _, name := range names {
			routes.Parameters(routes.Parameter{Name: name, In: routes.ParameterQuery, Schema: routes.SchemaOf[string]("")})(route)
		}
	}
}

// Idempotency declares optional compatibility with explicitly keyed retries.
func Idempotency() routes.RouteOption {
	return routes.Parameters(routes.Parameter{Name: "Idempotency-Key", In: routes.ParameterHeader, Schema: routes.SchemaOf[string]("")})
}

// Download declares a binary attachment and its filename header.
func Download(mediaType string) routes.RouteOption {
	return routes.Respond(strconv.Itoa(http.StatusOK), routes.Response{Description: "Download", Content: routes.Content{mediaType: routes.SchemaOf[binary]("")}, Headers: map[string]routes.Header{
		"Content-Disposition": {Description: "Attachment filename.", Required: true, Schema: routes.SchemaOf[string]("")},
	}})
}

type binary string

func (binary) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Format: "binary"}
}

// Either describes alternative wire representations without mixing their fields.
type Either[A, B any] struct{}

// JSONSchema describes both alternatives inline, keeping their schema scopes independent.
func (Either[A, B]) JSONSchema() *jsonschema.Schema {
	reflector := jsonschema.Reflector{Anonymous: true, DoNotReference: true}
	return &jsonschema.Schema{AnyOf: []*jsonschema.Schema{reflector.Reflect(new(A)), reflector.Reflect(new(B))}}
}
