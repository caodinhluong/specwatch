.PHONY: env infra-up infra-down up down lint-go test-go test-go-int test-worker test-worker-int test-web test-e2e build-web

# Creates .env from .env.example with freshly generated secrets. Never overwrites an existing .env.
env: .env

.env:
	@sed \
		-e "s|^JWT_SECRET=.*|JWT_SECRET=$$(openssl rand -hex 32)|" \
		-e "s|^WORKER_TOKEN=.*|WORKER_TOKEN=$$(openssl rand -hex 24)|" \
		-e "s|^WEBHOOK_HMAC_SECRET=.*|WEBHOOK_HMAC_SECRET=$$(openssl rand -hex 24)|" \
		.env.example > .env
	@chmod 600 .env
	@echo "Created .env with generated secrets (AUTO_SEED=true: local demo mode)."

infra-up: .env
	docker compose up -d --wait postgres nats minio

infra-down:
	docker compose down -v

up: .env
	docker compose up --build --scale worker=2

down:
	docker compose down -v

lint-go:
	docker run --rm -v $(PWD)/apps/control-plane:/src -w /src golangci/golangci-lint:v2.16.0 golangci-lint run ./...

test-go:
	docker run --rm -v $(PWD)/apps/control-plane:/src -w /src golang:1.23-alpine sh -c "go test -v -cover ./..."

# The integration tests supply their own JWT/worker/HMAC secrets; only the infrastructure addresses and the
# MinIO credentials of the compose stack are passed in.
test-go-int: infra-up
	docker run --rm --network host -v $(PWD)/apps/control-plane:/src -w /src \
		-e DATABASE_URL="postgres://specwatch:specwatch_dev@127.0.0.1:5434/specwatch?sslmode=disable" \
		-e NATS_URL="nats://127.0.0.1:4222" \
		-e MINIO_ENDPOINT="127.0.0.1:9000" \
		-e MINIO_ACCESS_KEY="specwatch" \
		-e MINIO_SECRET_KEY="specwatch_secret" \
		-e MINIO_BUCKET="specwatch-artifacts" \
		-e MINIO_USE_SSL="false" \
		golang:1.23-alpine sh -c "go test -v -tags=integration -cover ./..."

test-worker:
	cd apps/worker && npm test

test-worker-int: infra-up
	cd apps/worker && MINIO_ENDPOINT="http://127.0.0.1:9000" npm run test:int

test-web:
	cd apps/web && npm test

test-e2e:
	cd apps/worker && E2E_API_URL="http://localhost:8080" E2E_WEB_URL="http://localhost:3000" npm run test:e2e

build-web:
	cd apps/web && npm run typecheck && npm run build
