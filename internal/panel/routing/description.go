// Package routing describes shared Panel HTTP contracts on Kit routes.
package routing

import (
	"cmp"
	"net/http"
	"slices"
	"strings"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

// Describe completes application contracts on the caller-owned final routes.
// Paths and authentication must already be resolved by Blueprint composition.
func Describe(list []routes.Route) {
	identifier := strings.NewReplacer("/", "_", "{", "", "}", "", "-", "_")
	for i := range list {
		route := &list[i]
		if route.OperationID == "" {
			route.OperationID = strings.ToLower(route.Method) + "_" + identifier.Replace(strings.TrimPrefix(route.Path, "/"))
		}
		switch route.Auth {
		case routes.AuthRequired:
			cookie := routes.SecurityRequirement{{Name: "session", Type: routes.SecurityAPIKey, In: routes.ParameterCookie, ParameterName: httpboundary.SessionCookie}}
			if route.Method != http.MethodGet && route.Method != http.MethodHead {
				cookie = append(cookie, routes.SecurityScheme{Name: "csrf", Type: routes.SecurityAPIKey, In: routes.ParameterHeader, ParameterName: "X-CSRF-Token"})
			}
			if len(route.Security) == 0 {
				routes.Security(cookie, routes.SecurityRequirement{{Name: "apiToken", Type: routes.SecurityHTTP, Scheme: "bearer", BearerFormat: "opaque API token"}})(route)
			}
		case routes.AuthPublic:
		default:
			panic("unsupported Panel authentication policy: " + route.Auth)
		}
		declared := make(map[string]bool)
		for _, parameter := range route.Parameters {
			if parameter.In == routes.ParameterPath {
				declared[parameter.Name] = true
			}
		}
		for segment := range strings.SplitSeq(route.Path, "/") {
			if name, ok := strings.CutPrefix(segment, "{"); ok {
				name = strings.TrimSuffix(name, "}")
				if !declared[name] {
					routes.Parameters(routes.Parameter{Name: name, In: routes.ParameterPath, Required: true, Schema: routes.SchemaOf[string]("")})(route)
				}
			}
		}
		slices.SortStableFunc(route.Parameters, func(a, b routes.Parameter) int {
			if a.In == routes.ParameterPath && b.In == routes.ParameterPath {
				return cmp.Compare(strings.Index(route.Path, "{"+a.Name+"}"), strings.Index(route.Path, "{"+b.Name+"}"))
			}
			if a.In == routes.ParameterPath {
				return -1
			}
			if b.In == routes.ParameterPath {
				return 1
			}
			return 0
		})
		if _, exists := route.Responses["default"]; !exists {
			routes.Respond("default", routes.Response{Description: "Request failed; see error.code and error.request_id.", Content: routes.Content{"application/json": routes.SchemaOf[httpboundary.HTTPErrorEnvelope]("HTTPErrorEnvelope")}})(route)
		}
		for status, response := range route.Responses {
			if response.Headers == nil {
				response.Headers = make(map[string]routes.Header)
			}
			response.Headers["X-Request-ID"] = routes.Header{Description: "Request correlation identifier.", Required: true, Schema: routes.SchemaOf[string]("")}
			route.Responses[status] = response
		}
	}
}
