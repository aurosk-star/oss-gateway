DATABASE_URL ?= postgres://oneimg:oneimg_dev@localhost:55439/oneimg?sslmode=disable
CONFIG_SECRET ?= oneimg-local-development-only-change-me

.PHONY: infra-up infra-down infra-logs ent-generate api-dev test test-integration verify-foundation verify-auth verify-external-auth

infra-up:
	docker compose up -d postgres

infra-down:
	docker compose down

infra-logs:
	docker compose logs -f postgres

ent-generate:
	go generate ./ent

api-dev:
	HTTP_PORT=18473 CONFIG_SECRET="$(CONFIG_SECRET)" DATABASE_URL="$(DATABASE_URL)" go run ./cmd/api

test:
	CONFIG_SECRET="$(CONFIG_SECRET)" go test ./...

test-integration:
	CONFIG_SECRET="$(CONFIG_SECRET)" DATABASE_URL="$(DATABASE_URL)" go test -p 1 -tags=integration ./internal/...

verify-foundation:
	docker compose config --quiet
	go generate ./ent
	git diff --exit-code -- ent
	$(MAKE) test
	$(MAKE) test-integration

verify-auth: verify-foundation

verify-external-auth: verify-auth

.PHONY: ai-cli

ai-cli:
	go build -trimpath -o bin/objectharbor ./cmd/objectharbor
