#!/usr/bin/env bash
set -euo pipefail

readonly SERVICE="virtoka.service"
readonly UPDATE_SERVICE="virtoka-update.service"
readonly UPDATE_WATCH="virtoka-update.path"
readonly CONFIG="/etc/virtoka/virtoka.toml"
readonly STATE_DIR="/var/lib/virtoka"
readonly UPDATE_DIR="/var/lib/virtoka-update"
readonly KEYRING="${STATE_DIR}/credential.keyring"
readonly STATE_LOCK="${STATE_DIR}/panel.lock"
readonly CONTROL_DIR="/etc/virtoka/control"
readonly DATABASE_PASSWORD="/etc/virtoka/database.password"
readonly DATABASE_ADMIN_PASSWORD="/etc/virtoka/database-admin.password"
readonly DATABASE_APT_PIN="/etc/apt/preferences.d/virtoka-database"
readonly INSTALL_PENDING="/etc/virtoka/install-pending.json"
readonly INSTALL_LOCK="/run/virtoka-install.lock"
readonly DATABASE_NAME="virtoka"
readonly DATABASE_USER="virtoka"
readonly DATABASE_ADMIN_USER="virtoka_admin"
readonly DATABASE_SOCKET="/var/run/postgresql"
readonly DATABASE_PORT=5432
readonly SLOTS_ROOT="/opt/virtoka/releases"
readonly UPDATER_ROOT="/opt/virtoka/updater"
readonly CURRENT_LINK="/opt/virtoka/current"
readonly PREVIOUS_LINK="/opt/virtoka/previous"
readonly RELEASE_ROOT="${CURRENT_LINK}/release"
readonly BINARY="${CURRENT_LINK}/panel"
readonly CLI_LINK="/usr/local/bin/virtoka"
readonly INSTALLED_SCRIPT="/usr/local/libexec/virtoka/install.sh"
readonly UNIT="/etc/systemd/system/virtoka.service"
readonly UPDATE_UNIT="/etc/systemd/system/virtoka-update.service"
readonly UPDATE_WATCH_UNIT="/etc/systemd/system/virtoka-update.path"

die() {
	printf 'Virtoka: %s\n' "$*" >&2
	exit 1
}

usage() {
	cat <<'USAGE'
Usage:
  ./install.sh install --trust-key /absolute/release-trust.pem [--overwrite]
  /usr/local/libexec/virtoka/install.sh uninstall-panel [--backup /absolute/control.age --confirm-orphan-hosts] [--destructive --confirm-destroy-state]
  /usr/local/libexec/virtoka/install.sh uninstall-node --confirm-coordinated-remove [--destructive --confirm-destroy-state]

Clean install requires an independently obtained trust key. --overwrite repairs
only the exact already-installed signed release. New releases are installed by
the Panel's built-in update executor.
USAGE
}

require_root() {
	[[ "${EUID}" -eq 0 ]] || die "must run as root"
}

require_commands() {
	local command
	for command in "$@"; do
		command -v "${command}" >/dev/null 2>&1 || die "required command is missing: ${command}"
	done
}

clean_absolute() {
	[[ "$1" == /* && "$1" != "/" && "$1" != *$'\n'* && "$1" != *$'\r'* ]]
}

regular_file() {
	[[ -f "$1" && ! -L "$1" ]]
}

package_installed() {
	[[ "$(dpkg-query --show --showformat='${Status}' "$1" 2>/dev/null || true)" == "install ok installed" ]]
}

apt_version_for() {
	local package="$1" upstream="$2" version best=""
	while IFS='|' read -r _ version _; do
		version="${version#"${version%%[![:space:]]*}"}"
		version="${version%"${version##*[![:space:]]}"}"
		[[ "${version}" == "${upstream}" || "${version}" == "${upstream}"-* || "${version}" == "${upstream}"~* ]] || continue
		if [[ -z "${best}" ]] || dpkg --compare-versions "${version}" gt "${best}"; then
			best="${version}"
		fi
	done < <(apt-cache madison "${package}")
	[[ -n "${best}" ]] || die "repository has no ${package} package for required upstream version ${upstream}"
	printf '%s\n' "${best}"
}

verify_installed_upstream() {
	local package="$1" upstream="$2" version
	version="$(dpkg-query --show --showformat='${Version}' "${package}" 2>/dev/null)" ||
		die "required package was not installed: ${package}"
	[[ "${version}" == "${upstream}" || "${version}" == "${upstream}"-* || "${version}" == "${upstream}"~* ]] ||
		die "installed ${package} version ${version} does not match required upstream version ${upstream}"
}

verify_repository_key() {
	local path="$1" expected="$2" actual
	actual="$(gpg --show-keys --with-colons "${path}" 2>/dev/null |
		awk -F: '$1 == "pub" { primary = 1; next } primary && $1 == "fpr" { print $10; exit }')"
	[[ -n "${actual}" && "${actual}" == "${expected}" ]] ||
		die "repository signing-key fingerprint mismatch: expected ${expected}, got ${actual:-none}"
}

# Select the cluster behind the fixed local database endpoint before changing
# packages or creating credentials. Other clusters remain independently owned.
database_cluster() {
	local expected="$1" clusters version name port _status owner _rest selected=""
	command -v pg_lsclusters >/dev/null 2>&1 || return 0
	clusters="$(pg_lsclusters --no-header)" || die "could not inspect PostgreSQL clusters"
	[[ -n "${clusters}" ]] || return 0
	while read -r version name port _status owner _rest; do
		[[ "${port}" == "${DATABASE_PORT}" ]] || continue
		[[ "${version}" == "${expected}" && "${owner}" == postgres && -z "${selected}" ]] ||
			die "database endpoint ${DATABASE_PORT} must identify one PostgreSQL ${expected} cluster owned by postgres; existing clusters were not changed"
		selected="${name}"
	done <<<"${clusters}"
	[[ -n "${selected}" ]] || die "existing PostgreSQL clusters do not provide the required port ${DATABASE_PORT}; select the database endpoint before installation"
	printf '%s\n' "${selected}"
}

verify_database_server() {
	local expected="$1" actual
	actual="$(runuser -u postgres -- psql --host "${DATABASE_SOCKET}" --port "${DATABASE_PORT}" --no-psqlrc \
		--dbname postgres --tuples-only --no-align --set ON_ERROR_STOP=1 \
		--command "SELECT current_setting('server_version_num')::integer / 10000")" ||
		die "could not verify the local PostgreSQL server"
	[[ "${actual}" == "${expected}" ]] || die "database endpoint runs PostgreSQL ${actual}, expected ${expected}"
}

install_database_packages() {
	local root="$1" manifest postgres_major postgres_version timescale_version pg_fingerprint timescale_fingerprint
	local os_id codename architecture pg_key timescale_key timescale_key_raw pg_sources timescale_sources
	local pg_package timescale_package loader_package pg_exact client_exact timescale_exact loader_exact
	local pin_tmp cluster
	local postgres_preexisting=false timescale_preexisting=false
	local -a packages=()
	manifest="${root}/manifest.json"
	postgres_major="$(jq -er '.database_runtime.postgresql_major' "${manifest}")" || die "release PostgreSQL major is missing"
	postgres_version="$(jq -er '.database_runtime.postgresql_version' "${manifest}")" || die "release PostgreSQL version is missing"
	timescale_version="$(jq -er '.database_runtime.timescaledb_version' "${manifest}")" || die "release TimescaleDB version is missing"
	pg_fingerprint="$(jq -er '.database_runtime.postgresql_key_fingerprint' "${manifest}")" || die "release PostgreSQL key fingerprint is missing"
	timescale_fingerprint="$(jq -er '.database_runtime.timescaledb_key_fingerprint' "${manifest}")" || die "release TimescaleDB key fingerprint is missing"
	[[ "${postgres_version}" == "${postgres_major}".* ]] || die "release PostgreSQL baseline is inconsistent"
	cluster="$(database_cluster "${postgres_major}")"
	pg_package="postgresql-${postgres_major}"
	timescale_package="timescaledb-2-postgresql-${postgres_major}"
	loader_package="timescaledb-2-loader-postgresql-${postgres_major}"
	package_installed "${pg_package}" && postgres_preexisting=true
	package_installed "${timescale_package}" && timescale_preexisting=true
	if [[ "${postgres_preexisting}" == true && "${timescale_preexisting}" == true ]]; then
		[[ -n "${cluster}" ]] || die "installed PostgreSQL packages have no cluster on port ${DATABASE_PORT}"
		if regular_file "${DATABASE_APT_PIN}"; then
			verify_installed_upstream "${pg_package}" "${postgres_version}"
			verify_installed_upstream "${timescale_package}" "${timescale_version}"
			timescaledb-tune --quiet --yes --pg-config "/usr/lib/postgresql/${postgres_major}/bin/pg_config" \
				--conf-path "/etc/postgresql/${postgres_major}/${cluster}/postgresql.conf"
			pg_ctlcluster "${postgres_major}" "${cluster}" restart
			verify_database_server "${postgres_major}"
			return
		fi
		verify_database_server "${postgres_major}"
		printf 'Virtoka: preserving existing PostgreSQL %s and TimescaleDB %s packages.\n' \
			"$(dpkg-query --show --showformat='${Version}' "${pg_package}")" \
			"$(dpkg-query --show --showformat='${Version}' "${timescale_package}")"
		return
	fi

	[[ -r /etc/os-release ]] || die "supported Debian or Ubuntu release is required"
	# shellcheck disable=SC1091
	. /etc/os-release
	os_id="${ID:-}"
	codename="${VERSION_CODENAME:-}"
	case "${os_id}:${codename}" in
	debian:bookworm|debian:trixie|ubuntu:jammy|ubuntu:noble) ;;
	*) die "supported database installation targets are Debian 12/13 and Ubuntu 22.04/24.04" ;;
	esac
	architecture="$(dpkg --print-architecture)"
	[[ "${architecture}" == "amd64" || "${architecture}" == "arm64" ]] ||
		die "PostgreSQL/TimescaleDB packages require amd64 or arm64"

	apt-get update
	DEBIAN_FRONTEND=noninteractive apt-get install -y ca-certificates curl gnupg postgresql-common
	install -d -m 0755 /usr/share/postgresql-common/pgdg /usr/share/keyrings
	pg_key="$(mktemp /usr/share/postgresql-common/pgdg/.apt.postgresql.org.XXXXXX)"
	timescale_key="$(mktemp /usr/share/keyrings/.timescaledb.XXXXXX)"
	timescale_key_raw="$(mktemp /tmp/virtoka-timescaledb-key.XXXXXX)"
	pg_sources="$(mktemp /etc/apt/sources.list.d/.pgdg.XXXXXX)"
	timescale_sources="$(mktemp /etc/apt/sources.list.d/.timescaledb.XXXXXX)"
	curl --fail --show-error --silent --location \
		https://www.postgresql.org/media/keys/ACCC4CF8.asc --output "${pg_key}"
	curl --fail --show-error --silent --location \
		https://packagecloud.io/timescale/timescaledb/gpgkey --output "${timescale_key_raw}"
	verify_repository_key "${pg_key}" "${pg_fingerprint}"
	verify_repository_key "${timescale_key_raw}" "${timescale_fingerprint}"
	gpg --dearmor --yes --output "${timescale_key}" "${timescale_key_raw}"
	rm -f -- "${timescale_key_raw}"
	cat >"${pg_sources}" <<EOF
Types: deb
URIs: https://apt.postgresql.org/pub/repos/apt
Suites: ${codename}-pgdg
Architectures: ${architecture}
Components: main
Signed-By: /usr/share/postgresql-common/pgdg/apt.postgresql.org.asc
EOF
	cat >"${timescale_sources}" <<EOF
Types: deb
URIs: https://packagecloud.io/timescale/timescaledb/${os_id}/
Suites: ${codename}
Architectures: ${architecture}
Components: main
Signed-By: /usr/share/keyrings/timescaledb.gpg
EOF
	chmod 0644 "${pg_key}" "${timescale_key}" "${pg_sources}" "${timescale_sources}"
	mv -fT -- "${pg_key}" /usr/share/postgresql-common/pgdg/apt.postgresql.org.asc
	mv -fT -- "${timescale_key}" /usr/share/keyrings/timescaledb.gpg
	mv -fT -- "${pg_sources}" /etc/apt/sources.list.d/pgdg.sources
	mv -fT -- "${timescale_sources}" /etc/apt/sources.list.d/timescaledb.sources

	apt-get update
	if [[ "${postgres_preexisting}" == true ]]; then
		verify_installed_upstream "${pg_package}" "${postgres_version}"
		pg_exact="$(dpkg-query --show --showformat='${Version}' "${pg_package}")"
		if package_installed "postgresql-client-${postgres_major}"; then
			verify_installed_upstream "postgresql-client-${postgres_major}" "${postgres_version}"
			client_exact="$(dpkg-query --show --showformat='${Version}' "postgresql-client-${postgres_major}")"
		else
			client_exact="$(apt_version_for "postgresql-client-${postgres_major}" "${postgres_version}")"
			packages+=("postgresql-client-${postgres_major}=${client_exact}")
		fi
	else
		pg_exact="$(apt_version_for "${pg_package}" "${postgres_version}")"
		client_exact="$(apt_version_for "postgresql-client-${postgres_major}" "${postgres_version}")"
		packages+=("${pg_package}=${pg_exact}" "postgresql-client-${postgres_major}=${client_exact}")
	fi
	if [[ "${timescale_preexisting}" == true ]]; then
		verify_installed_upstream "${timescale_package}" "${timescale_version}"
		package_installed "${loader_package}" || die "existing TimescaleDB package has no matching loader"
		verify_installed_upstream "${loader_package}" "${timescale_version}"
		timescale_exact="$(dpkg-query --show --showformat='${Version}' "${timescale_package}")"
		loader_exact="$(dpkg-query --show --showformat='${Version}' "${loader_package}")"
	else
		timescale_exact="$(apt_version_for "${timescale_package}" "${timescale_version}")"
		loader_exact="$(apt_version_for "${loader_package}" "${timescale_version}")"
		[[ "${timescale_exact}" == "${loader_exact}" ]] ||
			die "TimescaleDB engine and loader package versions differ: ${timescale_exact} != ${loader_exact}"
		packages+=("${timescale_package}=${timescale_exact}" "${loader_package}=${loader_exact}")
	fi
	package_installed timescaledb-tools || packages+=(timescaledb-tools)
	install -d -m 0755 /etc/apt/preferences.d
	pin_tmp="$(mktemp /etc/apt/preferences.d/.virtoka-database.XXXXXX)"
	{
		printf 'Package: %s\nPin: version %s\nPin-Priority: 1001\n\n' "${pg_package}" "${pg_exact}"
		printf 'Package: postgresql-client-%s\nPin: version %s\nPin-Priority: 1001\n\n' "${postgres_major}" "${client_exact}"
		printf 'Package: %s\nPin: version %s\nPin-Priority: 1001\n\n' "${timescale_package}" "${timescale_exact}"
		printf 'Package: %s\nPin: version %s\nPin-Priority: 1001\n' "${loader_package}" "${loader_exact}"
	} >>"${pin_tmp}"
	chmod 0644 "${pin_tmp}"
	mv -fT -- "${pin_tmp}" "${DATABASE_APT_PIN}"
	DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends "${packages[@]}"
	verify_installed_upstream "${pg_package}" "${postgres_version}"
	verify_installed_upstream "${timescale_package}" "${timescale_version}"
	cluster="$(database_cluster "${postgres_major}")"
	[[ -n "${cluster}" ]] || die "PostgreSQL installation did not create a cluster on port ${DATABASE_PORT}"
	timescaledb-tune --quiet --yes --pg-config "/usr/lib/postgresql/${postgres_major}/bin/pg_config" \
		--conf-path "/etc/postgresql/${postgres_major}/${cluster}/postgresql.conf"
	pg_ctlcluster "${postgres_major}" "${cluster}" restart
	verify_database_server "${postgres_major}"
}

provision_database() {
	local app_password admin_password exists
	local roles_created=false database_created=false cleanup_failed=false
	[[ ! -e "${DATABASE_PASSWORD}" && ! -L "${DATABASE_PASSWORD}" &&
		! -e "${DATABASE_ADMIN_PASSWORD}" && ! -L "${DATABASE_ADMIN_PASSWORD}" ]] ||
		die "database credential files already exist"
	exists="$(runuser -u postgres -- psql --host "${DATABASE_SOCKET}" --port "${DATABASE_PORT}" --no-psqlrc --dbname postgres --tuples-only --no-align \
		--command "SELECT datname FROM pg_database WHERE datname = '${DATABASE_NAME}'")" || die "could not inspect PostgreSQL databases"
	[[ -z "${exists}" ]] || die "PostgreSQL database ${DATABASE_NAME} already exists"
	exists="$(runuser -u postgres -- psql --host "${DATABASE_SOCKET}" --port "${DATABASE_PORT}" --no-psqlrc --dbname postgres --tuples-only --no-align \
		--command "SELECT rolname FROM pg_roles WHERE rolname IN ('${DATABASE_USER}', '${DATABASE_ADMIN_USER}') LIMIT 1")" || die "could not inspect PostgreSQL roles"
	[[ -z "${exists}" ]] || die "reserved PostgreSQL role already exists: ${exists}"
	begin_initial_install "$1"

	app_password="$(openssl rand -hex 32)"
	admin_password="$(openssl rand -hex 32)"
	printf '%s\n' "${app_password}" >"${DATABASE_PASSWORD}"
	printf '%s\n' "${admin_password}" >"${DATABASE_ADMIN_PASSWORD}"
	chmod 0600 "${DATABASE_PASSWORD}"
	chown virtoka:virtoka "${DATABASE_PASSWORD}"
	chmod 0600 "${DATABASE_ADMIN_PASSWORD}"
	chown root:root "${DATABASE_ADMIN_PASSWORD}"

	if ! {
		printf '%s\n' \
			"BEGIN;" \
			"CREATE ROLE ${DATABASE_USER} LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION PASSWORD '${app_password}';" \
			"CREATE ROLE ${DATABASE_ADMIN_USER} LOGIN SUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION PASSWORD '${admin_password}';" \
			"COMMIT;" | runuser -u postgres -- psql --host "${DATABASE_SOCKET}" --port "${DATABASE_PORT}" --no-psqlrc --dbname postgres --set ON_ERROR_STOP=1 &&
			roles_created=true &&
			runuser -u postgres -- createdb --host "${DATABASE_SOCKET}" --port "${DATABASE_PORT}" --owner "${DATABASE_ADMIN_USER}" --template template0 --encoding UTF8 "${DATABASE_NAME}" &&
			database_created=true &&
		printf '%s\n' \
			"ALTER DATABASE ${DATABASE_NAME} SET timezone TO 'UTC';" \
			"CREATE EXTENSION IF NOT EXISTS timescaledb;" \
			"CREATE EXTENSION IF NOT EXISTS btree_gist;" \
			"CREATE EXTENSION IF NOT EXISTS citext;" \
			"CREATE EXTENSION IF NOT EXISTS pg_trgm;" | \
			runuser -u postgres -- psql --host "${DATABASE_SOCKET}" --port "${DATABASE_PORT}" --no-psqlrc --dbname "${DATABASE_NAME}" --set ON_ERROR_STOP=1 >/dev/null
	}; then
		if [[ "${database_created}" == true ]]; then
			runuser -u postgres -- dropdb --host "${DATABASE_SOCKET}" --port "${DATABASE_PORT}" "${DATABASE_NAME}" || cleanup_failed=true
		fi
		if [[ "${roles_created}" == true ]]; then
			runuser -u postgres -- psql --host "${DATABASE_SOCKET}" --port "${DATABASE_PORT}" --no-psqlrc --dbname postgres --set ON_ERROR_STOP=1 \
				--command "DROP ROLE ${DATABASE_USER}, ${DATABASE_ADMIN_USER}" || cleanup_failed=true
		fi
		unset app_password admin_password
		[[ "${cleanup_failed}" == false ]] || die "PostgreSQL provisioning and cleanup failed; credential files were retained for manual recovery"
		rm -f -- "${DATABASE_PASSWORD}" "${DATABASE_ADMIN_PASSWORD}"
		die "PostgreSQL role, database, or TimescaleDB provisioning failed"
	fi
	unset app_password admin_password
}

begin_initial_install() {
	local digest="$1" temporary
	[[ "${digest}" =~ ^[0-9a-f]{64}$ ]] || die "initial installation identity is invalid"
	temporary="$(mktemp "${INSTALL_PENDING}.XXXXXX")"
	jq -n --arg digest "${digest}" \
		'{format:"virtoka-install-v1", digest:$digest}' >"${temporary}"
	chmod 0600 "${temporary}"
	chown root:root "${temporary}"
	sync -f "${temporary}"
	ln -- "${temporary}" "${INSTALL_PENDING}"
	initial_install_owned=true
	rm -f -- "${temporary}"
	sync -f "$(dirname -- "${INSTALL_PENDING}")"
}

rollback_initial_install() {
	local digest="$1" slot
	regular_file "${INSTALL_PENDING}" && [[ "$(stat -c '%u:%g:%a' -- "${INSTALL_PENDING}")" == "0:0:600" ]] ||
		die "initial installation ownership record is unsafe"
	jq -e --arg digest "${digest}" \
		'.format == "virtoka-install-v1" and .digest == $digest' \
		"${INSTALL_PENDING}" >/dev/null || die "unfinished initial installation requires the same signed release"
	if systemctl is-active --quiet "${SERVICE}" || systemctl is-active --quiet "${UPDATE_SERVICE}"; then
		die "refusing to clean initial installation while a Panel or updater is running"
	fi
	slot="${SLOTS_ROOT}/${digest}"
	slot_path_valid "${slot}" || die "initial installation slot is invalid"
	# This receipt is created only after proving the database and role names
	# are unused, and removed before installing or starting service units.
	destroy_panel_database
	rm -f -- "${CONFIG}" "${KEYRING}" "${STATE_LOCK}" "${CURRENT_LINK}" \
		"${DATABASE_PASSWORD}" "${DATABASE_ADMIN_PASSWORD}" \
		"${CONTROL_DIR}/ca.pem" "${CONTROL_DIR}/ca.key" \
		"${CONTROL_DIR}/server.pem" "${CONTROL_DIR}/server.key" \
		"${STATE_DIR}/install-init.json" "${STATE_DIR}/initial-admin.json"
	rm -f -- /etc/virtoka/cert/cert.pem /etc/virtoka/cert/cert.key
	rm -rf -- "${slot}" "${slot}.preparing"
	rm -f -- "${INSTALL_PENDING}"
	sync -f "$(dirname -- "${INSTALL_PENDING}")"
	printf 'Unfinished initial installation was removed; installation can be retried.\n' >&2
}

destroy_panel_database() {
	local exists role
	command -v psql >/dev/null 2>&1 || die "PostgreSQL client is required to remove Panel state"
	exists="$(runuser -u postgres -- psql --host "${DATABASE_SOCKET}" --port "${DATABASE_PORT}" --no-psqlrc --dbname postgres --tuples-only --no-align \
		--command "SELECT datname FROM pg_database WHERE datname = '${DATABASE_NAME}'")"
	if [[ "${exists}" == "${DATABASE_NAME}" ]]; then
		runuser -u postgres -- psql --host "${DATABASE_SOCKET}" --port "${DATABASE_PORT}" --no-psqlrc --dbname postgres --set ON_ERROR_STOP=1 \
			--command "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '${DATABASE_NAME}' AND pid <> pg_backend_pid()" >/dev/null
		runuser -u postgres -- dropdb --host "${DATABASE_SOCKET}" --port "${DATABASE_PORT}" "${DATABASE_NAME}"
	elif [[ -n "${exists}" ]]; then
		die "unexpected PostgreSQL database identity during uninstall"
	fi
	for role in "${DATABASE_USER}" "${DATABASE_ADMIN_USER}"; do
		exists="$(runuser -u postgres -- psql --host "${DATABASE_SOCKET}" --port "${DATABASE_PORT}" --no-psqlrc --dbname postgres --tuples-only --no-align \
			--command "SELECT rolname FROM pg_roles WHERE rolname = '${role}'")"
		if [[ "${exists}" == "${role}" ]]; then
			runuser -u postgres -- dropuser --host "${DATABASE_SOCKET}" --port "${DATABASE_PORT}" "${role}"
		elif [[ -n "${exists}" ]]; then
			die "unexpected PostgreSQL role identity during uninstall"
		fi
	done
}

package_root() {
	local root
	root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)"
	printf '%s\n' "${root}"
}

verify_bundle() {
	local root="$1" trust="$2" arch="$3" artifact_lines kind file expected_size expected_digest path actual_size actual_digest count
	if ! clean_absolute "${root}" || ! clean_absolute "${trust}"; then
		die "bundle and trust key paths must be absolute"
	fi
	regular_file "${trust}" || die "external trust key is not a regular file"
	regular_file "${root}/manifest.json" || die "manifest.json is missing"
	regular_file "${root}/manifest.sig" || die "manifest.sig is missing"
	regular_file "${root}/release-trust.pem" || die "release-trust.pem is missing"
	[[ "$(readlink -f -- "${trust}")" != "$(readlink -f -- "${root}/release-trust.pem")" ]] ||
		die "clean install trust key must come from outside the release directory"
	openssl pkey -pubin -in "${trust}" | cmp -s - "${root}/release-trust.pem" ||
		die "release trust key differs from the out-of-band anchor"
	openssl pkeyutl -verify -pubin -inkey "${trust}" -rawin -in "${root}/manifest.json" \
		-sigfile "${root}/manifest.sig" >/dev/null 2>&1 || die "detached release signature is invalid"
	jq -e --arg arch "${arch}" '
		.format == "virtoka-panel-release-v1" and
		(.product_version | type == "string" and length > 0) and
		(.schema_version | type == "number" and . >= 0 and . == floor) and
		(.database_runtime.postgresql_major | type == "string" and length > 0) and
		(.database_runtime.postgresql_version | type == "string" and length > 0) and
		(.database_runtime.timescaledb_version | type == "string" and length > 0) and
		(.database_runtime.postgresql_key_fingerprint | test("^[0-9A-F]{40}$")) and
		(.database_runtime.timescaledb_key_fingerprint | test("^[0-9A-F]{40}$")) and
		([.artifacts[] | select(.kind == "panel" and .os == "linux" and .architecture == $arch)] | length == 1) and
		([.artifacts[] | select(.kind == "panel_installer" and .os == "linux" and .architecture == $arch)] | length == 1) and
		([.artifacts[] | select(.kind == "installer" and .os == "linux" and ((.architecture // "") == ""))] | length == 1) and
		([.artifacts[] | select(.kind == "web")] | length == 1) and
		([.artifacts[] | select(.kind == "sbom")] | length == 1) and
		([.artifacts[] | select(.kind == "third_party_notices")] | length == 1) and
		([.artifacts[] | select(.kind == "node" and .profile == "pve" and .os == "linux" and .architecture == $arch)] | length == 1) and
		([.artifacts[] | select(.kind == "node" and .profile == "native_qemu" and .os == "linux" and .architecture == $arch)] | length == 1)
	' "${root}/manifest.json" >/dev/null || die "release manifest target set is invalid"
	artifact_lines="$(jq -r '.artifacts[] | [.kind,.file,(.size|tostring),.sha256] | @tsv' "${root}/manifest.json")"
	count=0
	while IFS=$'\t' read -r kind file expected_size expected_digest; do
		[[ "${file}" =~ ^[a-z0-9][a-z0-9._-]{0,127}$ ]] || die "unsafe artifact file name"
		[[ "${expected_size}" =~ ^[1-9][0-9]*$ ]] || die "invalid artifact size"
		[[ "${expected_digest}" =~ ^sha256:[0-9a-f]{64}$ ]] || die "invalid artifact digest"
		if [[ "${kind}" == "panel_installer" ]]; then
			path="${root}/${file}"
		else
			path="${root}/artifacts/${file}"
		fi
		regular_file "${path}" || die "artifact ${file} is missing or unsafe"
		actual_size="$(stat -c '%s' -- "${path}")"
		[[ "${actual_size}" == "${expected_size}" ]] || die "artifact ${file} size mismatch"
		actual_digest="sha256:$(sha256sum -- "${path}" | cut -d ' ' -f1)"
		[[ "${actual_digest}" == "${expected_digest}" ]] || die "artifact ${file} digest mismatch"
		count=$((count + 1))
	done <<<"${artifact_lines}"
	[[ "${count}" -ge 7 ]] || die "release artifact set is incomplete"
}

artifact_file() {
	local root="$1" kind="$2" arch="$3" file
	file="$(jq -er --arg kind "${kind}" --arg arch "${arch}" '
		.artifacts[] | select(.kind == $kind and ((.os == "linux" and .architecture == $arch) or (.os == null))) | .file
	' "${root}/manifest.json")" || die "release has no ${kind} artifact for ${arch}"
	printf '%s\n' "${file}"
}

copy_release() {
	local source="$1" destination="$2" kind file mode path
	[[ ! -e "${destination}" ]] || die "release destination already exists: ${destination}"
	install -d -m 0755 -o root -g root "${destination}/artifacts"
	install -m 0644 -o root -g root "${source}/manifest.json" "${destination}/manifest.json"
	install -m 0644 -o root -g root "${source}/manifest.sig" "${destination}/manifest.sig"
	install -m 0644 -o root -g root "${source}/release-trust.pem" "${destination}/release-trust.pem"
	while IFS=$'\t' read -r kind file; do
		mode=0644
		[[ "${kind}" == "panel" || "${kind}" == "node" || "${kind}" == "installer" || "${kind}" == "panel_installer" ]] && mode=0755
		if [[ "${kind}" == "panel_installer" ]]; then
			path="${destination}/${file}"
			install -m "${mode}" -o root -g root "${source}/${file}" "${path}"
		else
			path="${destination}/artifacts/${file}"
			install -m "${mode}" -o root -g root "${source}/artifacts/${file}" "${path}"
		fi
	done < <(jq -r '.artifacts[] | [.kind,.file] | @tsv' "${source}/manifest.json")
}

extract_web() {
	local archive="$1" destination="$2" listing
	regular_file "${archive}" || die "Web artifact is missing"
	listing="$(tar -tvf "${archive}")" || die "Web artifact is not a readable tar archive"
	while IFS= read -r line; do
		[[ "${line:0:1}" != "l" && "${line:0:1}" != "h" ]] || die "Web artifact contains links"
	done <<<"${listing}"
	while IFS= read -r path; do
		[[ "${path}" != /* && "${path}" != ".." && "${path}" != ../* && "${path}" != */../* ]] ||
			die "Web artifact contains an unsafe path"
	done < <(tar -tf "${archive}")
	install -d -m 0755 -o root -g root "${destination}"
	tar --extract --file "${archive}" --directory "${destination}" --no-same-owner --no-same-permissions
	find "${destination}" -type d -exec chmod 0755 {} +
	find "${destination}" -type f -exec chmod 0644 {} +
	regular_file "${destination}/index.html" || die "Web artifact has no index.html"
}

install_unit() {
	local temporary update_temporary watch_temporary
	temporary="$(mktemp /etc/systemd/system/.virtoka.XXXXXX)"
	cat >"${temporary}" <<'UNIT'
[Unit]
Description=Virtoka Control Plane
Wants=network-online.target
After=network-online.target postgresql.service

[Service]
Type=notify
NotifyAccess=main
TimeoutStartSec=20min
User=virtoka
Group=virtoka
WorkingDirectory=/opt/virtoka
ExecStart=/opt/virtoka/current/panel serve --config /etc/virtoka/virtoka.toml
TimeoutStopSec=60
Restart=on-failure
RestartSec=2s
StateDirectory=virtoka
StateDirectoryMode=0700
RuntimeDirectory=virtoka
NoNewPrivileges=true
PrivateTmp=true
ProtectHome=true
ProtectSystem=strict
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectControlGroups=true
ProtectHostname=true
RestrictNamespaces=true
RestrictRealtime=true
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
SystemCallArchitectures=native
ReadWritePaths=/var/lib/virtoka /run/virtoka /etc/virtoka/control
RestrictSUIDSGID=true
LockPersonality=true
UMask=0077
LimitNOFILE=65536
TasksMax=1024
MemoryMax=4G

[Install]
WantedBy=multi-user.target
UNIT
	chmod 0644 "${temporary}"
	chown root:root "${temporary}"
	mv -fT -- "${temporary}" "${UNIT}"

	update_temporary="$(mktemp /etc/systemd/system/.virtoka-update.XXXXXX)"
	cat >"${update_temporary}" <<'UNIT'
[Unit]
Description=Virtoka Signed Update Executor
Wants=network-online.target
After=network-online.target postgresql.service virtoka.service

[Service]
Type=oneshot
WorkingDirectory=/opt/virtoka
ExecStart=/opt/virtoka/updater/current update execute --config /etc/virtoka/virtoka.toml
TimeoutStartSec=90min
Restart=on-failure
RestartSec=5s
UMask=0077
NoNewPrivileges=true
PrivateTmp=true
ProtectHome=true
ProtectSystem=strict
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectControlGroups=true
ProtectHostname=true
RestrictNamespaces=true
RestrictRealtime=true
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
SystemCallArchitectures=native
ReadWritePaths=/opt/virtoka /var/lib/virtoka /var/lib/virtoka-update /run/virtoka /etc/virtoka
RestrictSUIDSGID=true
LockPersonality=true
TasksMax=1024
MemoryMax=4G
UNIT
	chmod 0644 "${update_temporary}"
	chown root:root "${update_temporary}"
	mv -fT -- "${update_temporary}" "${UPDATE_UNIT}"

	watch_temporary="$(mktemp /etc/systemd/system/.virtoka-update-watch.XXXXXX)"
	cat >"${watch_temporary}" <<'UNIT'
[Unit]
Description=Watch for Virtoka Signed Update Requests

[Path]
PathExists=/var/lib/virtoka/panel-update-request.json
Unit=virtoka-update.service

[Install]
WantedBy=multi-user.target
UNIT
	chmod 0644 "${watch_temporary}"
	chown root:root "${watch_temporary}"
	mv -fT -- "${watch_temporary}" "${UPDATE_WATCH_UNIT}"
}

render_config() {
	local mode="$1" origin="$2" cert="$3" key="$4" control_host="$5" temporary
	temporary="$(mktemp /etc/virtoka/.virtoka.toml.XXXXXX)"
	{
		cat <<'TOML'
[database]
host = "127.0.0.1"
port = 5432
name = "virtoka"
user = "virtoka"
password_file = "/etc/virtoka/database.password"
ssl_mode = "disable"
credential_key_path = "/var/lib/virtoka/credential.keyring"

[log]
level = "info"
format = "json"

[http]
TOML
		if [[ "${mode}" == "proxy" ]]; then
			printf 'listen = "127.0.0.1:18006"\n'
			printf 'origin = "%s"\n' "${origin}"
			printf 'static_dir = "/opt/virtoka/current/web"\n'
			printf 'trusted_proxy_cidrs = ["127.0.0.1/32", "::1/128"]\n'
		else
			printf 'listen = "0.0.0.0:18006"\n'
			printf 'origin = "%s"\n' "${origin}"
			printf 'static_dir = "/opt/virtoka/current/web"\n'
			printf 'tls_cert_path = "%s"\n' "${cert}"
			printf 'tls_key_path = "%s"\n' "${key}"
		fi
			cat <<'TOML'

[metrics]
listen = "127.0.0.1:18008"

[control]
listen = "0.0.0.0:18007"
TOML
		printf 'advertise = "%s:18007"\n' "${control_host}"
		cat <<'TOML'
server_name = "virtoka-control"
ca_cert_path = "/etc/virtoka/control/ca.pem"
ca_key_path = "/etc/virtoka/control/ca.key"
server_cert_path = "/etc/virtoka/control/server.pem"
server_key_path = "/etc/virtoka/control/server.key"

[release]
bundle_root = "/opt/virtoka/current/release"
TOML
	} >"${temporary}"
	chmod 0640 "${temporary}"
	chown root:virtoka "${temporary}"
	mv -fT -- "${temporary}" "${CONFIG}"
}

release_digest() {
	local root="$1" digest
	digest="$(sha256sum -- "${root}/manifest.json" | cut -d ' ' -f1)"
	[[ "${digest}" =~ ^[0-9a-f]{64}$ ]] || die "release digest is invalid"
	printf '%s\n' "${digest}"
}

slot_path_valid() {
	[[ "$1" =~ ^/opt/virtoka/releases/[0-9a-f]{64}(-repair-[1-9][0-9]*)?$ ]]
}

current_slot() {
	local target slot
	[[ -L "${CURRENT_LINK}" ]] || die "current release link is missing"
	target="$(readlink -- "${CURRENT_LINK}")"
	[[ "${target}" =~ ^releases/[0-9a-f]{64}(-repair-[1-9][0-9]*)?$ ]] || die "current release link target is invalid"
	slot="/opt/virtoka/${target}"
	slot_path_valid "${slot}" || die "current release slot is invalid"
	[[ -d "${slot}" && ! -L "${slot}" ]] || die "current release slot is unavailable"
	printf '%s\n' "${slot}"
}

previous_slot() {
	local target slot
	[[ -L "${PREVIOUS_LINK}" ]] || die "previous release link is missing"
	target="$(readlink -- "${PREVIOUS_LINK}")"
	[[ "${target}" =~ ^releases/[0-9a-f]{64}(-repair-[1-9][0-9]*)?$ ]] || die "previous release link target is invalid"
	slot="/opt/virtoka/${target}"
	slot_path_valid "${slot}" || die "previous release slot is invalid"
	[[ -d "${slot}" && ! -L "${slot}" ]] || die "previous release slot is unavailable"
	printf '%s\n' "${slot}"
}

slot_complete() {
	local slot="$1" digest="$2" actual_digest
	slot_path_valid "${slot}" || return 1
	[[ -d "${slot}" && ! -L "${slot}" ]] || return 1
	regular_file "${slot}/panel" && regular_file "${slot}/release/manifest.json" &&
		regular_file "${slot}/web/index.html" || return 1
	actual_digest="$(sha256sum -- "${slot}/release/manifest.json" | cut -d ' ' -f1)"
	[[ "${actual_digest}" == "${digest}" ]]
}

prepare_slot() {
	local source="$1" destination="$2" panel_file="$3" web_file="$4" temporary digest
	slot_path_valid "${destination}" || die "candidate release slot path is invalid"
	[[ ! -e "${destination}" && ! -L "${destination}" ]] || die "candidate release slot already exists"
	digest="$(release_digest "${source}")"
	temporary="${destination}.preparing"
	rm -rf -- "${temporary}"
	install -d -m 0755 -o root -g root "${temporary}"
	copy_release "${source}" "${temporary}/release"
	extract_web "${source}/artifacts/${web_file}" "${temporary}/web"
	install -m 0755 -o root -g root "${source}/artifacts/${panel_file}" "${temporary}/panel"
	sync -f "${temporary}/panel"
	sync -f "${temporary}"
	mv -T -- "${temporary}" "${destination}"
	sync -f "${SLOTS_ROOT}"
	slot_complete "${destination}" "${digest}" || die "prepared release slot is incomplete"
}

switch_slot() {
	local slot="$1" temporary target
	slot_path_valid "${slot}" || die "release slot path is invalid"
	[[ -d "${slot}" && ! -L "${slot}" ]] || die "release slot is unavailable"
	target="releases/$(basename -- "${slot}")"
	temporary="/opt/virtoka/.current-$$"
	rm -f -- "${temporary}"
	ln -s -- "${target}" "${temporary}"
	mv -fT -- "${temporary}" "${CURRENT_LINK}"
	sync -f /opt/virtoka
}

set_previous_slot() {
	local slot="$1" temporary target
	slot_path_valid "${slot}" || die "previous release slot path is invalid"
	[[ -d "${slot}" && ! -L "${slot}" ]] || die "previous release slot is unavailable"
	target="releases/$(basename -- "${slot}")"
	temporary="/opt/virtoka/.previous-$$"
	rm -f -- "${temporary}"
	ln -s -- "${target}" "${temporary}"
	mv -fT -- "${temporary}" "${PREVIOUS_LINK}"
	sync -f /opt/virtoka
}

install_cli_link() {
	local temporary="${CLI_LINK}.new-$$"
	rm -f -- "${temporary}"
	ln -s -- "${BINARY}" "${temporary}"
	mv -fT -- "${temporary}" "${CLI_LINK}"
}

install_stable_updater() {
	local source="$1" next previous_next
	regular_file "${source}" || die "stable Panel updater source is unsafe"
	install -d -m 0755 -o root -g root "${UPDATER_ROOT}"
	if [[ -e "${UPDATER_ROOT}/current" || -L "${UPDATER_ROOT}/current" ]]; then
		[[ -f "${UPDATER_ROOT}/current" && ! -L "${UPDATER_ROOT}/current" &&
			"$(stat -c '%u:%g:%a' -- "${UPDATER_ROOT}/current")" == "0:0:755" ]] ||
			die "stable Panel updater is unsafe"
		if cmp -s -- "${source}" "${UPDATER_ROOT}/current"; then
			return
		fi
		previous_next="${UPDATER_ROOT}/.previous-$$"
		install -m 0755 -o root -g root "${UPDATER_ROOT}/current" "${previous_next}"
		mv -fT -- "${previous_next}" "${UPDATER_ROOT}/previous"
	fi
	next="${UPDATER_ROOT}/.current-$$"
	install -m 0755 -o root -g root "${source}" "${next}"
	mv -fT -- "${next}" "${UPDATER_ROOT}/current"
	sync -f "${UPDATER_ROOT}"
}

configure_tls() {
	local public_name="$1" choice="$2" cert_source="$3" key_source="$4" san
	install -d -m 0750 -o root -g virtoka /etc/virtoka/cert
	case "${choice}" in
	1)
		if [[ "${public_name}" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]; then
			san="IP:${public_name}"
		else
			san="DNS:${public_name}"
		fi
		openssl req -x509 -newkey rsa:3072 -sha256 -nodes -days 825 \
			-keyout /etc/virtoka/cert/cert.key -out /etc/virtoka/cert/cert.pem \
			-subj "/CN=${public_name}" -addext "subjectAltName=${san}" >/dev/null 2>&1
		;;
	2)
		install -m 0644 -o root -g virtoka "${cert_source}" /etc/virtoka/cert/cert.pem
		install -m 0640 -o root -g virtoka "${key_source}" /etc/virtoka/cert/cert.key
		;;
	*) die "invalid TLS selection" ;;
	esac
	chmod 0644 /etc/virtoka/cert/cert.pem
	chmod 0640 /etc/virtoka/cert/cert.key
	chown root:virtoka /etc/virtoka/cert/cert.pem /etc/virtoka/cert/cert.key
}

validate_admin_password() {
	local password="$1" bytes utf32_bytes
	bytes="$(printf '%s' "${password}" | wc -c)"
	[[ "${bytes}" -le 1024 ]] || die "administrator password must contain at most 1024 bytes"
	utf32_bytes="$(printf '%s' "${password}" | iconv -f UTF-8 -t UTF-32BE | wc -c)" || die "administrator password must be valid UTF-8"
	[[ "${utf32_bytes}" -ge 60 ]] || die "administrator password must contain at least 15 characters"
}

wait_ready() {
	local proxy_origin="$1" deadline=$((SECONDS + 900)) remaining request_timeout url curl_args=()
	if [[ -z "${proxy_origin}" ]]; then
		url="https://127.0.0.1:18006/health/ready"
		curl_args=(--insecure)
	else
		url="http://127.0.0.1:18006/health/ready"
		curl_args=(--header "X-Forwarded-Proto: https" --header "X-Forwarded-Host: ${proxy_origin#https://}" --header "X-Forwarded-For: 127.0.0.1")
	fi
	while ((SECONDS < deadline)); do
		remaining=$((deadline - SECONDS))
		((remaining > 0)) || return 1
		request_timeout=5
		((remaining >= request_timeout)) || request_timeout="${remaining}"
		if systemctl is-active --quiet "${SERVICE}" && curl --silent --show-error --fail \
			--connect-timeout "${request_timeout}" --max-time "${request_timeout}" \
			"${curl_args[@]}" "${url}" >/dev/null 2>&1; then
			return 0
		fi
		if systemctl is-failed --quiet "${SERVICE}"; then
			return 1
		fi
		sleep 1
	done
	return 1
}

secure_mutable_state() {
	regular_file "${KEYRING}" || die "mutable credential keyring is missing or unsafe"
	chown virtoka:virtoka "${KEYRING}"
	chmod 0640 "${KEYRING}"
	if [[ -e "${STATE_LOCK}" ]]; then
		regular_file "${STATE_LOCK}" || die "Panel state lock is not a regular file"
		chown virtoka:virtoka "${STATE_LOCK}"
		chmod 0600 "${STATE_LOCK}"
	fi
}

install_panel() (
	local overwrite=false trust="" argument root arch panel_file web_file mode choice public_name origin control_host password_choice password password_random=false initial_admin_output
	local digest slot previous_slot retired_slot="" installed candidate proxy_origin=""
	local tls_choice=1 tls_cert="" tls_key="" cert_public_key key_public_key
	local initial_install_owned=false install_lock
	exec {install_lock}>"${INSTALL_LOCK}"
	flock -n "${install_lock}" || die "another Panel installation is running"
	while [[ "$#" -gt 0 ]]; do
		argument="$1"
		shift
		case "${argument}" in
		--trust-key) [[ "$#" -gt 0 ]] || die "--trust-key requires a path"; trust="$1"; shift ;;
		--overwrite) overwrite=true ;;
		*) die "unknown install argument: ${argument}" ;;
		esac
	done
	[[ -n "${trust}" ]] || die "clean install requires --trust-key from an independent channel"
	root="$(package_root)"
	arch="$(uname -m)"
	[[ "${arch}" == "x86_64" ]] && arch="amd64"
	[[ "${arch}" == "aarch64" ]] && arch="arm64"
	[[ "${arch}" == "amd64" || "${arch}" == "arm64" ]] || die "unsupported Panel architecture"
	verify_bundle "${root}" "${trust}" "${arch}"
	panel_file="$(artifact_file "${root}" panel "${arch}")"
	web_file="$(artifact_file "${root}" web "${arch}")"
	digest="$(release_digest "${root}")"
	if [[ -e "${INSTALL_PENDING}" || -L "${INSTALL_PENDING}" ]]; then
		rollback_initial_install "${digest}"
		overwrite=false
	fi

	if [[ "${overwrite}" == true ]]; then
		if ! regular_file "${BINARY}" || ! regular_file "${CONFIG}"; then
			die "--overwrite requires an initialized Virtoka"
		fi
		secure_mutable_state
		installed="$(${BINARY} check --config "${CONFIG}")" || die "installed state is not healthy enough for repair"
		proxy_origin="$(jq -er '.proxy_origin' <<<"${installed}")"
		candidate="sha256:${digest}"
		[[ "$(jq -r '.release_digest' <<<"${installed}")" == "${candidate}" ]] ||
			die "--overwrite only repairs the exact current release; use the Panel update page for a new version"
		previous_slot="$(current_slot)"
		if [[ -e "${PREVIOUS_LINK}" || -L "${PREVIOUS_LINK}" ]]; then
			retired_slot="$(previous_slot)"
		fi
		slot="${SLOTS_ROOT}/${digest}-repair-$$"
		prepare_slot "${root}" "${slot}" "${panel_file}" "${web_file}"
		install_stable_updater "${slot}/panel"
		systemctl stop "${SERVICE}"
		switch_slot "${slot}"
		install_cli_link
		install -m 0700 -o root -g root "${root}/install.sh" "${INSTALLED_SCRIPT}"
		install -d -m 0750 -o root -g virtoka "${UPDATE_DIR}"
		install -d -m 0750 -o root -g virtoka "${UPDATE_DIR}/state"
		if [[ -e "${UPDATE_DIR}/state/transaction.json" ]]; then
			regular_file "${UPDATE_DIR}/state/transaction.json" || die "update transaction is not a regular file"
			chown root:virtoka "${UPDATE_DIR}/state/transaction.json"
			chmod 0640 "${UPDATE_DIR}/state/transaction.json"
		fi
		install -d -m 0750 -o root -g virtoka "${UPDATE_DIR}/staging"
		install_unit
		systemctl daemon-reload
		systemctl enable "${SERVICE}" >/dev/null
		systemctl enable --now "${UPDATE_WATCH}" >/dev/null
		if ! systemctl restart "${SERVICE}" || ! wait_ready "${proxy_origin}"; then
			systemctl stop "${SERVICE}" >/dev/null 2>&1 || true
			switch_slot "${previous_slot}"
			if ! systemctl restart "${SERVICE}"; then
				die "previous immutable slot was restored but the Panel service failed to start"
			fi
			rm -rf -- "${slot}"
			die "repaired Panel did not become ready; previous immutable slot was restored"
		fi
		set_previous_slot "${previous_slot}"
		if [[ -n "${retired_slot}" && "${retired_slot}" != "${previous_slot}" && "${retired_slot}" != "${slot}" ]]; then
			slot_path_valid "${retired_slot}" || die "retired release slot path is invalid"
			[[ -d "${retired_slot}" && ! -L "${retired_slot}" ]] || die "retired release slot is unavailable"
			rm -rf -- "${retired_slot}"
		fi
		printf 'Virtoka repair completed.\n'
		return
	fi

	[[ ! -e "${CONFIG}" && ! -e "${DATABASE_PASSWORD}" && ! -e "${DATABASE_ADMIN_PASSWORD}" && ! -e "${KEYRING}" &&
		! -e "${STATE_LOCK}" &&
		! -e "${CURRENT_LINK}" && ! -L "${CURRENT_LINK}" && ! -e "${PREVIOUS_LINK}" && ! -L "${PREVIOUS_LINK}" &&
		! -e "${UPDATER_ROOT}" && ! -L "${UPDATER_ROOT}" &&
		! -e "${CLI_LINK}" && ! -L "${CLI_LINK}" ]] ||
		die "existing installation state detected; inspect it before retrying; --overwrite only repairs an initialized installation of the exact same release"
	slot="${SLOTS_ROOT}/${digest}"
	[[ ! -e "${slot}" && ! -L "${slot}" && ! -e "${slot}.preparing" && ! -L "${slot}.preparing" ]] ||
		die "initial installation slot already exists"
	for argument in "${CONTROL_DIR}/ca.pem" "${CONTROL_DIR}/ca.key" "${CONTROL_DIR}/server.pem" "${CONTROL_DIR}/server.key" \
		/etc/virtoka/cert/cert.pem /etc/virtoka/cert/cert.key; do
		[[ ! -e "${argument}" && ! -L "${argument}" ]] || die "existing identity file detected: ${argument}"
	done
	# Invoked by the EXIT trap while installation still owns initialization.
	# shellcheck disable=SC2329
	cleanup_initial_install() {
		local status="$?"
		trap - EXIT
		if [[ "${status}" -ne 0 && "${initial_install_owned}" == true && -e "${INSTALL_PENDING}" ]]; then
			rollback_initial_install "${digest}"
		fi
		exit "${status}"
	}
	trap cleanup_initial_install EXIT
	printf 'Listen mode:\n  1) 127.0.0.1 HTTP behind an explicit trusted HTTPS proxy\n  2) 0.0.0.0 direct HTTPS (default)\n'
	read -r -p 'Select [2]: ' choice
	choice="${choice:-2}"
	case "${choice}" in
	1)
		mode="proxy"
		read -r -p 'Public HTTPS origin (for example https://panel.example): ' origin
		[[ "${origin}" =~ ^https://([a-zA-Z0-9][a-zA-Z0-9.-]*|\[[0-9a-fA-F:]+\])(:([0-9]{1,5}))?$ ]] || die "public origin must be one exact HTTPS origin"
		if [[ -n "${BASH_REMATCH[3]}" ]]; then
			[[ "$((10#${BASH_REMATCH[3]}))" -ge 1 && "$((10#${BASH_REMATCH[3]}))" -le 65535 ]] || die "public origin port is invalid"
		fi
		proxy_origin="${origin}"
		;;
	2)
		mode="direct"
		read -r -p 'Browser IPv4 address or DNS name: ' public_name
		[[ "${public_name}" =~ ^[a-zA-Z0-9]([a-zA-Z0-9.-]{0,251}[a-zA-Z0-9])?$ ]] || die "public name is invalid"
		origin="https://${public_name}:18006"
		;;
	*) die "invalid listen mode" ;;
	esac
	if [[ "${mode}" == "direct" ]]; then
		printf 'TLS certificate:\n  1) Generate a self-signed certificate (default)\n  2) Copy an existing certificate and key\n'
		read -r -p 'Select [1]: ' tls_choice
		tls_choice="${tls_choice:-1}"
		case "${tls_choice}" in
		1) ;;
		2)
			read -r -p 'Absolute certificate path: ' tls_cert
			read -r -p 'Absolute private key path: ' tls_key
			if ! clean_absolute "${tls_cert}" || ! clean_absolute "${tls_key}"; then
				die "TLS paths must be absolute"
			fi
			if ! regular_file "${tls_cert}" || ! regular_file "${tls_key}"; then
				die "TLS files are invalid"
			fi
			openssl x509 -in "${tls_cert}" -noout >/dev/null 2>&1 || die "TLS certificate is invalid"
			openssl pkey -in "${tls_key}" -passin pass: -noout >/dev/null 2>&1 || die "TLS private key must be valid and unencrypted"
			cert_public_key="$(openssl x509 -in "${tls_cert}" -pubkey -noout | openssl pkey -pubin -outform DER | sha256sum)"
			key_public_key="$(openssl pkey -in "${tls_key}" -passin pass: -pubout -outform DER | sha256sum)"
			[[ "${cert_public_key}" == "${key_public_key}" ]] || die "TLS certificate and private key do not match"
			;;
		*) die "invalid TLS selection" ;;
		esac
	fi
	if [[ "${mode}" == "direct" ]]; then
		read -r -p "Node control IPv4 address or DNS name [${public_name}]: " control_host
		control_host="${control_host:-${public_name}}"
	else
		read -r -p 'Node control IPv4 address or DNS name: ' control_host
	fi
	[[ "${control_host}" =~ ^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$ ]] || die "Node control address is invalid"

	printf 'Administrator password:\n  1) Enter a password\n  2) Generate a random password (default)\n'
	read -r -p 'Select [2]: ' password_choice
	password_choice="${password_choice:-2}"
	case "${password_choice}" in
	1)
		read -r -s -p 'Password: ' password; printf '\n'
		local confirmation
		read -r -s -p 'Confirm password: ' confirmation; printf '\n'
		[[ "${password}" == "${confirmation}" ]] || die "password confirmation differs"
		unset confirmation
		;;
	2)
		password="$(openssl rand -base64 24 | tr -d '\n')"
		password_random=true
		;;
	*) die "invalid password selection" ;;
	esac
	validate_admin_password "${password}"

	# All interactive input is validated before creating installation state.
	database_cluster "$(jq -er '.database_runtime.postgresql_major' "${root}/manifest.json")" >/dev/null
	if ! getent group virtoka >/dev/null; then groupadd --system virtoka; fi
	if ! id -u virtoka >/dev/null 2>&1; then
		useradd --system --gid virtoka --home-dir /var/lib/virtoka --shell /usr/sbin/nologin virtoka
	fi
	install -d -m 0750 -o root -g virtoka /etc/virtoka
	install -d -m 0750 -o root -g virtoka "${CONTROL_DIR}"
	install -d -m 0700 -o virtoka -g virtoka "${STATE_DIR}"
	install -d -m 0750 -o root -g virtoka "${UPDATE_DIR}"
	install -d -m 0750 -o root -g virtoka "${UPDATE_DIR}/state"
	install -d -m 0750 -o root -g virtoka "${UPDATE_DIR}/staging"
	install_database_packages "${root}"
	provision_database "${digest}"
	install -d -m 0755 -o root -g root /opt/virtoka "${SLOTS_ROOT}"
	if [[ "${mode}" == "direct" ]]; then
		configure_tls "${public_name}" "${tls_choice}" "${tls_cert}" "${tls_key}"
	fi
	prepare_slot "${root}" "${slot}" "${panel_file}" "${web_file}"
	switch_slot "${slot}"
	render_config "${mode}" "${origin}" /etc/virtoka/cert/cert.pem /etc/virtoka/cert/cert.key "${control_host}"

	"${BINARY}" init --config "${CONFIG}" --database-admin-user "${DATABASE_ADMIN_USER}" \
		--database-admin-password-file "${DATABASE_ADMIN_PASSWORD}" >"${STATE_DIR}/install-init.json"
	chown virtoka:virtoka "${KEYRING}" "${STATE_LOCK}"
	chmod 0640 "${KEYRING}"
	chmod 0600 "${STATE_LOCK}"
	chown root:virtoka "${CONTROL_DIR}" "${CONTROL_DIR}"/*
	chmod 0770 "${CONTROL_DIR}"
	chmod 0644 "${CONTROL_DIR}/ca.pem" "${CONTROL_DIR}/server.pem"
	chmod 0640 "${CONTROL_DIR}/ca.key" "${CONTROL_DIR}/server.key"
	initial_admin_output="${STATE_DIR}/initial-admin.json"
	printf '%s\n' "${password}" | runuser -u virtoka -- "${BINARY}" create-initial-admin --config "${CONFIG}" >"${initial_admin_output}"
	chmod 0600 "${initial_admin_output}"
	chown root:root "${initial_admin_output}"
	if [[ "${password_random}" == true ]]; then
		printf 'Administrator password: %s\n' "${password}"
	else
		printf 'Administrator password: the password entered during installation.\n'
	fi
	unset password
	rm -f -- "${INSTALL_PENDING}"
	sync -f "$(dirname -- "${INSTALL_PENDING}")"
	trap - EXIT
	install_stable_updater "${slot}/panel"
	install_cli_link
	install -d -m 0700 -o root -g root /usr/local/libexec/virtoka
	install -m 0700 -o root -g root "${root}/install.sh" "${INSTALLED_SCRIPT}"
	install_unit

	systemctl daemon-reload
	systemctl enable "${SERVICE}" >/dev/null
	systemctl enable --now "${UPDATE_WATCH}" >/dev/null
	systemctl restart "${SERVICE}"
	if ! wait_ready "${proxy_origin}"; then
		journalctl -u "${SERVICE}" -n 40 --no-pager >&2 || true
		die "Panel did not become ready"
	fi
	printf '\nVirtoka %s installed.\n' "$(jq -r '.product_version' "${RELEASE_ROOT}/manifest.json")"
	printf 'Address: %s\nAdministrator email: admin@admin.admin\n' "${origin}"
	printf 'Administrator account:\n'
	cat -- "${initial_admin_output}"
	printf 'MFA: configure it or explicitly continue without it at first sign-in.\n'
	rm -f -- "${initial_admin_output}" "${STATE_DIR}/install-init.json"
	printf 'Control: HTTPS and Node gRPC/mTLS active\nNode control endpoint: %s:18007/TCP\nSSH/Node/Meter: no Host is assumed enrolled by the installer\n' "${control_host}"
)


uninstall_panel() {
	local orphaned=false destructive=false confirmed=false backup="" argument result enrolled matching
	local -a preflight
	while [[ "$#" -gt 0 ]]; do
		argument="$1"; shift
		case "${argument}" in
		--backup) [[ "$#" -gt 0 ]] || die "--backup requires an absolute archive path"; backup="$1"; shift ;;
		--confirm-orphan-hosts) orphaned=true ;;
		--destructive) destructive=true ;;
		--confirm-destroy-state) confirmed=true ;;
		*) die "unknown uninstall-panel argument: ${argument}" ;;
		esac
		done
	if [[ "${destructive}" == true && "${confirmed}" != true ]]; then
		die "--destructive requires --confirm-destroy-state"
	fi
	systemctl disable --now "${UPDATE_WATCH}" >/dev/null 2>&1 || true
	systemctl stop "${UPDATE_SERVICE}" >/dev/null 2>&1 || true
	systemctl stop "${SERVICE}" >/dev/null 2>&1 || true
	preflight=("${BINARY}" uninstall-check --config "${CONFIG}")
	[[ -z "${backup}" ]] || preflight+=(--backup "${backup}")
	result="$("${preflight[@]}")" || die "Panel uninstall preflight failed"
	enrolled="$(jq -er '.enrolled_hosts' <<<"${result}")" || die "Panel uninstall preflight returned invalid data"
	matching="$(jq -er '.matching_backup | select(type == "boolean") | tostring' <<<"${result}")" || die "Panel uninstall preflight returned invalid data"
	if (( enrolled > 0 )); then
		[[ "${matching}" == true ]] || die "${enrolled} enrolled Host(s) require a matching encrypted backup before orphaning"
		[[ "${orphaned}" == true ]] || die "confirm orphaning ${enrolled} enrolled Host(s) with --confirm-orphan-hosts"
	fi
	systemctl disable "${SERVICE}" "${UPDATE_SERVICE}" >/dev/null 2>&1 || true
	rm -f -- "${UNIT}" "${UPDATE_UNIT}" "${UPDATE_WATCH_UNIT}" "${CLI_LINK}"
	systemctl daemon-reload
	if [[ "${destructive}" == true ]]; then
		destroy_panel_database
		rm -f -- "${DATABASE_APT_PIN}"
		rm -rf -- /etc/virtoka /var/lib/virtoka /var/lib/virtoka-update /opt/virtoka /usr/local/libexec/virtoka
		printf 'Panel database, database roles, database package pin, config, credential keyring, TLS files, releases and update journals were permanently removed.\n'
	else
		printf 'Panel service and binary removed; /etc/virtoka, /var/lib/virtoka, /var/lib/virtoka-update and /opt/virtoka were preserved.\n'
	fi
}

uninstall_node() {
	local coordinated=false destructive=false confirmed=false argument
	while [[ "$#" -gt 0 ]]; do
		argument="$1"; shift
		case "${argument}" in
		--confirm-coordinated-remove) coordinated=true ;;
		--destructive) destructive=true ;;
		--confirm-destroy-state) confirmed=true ;;
		*) die "unknown uninstall-node argument: ${argument}" ;;
		esac
	done
	[[ "${coordinated}" == true ]] || die "Node uninstall is only legal after the Panel remove Operation completes"
	if [[ "${destructive}" == true && "${confirmed}" != true ]]; then
		die "--destructive requires --confirm-destroy-state"
	fi
	if [[ -f /etc/systemd/system/virtoka-node-guests.service ]]; then
		/opt/virtoka-node/current/virtoka-node-cli shutdown-guests --disable || die "could not disarm Guest shutdown service"
	fi
	if [[ "$(systemctl show -p LoadState --value virtoka-node.service)" != not-found ]]; then
		systemctl disable --now virtoka-node.service || die "could not disable and stop virtoka-node.service"
	fi
	[[ "$(systemctl show -p ActiveState --value virtoka-node.service)" == inactive ]] ||
		die "could not confirm virtoka-node.service is stopped"
	rm -f -- /etc/systemd/system/virtoka-node.service
	if [[ -e /usr/local/sbin/virtoka-node-cli || -L /usr/local/sbin/virtoka-node-cli ]]; then
		[[ -L /usr/local/sbin/virtoka-node-cli &&
			"$(readlink -- /usr/local/sbin/virtoka-node-cli)" == "/opt/virtoka-node/current/virtoka-node-cli" ]] ||
			die "virtoka-node-cli command is not managed by this installation"
		rm -f -- /usr/local/sbin/virtoka-node-cli
	fi
	systemctl daemon-reload
	if [[ "${destructive}" == true ]]; then
		rm -rf -- /etc/virtoka-node /var/lib/virtoka-node /opt/virtoka-node /run/virtoka-node
		printf 'Node identity, Operation journal, Meter SQLite and releases were permanently removed.\n'
	else
		printf 'Node service removed; identity, journal, Meter SQLite and releases were preserved.\n'
	fi
}

main() {
	require_root
	require_commands openssl sha256sum jq tar systemctl install stat curl sync runuser cmp sed grep readlink iconv wc flock
	[[ "$#" -gt 0 ]] || { usage; exit 2; }
	case "$1" in
	install) shift; install_panel "$@" ;;
	uninstall-panel) shift; uninstall_panel "$@" ;;
	uninstall-node) shift; uninstall_node "$@" ;;
	-h|--help) usage ;;
	*) usage; die "unknown command: $1" ;;
	esac
}

main "$@"
