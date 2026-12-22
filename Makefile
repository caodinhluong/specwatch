.PHONY: infra-up infra-down up down test-go test-worker build-web

infra-up:
	docker compose up -d --wait postgres nats minio

infra-down:
	docker compose down

up:
	docker compose up --build

down:
	docker compose down

test-go:
	docker run --rm -v $(PWD)/apps/control-plane:/src -w /src golang:1.23-alpine sh -c "go test -v ./..."

test-worker:
	cd apps/worker && npm test

build-web:
	cd apps/web && npm run build
