---
status: draft
status_description: "Draft for advisory review and owner acceptance."
issue: https://github.com/vhco-pro/terraform-provider-garage/issues/16
goal: "Provision a predefined Garage access key from Vault ephemeral values without storing its secret in Terraform or OpenTofu artifacts."
covers:
  - internal/provider/
  - internal/garage/
  - docs/resources/
  - examples/resources/
  - testdata/
  - Makefile
---

# Plan: Provision a Garage key with write-only credentials

## Context

### Owner summary

People already store Garage key pairs in Vault. Both CLI engines reject using Vault ephemeral values with the existing `garage_key` arguments because those arguments can end up in state. An opt-in `garage_key_write_only` resource would let Terraform and OpenTofu send the pair to Garage during creation. Garage would return the same key ID as a normal output for permission grants. The ID is a durable resource identifier. The secret would remain available from the original secret store.

The existing key resource and its state would continue to work as they do today. The new resource would own the key it provisions. Destroying it would delete the key. It would only accept a predefined pair for creation, with an explicit error if that ID already exists. The existing key would stay usable if the same import were accidentally retried. A client that needs to rotate credentials can provision a new key and move its grants before deleting the old one.

This proposal requires Terraform 1.11 or later or OpenTofu 1.11 or later for the write-only resource. The verification will run against disposable Garage with both CLIs through a local Make target. We already reproduced the validation failure on the existing resource. The proposed resource and its state guarantees still need implementation and proof.

### Background

[The Vault request](https://github.com/DarkMukke/terraform-provider-garage/issues/6) passes both parts of the pair from an ephemeral Vault value. The existing provider rejected the equivalent ephemeral-variable configuration in Terraform 1.17.2 and OpenTofu 1.13.9 during the migration investigation. The old schema marks the secret sensitive and stores it in state (internal/provider/resource_key.go:68 and 82). Refresh requests the secret by default (internal/provider/resource_key.go:256).

Keeping the secret in a conventional variable lets the current resource work but puts it in state. Since state readers and saved plans can outlive a Vault lease, the opt-in write-only resource is preferable for projects that need an ephemeral input path.

## Scope

- Accept a Garage key ID and secret from Vault ephemeral inputs. Support a managed name and a durable non-secret ID for the existing permission resource.
- Cover creation, refresh, a name update, deletion and repeated plans on both CLIs. Keep the existing resource schemas and legacy behavior.
- Reuse the current Admin API client. Garage owns the key, Vault owns the input, and the CLI owns state and resource lifecycle.
- Provide local checks and a Vault example. Automatic key rotation, converting a legacy state entry to write-only in place, and Terraform CLI import of existing keys are outside this scope.

## Design

Add `garage_key_write_only` with `access_key_id_wo` and `secret_access_key_wo` as required sensitive write-only inputs, an optional name and computed `id`. Read the inputs from configuration during create, validate them before a write, and use Garage's existing ImportKey call to provision a new predefined pair. Put only the returned ID and name in ordinary state. The write-only fields stay null in state and plan. An ID read from a Vault entry is intentionally durable once Garage reports the key. Both CLI engines support this contract starting in 1.11.

Request the key by ID without the secret during refresh. Use the existing name update and delete endpoints. Re-read state by the known ID after updating, and remove state only on a confirmed 404. Treat deletion of a missing key as converged. The new resource does not request the secret or call ImportKey during refresh, update or deletion.

Return a redacted diagnostic on an ambiguous create response. Do not retry a write automatically or adopt an already-existing key. Two concurrent creates of the same ID must leave at most one Garage key. If Garage created the key before the response was lost, inspect the ID through the admin tools before deciding how to recover. A replay must not replace the first key or grant permissions to the wrong one. Redact request values and server bodies from failure diagnostics. Terraform and OpenTofu own locking for a single state.

Require the secret source to be available for provisioning. If Vault is unavailable, the operator can recover the same pair from an approved backup and supply it through ephemeral variables. Existing key access stays available while a plan cannot evaluate its Vault expression. Changing just a write-only value does not rotate a managed key. Provision a second resource with a different ID, verify the grant and consumer access, then remove the first key. Keep the new resource on its original provider version during a rollback until its state is deliberately moved or removed. A provider binary that predates the new resource cannot manage that state.

## Acceptance Criteria

- [ ] AC-01: Terraform and OpenTofu create the predefined key with ephemeral variables and the Vault KV example. The durable ID matches the Garage key and can be used in a permission grant.
- [ ] AC-02: The secret is absent from plans, state and provider diagnostics after creation, refresh and a name update. Two final plans propose zero changes.
- [ ] AC-03: Invalid pairs, an occupied ID and a lost response do not modify an existing key or expose its secret. A second create fails safely. Deleting a missing managed key converges.
- [ ] AC-04: Existing configured, generated and imported `garage_key` instances behave as before. Documentation covers supported versions, destruction and rotation.

## Test Plan

| Criterion | Proof |
| --- | --- |
| AC-01 | Local Make check on Terraform 1.17.2 and OpenTofu 1.13.9 with disposable Garage 2.6.0. Use generated ephemeral values and a test Vault KV secret. Apply with both CLIs and make an S3 request with the original credentials. |
| AC-02 | Inspect the JSON plan, raw local state and published diagnostics for the unique synthetic secret. Run refresh, update the name and run two detailed-exit-code plans on each CLI. Verify the request never sets ShowSecretKey in a focused transport test. |
| AC-03 | Use local Admin API fixtures for bad input and a deliberately dropped create response. In Garage 2.6.0 try a second resource with the first ID and a different secret, then verify the original key still works. Delete the test key in Garage before running the provider delete check. |
| AC-04 | Run existing key acceptance tests locally and compare legacy schema and state to the base. Generate and check the Registry reference and exercise the examples. |

## Tasks

None yet.

## Open Questions

None.

## Review Log

| Date | Review | Kind | Commit | Model | Isolation | Outcome |
| --- | --- | --- | --- | --- | --- | --- |

## Sources

- [Terraform write-only arguments](https://developer.hashicorp.com/terraform/plugin/framework/resources/write-only-arguments) explains CLI version support and retrieval from configuration.
- [OpenTofu write-only attributes](https://opentofu.org/docs/language/ephemerality/write-only-attributes/) describes supported versions and state behavior.
- [Garage Admin API specification](https://garagehq.deuxfleurs.fr/api/garage-admin-v2.json) documents the existing key operations.
