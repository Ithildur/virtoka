package domain

import (
	"slices"

	"github.com/invopop/jsonschema"
)

// JSONSchema describes the exactly-one-driver invariant enforced by Validate.
func (ObjectEndpointSpec) JSONSchema() *jsonschema.Schema {
	type wire ObjectEndpointSpec
	return variantSchema(wire{}, "driver", "local_mount", "https_webdav", "sftp", "ftps", "s3_compatible", "rsync_ssh")
}

// JSONSchema describes the exactly-one-driver invariant enforced by Validate.
func (BackupRepositorySpec) JSONSchema() *jsonschema.Schema {
	type wire BackupRepositorySpec
	return variantSchema(wire{}, "driver", "provider_storage", "object", "pbs")
}

// JSONSchema describes one configuration body selected by the server kind.
func (ServerTemplate) JSONSchema() *jsonschema.Schema {
	type wire ServerTemplate
	return variantSchema(wire{}, "kind", "pve_qemu", "pve_lxc", "native_qemu")
}

// JSONSchema describes one PVE configuration body selected by the server kind.
func (ServerSpec) JSONSchema() *jsonschema.Schema {
	type wire ServerSpec
	return variantSchema(wire{}, "kind", "pve_qemu", "pve_lxc")
}

// JSONSchema describes the mutually exclusive PVE and Native configurations.
func (ServerConfigurationValue) JSONSchema() *jsonschema.Schema {
	type wire ServerConfigurationValue
	return variantSchema(wire{}, "", "pve", "native")
}

// JSONSchema describes provider-specific placement and delivery configuration.
func (ProvisioningProfileSpec) JSONSchema() *jsonschema.Schema {
	type wire ProvisioningProfileSpec
	r := jsonschema.Reflector{Anonymous: true, DoNotReference: true}
	result := &jsonschema.Schema{}
	for _, provider := range []ProviderKind{ProviderKindPVE, ProviderKindNativeQEMU} {
		branch := r.Reflect(wire{})
		branch.Properties.Set("provider_kind", &jsonschema.Schema{Type: "string", Const: string(provider)})
		server, _ := branch.Properties.Get("server")
		if provider == ProviderKindPVE {
			branch.Properties.Delete("storage_location_id")
			branch.Required = append(branch.Required, "storage_pool_id")
			server.OneOf = server.OneOf[:2]
		} else {
			branch.Properties.Delete("storage_pool_id")
			branch.Required = append(branch.Required, "storage_location_id")
			server.OneOf = server.OneOf[2:]
		}
		result.OneOf = append(result.OneOf, branch)
	}
	return result
}

// JSONSchema describes bootable images and installation media as distinct contracts.
func (ImageContract) JSONSchema() *jsonschema.Schema {
	type wire ImageContract
	r := jsonschema.Reflector{Anonymous: true, DoNotReference: true}
	result := &jsonschema.Schema{}
	for _, purpose := range []ImagePurpose{ImagePurposeInstallMedia, ImagePurposeProvisioning, ImagePurposeRescue} {
		branch := r.Reflect(wire{})
		branch.Properties.Set("purpose", &jsonschema.Schema{Type: "string", Const: string(purpose)})
		if purpose == ImagePurposeInstallMedia {
			branch.Properties.Delete("guest")
		} else {
			branch.Required = append(branch.Required, "guest")
		}
		if purpose == ImagePurposeRescue {
			branch.Required = append(branch.Required, "expires_at")
		} else {
			branch.Properties.Delete("expires_at")
		}
		result.OneOf = append(result.OneOf, branch)
	}
	return result
}

func variantSchema(value any, discriminator string, variants ...string) *jsonschema.Schema {
	r := jsonschema.Reflector{Anonymous: true, DoNotReference: true}
	result := &jsonschema.Schema{}
	for _, selected := range variants {
		branch := r.Reflect(value)
		for _, other := range variants {
			if other != selected {
				branch.Properties.Delete(other)
			}
		}
		branch.Required = append(slices.Clone(branch.Required), selected)
		if discriminator != "" {
			branch.Properties.Set(discriminator, &jsonschema.Schema{Type: "string", Const: selected})
		}
		result.OneOf = append(result.OneOf, branch)
	}
	return result
}
