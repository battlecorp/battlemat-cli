# The CLI is plain Go: every target here is a go command you could type.

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build test live budget cross fmt vet check

# A static binary, built without cgo, in bin/.
build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/battlemat ./cmd/battlemat

test:
	go test ./...

# The live suite runs the built binary against a real server. It needs
# BATTLEMAT_TEST_URL and BATTLEMAT_TEST_TOKEN (a DM's API token with read and
# write), and makes and deletes games of its own there.
live:
	go test ./test -run Live -count=1 -v

# The budgets: how large the binary is and how fast it starts.
budget:
	BATTLEMAT_BUDGET=1 go test ./test -run Budget -count=1 -v

# Every release target, to prove they all build without cgo.
cross:
	scripts/build-release.sh $(VERSION) dist

fmt:
	gofmt -l -w .

vet:
	go vet ./...

check: vet test
	@test -z "$$(gofmt -l .)" || (echo "gofmt would change:"; gofmt -l .; exit 1)
