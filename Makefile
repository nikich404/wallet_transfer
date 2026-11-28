.PHONY: fmt vet test test-integration up down

-include .env
POSTGRES_USER ?= wallet
POSTGRES_PASSWORD ?= wallet
TEST_DB ?= wallet_test
TEST_DATABASE_URL ?= postgres://$(POSTGRES_USER):$(POSTGRES_PASSWORD)@localhost:5432/$(TEST_DB)?sslmode=disable

fmt:
	gofmt -w .

vet:
	go vet ./...

test:
	go test -race -count=1 ./...

# Needs Docker. Uses a separate database so the seeded data is never truncated.
test-integration:
	docker compose up -d --wait postgres
	-docker compose exec -T postgres createdb -U $(POSTGRES_USER) $(TEST_DB)
	TEST_DATABASE_URL="$(TEST_DATABASE_URL)" go test -race -count=1 -tags=integration ./...

up:
	docker compose up --build

down:
	docker compose down
