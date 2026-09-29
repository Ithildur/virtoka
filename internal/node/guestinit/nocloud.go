// Package guestinit owns the guest-side initialization policy shared by drivers.
package guestinit

// noCloudConfig separates first-install modules, per-password configuration,
// and boot-time networking. A changed password instance ID must not repeat
// account creation, host-key generation or arbitrary installation scripts.
func noCloudConfig(timezone string) map[string]any {
	modules := []any{"set_passwords"}
	config := map[string]any{
		"cloud_init_modules": []any{
			"growpart", "resizefs",
			[]string{"set_hostname", "once"}, []string{"update_etc_hosts", "once"},
			[]string{"users_groups", "once"}, []string{"ssh", "once"},
		},
		"cloud_final_modules": []string{},
		"ssh_deletekeys":      false,
		"updates":             map[string]any{"network": map[string]any{"when": []string{"boot"}}},
	}
	if timezone != "" {
		config["timezone"] = timezone
		modules = append(modules, []string{"timezone", "once"})
	}
	config["cloud_config_modules"] = modules
	return config
}
