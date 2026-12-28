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

# Set GARAGE_BIN to a native Garage 2.0.0 or 2.6.0 executable.
test-upgrade: build
	python3 -B testdata/check_release_upgrade.py ./terraform-provider-garage

# Run the upstream cluster layout contract against three native Garage nodes.
test-layout:
	python3 -B testdata/check_layout_wire.py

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

.PHONY: build generate test testacc test-migration test-upgrade test-layout testfilter lint fmt docs docs-validate
