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

.PHONY: build generate test testacc test-migration test-write-only-key testfilter lint fmt docs docs-validate
