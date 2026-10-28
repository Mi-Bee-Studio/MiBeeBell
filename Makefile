BIN := mibee-bell
PKG := ./cmd/mibee-bell
TOTAL_MIN ?= 85
CRITICAL_MIN ?= 80

.PHONY: build test cover gate lint vet fmt check clean

build:
	CGO_ENABLED=0 go build -ldflags "-s -w" -o $(BIN) $(PKG)

test:
	CGO_ENABLED=0 go test ./... -covermode=atomic -coverpkg=./internal/...,./pkg/... -coverprofile=coverage.out

cover: test
	go tool cover -func=coverage.out | tail -1

# Coverage gate (ADR-027): total >= TOTAL_MIN, critical packages >= CRITICAL_MIN.
gate:
	bash scripts/coverage_gate.sh coverage.out $(TOTAL_MIN) $(CRITICAL_MIN)

lint:
	golangci-lint run

vet:
	go vet ./...

fmt:
	@gofmt -l . | tee /dev/stderr | grep -q . && echo "^^ files need gofmt" && exit 1 || true

check: fmt vet test gate

clean:
	rm -f $(BIN) coverage.out
