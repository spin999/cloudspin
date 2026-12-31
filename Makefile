STATICCHECK := honnef.co/go/tools/cmd/staticcheck@v0.8.2

.PHONY: dist sign publish build check check-sandbox check-aws samples dashboard-preview

build:
	go build -trimpath -o bin/getspin ./cmd/getspin

# Builds the downloads of a release into dist/, such as make dist VERSION=0.1.0.
dist:
	scripts/release.sh build "$(VERSION)"

# Signs what is in dist/, to try the signing key.
sign:
	scripts/release.sh sign "$(VERSION)"

# Checks, builds and signs a release, and creates a draft of it on GitHub. See docs/releasing.md.
publish:
	scripts/release.sh publish "$(VERSION)"

# Everything that must pass before a change is merged.
check: build
	@unformatted=$$(gofmt -l cmd internal); test -z "$$unformatted" || { echo "run gofmt on: $$unformatted"; exit 1; }
	go vet ./...
	go run $(STATICCHECK) ./...
	go test -race ./...

# Builds in real containers. Run it after changing internal/sandbox or internal/build. It needs a container
# runtime and an internet connection.
check-sandbox:
	GETSPIN_TEST_SANDBOX=1 go test -race -count=1 -parallel 4 ./internal/sandbox ./internal/build

# Checks the AWS login, and creates and destroys real infrastructure, in a real account. Set AWS_PROFILE, GETSPIN_TEST_AWS_ACCOUNT and GETSPIN_TEST_AWS_REGION.
check-aws:
	GETSPIN_TEST_AWS=1 go test -race -count=1 -run Live -v -timeout 60m ./internal/awscloud ./internal/infrastructure ./internal/orchestrator

# Rewrites the sample files in testdata after a deliberate contract change.
samples:
	go test ./internal/simulation -run TestSampleFilesAreCurrent -update

# Shows the dashboard in every state, with invented data. Changes to internal/dashboard/page show up when saved.
dashboard-preview:
	go run ./cmd/dashboard-preview
