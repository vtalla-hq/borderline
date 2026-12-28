# The tool versions here are the ones CI uses.
BUF_VERSION      := v1.76.0
GOLANGCI_VERSION := v2.16.0
GITLEAKS_VERSION := v8.30.1
PGEN_GO_VERSION  := v1.36.12
PGEN_GRPC_VERSION := v1.6.2
POSTGRES_IMAGE   := postgres:18.7-alpine3.25

DB_CONTAINER := borderline-test-db
DB_URL := postgres://borderline:borderline@127.0.0.1:55432/borderline?sslmode=disable

.PHONY: demo build test test-db fuzz lint proto examples secrets tools proto-tools db-up db-down

build:
	go build -o bin/borderline ./cmd/borderline

# The fake bank leaking, on a throwaway local cluster. Needs kind, kubectl, helm, jq and openssl.
demo:
	deploy/demo.sh report.json

# Without a database the storage and end-to-end tests are skipped. `make test-db` runs them all.
test:
	go test -race ./...

test-db: db-up
	BORDERLINE_TEST_DATABASE_URL="$(DB_URL)" go test -race -count=1 ./... ; \
	status=$$? ; $(MAKE) db-down ; exit $$status

fuzz:
	go test ./internal/match -run '^$$' -fuzz '^FuzzPlaintext$$' -fuzztime 30s
	go test ./internal/match -run '^$$' -fuzz '^FuzzDecoder$$' -fuzztime 60s -fuzzminimizetime 5x

lint:
	golangci-lint run ./...
	buf lint

proto:
	buf generate

# Rewrites docs/examples from the code.
examples:
	UPDATE_EXAMPLES=1 go test -count=1 ./internal/model ./internal/people

secrets:
	gitleaks git --no-banner --redact .

tools: proto-tools
	go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_VERSION)
	go install github.com/zricethezav/gitleaks/v8@$(GITLEAKS_VERSION)

proto-tools:
	go install github.com/bufbuild/buf/cmd/buf@$(BUF_VERSION)
	go install google.golang.org/protobuf/cmd/protoc-gen-go@$(PGEN_GO_VERSION)
	go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@$(PGEN_GRPC_VERSION)

db-up:
	docker run -d --rm --name $(DB_CONTAINER) -p 127.0.0.1:55432:5432 \
		-e POSTGRES_USER=borderline -e POSTGRES_PASSWORD=borderline -e POSTGRES_DB=borderline \
		$(POSTGRES_IMAGE)
	@for i in $$(seq 60); do \
		docker exec $(DB_CONTAINER) pg_isready -q -h 127.0.0.1 -U borderline && exit 0; sleep 1; \
	done; echo "database did not start" >&2; exit 1

db-down:
	docker stop $(DB_CONTAINER)
