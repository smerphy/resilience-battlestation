.PHONY: build test test-integration vet fmt

build:
	go build -o bin/battlestation ./cmd/battlestation

vet:
	go vet ./...

fmt:
	gofmt -l -w .

# Unit tests only. Integration tests skip without a database.
test:
	go test -race ./...

# Needs BATTLESTATION_TEST_ADMIN_URL, a superuser connection string.
test-integration:
	@test -n "$$BATTLESTATION_TEST_ADMIN_URL" || { echo "set BATTLESTATION_TEST_ADMIN_URL"; exit 1; }
	go test -race -count=1 ./...
