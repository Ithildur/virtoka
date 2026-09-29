.PHONY: check backend-check web-check contract-check go-contract web-contract gofmt-check shell-check workflow-lint go-vet go-build go-test web-lint web-typecheck web-build

GO_PACKAGES := ./cmd/... ./db/... ./internal/...

check: backend-check web-check

backend-check: go-contract gofmt-check shell-check workflow-lint go-vet go-build go-test

web-check: web-contract web-lint web-typecheck web-build

contract-check: go-contract web-contract

go-contract:
	go run ./cmd/http-contract

web-contract:
	cd web && bun scripts/api-contract.ts

gofmt-check:
	@test -z "$$(gofmt -l cmd db internal)" || (gofmt -l cmd db internal; exit 1)

shell-check:
	bash -n install.sh deploy/node-installer.sh scripts/*.sh
	@command -v shellcheck >/dev/null 2>&1 || (echo "shell-check requires ShellCheck $$(. scripts/release-tools.env; printf '%s' \"$$SHELLCHECK_VERSION\")" >&2; exit 1)
	@actual="$$(shellcheck --version | awk '/^version:/ {print $$2}')"; expected="$$(. scripts/release-tools.env; printf '%s' "$$SHELLCHECK_VERSION")"; \
		test "$$actual" = "$$expected" || (echo "shell-check requires ShellCheck $$expected, got $$actual" >&2; exit 1)
	shellcheck install.sh deploy/node-installer.sh scripts/*.sh

workflow-lint:
	go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12

go-vet:
	go vet $(GO_PACKAGES)
	go vet -tags=native_qemu $(GO_PACKAGES)

go-build:
	go build $(GO_PACKAGES)
	go build -tags=native_qemu $(GO_PACKAGES)

go-test:
	go test $(GO_PACKAGES)

web-lint:
	cd web && bun run lint

web-typecheck:
	cd web && bun run typecheck

web-build:
	cd web && bun run build
