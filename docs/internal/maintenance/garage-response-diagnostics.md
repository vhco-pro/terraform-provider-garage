# Maintenance for Garage response diagnostics

## Definition

Outcome: Keep Garage error response bodies out of the four Terraform diagnostic paths identified under [#12](https://github.com/vhco-pro/terraform-provider-garage/issues/12).
Preserved contract: Bucket and alias request behavior, HTTP status diagnostics, and the per-node layout deletion warning when Garage rejects a removal that violates the replication factor.
Task base: fb94289bea29b65693ac186dd67577835b655d69
Affected paths: internal/provider/resource_bucket.go, internal/provider/resource_bucket_alias.go, internal/provider/resource_layout_node.go, internal/provider/resource_layout_node_internal_test.go.
Verification inputs: The existing generated client and provider models, Go module lock, Makefile, lint configuration, and a loopback HTTP fixture using synthetic response values.
Proposed change: Use numeric HTTP status for unexpected responses and translate the existing Garage replication-floor diagnostic into a provider-owned error.
Required checks: Observe a failing regression before changing production code. Run make build, make lint, make test and git diff --check after the repair.

## Evidence

The focused layout test failed on the original code because both an unexpected
apply response and a replication-floor diagnostic contained the synthetic
response value. After the repair, the same test passed on both branches of
the error handling. The normal Go build, lint and race-enabled unit suite
passed locally. The source change leaves request generation and the existing
replication-floor warning behavior intact.

An independent framework-level check verified all four diagnostics kept
operation and status data and omitted the synthetic response value. A
disposable Garage 2.6.0 last-node removal returned the replication condition
and HTTP 500, which the provider preserves as a numeric status. The
review found the same 13 callable advisory IDs as the base.

## Reviews

### R-1

Target: dd32a450ab907833961cab7c024685c572c63725
Model: unknown
Isolation: procedural

```text
NO FINDINGS
```

## State

Locally complete for raw response body redaction. Retry, redirect, private
CA and ambiguous-write handling remain in issue #12.
