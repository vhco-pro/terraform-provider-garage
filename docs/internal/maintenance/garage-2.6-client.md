# Maintenance for the Garage 2.6.0 client

## Definition

Outcome: Update the generated Admin API client for [issue 7](https://github.com/vhco-pro/terraform-provider-garage/issues/7).
Preserved contract: Keep all 16 Terraform types and their schemas. List calls still omit the optional pagination parameters. Keep the existing module versions and CI.
Task base: 91c78d8b1ceb8a2b985165db986d4bd1d0aca967
Affected paths: internal/garage/client.gen.go, internal/garage/openapi/spec.json, internal/garage/openapi/spec.processed.json, internal/provider/datasource_buckets.go, internal/provider/datasource_keys.go and this record.
Verification inputs: The [Garage Admin API](https://garagehq.deuxfleurs.fr/api/garage-admin-v2.json) at SHA-256 604c9fdedf8a5cc37e84c10fdcf53c8e082b154c8493477798c5017514324923, the pre-existing Go module lock, generator and test suite.
Proposed change: Adopt the Fedora checker’s patch, verify the upstream bytes and regenerate the client. The new list signatures require nil parameters to preserve the existing requests.
Required checks: Compare the upstream digest, regenerate with make generate and check the patch digest. Run git diff --check, golangci-lint run ./... and go test -race -count=1 ./... on the checkout. Compare Terraform 1.17.2 schema JSON and run the acceptance suite against Garage 2.0.0 and 2.6.0 on fresh single-node clusters.

## Evidence

The starting schema was v2.2.0. The Fedora candidate and a fresh download matched the digest above. The patch reproduced byte for byte with make generate on both an isolated checkout and the provider branch. The five-file diff had SHA-256 7b20decd47552aebf6c754167be07a535b6881e96286873e49150fde04b97c41. Lint reported zero issues. The race-enabled Go suite and diff checks passed.

The isolated checkout had the same five-file diff. Terraform providers schema -json returned identical parsed output for the two local binaries, including six resources and ten data sources. With TF_ACC=1, go test ./... -v -count=1 -timeout 30m -race passed 58 top-level tests per Garage version, including 35 acceptance tests. Both runs skipped TestAccDataSourceAdminToken_current for the static token. The 2.0.0 binary required the explicit layout steps from CI. The 2.6.0 binary supported single-node bootstrap. Both clusters stopped after the tests.

The two new Admin API operations are ListBucketsInfo and ListKeysInfo. They remain outside the Terraform schema. The [Admin API coverage matrix](garage-admin-api-coverage.md) maps all operations to existing Terraform types, follow-up work, or an explicit exclusion.

## Reviews

### R-1

Target: de509e63f40a99b9bfdd0fd6cbc5c360e37d3b79
Model: unknown
Isolation: procedural

```text
NO FINDINGS
```

## State

Locally complete for the client refresh and coverage inventory. New provider capabilities and broader upgrade checks are tracked in the coverage matrix.
