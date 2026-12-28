---
status: complete
status_description: "Local Make checks and independent review passed."
branch: feat/garage-write-only-key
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

The existing key resource and its state would continue to work as they do today. The new resource would own the key it provisions. Assign each ID to one provisioner per cluster. Destroying the resource would delete the key and retire that ID on the cluster. Recover or rotate with a new pair and move the grants before removing a working key.

The credential-bearing request would use verified HTTPS for remote Garage endpoints and would reject redirects. Literal loopback HTTP would remain available for the disposable test cluster. The resource would adopt Garage's effective name when no name is supplied.

The resource requires Terraform 1.11 or OpenTofu 1.11 or later. The local Make rehearsal passed on both the 1.11 release lines and the current test versions against disposable Vault and Garage. Independent review verified all four criteria. The local Go advisory scan reported the same reachable advisory IDs at the base and candidate revisions.

### Background

[The Vault request](https://github.com/DarkMukke/terraform-provider-garage/issues/6) passes both parts of the pair from an ephemeral Vault value. The existing provider rejected the equivalent ephemeral-variable configuration in Terraform 1.17.2 and OpenTofu 1.13.9 during the migration investigation. The old schema marks the secret sensitive and stores it in state (internal/provider/resource_key.go:68 and 82). Refresh requests the secret by default (internal/provider/resource_key.go:256).

Keeping the secret in a conventional variable lets the current resource work but puts it in state. Since state readers and saved plans can outlive a Vault lease, the opt-in write-only resource is preferable for projects that need an ephemeral input path.

## Scope

- Accept a Garage key ID and secret from Vault ephemeral inputs. Support a managed name and a durable non-secret ID for the existing permission resource.
- Cover creation, refresh, a name update, deletion and repeated plans on both CLIs. Keep the existing resource schemas and legacy behavior.
- Reuse the current Admin API client. Garage owns the key, Vault owns the input, and the CLI owns state and resource lifecycle.
- Provide local checks and a Vault example. Automatic key rotation, converting a legacy state entry to write-only in place, and Terraform CLI import of existing keys are outside this scope.

## Design

Add `garage_key_write_only` with `access_key_id_wo` and `secret_access_key_wo` as required sensitive write-only inputs, an optional computed name and computed `id`. Read the inputs from the current configuration during create, validate them before a write, and use Garage's existing ImportKey call to provision a new predefined pair. Store only the returned ID and effective name. Garage 2.6.0 returns `Imported key` when the request omits a name. The write-only fields stay null in state and plan, and provider-private fields carry no secret. An ID read from a Vault entry is intentionally durable once Garage reports the key. Both CLI engines support this contract starting in 1.11.

Request the key by ID without the secret during refresh. Use the existing name update and delete endpoints. Re-read state by the known ID after updating, and remove state only on a confirmed 404. Treat deletion of a missing key as converged. The new resource does not request the secret or call ImportKey during refresh, update or deletion.

Use verified HTTPS for remote endpoints and allow plaintext only for literal loopback IPs. Refuse redirects for the credential-bearing request, including statuses 307 and 308. Keep the existing transport behavior for the legacy key resource. Redact request values and server bodies from failure diagnostics.

Return a redacted diagnostic on an ambiguous create response. Do not retry the write automatically or adopt an occupied key. If Garage created the key before the response was lost, inspect the ID through the admin tools before deciding how to recover. A sequential replay must fail while the first key remains usable. Garage 2.6.0 checks for an occupied ID before writing, with separate operations. Assign one provisioner per cluster and key ID. State locking only coordinates operations against the same state and cannot protect separate states racing to create one key.

Require the secret source to be available for provisioning. If Vault is unavailable, the operator can recover the pair from an approved backup and supply it through ephemeral variables. Existing key access stays available while a plan cannot evaluate its Vault expression. Garage retains a deleted ID and rejects recreating the same pair. After out-of-band deletion, recover with a fresh ID and secret and restore the grants. Changing just a write-only value does not rotate a managed key. For planned rotation, provision a second resource with a different ID, verify the grant and consumer access, then remove the first key. Keep the new resource on its original provider version during a rollback until its state is deliberately moved or removed. A provider binary that predates the new resource cannot manage that state.

## Acceptance Criteria

- [x] AC-01: Terraform and OpenTofu create the predefined key with ephemeral variables and the Vault KV example, and store Garage's effective name when omitted. The durable ID matches the Garage key. A grant that uses that ID permits a private S3 operation.
      Evidence: `make test-write-only-key` passed against native Garage 2.6.0 and Vault 1.21.1. Both input paths stored the default name and expected ID and wrote and read an object through a private bucket grant.
- [x] AC-02: The secret is absent from saved plans, state, provider-private data and diagnostics after creation, refresh and a name update. Apply uses the current ephemeral input. Two final plans propose zero changes.
      Evidence: The Make rehearsal found neither synthetic secret in the plan entries, state or captured diagnostics. It changed both inputs after saving the plan and validated S3 access with the apply-time pairs. Name update, refresh and two no-op plans passed for both CLIs. The Go refresh test verified the API request omits the secret flag.
- [x] AC-03: Invalid pairs, a remote plaintext endpoint, redirects, an occupied ID and a lost response do not let the write-only credential reach an unintended destination or alter an existing key. Deleting a missing managed key converges. Recovery after out-of-band deletion succeeds with a fresh pair and restored grants.
      Evidence: Local Go tests blocked remote HTTP, untrusted TLS and redirect destinations and observed one request for a lost response. In the Make rehearsal, invalid and occupied pairs failed safely and the original pair still read the bucket. A deleted ID was rejected. A fresh pair restored private object access, and deleting an already-missing key completed.
- [x] AC-04: Existing configured, generated and imported `garage_key` instances behave as before. Documentation covers supported versions, destruction and rotation.
      Evidence: `make testacc` passed 64 top-level tests, including 35 acceptance tests, with the built-in static-token skip. Terraform and OpenTofu both reported identical schemas for the six existing resources and ten data sources. The pinned documentation generator and validator passed.

## Test Plan

| Criterion | Proof |
| --- | --- |
| AC-01 | Local Make check on Terraform 1.17.2 and OpenTofu 1.13.9 with disposable Garage 2.6.0. Use generated ephemeral values and a test Vault KV secret. Apply without a name and confirm Garage's default. Bind a private bucket grant through the computed ID. Read or write an object through that grant. |
| AC-02 | Search saved-plan entries, the JSON plan, raw local state, decoded provider-private data and captured diagnostics for the unique synthetic secret. Apply a saved plan with the current ephemeral input and verify access with that pair. Run refresh, update the name and run two detailed-exit-code plans on each CLI. Verify the request never sets ShowSecretKey in a focused transport test. |
| AC-03 | Use local Admin API fixtures for bad input, a deliberately dropped create response and redirect rejection. Prove a plaintext remote endpoint fails without a request and that the redirected destination receives no request. In Garage 2.6.0 try a second resource with the first ID and a different secret, then verify the first still works. Delete a test key out of band, verify the original pair cannot be reapplied, and recover with a new pair and grant. Also check provider deletion against an already-missing key. |
| AC-04 | Run existing key acceptance tests locally and compare legacy schema and state to the base. Generate and check the Registry reference and exercise the examples. |

## Tasks

- [x] T1 `internal/garage/client.go`, `internal/garage/client_test.go` - scoped transport accepts verified HTTPS or literal loopback HTTP and rejects redirects, with local transport tests (AC-02, AC-03)
  - Evidence: The focused tests first failed to compile because the scoped client was missing. They passed under the race detector after the change, and `make test` passed. A remote plaintext endpoint and an untrusted HTTPS certificate were rejected. Both redirect fixtures received zero requests at the redirected destination, and legacy redirects still worked.
- [x] T2 `internal/provider/provider.go`, `internal/provider/resource_key_write_only.go`, `internal/provider/resource_key_write_only_test.go` - new resource provisions with write-only values, maintains name and durable ID, and handles errors without exposing credentials (AC-01, AC-02, AC-03, AC-04)
  - Evidence: Schema and refresh tests first failed because the resource was missing. They passed after registration. The synthetic lost-response check saw one request and no state per create attempt. Refresh ignored the returned secret and did not ask for it. `make build`, `make lint` and `make test` passed locally.
- [x] T3 `Makefile`, `testdata/check_write_only_key.py`, `examples/resources/garage_key_write_only/resource.tf`, `docs/resources/key_write_only.md` - local Vault and Garage rehearsal checks both CLIs and generated reference describes provisioning, deletion and recovery (AC-01, AC-02, AC-03, AC-04)
  - Evidence: The published provider rejected both Vault ephemeral arguments in local Terraform and OpenTofu validation. The new Make target passed on Terraform 1.17.2 and 1.11.4 and OpenTofu 1.13.9 and 1.11.7. Existing acceptance, schema parity, generated documentation, lint and race-enabled tests all passed locally. No workflow changed.

## Open Questions

None.

## Review Log

| Date | Review | Kind | Commit | Model | Isolation | Outcome |
| --- | --- | --- | --- | --- | --- | --- |
| 2026-12-28 | R-1 | spec | `1b00c4229e295dac6238f0109ce14d2ab64f4d64` | unknown | procedural | Five advisory findings |
| 2026-12-28 | R-1 | spec | `4101da855b4943fe07da15d6187cfb10c99c4c99` | n/a | n/a | accepted by owner |
| 2026-12-28 | R-2 | implementation | `ae928d4ecfdf22648fece68544a158cc4248415d` | unknown | procedural | Four criteria met |
| 2026-12-28 | R-3 | implementation | `1ebd4300e0754bfd81d78685ce04855797400032` | unknown | procedural | Four criteria met after resolving the Makefile merge conflict |

### R-1

FINDING: F-01
KIND: factual
SEVERITY: should-fix
WHERE: Scope line 37, Design lines 42–46, AC-02 and AC-03
EVIDENCE: Reusing the client leaves a path for the Vault secret to leave the configured endpoint. The client follows redirects by default (`internal/garage/client.go:65–76`) and `ImportKey` builds a replayable request body (`internal/garage/client.gen.go:4992–5028`). Go can retain that body through a 307 or 308. Redacting diagnostics does not protect the request in transit. [Go HTTP client behavior](https://pkg.go.dev/net/http#Client.Do)
PROPOSAL: Require verified HTTPS for remote write-only requests, permit loopback HTTP for the disposable fixture, and reject redirects on the credential-bearing path. Add local transport checks for that behavior while preserving the legacy resource contract.

FINDING: F-02
KIND: factual
SEVERITY: should-fix
WHERE: Design line 46, AC-03 and its Test Plan row
EVIDENCE: Garage v2.6.0 reads the ID and inserts the key in separate operations. Two independent states can both see an unused ID before either writes. The sequential duplicate check would pass with an implementation that lets both states record ownership, after which destroying either resource could delete the key used by the other. [Garage ImportKey implementation](https://github.com/deuxfleurs-org/garage/blob/v2.6.0/src/api/admin/key.rs#L152-L175)
PROPOSAL: Specify one provisioner per cluster and key ID as an operational requirement unless Garage offers an atomic create guarantee. Keep the occupied-ID and lost-response checks, and state that independent state locks do not coordinate concurrent provisioning.

FINDING: F-03
KIND: factual
SEVERITY: should-fix
WHERE: Owner summary line 23, Design lines 44–48, AC-03 and its Test Plan row
EVIDENCE: A disposable Garage v2.6.0 fixture returned 200 on creation and deletion, 404 on refresh after deletion, and 409 `KeyAlreadyExists` when re-creating the same pair. The planned deletion check would pass while the next ordinary apply with the same Vault pair fails.
PROPOSAL: Document that deletion retires an ID on the same cluster. Exercise out-of-band deletion and the next apply, then verify recovery with a fresh pair and grants.

FINDING: F-04
KIND: factual
SEVERITY: should-fix
WHERE: AC-02 and its Test Plan row
EVIDENCE: The proof inspects the JSON plan but does not inspect the saved plan artifact. An implementation could copy the secret into opaque provider-private plan data, such as a deferred create input, and pass the JSON plan inspection.
PROPOSAL: Inspect the unpacked saved-plan payload and raw state for the synthetic secret, including provider-private data. Verify that apply takes the secret from the current ephemeral input.

FINDING: F-05
KIND: factual
SEVERITY: should-fix
WHERE: Scope line 35, Design lines 42–44, AC-01 and AC-02 and their Test Plan rows
EVIDENCE: A disposable Garage v2.6.0 fixture returned `Imported key` when the name was omitted. The plan leaves the optional name's state semantics unspecified, and the proof can supply a name throughout. A resource that plans null and returns the server default would then fail only for users who omit the name. The current proof also allows an S3 operation that does not require the named bucket grant.
PROPOSAL: Specify how an omitted name takes Garage's effective value and cover create without a name before checking a name update against Garage. Bind the test grant through the computed `id` and use an S3 operation that requires that grant.

### R-2

TARGET: ae928d4ecfdf22648fece68544a158cc4248415d

CRITERION: AC-01 Terraform and OpenTofu create the predefined key with ephemeral variables and the Vault KV example, and store Garage's effective name when omitted. The durable ID matches the Garage key. A grant that uses that ID permits a private S3 operation.
VERDICT: met
EVIDENCE: `make test-write-only-key` passed on Terraform 1.17.2 and OpenTofu 1.13.9 against local Garage 2.6.0 and Vault 1.21.1. Both input paths stored the expected key ID and effective name and wrote and read an object using the private bucket grant. A separate local run also exercised the committed Vault KV example on both CLIs.

CRITERION: AC-02 The secret is absent from saved plans, state, provider-private data and diagnostics after creation, refresh and a name update. Apply uses the current ephemeral input. Two final plans propose zero changes.
VERDICT: met
EVIDENCE: The local rehearsal changed the input secret after saving the plan and validated S3 access with the apply-time secret for both CLIs. It checked the saved plan payloads, state and backup, including decoded private fields, and captured diagnostics for both synthetic secrets. Refresh and name update passed, as did two subsequent zero-change plans per input path. The unit test verified that refresh never asks Garage for the secret.

CRITERION: AC-03 Invalid pairs, a remote plaintext endpoint, redirects, an occupied ID and a lost response do not let the write-only credential reach an unintended destination or alter an existing key. Deleting a missing managed key converges. Recovery after out-of-band deletion succeeds with a fresh pair and restored grants.
VERDICT: met
EVIDENCE: Local unit tests blocked a remote HTTP endpoint and 307 and 308 redirects before the destination received credentials. The simulated lost response produced one write attempt with no retry and no state adoption. The local Garage rehearsal rejected an invalid pair and an occupied ID while the original credential retained private S3 access. It rejected reusing a retired ID, restored access with a fresh pair and grant, and converged when destroying an already-missing key.

CRITERION: AC-04 Existing configured, generated and imported `garage_key` instances behave as before. Documentation covers supported versions, destruction and rotation.
VERDICT: met
EVIDENCE: Terraform and OpenTofu matched the exact claim base for configured legacy key provisioning and no-op plans, and returned identical schemas for the six existing resources and ten data sources. Local `make testacc` passed 35 acceptance tests, including legacy generate, update and import, with one built-in static-token skip. `make test` and `make lint` passed. `make docs` reproduced the committed Registry page byte for byte, and `make docs-validate` passed. The page covers supported versions, ID retirement on destruction, and rotation with a fresh pair and grant changes.

### R-3

TARGET: 1ebd4300e0754bfd81d78685ce04855797400032

CRITERION: AC-01 Terraform and OpenTofu create the predefined key with ephemeral variables and the Vault KV example, and store Garage's effective name when omitted. The durable ID matches the Garage key. A grant that uses that ID permits a private S3 operation.
VERDICT: met
EVIDENCE: `make test-write-only-key` passed on Terraform 1.17.2 and 1.11.4 and OpenTofu 1.13.9 and 1.11.7 against local Garage 2.6.0 and Vault 1.21.1. Both input paths stored the expected ID and Garage's default name and wrote and read an object through the private bucket grant. A separate local run also passed with the committed Vault KV example in Terraform and OpenTofu.

CRITERION: AC-02 The secret is absent from saved plans, state, provider-private data and diagnostics after creation, refresh and a name update. Apply uses the current ephemeral input. Two final plans propose zero changes.
VERDICT: met
EVIDENCE: The local rehearsal changed the input secret after saving the plan and used the apply-time pair for S3 access. It checked the saved-plan payloads, state and backup, including decoded private fields, and captured diagnostics for both synthetic secrets. Refresh, name update, and two subsequent zero-change plans per input path passed on both CLIs. The race-enabled unit suite verified that refresh never asks Garage for the secret.

CRITERION: AC-03 Invalid pairs, a remote plaintext endpoint, redirects, an occupied ID and a lost response do not let the write-only credential reach an unintended destination or alter an existing key. Deleting a missing managed key converges. Recovery after out-of-band deletion succeeds with a fresh pair and restored grants.
VERDICT: met
EVIDENCE: `make test` passed focused checks for remote HTTP, untrusted TLS, 307 and 308 redirects with zero requests at the redirected endpoint, and an ambiguous response with one write attempt and no state adoption. The native Garage rehearsal rejected an invalid pair and an occupied ID while the original key retained private S3 access. It rejected reusing a retired ID, restored access with a fresh pair and grant, and converged when destroying an already-missing key.

CRITERION: AC-04 Existing configured, generated and imported `garage_key` instances behave as before. Documentation covers supported versions, destruction and rotation.
VERDICT: met
EVIDENCE: Configured legacy key provisioning and no-op plans matched the exact current-main parent in Terraform and OpenTofu, as did six legacy resource schemas and ten data-source schemas. `make testacc` passed 35 acceptance tests, including key generation and import, with one built-in static-token skip. `make test-migration` passed on both CLIs with zero-change plans and the original key reading the original object. `make lint` passed. `make docs` reproduced the committed Registry page byte for byte, and `make docs-validate` passed.

## Sources

- [Terraform write-only arguments](https://developer.hashicorp.com/terraform/plugin/framework/resources/write-only-arguments) explains CLI version support and retrieval from configuration.
- [OpenTofu write-only attributes](https://opentofu.org/docs/language/ephemerality/write-only-attributes/) describes supported versions and state behavior.
- [Garage Admin API specification](https://garagehq.deuxfleurs.fr/api/garage-admin-v2.json) documents the existing key operations.
- [Garage 2.6.0 ImportKey implementation](https://github.com/deuxfleurs-org/garage/blob/v2.6.0/src/api/admin/key.rs#L152-L175) shows the separate duplicate check and write. The local review fixture confirmed the default name and rejection of a retired ID.
- [Go HTTP request redirects](https://pkg.go.dev/net/http#Client.Do) explain why the credential-bearing client must reject redirects.
