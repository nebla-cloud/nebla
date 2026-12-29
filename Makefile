.PHONY: generate migrate-diff migrate-hash migrate-validate test build web release-snapshot sdk-pin sdk-pin-check

MIGRATIONS_DIR := file://internal/db/migrations?format=goose
ATLAS_DEV_URL := docker://postgres/17/dev?search_path=public

generate:
	go generate ./internal/ent
	@if [ -f api/openapi.yaml ]; then go tool oapi-codegen -config api/oapi-codegen.yaml api/openapi.yaml; go tool oapi-codegen -config api/oapi-codegen-sdk.yaml api/openapi.yaml; fi
	@if command -v pnpm >/dev/null 2>&1; then cd web && pnpm gen; fi

web:
	cd web && pnpm install --frozen-lockfile && pnpm build

# Writes a goose-format migration from the ent schema; needs the atlas CLI and Docker.
migrate-diff:
	@test -n "$(name)" || (echo "usage: make migrate-diff name=<name>" && exit 1)
	atlas migrate diff $(name) --dir "$(MIGRATIONS_DIR)" --to "ent://internal/ent/schema" --dev-url "$(ATLAS_DEV_URL)"

# Rewrites atlas.sum after a migration file changes.
migrate-hash:
	atlas migrate hash --dir "$(MIGRATIONS_DIR)"

# migrate lint is Atlas Pro only, so validate replays the dir on a dev database instead.
migrate-validate:
	atlas migrate validate --dir "$(MIGRATIONS_DIR)" --dev-url "$(ATLAS_DEV_URL)"

test:
	go test -timeout 20m ./...

build:
	go build -o bin/nebla-server ./cmd/nebla-server
	go build -ldflags "-X github.com/nebla-cloud/nebla/internal/cli.Version=$$(git describe --tags --match 'v[0-9]*' --always --dirty 2>/dev/null || echo dev)" -o bin/nebla ./cmd/nebla

# Local dry run of the CLI release; writes dist/.
release-snapshot:
	goreleaser release --snapshot --clean

# Pins the sdk module in go.mod to the current commit; push it first so the proxy can resolve it.
sdk-pin:
	GOWORK=off go get github.com/nebla-cloud/nebla/sdk@$$(git rev-parse HEAD) && GOWORK=off go mod tidy
	cd sdk/internal/paneltest && GOWORK=off go mod tidy
	$(MAKE) sdk-pin-check

# Fails unless the sdk module go.mod pins is identical to ./sdk: the go.work build (and so the
# release binary) uses ./sdk, while outside consumers get the pinned module. The module zip omits
# the nested module sdk/internal/paneltest and VCS dirs, so those are left out of the comparison.
sdk-pin-check:
	@set -e; \
	GOWORK=off go mod download github.com/nebla-cloud/nebla/sdk; \
	pinned=$$(GOWORK=off go list -m -f '{{.Dir}}' github.com/nebla-cloud/nebla/sdk); \
	tmp=$$(mktemp -d); trap 'rm -rf "$$tmp"' EXIT; \
	tar -C sdk --exclude=./internal/paneltest --exclude=.git -cf - . | tar -C "$$tmp" -xf -; \
	rmdir "$$tmp/internal" 2>/dev/null || true; \
	echo "comparing ./sdk with $$pinned"; \
	out=$$(diff -r "$$tmp" "$$pinned") || { echo "$$out" | head -40; echo "sdk-pin-check: the pinned sdk differs from ./sdk; push the branch and run make sdk-pin" >&2; exit 1; }; \
	echo "sdk pin matches ./sdk"
