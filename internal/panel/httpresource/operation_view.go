package httpresource

import (
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/invopop/jsonschema"
)

// OperationView describes the alternative operation schemas. Runtime responses
// encode domain.Operation or ServerProductOperation directly through WriteOperation.
type OperationView struct{}

// JSONSchema describes the administrator and customer operation representations.
func (OperationView) JSONSchema() *jsonschema.Schema {
	r := jsonschema.Reflector{Anonymous: true, DoNotReference: true}
	return &jsonschema.Schema{AnyOf: []*jsonschema.Schema{r.Reflect(domain.Operation{}), r.Reflect(ServerProductOperation{})}}
}
