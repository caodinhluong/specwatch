.PHONY: infra-up infra-down up down test-go test-go-int test-worker test-worker-int test-web test-e2e build-web

infra-up:
	docker compose up -d --wait postgres nats minio

infra-down:
	docker compose down -v

up:
	docker compose up --build --scale worker=2

down:
	docker compose down -v

test-go:
	docker run --rm -v $(PWD)/apps/control-plane:/src -w /src golang:1.23-alpine sh -c "go test -v -cover ./..."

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
