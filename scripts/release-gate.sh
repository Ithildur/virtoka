#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."

# shellcheck disable=SC1091
source scripts/release-tools.env
go_packages=(./cmd/... ./db/... ./internal/...)

for command in go bun jq openssl govulncheck gitleaks trivy syft shellcheck; do
	command -v "${command}" >/dev/null 2>&1 || {
		printf 'release gate requires %s\n' "${command}" >&2
		exit 1
	}
done

[[ "$(govulncheck -version 2>&1 | awk '/^Scanner:/ {print $2}')" == "govulncheck@${GOVULNCHECK_VERSION}" ]] || {
	printf 'release gate requires govulncheck %s\n' "${GOVULNCHECK_VERSION}" >&2
	exit 1
}
[[ "$(gitleaks version)" == "${GITLEAKS_VERSION}" ]] || {
	printf 'release gate requires gitleaks %s\n' "${GITLEAKS_VERSION}" >&2
	exit 1
}
[[ "$(trivy --version | awk '/^Version:/ {print $2}')" == "${TRIVY_VERSION}" ]] || {
	printf 'release gate requires trivy %s\n' "${TRIVY_VERSION}" >&2
	exit 1
}
[[ "$(syft version | awk '/^Version:/ {print $2}')" == "${SYFT_VERSION}" ]] || {
	printf 'release gate requires syft %s\n' "${SYFT_VERSION}" >&2
	exit 1
}
[[ "$(shellcheck --version | awk '/^version:/ {print $2}')" == "${SHELLCHECK_VERSION}" ]] || {
	printf 'release gate requires ShellCheck %s\n' "${SHELLCHECK_VERSION}" >&2
	exit 1
}

[[ -f go.sum && -f web/bun.lock ]] || {
	printf 'locked Go and Bun dependency graphs are required\n' >&2
	exit 1
}

go mod verify
govulncheck "${go_packages[@]}"
make shell-check

# A scanner that silently accepts a real private key is worse than no gate:
# it produces false confidence. Keep the canary outside the source tree so it
# can never become release input, and require the configured leak exit code.
canary="$(mktemp -d)"
license_report=""
cleanup() {
	rm -rf -- "${canary}"
	[[ -z "${license_report}" ]] || rm -f -- "${license_report}"
}
trap cleanup EXIT
openssl genpkey -algorithm ED25519 -out "${canary}/private-key.pem" >/dev/null 2>&1
set +e
gitleaks detect --no-banner --redact --no-git --source "${canary}" --exit-code 42 >/dev/null 2>&1
canary_status=$?
set -e
[[ "${canary_status}" -eq 42 ]] || {
	printf 'release gate rejected gitleaks: private-key canary was not detected\n' >&2
	exit 1
}
gitleaks detect --no-banner --redact --no-git --source .
trivy fs --quiet --exit-code 1 --severity HIGH,CRITICAL --scanners vuln,secret,misconfig \
	--skip-dirs web/node_modules --skip-dirs web/dist --skip-dirs build .

license_report="$(mktemp)"
trivy fs --quiet --scanners license --format json --output "${license_report}" \
	--skip-dirs web/node_modules --skip-dirs web/dist --skip-dirs build .
if jq -e '[.Results[]?.Licenses[]?.Name | select(
	. == "AGPL-1.0" or . == "AGPL-3.0" or . == "GPL-2.0" or . == "GPL-3.0" or
	. == "LGPL-2.0" or . == "LGPL-2.1" or . == "LGPL-3.0" or . == "SSPL-1.0"
)] | length != 0' "${license_report}" >/dev/null; then
	printf 'release gate found a license outside the distributable policy\n' >&2
	exit 1
fi

(
	cd web
	bun install --frozen-lockfile
	bun audit --production
	bun run lint
)
scripts/check-web-licenses.sh
