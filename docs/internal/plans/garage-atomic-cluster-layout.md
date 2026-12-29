---
status: complete
branch: feat/garage-atomic-cluster-layout
status_description: "Aggregate layout changes passed local Make checks and independent implementation review."
issue: https://github.com/vhco-pro/terraform-provider-garage/issues/4
goal: "Manage several Garage node roles in one layout version, including bootstrapping a replication-factor-three cluster."
covers:
  - internal/provider/provider.go
  - internal/provider/resource_layout_node.go
  - internal/provider/resource_cluster_layout.go
  - internal/provider/resource_cluster_layout_test.go
  - internal/garage/client.go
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
operator remove selected roles in the same batch. Newly assigned storage
nodes must be connected. An operator can remove an offline role with a
connected replacement if Garage accepts the preview. Activating a
removal starts a layout transition. Keep the former node and storage
available until Garage reports that it has finished draining the former
role. The new resource covers Garage 2.6.0 and compatible later 2.x releases.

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

Use a map called `roles` keyed by a full lowercase 64-character hexadecimal
Garage node ID. Each value has a required nonempty zone, optional
`capacity` of at least 1024 bytes and optional tags as an unordered
collection. Omitting capacity configures a gateway. Use the same ID
validation for removal targets.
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

The aggregate client rejects redirects, including 307 and 308. Leave the
per-node client behavior unchanged. The Admin token needs
`GetClusterStatus`, `GetClusterLayout`, `UpdateClusterLayout`,
`PreviewClusterLayoutChanges` and `ApplyClusterLayout`.

Before staging or applying, check `GetClusterStatus` on the same direct
Admin node. Require the connected nodes to report Garage 2.6.0 or a
compatible later 2.x version. Require a live node for each new storage
assignment or gateway promotion. Refuse an unavailable target before
staging. A node being removed can be offline. Check the current layout
and refuse to stage or apply if there are already staged roles or staged
parameters. Compute the minimal batch against committed roles and capture
the expected full result. Stage it in one request. Inspect the returned
stage and preview. Before applying, read back the active version and
staged role changes from the same node. Proceed only when the base
version remains the same, the stage contains exactly the requested
changes without staged parameters, and the preview's roles and layout
parameters match the expected result. Refuse an invalid or
conflicting preview without applying or reverting anything.

Ask Garage to apply the next version once. Read the committed version,
roles and layout parameters afterward using the same node. If the apply
response is lost, use that same readback to confirm all three before
returning success. On uncertainty, retain the previous provider state and
give recovery steps with the observed and intended versions. If staging
or preview fails after changes may have been staged, tell the operator
to inspect Garage's pending stage and resolve it before retrying.
Never automatically retry apply or stage, or revert a shared stage.
Use sanitized errors and include no raw response bodies. This uses
Garage's version checks and narrows the race window, while still
requiring operators to serialize separate Terraform states, provider
processes and manual administrators. Activation completes the layout
change. Garage moves data in the background. Check the cluster status
for draining roles before removing the former node or its storage.

## Acceptance Criteria

- [x] AC-01: Terraform and OpenTofu bootstrap three native Garage nodes with replication factor three using one aggregate resource. All peers see a single version advance after one stage request and one apply request. A repeat plan is empty and an S3 write and read succeed.
      Evidence: R-2 met. Both CLIs used one stage and one apply on native Garage 2.6.0. All four peers saw the version, repeated plans were empty and S3 returned the written data.
- [x] AC-02: Creates, updates, imports and refreshes preserve unlisted roles and layout parameters. Gateway drift and a restored removal target produce corrective plans. Explicit removals and assignments can share one batch, including removal of an offline role with a connected replacement. Removing a map entry or destroying the aggregate leaves existing roles in Garage.
      Evidence: R-2 met. Native and supplemental probes confirmed import, gateway and removal drift, offline replacement, unlisted roles and parameters, and relinquishment.
- [x] AC-03: Invalid inputs, an unavailable new storage or promotion target, a pre-existing stage and an unsupported Garage version fail before staging. A failed stage, invalid preview, external stage, redirect or version conflict never triggers a retry or automatic revert. A lost apply response succeeds only when committed version, roles and parameters match.
      Evidence: R-2 met. Focused loopback cases and native invalid preview checks confirmed rejection and single-write recovery.
- [x] AC-04: Registry documentation contains an RF3 example, single-writer instructions, per-node adoption, pending-stage recovery and safe draining instructions. The build, Go tests, lint, existing local acceptance and native aggregate rehearsal run through Make.
      Evidence: R-2 met. Local Make checks and both Registry example format and validation checks passed. The acceptance suite passed 35 tests with one existing skip.

## Test Plan

| Criterion | Proof |
| --- | --- |
| AC-01 | Extend the existing three-node fixture behind `make test-layout` and run each engine in a fresh local state. Count Admin calls, verify the connected storage IDs and committed state on all peers, and pass an S3 round trip after convergence. |
| AC-02 | Exercise import and a no-op plan, gateway drift, deliberate removal with a concurrent assignment in the same batch, replacement of an offline storage role with a connected node, restored-role drift, state relinquishment and Terraform destroy. Compare full committed roles and parameters with Admin API reads. |
| AC-03 | Check lowercase ID and overlap validation, capacities of 1023 and 1024 bytes, and omitted gateway capacity. Exercise unsupported Garage 2.0, an unknown storage ID, an offline gateway promotion, pending stages, stage failure, invalid preview, 307 and 308 redirects, and version conflict with focused HTTP cases. Drop the apply response and check preserved state for matching version and roles but different parameters. Assert the exact call counts and payloads. Keep a native rejection case for an under-provisioned layout. |
| AC-04 | Run `make build`, `make test`, `make lint`, `make testacc`, `make test-layout`, and `make docs-validate` locally. Format and validate the HCL example through both CLIs. Verify the docs require checking that the former role has finished draining before taking its node or storage offline. |

## Tasks

- [x] T1 `internal/provider/provider.go`, `internal/provider/resource_cluster_layout.go`, `internal/provider/resource_cluster_layout_test.go`, `internal/garage/client.go` - Exercise the aggregate resource schema, staged-write guards, state, and recovery with `make testfilter FILTER=TestClusterLayout` (AC-02, AC-03).
- [x] T2 `Makefile`, `testdata/check_cluster_layout.py`, `docs/resources/cluster_layout.md`, `examples/resources/garage_cluster_layout/resource.tf` - Rehearse on three native Garage nodes with both CLIs and run the local Make suite (AC-01, AC-02, AC-03, AC-04).

## Verification

- T1 `make testfilter FILTER=TestClusterLayout` passed 19 cases. The first run
  failed because the provider catalogue did not expose the resource.
- T2 `make test-layout` passed against native Garage 2.6.0 with Terraform and OpenTofu.
  `make test`, `make lint` and `make docs-validate` passed. The native run built the provider
  with `make build` and validated the Registry example in both CLIs.
  `make testacc` passed 35 tests with the existing static-token skip.

## Open Questions

None.

## Review Log

| Date | Review | Kind | Commit | Model | Isolation | Outcome |
| --- | --- | --- | --- | --- | --- | --- |
| 2026-12-28 | R-1 | spec | `df30dca4214473f86cd4e394604aad4b9b6b1eed` | unknown | procedural | 6 should-fix |
| 2026-12-29 | R-1 | spec | `b7355a27b4e29ec78629c3874a3f006ff6382a93` | n/a | n/a | accepted by owner |
| 2026-12-29 | R-2 | implementation | `b9695783c0cfe5acd23b52701f93ee08fc23fae0` | unknown | procedural | 4 met |

- R-1 F-01 applied. Check that newly assigned storage nodes and gateway promotions are connected.
- R-1 F-02 applied. Use a redirect-free aggregate client and assert no redirected write occurs.
- R-1 F-03 applied. Enforce Garage's 1024-byte minimum and canonical lowercase IDs.
- R-1 F-04 applied. Confirm version, roles and parameters after all apply outcomes.
- R-1 F-05 applied. Keep and enforce the Garage 2.6.0 baseline before mutation.
- R-1 F-06 applied. Document completion of draining before staff take the former storage offline.

### R-1

FINDING: F-01
KIND: factual
SEVERITY: should-fix
WHERE: Owner summary, Stage, preview and apply, AC-01, AC-02, AC-03 and Test Plan
EVIDENCE: On a disposable Garage 2.6.0 cluster with replication factor three, I staged removal of a live storage role and added an unknown full node ID in the same zone. I did not apply the stage. Garage accepted the preview and assigned all 256 partitions for that zone to the unknown ID. The proposed preview check would therefore approve a layout that cannot place those replica copies.
PROPOSAL: Verify that newly assigned storage nodes, including gateway promotions, are connected before staging. Test an unknown or disconnected replacement, and retain coverage for replacing an offline role with a connected node.

FINDING: F-02
KIND: factual
SEVERITY: should-fix
WHERE: Role ownership and state, Stage, preview and apply, AC-03 and Test Plan
EVIDENCE: The generated ApplyClusterLayout and UpdateClusterLayout builders submit replayable POST bodies, and the general Garage client follows redirects by default. A 307 or 308 can repeat the mutation or forward it to a different endpoint even when the provider calls the generated method only once. See internal/garage/client.gen.go:4198, internal/garage/client.gen.go:6280, and internal/garage/client.go:69.
PROPOSAL: Require the aggregate resource's transport to reject redirects and test that a redirect never produces a second mutation request. Preserve the existing per-node transport behavior.

FINDING: F-03
KIND: factual
SEVERITY: should-fix
WHERE: Role ownership and state, AC-03 and Test Plan
EVIDENCE: The spec accepts any positive capacity, but Garage 2.6.0 rejects a storage capacity below 1024 bytes in src/api/admin/layout.rs:180-187. That endpoint also decodes hex identifiers, while its read response formats them as lowercase. Mixed-case versions of one ID could bypass a raw-string overlap check and conflict in the same stage.
PROPOSAL: Set the storage capacity floor to 1024 bytes and reuse the provider's canonical lowercase, 64-character ID validation in both collections. Test the capacity boundary, omitted gateway capacity, and mixed-case overlap.

FINDING: F-04
KIND: factual
SEVERITY: should-fix
WHERE: Stage, preview and apply, AC-02, AC-03 and Test Plan
EVIDENCE: The spec checks parameters on preview but confirms only the active version and roles after apply. Garage recalculates from the stage it sees when ApplyClusterLayout runs, so a parameter-only stage arriving between the last read and apply can produce the expected version and roles with different parameters. The specified recovery would report success despite that mismatch. See Garage 2.6.0 src/api/admin/layout.rs:253-274.
PROPOSAL: Include the expected parameters in committed readback confirmation, including after a lost response. Exercise a mismatch with the correct version and roles and require an uncertainty diagnostic without another apply.

FINDING: F-05
KIND: factual
SEVERITY: should-fix
WHERE: Owner summary, Stage, preview and apply, AC-01, AC-03 and Test Plan
EVIDENCE: The summary names Garage 2.6 and later compatible 2.x versions, while Design defines support by endpoint availability. I ran the existing native three-node Make fixture using Garage 2.0.0. The one-role preview rejected the invalid layout, and the three-role stage and apply succeeded once. The endpoint list alone therefore admits a version outside the stated floor.
PROPOSAL: Specify one support rule and test it. If 2.6 remains the floor, verify the version before any mutation and target 2.0 in the unsupported-version test. If support is capability-based, establish the lower version with the Terraform and OpenTofu rehearsal before advertising it.

FINDING: F-06
KIND: factual
SEVERITY: should-fix
WHERE: Owner summary, Stage, preview and apply, AC-04 and Test Plan
EVIDENCE: The summary describes decommissioning node roles, but the documentation criteria do not require operators to keep the removed node and its storage available until Garage finishes draining. Garage 2.6.0 reports nodes that still serve an older layout version as draining. See src/api/admin/cluster.rs:85-104.
PROPOSAL: Document that applying a removal starts the layout transition and that an operator should confirm Garage has finished draining the former role before taking its node or storage offline. Include that instruction in AC-04's documentation check.

## Sources

- [Issue #4](https://github.com/vhco-pro/terraform-provider-garage/issues/4) describes RF3 bootstrap and the existing per-node behavior.
- [Garage layout documentation](https://garagehq.deuxfleurs.fr/documentation/operations/layout/) describes asynchronous staging, one Admin node and the version constraints on applying layouts.
- [Garage Admin API](https://garagehq.deuxfleurs.fr/api/garage-admin-v2.html) defines role batches, previews and activation.

### R-2

CRITERION: AC-01 Terraform and OpenTofu bootstrap three native Garage nodes with replication factor three using one aggregate resource. All peers see a single version advance after one stage request and one apply request. A repeat plan is empty and an S3 write and read succeed.
VERDICT: met
EVIDENCE: `make test-layout` at `b9695783c0cfe5acd23b52701f93ee08fc23fae0` passed with Terraform and OpenTofu on separate native Garage 2.6.0 clusters. In each cluster, one stage and one apply assigned three storage roles. All four peers observed the new version, the repeat plan was empty, and S3 returned the bytes written.

CRITERION: AC-02 Creates, updates, imports and refreshes preserve unlisted roles and layout parameters. Gateway drift and a restored removal target produce corrective plans. Explicit removals and assignments can share one batch, including removal of an offline role with a connected replacement. Removing a map entry or destroying the aggregate leaves existing roles in Garage.
VERDICT: met
EVIDENCE: The committed `make test-layout` passed with both CLIs and verified import without writes, corrective plans for a missing gateway and a reappearing removal target, one-batch offline role replacement, and relinquishment without changing Garage. A supplemental native Terraform probe against the same implementation compared full role values and layout parameters, including an independently assigned gateway. The unlisted gateway survived assignment, replacement, explicit removal and relinquishment. The probe compared actual API readbacks after correcting its initial assumption about the gateway’s nullable capacity field.

CRITERION: AC-03 Invalid inputs, an unavailable new storage or promotion target, a pre-existing stage and an unsupported Garage version fail before staging. A failed stage, invalid preview, external stage, redirect or version conflict never triggers a retry or automatic revert. A lost apply response succeeds only when committed version, roles and parameters match.
VERDICT: met
EVIDENCE: The committed Go cases passed and checked write counts for invalid input, unknown storage, offline promotion, Garage 2.0, existing role and parameter stages, stage failure, invalid preview, a changed stage, redirects 307 and 308, and version conflict. Both native runs rejected a one-role RF3 preview without applying the layout. Supplemental loopback cases dropped the apply response and varied version, roles and parameters independently. Each mismatch produced an error and retained the prior Terraform state, while matching readback succeeded.

CRITERION: AC-04 Registry documentation contains an RF3 example, single-writer instructions, per-node adoption, pending-stage recovery and safe draining instructions. The build, Go tests, lint, existing local acceptance and native aggregate rehearsal run through Make.
VERDICT: met
EVIDENCE: At `b9695783c0cfe5acd23b52701f93ee08fc23fae0`, `make test-layout` ran `make build` and passed for both CLIs, including validation of the Registry example. `make test`, `make lint` and `make docs-validate` passed. Registry validation needed `GOFLAGS=-buildvcs=false` in the disposable Git archive. `make testacc` passed 35 acceptance tests with the existing static-token skip. Terraform and OpenTofu format checks passed. The Registry document includes the RF3 example, the single-writer rule, adoption through state removal and import, pending-stage recovery, and a check for completed draining before decommissioning.
