package control

// JSONSchemaProperty describes netip values using their JSON text representation.
func (NetworkCreate) JSONSchemaProperty(property string) any {
	switch property {
	case "dns":
		return []string{}
	}
	return nil
}

// JSONSchemaProperty describes netip values using their JSON text representation.
func (NetworkDelegationCreate) JSONSchemaProperty(property string) any {
	switch property {
	case "prefix":
		return ""
	}
	return nil
}

// JSONSchemaProperty describes netip values using their JSON text representation.
func (NetworkIPRangeCreate) JSONSchemaProperty(property string) any {
	switch property {
	case "start":
		return ""
	case "end":
		return ""
	}
	return nil
}

// JSONSchemaProperty describes netip values using their JSON text representation.
func (NetworkIPReservationCreate) JSONSchemaProperty(property string) any {
	switch property {
	case "start":
		return ""
	case "end":
		return ""
	}
	return nil
}

// JSONSchemaProperty describes netip values using their JSON text representation.
func (NetworkPrefixCreate) JSONSchemaProperty(property string) any {
	switch property {
	case "prefix":
		return ""
	case "gateway":
		return ""
	case "allocation_start":
		return ""
	case "allocation_end":
		return ""
	}
	return nil
}
