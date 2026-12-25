STATICCHECK := honnef.co/go/tools/cmd/staticcheck@v0.8.2

.PHONY: build check samples

build:
	go build -trimpath -o bin/getspin ./cmd/getspin

# Everything that must pass before a change is merged.
check: build
	@unformatted=$$(gofmt -l cmd internal); test -z "$$unformatted" || { echo "run gofmt on: $$unformatted"; exit 1; }
	go vet ./...
	go run $(STATICCHECK) ./...
	go test -race ./...

# Rewrites the sample files in testdata after a deliberate contract change.
samples:
	go test ./internal/simulation -run TestSampleFilesAreCurrent -update
