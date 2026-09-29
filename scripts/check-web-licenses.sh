#!/usr/bin/env bash
set -euo pipefail

repo="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
readonly repo
readonly installed_modules="${repo}/web/node_modules"
modules="${VIRTOKA_WEB_MODULES:-}"
inventory_root=""

die() {
	printf 'web license gate: %s\n' "$*" >&2
	exit 1
}

[[ -d "${installed_modules}" ]] || die "web dependencies are not installed"

cli="${installed_modules}/heroui-pro"
[[ -f "${cli}/package.json" && ! -L "${cli}" ]] || die "HeroUI Pro build tool is not installed"
[[ "$(jq -r '.name + ":" + (.license // "")' "${cli}/package.json")" == "heroui-pro:UNLICENSED" ]] ||
	die "HeroUI Pro build tool license boundary changed"
cli_version="$(jq -er '.version | select(type == "string" and length > 0)' "${cli}/package.json")" ||
	die "HeroUI Pro build tool version is invalid"
readonly cli_version
[[ -n "${HEROUI_AUTH_TOKEN:-}" ]] || die "HeroUI Pro build tool requires an active build credential"
jq -e '.trustedDependencies | index("heroui-pro") != null' "${repo}/web/package.json" >/dev/null ||
	die "HeroUI Pro build tool is not explicitly trusted"
jq -e '((.dependencies // {}) + (.devDependencies // {})) | has("heroui-pro") | not' "${repo}/web/package.json" >/dev/null ||
	die "unlicensed HeroUI CLI must not be an application dependency"

cleanup() {
	if [[ -n "${inventory_root}" && "${inventory_root}" == /tmp/virtoka-web-runtime.* &&
		-d "${inventory_root}" && ! -L "${inventory_root}" ]]; then
		rm -rf -- "${inventory_root}"
	fi
}
trap cleanup EXIT

if [[ -z "${modules}" ]]; then
	inventory_root="$(mktemp -d /tmp/virtoka-web-runtime.XXXXXX)"
	install -m 0644 "${repo}/web/package.json" "${repo}/web/bun.lock" "${inventory_root}/"
	(
		cd "${inventory_root}"
		BUN_TMPDIR=/tmp BUN_INSTALL=/tmp/bun-install bun install --production --frozen-lockfile >/dev/null
	)
	modules="${inventory_root}/node_modules"
fi
[[ "${modules}" == /* && "${modules}" != "/" && -d "${modules}" && ! -L "${modules}" ]] ||
	die "production web dependency inventory is invalid"

shopt -s nullglob
packages=("${modules}"/* "${modules}"/@*/*)
checked=0
found_pro=false
for package in "${packages[@]}"; do
	[[ -f "${package}/package.json" ]] || continue
	name="$(jq -er '.name | select(type == "string" and length > 0)' "${package}/package.json")" ||
		die "package metadata is invalid: ${package}"
	version="$(jq -er '.version | select(type == "string" and length > 0)' "${package}/package.json")" ||
		die "package version is invalid: ${name}"
	license="$(jq -r '.license // "MISSING"' "${package}/package.json")"
	case "${license}" in
	0BSD|Apache-2.0|BSD-2-Clause|BSD-3-Clause|BlueOak-1.0.0|EPL-2.0|ISC|MIT|MPL-2.0|Unlicense) ;;
	'MIT AND ISC'|'MIT AND ISC AND BSD-3-Clause'|'(MPL-2.0 OR Apache-2.0)') ;;
	MISSING)
		[[ "${name}" == "khroma" && "${version}" == "2.1.0" && -f "${package}/license" ]] ||
			die "package ${name}@${version} has no declared license"
		grep -Fq 'The MIT License (MIT)' "${package}/license" ||
			die "khroma license text differs from its reviewed MIT license"
		;;
	'SEE LICENSE IN LICENSE')
		[[ "${name}" == "@heroui-pro/react" && -f "${package}/LICENSE" ]] ||
			die "unreviewed custom license: ${name}@${version}"
		[[ -n "${HEROUI_AUTH_TOKEN:-}" ]] || die "HeroUI Pro dependency requires an active build credential"
		grep -Fq 'permits building, publishing, and distributing' "${package}/LICENSE" ||
			die "HeroUI Pro license grant differs from the reviewed contract"
		found_pro=true
		;;
	UNLICENSED)
		# Bun's production closure contains the authenticated downloader used by
		# @heroui-pro/react. It is validated above but is not shipped in web.tar.
		[[ "${name}" == "heroui-pro" && "${version}" == "${cli_version}" ]] ||
			die "unlicensed runtime dependency: ${name}@${version}"
		continue
		;;
	*) die "license ${license} for ${name}@${version} is outside the reviewed distribution policy" ;;
	esac
	checked=$((checked + 1))
done

(( checked >= 100 )) || die "dependency inventory is unexpectedly incomplete"
[[ "${found_pro}" == true ]] || die "HeroUI Pro runtime license boundary is incomplete"
printf 'web license gate: %d packages checked\n' "${checked}"
