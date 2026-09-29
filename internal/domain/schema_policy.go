package domain

import "github.com/invopop/jsonschema"

// JSONSchemaExtend includes role-less system actors in historical operation facts.
func (PrincipalRef) JSONSchemaExtend(schema *jsonschema.Schema) {
	role := Role("").JSONSchema()
	role.Enum = append(role.Enum, "")
	schema.Properties.Set("role", role)
}
