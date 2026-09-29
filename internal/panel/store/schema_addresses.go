package store

// JSONSchemaProperty describes netip values using their JSON text representation.
func (IPGroupSummary) JSONSchemaProperty(property string) any {
	switch property {
	case "prefix":
		return ""
	case "gateway":
		return ""
	}
	return nil
}
