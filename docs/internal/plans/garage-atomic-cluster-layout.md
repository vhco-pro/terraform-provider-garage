---
status: draft
status_description: "Draft for review of the aggregate Garage layout contract."
issue: https://github.com/vhco-pro/terraform-provider-garage/issues/4
goal: "Manage several Garage node roles in one layout version, including bootstrapping a replication-factor-three cluster."
covers:
  - internal/provider/provider.go
  - internal/provider/resource_layout_node.go
  - internal/provider/resource_cluster_layout.go
  - internal/provider/resource_cluster_layout_test.go
  - internal/garage/client.gen.go
  - docs/resources/cluster_layout.md
  - examples/resources/garage_cluster_layout/resource.tf
  - testdata/
  - Makefile
---

# Plan: Apply a multi-node Garage layout in one Terraform operation

## Context

### Owner summary

Add a `garage_cluster_layout` resource that can bootstrap a three-node
replica from one plan. It stages the role changes together, asks Garage to
preview the proposed layout, and applies one new layout version. The
existing per-node resource remains available. Each cluster should have one
layout writer.

The new resource owns the roles named in its configuration. Removing a
configuration entry or destroying the Terraform resource releases
management of those roles. A separate explicit removal list lets an
operator decommission selected node roles in the same batch. Storage-node
removal can move data, so Garage validates the resulting layout before
the provider requests activation. The new resource covers the Garage
2.6 Admin API and compatible later 2.x versions.

### Background

The per-node resource stages and applies each role separately. On a
replication-factor-three cluster, the first two partial layouts can be
invalid even when Terraform serializes the resources. The Admin API
accepts one list of changes and can preview the result before activation.
That gives the provider a way to validate and activate all three roles in
one operation.

The existing local Make probe on the upgrade branch ran three native
Garage 2.6.0 processes. It confirmed the one-role preview fails and the
three-role batch advances the active version once on all three nodes.
The feature needs the same proof through Terraform and OpenTofu, plus
tests for how it handles staged changes and ambiguous responses.

## Scope

Add an aggregate resource for adding or changing storage and gateway
roles and explicitly removing selected roles in one revision. Include
import, drift detection and recovery instructions. Cluster parameter
changes, automatic peer connection, rebalance-completion monitoring and
changes to the per-node public schema are outside this feature.

## Design

### Role ownership and state

Use a map called `roles` keyed by full Garage node ID. Each value has a
required nonempty zone, optional positive `capacity` in bytes and optional
tags as an unordered collection. Omitting capacity configures a gateway.
Normalize tags for comparison and preserve the configured null spelling
for an empty remote tag list. Require a nonempty role map or at least one
entry in a separate optional set called `remove_node_ids`. Reject IDs in
both collections. Send deterministic, sorted role changes. Keep
unlisted roles and layout parameters intact.

Refresh reads active roles for IDs previously managed in state. An
absent managed role is omitted from the refreshed map so Terraform
plans to restore the entry from configuration, including a gateway.
Refresh drops a removal ID from state when its role reappears so the
configured removal produces a new plan. Report the active layout
version as a computed attribute. Reapplying the same layout issues
no write and retains the current version.

Use one aggregate resource per Garage cluster and the same direct Admin
endpoint for the whole operation. Import with the singleton ID
`cluster-layout` reflects current roles without writing. Configure the
desired managed subset and inspect the first plan. Existing per-node
owners must relinquish their Terraform state entries without applying
their destroy behavior before the aggregate takes over. Document the
state backup and import path. Deleting the aggregate itself leaves all
cluster roles unchanged.

### Stage, preview and apply

Require a compatible 2.x Admin API with `GetClusterLayout`,
`UpdateClusterLayout`, `PreviewClusterLayoutChanges` and
`ApplyClusterLayout` available. Check the current layout and refuse to
stage or apply if there are already staged roles or staged parameters.
Compute the minimal change batch against committed roles and capture the
expected full result. Stage it in one request. Inspect the returned
stage and preview. Before applying, read back the active version and
staged role changes from the same node. Proceed only when the base
version remains the same, the stage contains exactly the requested
changes without staged parameters, and the preview's roles and layout
parameters match the expected result. Refuse an invalid or
conflicting preview without applying or reverting anything.

Ask Garage to apply the next version once. Check the committed version
and roles afterward. If the apply response is lost, read the layout from
the same node and confirm the exact intended version and roles before
returning success. On uncertainty, retain the previous provider state and
give recovery steps with the observed and intended versions. If staging
or preview fails after changes may have been staged, tell the operator
to inspect Garage's pending stage and resolve it before retrying.
Never automatically retry apply or stage, or revert a shared stage.
Use sanitized errors and include no raw response bodies. This uses
Garage's version checks and narrows the race window, while still
requiring operators to serialize separate Terraform states, provider
processes and manual administrators. Activation completes the layout
change. Garage moves data in the background.

## Acceptance Criteria

- [ ] AC-01: Terraform and OpenTofu bootstrap three native Garage nodes with replication factor three using one aggregate resource. All peers see a single version advance after one stage request and one apply request. A repeat plan is empty and an S3 write and read succeed.
- [ ] AC-02: Creates, updates, imports and refreshes preserve unlisted roles and layout parameters. Gateway drift and a restored removal target produce corrective plans. Explicit removals and assignments can share one batch. Removing a map entry or destroying the aggregate leaves existing roles in Garage.
- [ ] AC-03: Invalid inputs, a pre-existing stage and unsupported API access fail before any apply. A failed stage, invalid preview, external stage or version conflict never triggers a retry or automatic revert. A lost apply response succeeds only after matching committed readback.
- [ ] AC-04: Registry documentation contains an RF3 example, single-writer instructions, per-node adoption and pending-stage recovery steps. The build, Go tests, lint, existing local acceptance and native aggregate rehearsal run through Make.

## Test Plan

| Criterion | Proof |
| --- | --- |
| AC-01 | Extend the existing three-node fixture behind `make test-layout` and run each engine in a fresh local state. Count Admin calls, check committed state on all peers and pass an S3 round trip after convergence. |
| AC-02 | Exercise import and a no-op plan, gateway drift, deliberate removal with a concurrent assignment in the same batch, restored-role drift, state relinquishment and Terraform destroy. Compare full committed roles and parameters with Admin API reads. |
| AC-03 | Use focused HTTP fixtures for invalid configuration, unsupported API, pending stage, stage failure, invalid preview, version conflict and lost apply response. Assert the exact count and payload of calls as well as state preservation. Keep a native rejection case for an under-provisioned layout. |
| AC-04 | Run `make build`, `make test`, `make lint`, `make testacc`, `make test-layout`, and `make docs-validate` locally. Format and validate the HCL example through both CLIs. |

## Tasks

None yet.

## Open Questions

None.

## Review Log

| Date | Review | Kind | Commit | Model | Isolation | Outcome |
| --- | --- | --- | --- | --- | --- | --- |

## Sources

- [Issue #4](https://github.com/vhco-pro/terraform-provider-garage/issues/4) describes RF3 bootstrap and the existing per-node behavior.
- [Garage layout documentation](https://garagehq.deuxfleurs.fr/documentation/operations/layout/) describes asynchronous staging, one Admin node and the version constraints on applying layouts.
- [Garage Admin API](https://garagehq.deuxfleurs.fr/api/garage-admin-v2.html) defines role batches, previews and activation.
