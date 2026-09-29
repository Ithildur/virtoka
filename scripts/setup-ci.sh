#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")"
# shellcheck disable=SC1091
source ./release-tools.env

bin="${RUNNER_TEMP}/virtoka-tools"
mkdir -p "${bin}"
printf '%s\n' "${bin}" >> "${GITHUB_PATH}"

install_tool() {
	local repo="$1" version="$2" archive="$3" member="$4"
	local path="${RUNNER_TEMP}/${archive}"
	curl --fail --silent --show-error --location --retry 3 \
		"https://github.com/${repo}/releases/download/v${version}/${archive}" -o "${path}"
	grep -F "  ${archive}" release-tools.sha256 | (cd "${RUNNER_TEMP}" && sha256sum --check --strict -)
	tar -xOf "${path}" "${member}" > "${bin}/${member##*/}"
	chmod 0755 "${bin}/${member##*/}"
}

case "$(uname -m)" in
	x86_64) arch=amd64; gitleaks_arch=x64; trivy_arch=64bit ;;
	aarch64) arch=arm64; gitleaks_arch=arm64; trivy_arch=ARM64 ;;
	*) echo "Unsupported runner architecture" >&2; exit 1 ;;
esac

install_tool koalaman/shellcheck "${SHELLCHECK_VERSION}" \
	"shellcheck-v${SHELLCHECK_VERSION}.linux.$(uname -m).tar.xz" "shellcheck-v${SHELLCHECK_VERSION}/shellcheck"
if [[ "${1:-}" == release ]]; then
	GOBIN="${bin}" go install "golang.org/x/vuln/cmd/govulncheck@${GOVULNCHECK_VERSION}"
	install_tool gitleaks/gitleaks "${GITLEAKS_VERSION}" "gitleaks_${GITLEAKS_VERSION}_linux_${gitleaks_arch}.tar.gz" gitleaks
	install_tool aquasecurity/trivy "${TRIVY_VERSION}" "trivy_${TRIVY_VERSION}_Linux-${trivy_arch}.tar.gz" trivy
	install_tool anchore/syft "${SYFT_VERSION}" "syft_${SYFT_VERSION}_linux_${arch}.tar.gz" syft
fi
