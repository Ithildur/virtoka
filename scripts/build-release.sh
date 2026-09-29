#!/usr/bin/env bash
set -euo pipefail

die() {
	printf 'release build: %s\n' "$*" >&2
	exit 1
}

repo="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
output=""
version=""
node_version=""
signing_key=""
trust_key=""
panel_arch="amd64"
node_arches="amd64"

while [[ "$#" -gt 0 ]]; do
	case "$1" in
	--output) [[ "$#" -ge 2 ]] || die "--output requires a directory"; output="$2"; shift 2 ;;
	--version) [[ "$#" -ge 2 ]] || die "--version requires a value"; version="$2"; shift 2 ;;
	--node-version) [[ "$#" -ge 2 ]] || die "--node-version requires a value"; node_version="$2"; shift 2 ;;
	--signing-key) [[ "$#" -ge 2 ]] || die "--signing-key requires a path"; signing_key="$2"; shift 2 ;;
	--trust-key) [[ "$#" -ge 2 ]] || die "--trust-key requires a path"; trust_key="$2"; shift 2 ;;
	--panel-arch) [[ "$#" -ge 2 ]] || die "--panel-arch requires a value"; panel_arch="$2"; shift 2 ;;
	--node-arches) [[ "$#" -ge 2 ]] || die "--node-arches requires a comma-separated value"; node_arches="$2"; shift 2 ;;
	*) die "unknown argument $1" ;;
	esac
done

[[ "${output}" == /* && "${output}" != "/" ]] || die "--output must be an absolute directory"
[[ "${signing_key}" == /* && "${trust_key}" == /* ]] || die "signing and trust key paths must be absolute"
[[ "${panel_arch}" == "amd64" || "${panel_arch}" == "arm64" ]] || die "unsupported Panel architecture"
host_arch="$(go env GOARCH)"
[[ "${host_arch}" == "${panel_arch}" ]] || die "Panel CGO build requires a clean builder matching --panel-arch"
IFS=',' read -r -a architectures <<<"${node_arches}"
for architecture in "${architectures[@]}"; do
	[[ "${architecture}" == "amd64" || "${architecture}" == "arm64" ]] || die "unsupported Node architecture ${architecture}"
done
[[ ",${node_arches}," == *,amd64,* ]] || die "--node-arches must include amd64"
[[ ",${node_arches}," == *,"${panel_arch}",* ]] || die "--node-arches must include the Panel architecture ${panel_arch}"
[[ -z "$(git -C "${repo}" status --porcelain=v1)" ]] || die "official release requires a clean tracked worktree"

if [[ -z "${version}" && "${GITHUB_REF_TYPE:-}" == "tag" && -n "${GITHUB_REF_NAME:-}" ]]; then
	version="${GITHUB_REF_NAME}"
fi
if [[ -z "${version}" ]]; then
	mapfile -t release_tags < <(git -C "${repo}" tag --points-at HEAD | sed '/^$/d')
	[[ "${#release_tags[@]}" -eq 1 ]] || die "--version is required unless HEAD has exactly one release tag"
	version="${release_tags[0]}"
fi
go -C "${repo}" run ./cmd/releasever validate "${version}" || die "release version must be strict SemVer without a v prefix"
[[ -n "${node_version}" ]] || node_version="${version}"
go -C "${repo}" run ./cmd/releasever validate "${node_version}" || die "Node version must be strict SemVer without a v prefix"
schema="$(sed -n 's/^const CurrentVersion int64 = \([0-9][0-9]*\)$/\1/p' "${repo}/db/migrations.go")"
runtime_source="${repo}/internal/release/manifest.go"
postgresql_major="$(sed -n 's/^[[:space:]]*DatabasePostgreSQLMajor[[:space:]]*=[[:space:]]*"\([^"]*\)"$/\1/p' "${runtime_source}")"
postgresql_version="$(sed -n 's/^[[:space:]]*DatabasePostgreSQLVersion[[:space:]]*=[[:space:]]*"\([^"]*\)"$/\1/p' "${runtime_source}")"
timescale_version="$(sed -n 's/^[[:space:]]*DatabaseTimescaleVersion[[:space:]]*=[[:space:]]*"\([^"]*\)"$/\1/p' "${runtime_source}")"
timescale_major="${timescale_version%%.*}"
[[ -n "${version}" && -n "${schema}" && "${postgresql_major}" =~ ^[0-9]+$ &&
	"${postgresql_version}" =~ ^${postgresql_major}\.[0-9]+$ &&
	"${timescale_version}" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] ||
	die "cannot determine product, schema, or database runtime version"
source_date_epoch="$(git -C "${repo}" log -1 --format=%ct)"
source_commit="$(git -C "${repo}" rev-parse HEAD)"
source_created="$(date -u -d "@${source_date_epoch}" '+%Y-%m-%dT%H:%M:%SZ')"
export SOURCE_DATE_EPOCH="${source_date_epoch}"

if [[ -z "${HEROUI_AUTH_TOKEN:-}" && -f /root/.config/heroui-pro/env ]]; then
	set +x
	# shellcheck disable=SC1091
	source /root/.config/heroui-pro/env
fi
[[ -n "${HEROUI_AUTH_TOKEN:-}" ]] || die "HEROUI_AUTH_TOKEN is required without being written to the build output"
export HEROUI_AUTH_TOKEN

BUN_TMPDIR=/tmp BUN_INSTALL=/tmp/bun-install "${repo}/scripts/release-gate.sh"

work="$(mktemp -d)"
trap 'rm -rf -- "${work}"' EXIT
bundle="${work}/virtoka-${version}-linux-${panel_arch}"
install -d -m 0755 "${bundle}/artifacts"

(
	cd "${repo}/web"
	bun run build
)
tar --sort=name --mtime="@${SOURCE_DATE_EPOCH}" --owner=0 --group=0 --numeric-owner \
	-C "${repo}/web/dist" -cf "${bundle}/artifacts/web.tar" .

"${repo}/scripts/build-third-party-notices.sh" "${work}/third-party-notices" \
	"${postgresql_version}" "${timescale_version}"
tar --sort=name --mtime="@${SOURCE_DATE_EPOCH}" --owner=0 --group=0 --numeric-owner \
	-C "${work}/third-party-notices" -cf "${bundle}/artifacts/third-party-notices.tar" .

go_flags=(-trimpath -buildvcs=false)
panel_ld_flags="-s -w -buildid= -X github.com/Ithildur/virtoka/internal/version.Current=${version} -X github.com/Ithildur/virtoka/internal/version.BundledNode=${node_version}"
node_ld_flags="-s -w -buildid= -X github.com/Ithildur/virtoka/internal/version.Current=${node_version}"
(
	cd "${repo}"
	CGO_ENABLED=1 GOOS=linux GOARCH="${panel_arch}" go build "${go_flags[@]}" -ldflags "${panel_ld_flags}" \
		-o "${bundle}/artifacts/virtoka-linux-${panel_arch}" ./cmd/virtoka
	for architecture in "${architectures[@]}"; do
		CGO_ENABLED=0 GOOS=linux GOARCH="${architecture}" go build "${go_flags[@]}" \
			-ldflags "${node_ld_flags}" \
			-o "${bundle}/artifacts/virtoka-node-pve-linux-${architecture}" ./cmd/virtoka-node
		CGO_ENABLED=0 GOOS=linux GOARCH="${architecture}" go build -tags native_qemu "${go_flags[@]}" \
			-ldflags "${node_ld_flags}" \
			-o "${bundle}/artifacts/virtoka-node-native_qemu-linux-${architecture}" ./cmd/virtoka-node
	done
	go build "${go_flags[@]}" -o "${work}/virtoka-release" ./cmd/virtoka-release
)

install -m 0755 "${repo}/install.sh" "${bundle}/install.sh"
install -m 0755 "${repo}/deploy/node-installer.sh" "${bundle}/artifacts/node-installer.sh"
sbom_name="virtoka-artifacts-${version}-linux-${panel_arch}"
sbom_namespace="https://github.com/Ithildur/virtoka/releases/spdx/${version}/${source_commit}/${panel_arch}"
syft "dir:${bundle}/artifacts" --base-path "${bundle}/artifacts" \
	--source-name "${sbom_name}" --source-version "${version}" \
	-o "spdx-json=${work}/sbom.raw.json"
jq --arg name "${sbom_name}" --arg namespace "${sbom_namespace}" --arg created "${source_created}" \
	--arg postgresql_major "${postgresql_major}" --arg postgresql "${postgresql_version}" \
	--arg timescale_major "${timescale_major}" --arg timescale "${timescale_version}" '
	(.documentDescribes[0]) as $root |
	.name = $name |
	.documentNamespace = $namespace |
	.creationInfo.created = $created |
	.packages = ((.packages // []) + [
		{
			"SPDXID": ("SPDXRef-Runtime-PostgreSQL-" + $postgresql_major),
			"name": "PostgreSQL",
			"versionInfo": $postgresql,
			"supplier": "Organization: PostgreSQL Global Development Group",
			"downloadLocation": "https://apt.postgresql.org/pub/repos/apt",
			"filesAnalyzed": false,
			"licenseConcluded": "NOASSERTION",
			"licenseDeclared": "PostgreSQL",
			"copyrightText": "NOASSERTION",
			"comment": "Required runtime package installed by the signed self-hosted installer."
		},
		{
			"SPDXID": ("SPDXRef-Runtime-TimescaleDB-" + $timescale_major),
			"name": "TimescaleDB",
			"versionInfo": $timescale,
			"supplier": "Organization: Timescale, Inc.",
			"downloadLocation": "https://packagecloud.io/timescale/timescaledb",
			"filesAnalyzed": false,
			"licenseConcluded": "NOASSERTION",
			"licenseDeclared": "NOASSERTION",
			"licenseComments": "Mixed Apache-2.0 and Timescale License distribution; current license URLs are shipped in third-party notices.",
			"copyrightText": "NOASSERTION",
			"comment": ("Required self-hosted runtime extension; new installations resolve the exact " + $timescale + " package for PostgreSQL " + $postgresql + ".")
		}
	]) |
	.relationships = ((.relationships // []) + [
		{"spdxElementId": $root, "relatedSpdxElement": ("SPDXRef-Runtime-PostgreSQL-" + $postgresql_major), "relationshipType": "DEPENDS_ON"},
		{"spdxElementId": $root, "relatedSpdxElement": ("SPDXRef-Runtime-TimescaleDB-" + $timescale_major), "relationshipType": "DEPENDS_ON"}
	])' \
	"${work}/sbom.raw.json" >"${work}/sbom.spdx.json"
install -m 0644 "${work}/sbom.spdx.json" "${bundle}/artifacts/sbom.spdx.json"

"${work}/virtoka-release" --bundle "${bundle}" \
	--version "${version}" --schema "${schema}" --panel-arch "${panel_arch}" \
	--node-version "${node_version}" \
	--signing-key "${signing_key}" --trust-key "${trust_key}" >"${work}/release.txt"

mkdir -p -- "${output}"
archive="${output}/virtoka-${version}-linux-${panel_arch}.tar.gz"
[[ ! -e "${archive}" ]] || die "output archive already exists"
tar --sort=name --mtime="@${SOURCE_DATE_EPOCH}" --owner=0 --group=0 --numeric-owner \
	-C "${work}" -cf - "$(basename -- "${bundle}")" | gzip -n >"${archive}"
(cd -- "${output}" && sha256sum -- "$(basename -- "${archive}")" >"$(basename -- "${archive}").sha256")
printf '%s\n' "${archive}"
