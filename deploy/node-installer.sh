#!/usr/bin/env bash
set -euo pipefail

# Full SSH installation, manual outbound pairing, and narrow SSH certificate
# repair are explicit modes of the same signed installer.

# Node releases are root-owned system files. Runtime secrets and state use the
# separate 0700/0600 contract below.
readonly release_directory_mode=0755
readonly release_executable_mode=0755
readonly release_metadata_mode=0644

die() {
	printf 'node install failed: %s\n' "$*" >&2
	exit 1
}

mode="${1:-}"
[[ -n "${mode}" ]] || die "install mode is required"
shift

command -v openssl >/dev/null 2>&1 || die "openssl is required"
command -v sha256sum >/dev/null 2>&1 || die "sha256sum is required"
command -v systemctl >/dev/null 2>&1 || die "systemd is required"
command -v cmp >/dev/null 2>&1 || die "cmp is required"
command -v readlink >/dev/null 2>&1 || die "readlink is required"

verify_control_identity() {
	local ca_file="$1" identity_file="$2" certificate_public key_public
	[[ -f "${ca_file}" && ! -L "${ca_file}" ]] || die "control CA is absent"
	[[ -f "${identity_file}" && ! -L "${identity_file}" ]] || die "control identity is absent"
	openssl verify -CAfile "${ca_file}" -purpose sslclient "${identity_file}" >/dev/null 2>&1 ||
		die "Node control certificate does not verify"
	certificate_public="$(openssl x509 -in "${identity_file}" -pubkey -noout | openssl pkey -pubin -outform DER | sha256sum | cut -d ' ' -f1)"
	key_public="$(openssl pkey -in "${identity_file}" -pubout -outform DER | sha256sum | cut -d ' ' -f1)"
	[[ "${certificate_public}" == "${key_public}" ]] || die "Node control certificate and key differ"
}

load_manual_package() {
	local config_file="$1" key value
	declare -A seen=()
	[[ -f "${config_file}" && ! -L "${config_file}" ]] || die "manual package configuration is absent"
	while IFS='=' read -r key value; do
		[[ "${key}" =~ ^[A-Z_]+$ && -n "${value}" && -z "${seen[${key}]:-}" ]] ||
			die "manual package configuration is invalid"
		seen["${key}"]=1
		case "${key}" in
		PACKAGE_FORMAT) package_format="${value}" ;;
		PANEL_ORIGIN) panel_origin="${value}" ;;
		HOST_ID) host_id="${value}" ;;
		PROFILE) profile="${value}" ;;
		ARCHITECTURE) package_architecture="${value}" ;;
		SUPPORT_TIER) support_tier="${value}" ;;
		RELEASE_DIGEST) release_digest="${value}" ;;
		PRODUCT_VERSION) product_version="${value}" ;;
		NODE_FILE) node_file="${value}" ;;
		NODE_SIZE) node_size="${value}" ;;
		NODE_DIGEST) node_digest="${value}" ;;
		INSTALLER_FILE) installer_file="${value}" ;;
		INSTALLER_SIZE) installer_size="${value}" ;;
		INSTALLER_DIGEST) installer_digest="${value}" ;;
		TRUST_SEQUENCE) trust_sequence="${value}" ;;
		CONTROL_ENDPOINT) control_endpoint="${value}" ;;
		CONTROL_SERVER_NAME) control_server_name="${value}" ;;
		*) die "manual package configuration contains an unknown field" ;;
		esac
	done < "${config_file}"
	[[ "${#seen[@]}" -eq 17 ]] || die "manual package configuration is incomplete"
}

if [[ "${mode}" == "repair-control" ]]; then
	[[ "$#" -eq 5 ]] || die "invalid control repair argument count"
	staging="$1"
	profile="$2"
	expected_installation_id="$3"
	control_ca_file="$4"
	control_identity_file="$5"
	[[ "${staging}" =~ ^/var/lib/virtoka-node/bootstrap/bootstrap_[0-9a-f]{32}$ ]] || die "invalid staging directory"
	[[ "${profile}" == "pve" || "${profile}" == "native_qemu" ]] || die "invalid Node profile"
	[[ "${expected_installation_id}" =~ ^installation_[0-9a-f]{32}$ ]] || die "invalid expected installation ID"
	[[ "${control_ca_file}" == "control-ca.pem" ]] || die "invalid control CA path"
	[[ "${control_identity_file}" == "control-client.pem" ]] || die "invalid control identity path"
	cd -- "${staging}"
	verify_control_identity "${control_ca_file}" "${control_identity_file}"
	[[ -f /etc/virtoka-node/profile && ! -L /etc/virtoka-node/profile ]] || die "stored profile path is unsafe"
	[[ "$(< /etc/virtoka-node/profile)" == "${profile}" ]] || die "stored Node profile differs"
	[[ -f /etc/virtoka-node/installation-id && ! -L /etc/virtoka-node/installation-id ]] || die "stored installation ID path is unsafe"
	[[ "$(< /etc/virtoka-node/installation-id)" == "${expected_installation_id}" ]] || die "stored installation ID differs"
	[[ -f /etc/virtoka-node/control/ca.pem && ! -L /etc/virtoka-node/control/ca.pem ]] || die "stored control CA path is unsafe"
	cmp -s -- "${control_ca_file}" /etc/virtoka-node/control/ca.pem || die "control CA re-anchoring requires a separate operation"
	systemctl cat virtoka-node.service >/dev/null 2>&1 || die "Node service is not installed"
	install -m 0600 -o root -g root "${control_identity_file}" /etc/virtoka-node/control/client.pem.new
	mv -fT -- /etc/virtoka-node/control/client.pem.new /etc/virtoka-node/control/client.pem
	systemctl restart virtoka-node.service
	systemctl is-active --quiet virtoka-node.service || die "Node Daemon did not become active"
	printf '{"installation_id":"%s","profile":"%s"}\n' "${expected_installation_id}" "${profile}"
	exit 0
fi

manual_install=false
panel_origin=""
installer_file=""
installer_size=""
installer_digest=""
if [[ "${mode}" == "manual-install" ]]; then
	[[ "$#" -eq 2 && "$2" == "node-package.env" ]] || die "invalid manual installation arguments"
	staging="$(cd -- "$1" && pwd -P)" || die "manual package directory is invalid"
	cd -- "${staging}"
	load_manual_package "$2"
	manual_install=true
	manager_key_file=""
	control_ca_file="control-ca.pem"
	control_identity_file="control-client.pem"
elif [[ "${mode}" == "install" ]]; then
	[[ "$#" -eq 15 ]] || die "invalid fixed argument count"
	staging="$1"
	profile="$2"
	support_tier="$3"
	release_digest="$4"
	product_version="$5"
	node_file="$6"
	node_size="$7"
	node_digest="$8"
	manager_key_file="$9"
	trust_sequence="${10}"
	host_id="${11}"
	control_endpoint="${12}"
	control_server_name="${13}"
	control_ca_file="${14}"
	control_identity_file="${15}"
	[[ "${staging}" =~ ^/var/lib/virtoka-node/bootstrap/bootstrap_[0-9a-f]{32}$ ]] || die "invalid staging directory"
else
	die "unsupported install mode"
fi

[[ "${profile}" == "pve" || "${profile}" == "native_qemu" ]] || die "invalid Node profile"
[[ "${support_tier}" == "stable" || "${support_tier}" == "experimental_arm64" ]] || die "invalid Node support tier"
[[ "${release_digest}" =~ ^sha256:[0-9a-f]{64}$ ]] || die "invalid release digest"
[[ "${product_version}" =~ ^[0-9][0-9A-Za-z.+-]{0,63}$ ]] || die "invalid product version"
[[ "${node_file}" =~ ^[a-z0-9][a-z0-9._-]{0,127}$ ]] || die "invalid Node artifact name"
[[ "${node_size}" =~ ^[1-9][0-9]{0,18}$ ]] || die "invalid Node artifact size"
[[ "${node_digest}" =~ ^sha256:[0-9a-f]{64}$ ]] || die "invalid Node artifact digest"
if [[ "${manual_install}" == true ]]; then
	[[ "${panel_origin}" =~ ^https://(\[[0-9A-Fa-f:]+\]|[A-Za-z0-9][A-Za-z0-9.-]{0,252})(:[1-9][0-9]{0,4})?$ ]] ||
		die "invalid Panel HTTPS origin"
	[[ "${package_format}" == "virtoka-node-manual-v1" ]] || die "unsupported manual package format"
	[[ "${installer_file}" =~ ^[a-z0-9][a-z0-9._-]{0,127}$ ]] || die "invalid installer artifact name"
	[[ "${installer_size}" =~ ^[1-9][0-9]{0,18}$ ]] || die "invalid installer artifact size"
	[[ "${installer_digest}" =~ ^sha256:[0-9a-f]{64}$ ]] || die "invalid installer artifact digest"
else
	[[ "${manager_key_file}" == "manager-key.pub" ]] || die "invalid Manager key path"
fi
[[ "${trust_sequence}" =~ ^[1-9][0-9]{0,18}$ ]] || die "invalid release trust sequence"
[[ "${host_id}" =~ ^[1-9][0-9]{0,18}$ ]] || die "invalid platform Host ID"
[[ "${control_endpoint}" =~ ^(\[[0-9A-Fa-f:]+\]|[A-Za-z0-9][A-Za-z0-9.-]{0,252}):[1-9][0-9]{0,4}$ ]] || die "invalid Panel control endpoint"
[[ "${control_server_name}" =~ ^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$ ]] || die "invalid Panel control server name"
[[ "${control_ca_file}" == "control-ca.pem" ]] || die "invalid control CA path"
[[ "${control_identity_file}" == "control-client.pem" ]] || die "invalid control identity path"

case "$(uname -m)" in
x86_64) node_architecture="amd64" ;;
aarch64) node_architecture="arm64" ;;
*) die "unsupported Node architecture" ;;
esac
if [[ "${manual_install}" == true && "${package_architecture}" != "${node_architecture}" ]]; then
	die "manual package architecture differs from this Node"
fi
case "${profile}:${node_architecture}:${support_tier}" in
pve:amd64:stable | pve:arm64:stable | native_qemu:amd64:stable | native_qemu:arm64:experimental_arm64) ;;
*) die "Node profile, architecture, and support tier do not match" ;;
esac

cd -- "${staging}"
[[ -f manifest.json && ! -L manifest.json ]] || die "manifest is absent"
[[ -f manifest.sig && ! -L manifest.sig ]] || die "manifest signature is absent"
[[ -f release-trust.pem && ! -L release-trust.pem ]] || die "release trust key is absent"
[[ -f "${node_file}" && ! -L "${node_file}" ]] || die "Node artifact is absent"
[[ -f "${control_ca_file}" && ! -L "${control_ca_file}" ]] || die "control CA is absent"
if [[ "${manual_install}" == true ]]; then
	[[ -f "${installer_file}" && ! -L "${installer_file}" ]] || die "installer artifact is absent"
else
	[[ -f "${manager_key_file}" && ! -L "${manager_key_file}" ]] || die "Manager key is absent"
	[[ -f "${control_identity_file}" && ! -L "${control_identity_file}" ]] || die "control identity is absent"
	command -v ssh-keygen >/dev/null 2>&1 || die "ssh-keygen is required"
fi

openssl pkeyutl -verify -pubin -inkey release-trust.pem -rawin \
	-in manifest.json -sigfile manifest.sig >/dev/null 2>&1 || die "manifest signature does not verify"
[[ "sha256:$(sha256sum manifest.json | cut -d ' ' -f1)" == "${release_digest}" ]] || die "manifest digest does not match"
[[ "$(stat -c '%s' -- "${node_file}")" == "${node_size}" ]] || die "Node artifact size does not match"
[[ "sha256:$(sha256sum "${node_file}" | cut -d ' ' -f1)" == "${node_digest}" ]] || die "Node artifact digest does not match"
if [[ "${manual_install}" == true ]]; then
	[[ "$(stat -c '%s' -- "${installer_file}")" == "${installer_size}" ]] || die "installer artifact size does not match"
	[[ "sha256:$(sha256sum "${installer_file}" | cut -d ' ' -f1)" == "${installer_digest}" ]] ||
		die "installer artifact digest does not match"
	if [[ -e /etc/virtoka-node/host-id || -L /etc/virtoka-node/host-id ]]; then
		[[ -f /etc/virtoka-node/host-id && ! -L /etc/virtoka-node/host-id ]] || die "stored Host ID path is unsafe"
		[[ "$(< /etc/virtoka-node/host-id)" == "${host_id}" ]] || die "manual package belongs to another Host"
	fi
	if [[ -e /etc/virtoka-node/panel-origin || -L /etc/virtoka-node/panel-origin ]]; then
		[[ -f /etc/virtoka-node/panel-origin && ! -L /etc/virtoka-node/panel-origin ]] || die "stored Panel origin path is unsafe"
		[[ "$(< /etc/virtoka-node/panel-origin)" == "${panel_origin}" ]] || die "manual package Panel origin differs"
	fi
	if [[ -e /etc/virtoka-node/control/ca.pem || -L /etc/virtoka-node/control/ca.pem ]]; then
		[[ -f /etc/virtoka-node/control/ca.pem && ! -L /etc/virtoka-node/control/ca.pem ]] || die "stored control CA path is unsafe"
		cmp -s -- "${control_ca_file}" /etc/virtoka-node/control/ca.pem || die "control CA re-anchoring requires removal and re-enrollment"
	fi
	if [[ -e /var/lib/virtoka-node/maintenance/.ssh/authorized_keys || -L /var/lib/virtoka-node/maintenance/.ssh/authorized_keys ]]; then
		die "manual installation cannot replace an SSH-managed Node"
	fi
else
	ssh-keygen -l -E sha256 -f "${manager_key_file}" >/dev/null 2>&1 || die "Manager key is invalid"
	[[ "$(cut -d ' ' -f1 <"${manager_key_file}")" == "ssh-ed25519" ]] || die "Manager key must be Ed25519"
	verify_control_identity "${control_ca_file}" "${control_identity_file}"
fi

# Repeating the exact enrollment release is idempotent. Switching a Node that
# already owns durable identity must use the release transaction or an explicit
# reset; replacing only the binary would leave identity.json on the old signed
# capability contract and make the Daemon fail after the symlink switch.
if [[ -e /var/lib/virtoka-node/state/identity.json || -L /var/lib/virtoka-node/state/identity.json ]]; then
	[[ -f /var/lib/virtoka-node/state/identity.json && ! -L /var/lib/virtoka-node/state/identity.json ]] ||
		die "stored Node identity path is unsafe"
	[[ "$(readlink /opt/virtoka-node/current)" == "releases/${release_digest#sha256:}" ]] ||
		die "existing Node state belongs to another release; run sudo virtoka-node-cli reset before enrollment"
fi

install -d -m 0700 -o root -g root /etc/virtoka-node /etc/virtoka-node/control
if [[ -e /etc/virtoka-node/profile ]]; then
	[[ -f /etc/virtoka-node/profile && ! -L /etc/virtoka-node/profile ]] || die "stored profile path is unsafe"
	[[ "$(< /etc/virtoka-node/profile)" == "${profile}" ]] || die "Node profile changes require removal and re-enrollment"
fi

installation_id=""
if [[ -e /etc/virtoka-node/installation-id ]]; then
	[[ -f /etc/virtoka-node/installation-id && ! -L /etc/virtoka-node/installation-id ]] || die "stored installation ID path is unsafe"
	installation_id="$(< /etc/virtoka-node/installation-id)"
	[[ "${installation_id}" =~ ^installation_[0-9a-f]{32}$ ]] || die "stored installation ID is invalid"
else
	installation_id="installation_$(openssl rand -hex 16)"
	printf '%s\n' "${installation_id}" > /etc/virtoka-node/installation-id
	chmod 0600 /etc/virtoka-node/installation-id
fi
printf '%s\n' "${profile}" > /etc/virtoka-node/profile
chmod 0600 /etc/virtoka-node/profile
printf '%s\n' "${host_id}" > /etc/virtoka-node/host-id
chmod 0600 /etc/virtoka-node/host-id
if [[ "${manual_install}" == true ]]; then
	printf '%s\n' "${panel_origin}" > /etc/virtoka-node/panel-origin
	chmod 0600 /etc/virtoka-node/panel-origin
fi
install -m 0600 -o root -g root "${control_ca_file}" /etc/virtoka-node/control/ca.pem
if [[ "${manual_install}" != true ]]; then
	install -m 0600 -o root -g root "${control_identity_file}" /etc/virtoka-node/control/client.pem
fi

if ! getent group virtoka-node >/dev/null; then
	groupadd --system virtoka-node
fi
if ! id -u virtoka-node >/dev/null 2>&1; then
	useradd --system --gid virtoka-node --home-dir /var/lib/virtoka-node/maintenance --shell /bin/sh virtoka-node
fi
maintenance_uid="$(id -u virtoka-node)"
maintenance_gid="$(getent group virtoka-node | cut -d: -f3)"
[[ "${maintenance_uid}" =~ ^[1-9][0-9]*$ && "${maintenance_gid}" =~ ^[1-9][0-9]*$ ]] || die "Node maintenance account is invalid"

install -d -m 0700 -o root -g root /var/lib/virtoka-node/state /var/lib/virtoka-node/state/operations /var/lib/virtoka-node/meter
install -d -m 0700 -o virtoka-node -g virtoka-node /var/lib/virtoka-node/maintenance/.ssh
install -d -m "${release_directory_mode}" -o root -g root /opt/virtoka-node /opt/virtoka-node/releases /opt/virtoka-node/supervisor

slot="/opt/virtoka-node/releases/${release_digest#sha256:}"
if [[ -e "${slot}" ]]; then
	slot_mode="$(stat -c '%u:%g:%a' -- "${slot}")"
	[[ -d "${slot}" && ! -L "${slot}" &&
		("${slot_mode}" == "0:0:${release_directory_mode#0}" || "${slot_mode}" == "0:0:700") ]] ||
		die "existing release slot is unsafe"
	for slot_file in virtoka-node virtoka-node-cli manifest.json manifest.sig signing-key.sequence; do
		[[ -f "${slot}/${slot_file}" && ! -L "${slot}/${slot_file}" ]] || die "existing release slot is incomplete"
	done
	[[ "$(stat -c '%u:%g:%a' -- "${slot}/virtoka-node")" == "0:0:${release_executable_mode#0}" &&
		"$(stat -c '%u:%g:%a' -- "${slot}/virtoka-node-cli")" == "0:0:${release_executable_mode#0}" &&
		"${slot}/virtoka-node" -ef "${slot}/virtoka-node-cli" ]] || die "existing Node command entry points differ"
	for slot_file in manifest.json manifest.sig signing-key.sequence; do
		slot_file_mode="$(stat -c '%u:%g:%a' -- "${slot}/${slot_file}")"
		[[ "${slot_file_mode}" == "0:0:${release_metadata_mode#0}" || "${slot_file_mode}" == "0:0:600" ]] ||
			die "existing release metadata ownership or mode differs"
	done
	[[ "$(stat -c '%s' -- "${slot}/virtoka-node")" == "${node_size}" ]] || die "existing release slot size differs"
	[[ "sha256:$(sha256sum "${slot}/virtoka-node" | cut -d ' ' -f1)" == "${node_digest}" ]] || die "existing release slot digest differs"
	cmp -s -- manifest.json "${slot}/manifest.json" || die "existing release manifest differs"
	cmp -s -- manifest.sig "${slot}/manifest.sig" || die "existing release signature differs"
	[[ "$(< "${slot}/signing-key.sequence")" == "${trust_sequence}" ]] || die "existing release signing key sequence differs"
	chmod "${release_directory_mode}" "${slot}"
	chmod "${release_executable_mode}" "${slot}/virtoka-node" "${slot}/virtoka-node-cli"
	chmod "${release_metadata_mode}" "${slot}/manifest.json" "${slot}/manifest.sig" \
		"${slot}/signing-key.sequence"
else
	slot_tmp="/opt/virtoka-node/releases/.candidate-${release_digest#sha256:}-${staging##*/}"
	rm -rf -- "${slot_tmp}"
	install -d -m "${release_directory_mode}" -o root -g root "${slot_tmp}"
	install -m "${release_executable_mode}" -o root -g root "${node_file}" "${slot_tmp}/virtoka-node"
	ln -- "${slot_tmp}/virtoka-node" "${slot_tmp}/virtoka-node-cli"
	install -m "${release_metadata_mode}" -o root -g root manifest.json "${slot_tmp}/manifest.json"
	install -m "${release_metadata_mode}" -o root -g root manifest.sig "${slot_tmp}/manifest.sig"
	printf '%s\n' "${trust_sequence}" > "${slot_tmp}/signing-key.sequence"
	chmod "${release_metadata_mode}" "${slot_tmp}/signing-key.sequence"
	mv -T -- "${slot_tmp}" "${slot}"
fi
"${slot}/virtoka-node-cli" trust-init --key "${staging}/release-trust.pem" \
	--state /etc/virtoka-node/release-trust.json --sequence "${trust_sequence}" ||
	die "Node release trust state could not be initialized"

if [[ "${manual_install}" != true ]]; then
	maintenance_command="/usr/bin/sudo -n /opt/virtoka-node/current/virtoka-node-cli maintenance"
	authorized_keys_tmp="/var/lib/virtoka-node/maintenance/.ssh/authorized_keys.new"
	{
		printf 'restrict,no-agent-forwarding,no-port-forwarding,no-pty,no-user-rc,no-X11-forwarding,command="%s" ' "${maintenance_command}"
		cat -- "${manager_key_file}"
	} > "${authorized_keys_tmp}"
	chown virtoka-node:virtoka-node "${authorized_keys_tmp}"
	chmod 0600 "${authorized_keys_tmp}"
	mv -fT -- "${authorized_keys_tmp}" /var/lib/virtoka-node/maintenance/.ssh/authorized_keys
fi

supervisor_current="/opt/virtoka-node/supervisor/current"
if [[ -e "${supervisor_current}" || -L "${supervisor_current}" ]]; then
	[[ -f "${supervisor_current}" && ! -L "${supervisor_current}" &&
		"$(stat -c '%u:%g:%a' -- "${supervisor_current}")" == "0:0:${release_executable_mode#0}" ]] ||
		die "stable Node supervisor is unsafe"
else
	install -m "${release_executable_mode}" -o root -g root "${slot}/virtoka-node" "${supervisor_current}.new"
	mv -fT -- "${supervisor_current}.new" "${supervisor_current}"
fi

current_tmp="/opt/virtoka-node/.current-${release_digest#sha256:}"
rm -f -- "${current_tmp}"
ln -s "releases/${release_digest#sha256:}" "${current_tmp}"
mv -fT -- "${current_tmp}" /opt/virtoka-node/current

install -d -m 0755 -o root -g root /usr/local/sbin
cli_command="/usr/local/sbin/virtoka-node-cli"
cli_target="/opt/virtoka-node/current/virtoka-node-cli"
if [[ -e "${cli_command}" || -L "${cli_command}" ]]; then
	[[ -L "${cli_command}" && "$(readlink -- "${cli_command}")" == "${cli_target}" ]] ||
		die "existing virtoka-node-cli command is not managed by this installer"
fi
cli_tmp="/usr/local/sbin/.virtoka-node-cli-${release_digest#sha256:}"
if [[ -e "${cli_tmp}" || -L "${cli_tmp}" ]]; then
	[[ -L "${cli_tmp}" ]] || die "temporary virtoka-node-cli command path is unsafe"
	rm -f -- "${cli_tmp}"
fi
ln -s "${cli_target}" "${cli_tmp}"
mv -fT -- "${cli_tmp}" "${cli_command}"

driver_arguments=""
write_paths="/var/lib/virtoka-node /opt/virtoka-node /etc/virtoka-node/release-trust.json"
network_state_bind=""
# Persistent network editing is available only with ifupdown2. Installing or
# restarting the Node must never install a package that can reload networking.
if [[ -f /etc/network/interfaces ]]; then
	write_paths+=" /etc/network"
	mkdir -p /var/tmp/network
	network_state_bind="BindPaths=/var/tmp/network"
	if ! command -v ifreload >/dev/null 2>&1; then
		printf 'Network configuration requires ifupdown2; install it before applying network changes.\n' >&2
	fi
fi
private_devices=true
device_access=""
protect_home=true
virtfusion_paths=""
protect_system=strict
protect_kernel_tunables=true
protect_kernel_modules=true
protect_control_groups=true
protect_hostname=true
restrict_namespaces=true
capability_access=""
unit_dependencies=""
case "${profile}" in
pve)
	unit_dependencies="Before=pve-guests.service"
	pve_node="$(hostname -s)"
	[[ "${pve_node}" =~ ^[A-Za-z0-9][A-Za-z0-9.-]{0,62}$ ]] || die "local PVE node name is invalid"
	command -v pvesh >/dev/null 2>&1 || die "pvesh is required by the PVE profile"
	driver_arguments=" --pve-node ${pve_node}"
	# pvesh executes the local PVE API as Host root. VM/LXC, storage and network
	# workers need the real Host device/capability namespace; pretending this is
	# a two-capability service breaks the advertised control surface.
	private_devices=false
	protect_system=full
	protect_kernel_tunables=false
	protect_kernel_modules=false
	protect_control_groups=false
	protect_hostname=false
	restrict_namespaces=false
	# Local PVE storage workers archive LVM metadata below /etc/lvm before
	# mutating thin pools. A root subprocess still inherits this mount policy.
	write_paths+=" /etc/pve /etc/lvm"
	;;
native_qemu)
	# Native health must observe the real KVM device. Keep the host /dev mount,
	# but allow opening only /dev/kvm instead of granting every device.
	private_devices=false
	device_access=$'DevicePolicy=closed\nDeviceAllow=/dev/kvm r'
	# VF keeps policy evidence and its default storage under /home/vf-data.
	protect_home=tmpfs
	virtfusion_paths=$'BindReadOnlyPaths=-/home/vf-data/server\nBindPaths=-/home/vf-data/disk'
	# Native data transfer, NVRAM and backup paths are resolved from exact
	# libvirt pool/domain identities. They must remain writable outside /etc,
	# /usr and /boot; strict mode would make the advertised methods unusable.
	protect_system=full
	# ifupdown2 configures network sysctls; DHCP and address-conflict probes
	# additionally need raw packets and privileged UDP ports.
	write_paths+=" /proc/sys/net"
	capability_access=$'CapabilityBoundingSet=CAP_DAC_OVERRIDE CAP_DAC_READ_SEARCH CAP_NET_ADMIN CAP_NET_RAW CAP_NET_BIND_SERVICE\nAmbientCapabilities=CAP_DAC_OVERRIDE CAP_DAC_READ_SEARCH CAP_NET_ADMIN CAP_NET_RAW CAP_NET_BIND_SERVICE'
	# Restore the committed topology and fail-closed packet policy before
	# libvirt processes any persistent guest autostart request.
	unit_dependencies="Before=libvirt-guests.service"
	if systemctl cat vf-network-policy.service >/dev/null 2>&1; then
		unit_dependencies+=$'\nWants=vf-network-policy.service\nAfter=vf-network-policy.service'
	fi
	;;
esac

pairing_code=""
if [[ "${manual_install}" == true ]]; then
	printf 'Pairing code: ' >&2
	IFS= read -r pairing_code
	pairing_code="${pairing_code^^}"
	[[ "${pairing_code}" =~ ^[23456789ABCDEFGHJKMNPQRSTUVWXYZ]{5}-?[23456789ABCDEFGHJKMNPQRSTUVWXYZ]{5}$ ]] ||
		die "pairing code is invalid"
	printf '%s\n' "${pairing_code}" | /opt/virtoka-node/current/virtoka-node-cli pairing identity \
		--prompt=false --panel-origin "${panel_origin}" --purpose enroll --host-id "${host_id}" \
		--installation-id "${installation_id}" \
		--release-digest "${release_digest}" --control-ca /etc/virtoka-node/control/ca.pem \
		--control-identity /etc/virtoka-node/control/client.pem || die "Node identity pairing failed"
	verify_control_identity /etc/virtoka-node/control/ca.pem /etc/virtoka-node/control/client.pem
fi

unit_tmp="/etc/systemd/system/virtoka-node.service.new"
cat >"${unit_tmp}" <<UNIT
[Unit]
Description=Virtoka Node Daemon
After=network.target
${unit_dependencies}

[Service]
Type=notify
NotifyAccess=main
TimeoutStartSec=240
User=root
Group=root
ExecStart=/opt/virtoka-node/supervisor/current supervise --root /opt/virtoka-node --state /var/lib/virtoka-node/state --candidate-timeout 180s --stop-timeout 60s -- --state /var/lib/virtoka-node/state --meter-store /var/lib/virtoka-node/meter --installation-id ${installation_id} --host-id ${host_id} --control-endpoint ${control_endpoint} --control-server-name ${control_server_name} --control-ca /etc/virtoka-node/control/ca.pem --control-identity /etc/virtoka-node/control/client.pem --maintenance-uid ${maintenance_uid} --maintenance-gid ${maintenance_gid}${driver_arguments}
TimeoutStopSec=60
Restart=on-failure
RestartSec=2s
NoNewPrivileges=true
PrivateTmp=true
${network_state_bind}
PrivateDevices=${private_devices}
${device_access}
ProtectHome=${protect_home}
${virtfusion_paths}
ProtectSystem=${protect_system}
ProtectKernelTunables=${protect_kernel_tunables}
ProtectKernelModules=${protect_kernel_modules}
ProtectKernelLogs=true
ProtectControlGroups=${protect_control_groups}
ProtectHostname=${protect_hostname}
RestrictNamespaces=${restrict_namespaces}
RestrictRealtime=true
RestrictAddressFamilies=AF_UNIX AF_NETLINK AF_INET AF_INET6 AF_PACKET
SystemCallArchitectures=native
ReadWritePaths=${write_paths} /etc/virtoka-node/control
RestrictSUIDSGID=true
LockPersonality=true
${capability_access}
UMask=0077
LimitNOFILE=65536
TasksMax=512
MemoryMax=2G

[Install]
WantedBy=multi-user.target
UNIT
chmod 0644 "${unit_tmp}"
chown root:root "${unit_tmp}"
mv -fT -- "${unit_tmp}" /etc/systemd/system/virtoka-node.service
systemctl daemon-reload
systemctl enable virtoka-node.service >/dev/null
systemctl restart virtoka-node.service
systemctl is-active --quiet virtoka-node.service || die "Node Daemon did not become active"

if [[ "${manual_install}" == true ]]; then
	printf '%s\n' "${pairing_code}" | /opt/virtoka-node/current/virtoka-node-cli pairing complete \
		--prompt=false --panel-origin "${panel_origin}" --purpose enroll --host-id "${host_id}" \
		--installation-id "${installation_id}" \
		--release-digest "${release_digest}" --control-ca /etc/virtoka-node/control/ca.pem \
		--control-identity /etc/virtoka-node/control/client.pem || die "Node pairing completion failed"
	unset pairing_code
fi

printf '{"installation_id":"%s","profile":"%s","version":"%s","release_digest":"%s"}\n' \
	"${installation_id}" "${profile}" "${product_version}" "${release_digest}"
