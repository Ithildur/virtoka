#!/usr/bin/env bash
set -euo pipefail

repo="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
readonly repo
readonly destination="${1:-}"
readonly postgresql_version="${2:-}"
readonly timescale_version="${3:-}"

die() {
	printf 'third-party notices: %s\n' "$*" >&2
	exit 1
}

[[ "${destination}" == /* && "${destination}" != "/" && ! -e "${destination}" ]] ||
	die "destination must be a new absolute path"
[[ "${postgresql_version}" =~ ^[0-9]+\.[0-9]+$ && "${timescale_version}" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] ||
	die "PostgreSQL and TimescaleDB versions are required"
web_inventory="$(mktemp -d /tmp/virtoka-web-notices.XXXXXX)"
cleanup() {
	if [[ "${web_inventory}" == /tmp/virtoka-web-notices.* && -d "${web_inventory}" && ! -L "${web_inventory}" ]]; then
		rm -rf -- "${web_inventory}"
	fi
}
trap cleanup EXIT
install -m 0644 "${repo}/web/package.json" "${repo}/web/bun.lock" "${web_inventory}/"
(
	cd "${web_inventory}"
	BUN_TMPDIR=/tmp BUN_INSTALL=/tmp/bun-install bun install --production --frozen-lockfile >/dev/null
)
web_modules="${web_inventory}/node_modules"
VIRTOKA_WEB_MODULES="${web_modules}" "${repo}/scripts/check-web-licenses.sh"

install -d -m 0755 "${destination}/virtoka" "${destination}/go" "${destination}/web" "${destination}/system"
install -m 0644 "${repo}/LICENSE" "${repo}/LICENSING.md" "${destination}/virtoka/"
summary="${destination}/PACKAGES.tsv"
printf 'ecosystem\tpackage\tversion\tdeclared_license\n' >"${summary}"

copy_notices() {
	local source="$1" target="$2" found=false file
	local -a candidates
	candidates=("${source}"/{LICENSE,LICENSE.*,License,License.*,license,license.*,LICENCE,LICENCE.*,Licence,Licence.*,COPYING,COPYING.*,Copying,Copying.*,NOTICE,NOTICE.*,Notice,Notice.*})
	for file in "${candidates[@]}"; do
		[[ -f "${file}" && ! -L "${file}" ]] || continue
		install -m 0644 "${file}" "${target}/$(basename -- "${file}")"
		found=true
	done
	# c2sp.org/CCTV modules publish the module license in internal/LICENSE.
	# Keep this explicit instead of recursively collecting unrelated vendored notices.
	if [[ "${found}" == false && -f "${source}/internal/LICENSE" && ! -L "${source}/internal/LICENSE" ]]; then
		install -m 0644 "${source}/internal/LICENSE" "${target}/internal-LICENSE"
		found=true
	fi
	[[ "${found}" == true ]]
}

go -C "${repo}" list -m -json all | jq -rs -r '
	.[] | select(.Main != true and .Dir != null) | [.Path,.Version,.Dir] | @tsv' |
	LC_ALL=C sort >"${web_inventory}/go-modules.tsv"

while IFS=$'\t' read -r path version directory; do
	name="${path//@/__at__}"
	name="${name//\//__}"
	target="${destination}/go/${name}@${version}"
	install -d -m 0755 "${target}"
	copy_notices "${directory}" "${target}" || die "Go module ${path}@${version} has no distributable notice"
	printf 'go\t%s\t%s\tsee copied license files\n' "${path}" "${version}" >>"${summary}"
done <"${web_inventory}/go-modules.tsv"

for required in github.com/Ithildur/EiluneKit github.com/jackc/pgx/v5 \
	github.com/pressly/goose/v3 gorm.io/gorm; do
	awk -F '\t' -v package="${required}" '$1 == "go" && $2 == package { found = 1 } END { exit !found }' \
		"${summary}" || die "required database dependency ${required} is absent from notices"
done

install -m 0644 "${repo}/deploy/licenses/PostgreSQL-LICENSE.txt" "${destination}/system/PostgreSQL-LICENSE.txt"
install -m 0644 "${repo}/deploy/licenses/TimescaleDB-NOTICE.txt" "${destination}/system/TimescaleDB-NOTICE.txt"
printf 'system\tPostgreSQL\t%s\tPostgreSQL License\n' "${postgresql_version}" >>"${summary}"
printf 'system\tTimescaleDB\t%s\tApache-2.0 and Timescale License\n' "${timescale_version}" >>"${summary}"

shopt -s nullglob
packages=("${web_modules}"/* "${web_modules}"/@*/*)
for package in "${packages[@]}"; do
	[[ -f "${package}/package.json" ]] || continue
	name="$(jq -er '.name' "${package}/package.json")"
	version="$(jq -er '.version' "${package}/package.json")"
	license="$(jq -r '.license // "see packaged license"' "${package}/package.json")"
	# The HeroUI CLI is a build-time downloader/auth helper and is never part of
	# Web dist. The licensed React package itself is included below.
	[[ "${name}" != "heroui-pro" ]] || continue
	path_name="${name//@/__at__}"
	path_name="${path_name//\//__}"
	target="${destination}/web/${path_name}@${version}"
	install -d -m 0755 "${target}"
	copy_notices "${package}" "${target}" || true
	printf 'web\t%s\t%s\t%s\n' "${name}" "${version}" "${license}" >>"${summary}"
done

LC_ALL=C sort -t $'\t' -k1,1 -k2,2 -k3,3 "${summary}" -o "${summary}"
printf '%s\n' 'See virtoka/ for the Virtoka license and licensing options.' \
	'PACKAGES.tsv lists third-party packages. Their notices are in go/, web/ and system/.' \
	>"${destination}/README.txt"
