# ADR 002. Aggregate cluster layout management

Status proposed. [Garage issue #4](https://github.com/vhco-pro/terraform-provider-garage/issues/4)

## Context

`garage_layout_node` stages and applies one role at a time. Ordering three
resources with `depends_on` cannot make an intermediate layout valid if Garage
requires more replicas than the first role can supply. The API accepts a list
of role changes in `UpdateClusterLayout`, previews the staged layout separately,
and applies the full staged layout at the next version. The staged role changes
belong to the cluster; `RevertClusterLayout` can clear another operator's work.

## Options

| Option | Effect |
| --- | --- |
| Add one aggregate resource, keep the per-node resource | Supports multi-node bootstrap with one apply and gives existing users a deliberate adoption path. Requires an exclusive ownership rule for each cluster. |
| Add the aggregate resource and deprecate the per-node resource | Reduces the number of long-term management models, but forces users with working state to schedule a handover. |
| Retain per-node management and explicit ordering | Needs no state migration. Users still need a separate bootstrap procedure where partial layouts violate replication constraints. |

## Proposed decision

Add one optional aggregate resource and retain the existing per-node type.
Use a map keyed by Garage node ID, with each value holding zone, capacity and
tags. Node IDs have stable API identity across hostname changes. Omitted
capacity represents a gateway. Expose live roles in the aggregate read so
out-of-band role drift appears in planning. A connected peer without an
assigned role does not become a managed role.

Treat removal from the role map as a requested removal. Reject unsafe layouts
during preview before applying, including a layout that would violate the
replication factor. Require explicit permission before an aggregate resource
destruction can remove configured roles. Users can elect to unmanage the
aggregate using Terraform's state handover features.

To adopt an existing cluster, first capture the active roles and stage a
no-change plan using the aggregate view. Coordinate an exclusive state handover
from per-node resource addresses to the aggregate. Use import and removal
from state without destroying roles. Protect the backup and pause other
layout writers until the aggregate plan has no changes. Different states
cannot share a provider-local lock, so the operator must enforce a single
writer across Terraform, the Garage CLI, and direct API consumers.

## Apply and failure recovery

Read the active version and staged changes before writing. Decline to stage
over existing staged work. Stage a single role batch, verify the staged
content, preview, and apply once with the next version. Read back the live
version and desired roles. After a lost or ambiguous response, reconcile those
observations before retrying or updating state.

If stage or apply fails, report the active version, the intended operation,
and whether the staged batch is still visible. Avoid an automatic global
revert. Garage exposes no caller-owned staging transaction, so the provider
cannot prove another writer did not add changes between a verification read
and revert. Document manual recovery for still-staged roles and keep failed
removals visible in Terraform state.

Keep zone redundancy out of the first role-management change unless the
accepted spec includes its upgrade, drift and removal semantics.

## Native Garage rehearsal

Three loopback Garage 2.6.0 instances with replication factor three joined one
disposable cluster. Preview rejected a single staged storage role and left
the active version unchanged. A batch of three roles previewed successfully,
applied with one version increase, and all three nodes reported that version.
This check exercised the Garage Admin API directly. The Terraform resource
and its ownership and failure behavior still need implementation and tests.

## Verification required before implementation can ship

Use a disposable native multi-node Garage fixture under a local Make target.
Verify replication-factor-three bootstrap with one layout version increase,
a gateway role, a repeated no-op plan, a rejected undersized layout, out-of-band
drift, external staging refusal, an ambiguous apply response, and a no-replace
handover from per-node state. Exercise supported Garage versions and both CLIs.
