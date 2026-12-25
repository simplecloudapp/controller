.PHONY: help generate migrate-up migrate-down migrate-status migrate-create clean build test \
	swagger check vet lint test-race test-integration guard-querier swagger-check swagger-update test-fast smoke release

COVERAGE_DIR := .coverage
COVERAGE_PROFILE := $(COVERAGE_DIR)/current.out
INTEGRATION_COVERAGE_PROFILE := $(COVERAGE_DIR)/integration.out

# Default target
help:
	@echo "Available commands:"
	@echo "  generate      - Generate Go code from SQL using sqlc"
	@echo "  migrate-up    - Run database migrations up"
	@echo "  migrate-down  - Rollback database migrations"
	@echo "  migrate-status - Show migration status"
	@echo "  migrate-create - Create new migration (use NAME=migration_name)"
	@echo "  build         - Build the application"
	@echo "  test          - Run tests"
	@echo "  test-fast     - Run the short, Docker-free inner-loop tests"
	@echo "  test-integration - Run the real Postgres and NATS integration tests"
	@echo "  smoke         - Boot production controllers and run the release smoke procedure"
	@echo "  release       - Tag main on GitHub with the current date and deploy it"
	@echo "  check         - Run the complete verification gauntlet"
	@echo "  clean         - Clean generated files"
	@echo "  swagger       - Generate OpenAPI specs using Swaggo"
	@echo "  swagger-check - Fail if the committed OpenAPI specs are stale"
	@echo "  swagger-update - Upgrade swag to the latest release and regenerate the specs"

# Generate Go code from SQL
generate:
	sqlc generate

# Database migrations (adjust tool as needed - dbmate, migrate, etc.)
migrate-up:
	dbmate up

migrate-down:
	dbmate down

migrate-status:
	dbmate status

# Create new migration file
migrate-create:
	@if [ -z "$(NAME)" ]; then \
		echo "Usage: make migrate-create NAME=migration_name"; \
		exit 1; \
	fi
	dbmate new $(NAME)

# Build application
build:
	go build -o bin/app ./cmd/...

# Run tests
test:
	go test ./...

check: build vet lint test-race test-integration guard-querier swagger-check

vet:
	go vet ./...

lint:
	@./scripts/lint.sh

test-race:
	@mkdir -p $(COVERAGE_DIR)
	go test -race -coverprofile=$(COVERAGE_PROFILE) ./...

test-integration:
	@command -v dbmate >/dev/null 2>&1 || { \
		echo "dbmate is required for integration tests"; \
		exit 1; \
	}
	@mkdir -p $(COVERAGE_DIR)
	@packages="$$(find . -type f -name '*_integration_test.go' \
		-not -path './.git/*' -exec dirname {} \; | sort -u)"; \
	test -n "$$packages" || { echo "no integration test packages found"; exit 1; }; \
	go test -race -count=1 -tags=integration \
		-coverprofile=$(INTEGRATION_COVERAGE_PROFILE) $$packages

guard-querier:
	@./scripts/querier-guard.sh

swagger-check:
	@./scripts/swagger-check.sh

test-fast:
	go test -short ./...

smoke:
	@command -v dbmate >/dev/null 2>&1 || { \
		echo "dbmate is required for the release smoke procedure"; \
		exit 1; \
	}
	go test -race -count=1 -tags='integration smoke' ./internal/smoke

# The tag starts the deployment in .depot/workflows/build.yml.
release:
	gh release create "v$$(date -u +%Y.%m.%d-%H%M)" --target main --generate-notes

# Clean generated files
clean:
	rm -rf bin/
	rm -rf $(COVERAGE_DIR)/
	rm -f *.out

# Generate OpenAPI 3.1 specs using Swaggo v2
swagger:
	go tool swag init -g internal/web/docs.go -o internal/web/docs --v3.1

swagger-update:
	go get -tool github.com/swaggo/swag/v2/cmd/swag@latest
	$(MAKE) swagger
