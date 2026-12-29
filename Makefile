default: build

build:
	go build -o terraform-provider-garage

generate:
	cd internal/garage && go generate ./...

test:
	go test ./... -v -count=1 -race

testacc:
	TF_ACC=1 go test ./... -v -count=1 -timeout 30m

test-migration:
	python3 testdata/check_migration.py

# Set GARAGE_BIN and VAULT_BIN if the native fixture binaries are outside PATH.
test-write-only-key: build
	python3 testdata/check_write_only_key.py

# Set GARAGE_BIN and GARAGE_OLD_BIN to native Garage 2.6.0 and 2.0.0 executables.
test-cors: build
	python3 -B testdata/check_bucket_cors.py

# Run the native Garage worker and both CLIs against disposable clusters.
test-lifecycle: build
	python3 -B testdata/check_bucket_lifecycle.py

# Set GARAGE_BIN to a native Garage 2.6.0 executable when it is outside PATH.
test-layout: build
	python3 -B testdata/check_cluster_layout.py

testfilter:
	TF_ACC=1 go test ./... -v -count=1 -run=$(FILTER)

lint:
	golangci-lint run ./...

fmt:
	gofmt -s -w .
	goimports -w .

docs:
	tfplugindocs generate --provider-name garage

docs-validate:
	tfplugindocs validate --provider-name garage

.PHONY: build generate test testacc test-migration test-write-only-key test-cors test-lifecycle test-layout testfilter lint fmt docs docs-validate
