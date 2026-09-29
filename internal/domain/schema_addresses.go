package domain

// JSONSchemaProperty describes netip values using their JSON text representation.
func (EffectiveNICPolicy) JSONSchemaProperty(property string) any {
	switch property {
	case "ipv4", "ipv6", "ipv6_delegations":
		return []string{}
	}
	return nil
}

// JSONSchemaProperty describes netip values using their JSON text representation.
func (IPAssignment) JSONSchemaProperty(property string) any {
	switch property {
	case "address":
		return ""
	}
	return nil
}

// JSONSchemaProperty describes netip values using their JSON text representation.
func (IPReservation) JSONSchemaProperty(property string) any {
	switch property {
	case "start", "end":
		return ""
	}
	return nil
}

// JSONSchemaProperty describes netip values using their JSON text representation.
func (IPv4BlockUnit) JSONSchemaProperty(property string) any {
	switch property {
	case "prefix", "gateway":
		return ""
	}
	return nil
}

// JSONSchemaProperty describes netip values using their JSON text representation.
func (NICPolicyInput) JSONSchemaProperty(property string) any {
	switch property {
	case "ipv4", "ipv6", "ipv6_delegations":
		return []string{}
	}
	return nil
}

// JSONSchemaProperty describes netip values using their JSON text representation.
func (NICSecurityPolicy) JSONSchemaProperty(property string) any {
	switch property {
	case "ipv4_prefixes", "ipv6_prefixes":
		return []string{}
	}
	return nil
}

// JSONSchemaProperty describes netip values using their JSON text representation.
func (Network) JSONSchemaProperty(property string) any {
	switch property {
	case "dns":
		return []string{}
	}
	return nil
}

// JSONSchemaProperty describes netip values using their JSON text representation.
func (NetworkIPRange) JSONSchemaProperty(property string) any {
	switch property {
	case "start", "end":
		return ""
	}
	return nil
}

// JSONSchemaProperty describes netip values using their JSON text representation.
func (NetworkPrefix) JSONSchemaProperty(property string) any {
	switch property {
	case "prefix", "gateway":
		return ""
	}
	return nil
}

// JSONSchemaProperty describes netip values using their JSON text representation.
func (PrefixDelegation) JSONSchemaProperty(property string) any {
	switch property {
	case "prefix":
		return ""
	}
	return nil
}

// JSONSchemaProperty describes netip values using their JSON text representation.
func (ReverseDNSRecord) JSONSchemaProperty(property string) any {
	switch property {
	case "address":
		return ""
	}
	return nil
}

// JSONSchemaProperty describes netip values using their JSON text representation.
func (ReverseDNSRevocation) JSONSchemaProperty(property string) any {
	switch property {
	case "address":
		return ""
	}
	return nil
}
