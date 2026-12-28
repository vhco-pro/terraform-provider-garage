---
status: complete
branch: feat/garage-bucket-lifecycle
status_description: "Lifecycle behavior passed local Make verification and independent implementation review."
issue: https://github.com/vhco-pro/terraform-provider-garage/issues/9
goal: "Manage object expiration and incomplete multipart upload cleanup on a Garage bucket without disturbing lifecycle rules that Terraform does not own."
covers:
  - internal/provider/resource_bucket.go
  - internal/provider/resource_bucket_lifecycle.go
  - internal/provider/resource_bucket_lifecycle_test.go
  - internal/provider/resource_bucket_cors_test.go
  - internal/garage/client.gen.go
  - internal/garage/openapi/spec.json
  - docs/resources/bucket.md
  - examples/resources/garage_bucket/resource.tf
  - testdata/
  - Makefile
---

# Plan: Manage Garage bucket lifecycle rules

## Context

### Owner summary

Add an optional `lifecycle_rules` list to `garage_bucket` for object expiration
and incomplete multipart upload cleanup. An omitted or null list leaves any
existing lifecycle policy under its current owner, including after import.
An explicit empty list clears the policy. A nonempty list manages the whole
ordered policy and exposes external changes as drift, including a policy added
after Terraform clears it.

Garage applies expiration to existing matching objects as well as future
objects. An active scan can still use the prior policy after a clear,
disable, or replacement, and queued changes can still take effect. Once
an object expires or an upload is aborted, restoring the Terraform
configuration cannot recover it. The example uses a dedicated
prefix, a retention period in positive days, and a separate prefix-only
multipart cleanup rule. Garage 2.6.0 applies object size bounds to completed
objects and ignores those bounds when processing upload aborts. The provider
will reject size bounds on any rule with an abort action so a narrower-looking
rule cannot abort a broader set of uploads.

Managing the policy requires Garage 2.6.0 or a compatible later 2.x release
and an Admin API token that can read `GetClusterStatus`. An unsupported node
or unreadable cluster status stops a managed write before a bucket is created
or updated. A managed read or write confirmation requires evidence of support
before an absent policy field can be treated as empty. Existing configurations
with the lifecycle field omitted keep their existing token requirements. Acceptance authorizes implementation and
local Make verification. Merging and release retain their separate approvals.

### Background

Bucket operators can currently set expiration and multipart cleanup separately
through Garage's S3 API. That leaves retention intent outside Terraform,
where an operator can miss drift or keep retrying uploads that Garage has
already aborted. A single optional bucket attribute lets Terraform manage
the policy while leaving existing manual ownership intact for other buckets.

The CORS work in [PR #25](https://github.com/vhco-pro/terraform-provider-garage/pull/25)
established an explicit distinction between omitted and empty bucket policies,
a version check before writes, and readback after an ambiguous response.
Garage 2.6.0's Admin API exposes lifecycle policy through the same bucket
read and update operations. Garage 2.0.0 can return success for the update
while leaving the lifecycle field absent from readback. The independent
reviewer seeded a legacy policy through S3 and confirmed that the 2.0.0
Admin API accepted an empty list while the policy remained active.

A local Make rehearsal against disposable native Garage 2.6.0 and 2.0.0
confirmed the version difference. On 2.6.0 the two rules round-tripped, an
unrelated quota change preserved them, and an empty collection cleared them.
A non-midnight expiration time was rejected. In a separate pass of the native
lifecycle worker, a due date expired a matching existing object. An object
at the excluded size boundary, an object under another prefix, and a fresh
incomplete upload remained after Garage reported the scan complete and the
object insertion queue drained. The rehearsal read back the abort interval
and verified fresh-upload preservation. The Terraform and OpenTofu feature
tests below remain to be implemented.

## Scope

Expose rule status, optional rule ID, key-prefix and strict object-size
filters, expiration after a positive number of days or on a calendar
date, and incomplete multipart upload cleanup after a positive number of
days. Preserve CORS, website, quota and bucket identity behavior. Storage
class transitions, version-specific retention, and unsupported S3 lifecycle
fields stay outside this feature. Garage schedules and executes expiration
and cleanup through its lifecycle worker.

## Design

### Terraform configuration and validation

Use an optional ordered list of rule objects with optional `id`, a required
`enabled` boolean, optional `filter`, optional `expiration` and optional
`abort_incomplete_multipart_upload`. Require at least one action in each
configured rule. Encode the boolean as Garage's `Enabled` or `Disabled`
status. Preserve the order returned by Garage.

The optional filter accepts `prefix`, `object_size_greater_than` and
`object_size_less_than`. A filter with multiple conditions uses Garage's
`And` wrapper internally. All supplied conditions must match. Size bounds
are nonnegative bytes and operate as strict inequalities. When both bounds
are present they must leave room for at least one whole-byte size. Normalize
an empty filter like an omitted filter. Omission matches every key and size
in the bucket. Reject an abort action combined with either size bound in
desired configuration. Operators who need size-limited expiration and
prefix-based upload cleanup use separate rules. A managed refresh still
represents a rule Garage returns with both size bounds and an abort action
so the operator can observe and remove the external policy.

An expiration takes exactly one of `days` or `date`. An abort action takes
`days_after_initiation`. Validate days in the range from 1 to 2,147,483,647
before converting to Garage's integer payload. Accept calendar dates as
`YYYY-MM-DD` or `YYYY-MM-DDT00:00:00Z`; validate the calendar and compare
the two spellings by date. Preserve the planned or prior spelling in state
on equivalent readback. A user edit to the other spelling may update
Terraform state without writing the policy. Invalid desired rules fail
before bucket creation or update.

Garage scans lifecycle rules in a background pass. For day-based expiry
and abort actions, Garage counts days from the UTC day after the relevant
object version or upload timestamp. The daily scan and absolute-date
eligibility follow the worker's time zone, which defaults to UTC and can
use the host's local time zone when configured. A past date can make
existing matching objects eligible during the next pass. Disabled rules
remain stored and are skipped under the new policy. The docs example
starts with a narrow prefix and a day-based retention period. It explains
that a scan already using the previous policy can finish and queued
expiry or abort actions can still take effect after a policy change.

### State, writes and recovery

Reuse the bucket Admin API, version guard and readback approach from CORS.
Omitting lifecycle leaves it unmanaged and sends no lifecycle field. Import
starts unmanaged. An explicit empty list is still managed, so Terraform
detects a rule added externally after a clear. Removing the argument
relinquishes control without clearing Garage.

Check cluster support at the configured Admin endpoint before creating a
bucket with explicit lifecycle, including an empty list, or updating its
managed lifecycle policy. Require the nodes reported by cluster status to
have a usable 2.6 or later compatible 2.x version. During managed refresh,
adoption, and write confirmation, interpret a missing lifecycle field as
empty only after checking support at that endpoint. Refresh the capability
check for absent readback after a write. If support is unavailable, report
the version or permission problem and preserve the prior managed state
and bucket ID. Unmanaged lifecycle remains null and adds no cluster-status
requests.

Managed lifecycle expects a direct Garage Admin endpoint or a proxy that
routes only to compatible nodes in the same cluster. Cluster status covers
reported nodes. Operators with a proxy must ensure compatible routing
because the Admin API cannot attest the proxy's backend inventory. Document
that deployment requirement and the managed scope for the existing token.

Send only changed settings in a lifecycle-only update. Include CORS,
website, or quota fields when their own planned changes are part of the same
apply. Keep unmodified policies out of the request. When adopting a policy
that already matches the explicit configuration, record ownership without
issuing a lifecycle write. Terraform state locking serializes applies to one
state. Use one owner per bucket policy across independently managed states,
since the Admin API replaces a whole policy and has no per-rule lock.

After a lost or ambiguous update response, read the known bucket once and
compare all settings the request attempted to change. Confirm the result
only when readback matches. This verifies the stored settings. Garage's
background worker may still be processing the previous policy. After
bucket creation, retain the confirmed bucket ID even if the policy update
cannot be verified. Give the operator
the ID and recovery steps before retrying. Use the existing identity and
import path for state recovery. To roll back to an older provider, relinquish
the new argument before downgrading and restore a compatible state backup
when necessary. Keep the existing policy in Garage until deliberately
cleared or changed.

## Acceptance Criteria

- [x] AC-01: Terraform and OpenTofu round-trip ordered lifecycle rules with a day- or date-based expiration, supported filters, a disabled rule and a prefix-only multipart abort rule on Garage 2.6.0. An equivalent expiration-date edit sends no lifecycle update and is followed by two no-change plans.
      Evidence: The local Make rehearsal passed both CLIs against Garage 2.6.0. It verified live ordered rules, both action ages, equivalent date handling without a policy write and two no-change plans. R-2 independently verified the result.
- [x] AC-02: Existing and imported buckets keep external rules when the list is omitted. Removing the argument preserves the policy. An empty list clears it and still detects and repairs future drift, including a Garage-accepted rule with size bounds and an abort action. A lifecycle-only request preserves CORS, website and quota settings. Combined changes apply together, and confirmed readback after an ambiguous response keeps the original bucket ID.
      Evidence: The native Make run verified unmanaged import, relinquishing ownership, explicit empty policy drift repair, scoped and combined payloads and lost-response recovery. The focused Go tests covered conflicting and unavailable readbacks. R-2 independently verified the result.
- [x] AC-03: Invalid actions, dates, age bounds and filter combinations fail before server writes. Explicit management, including an empty clear, reports an actionable error before bucket creation or update on an unsupported or unreadable server. Managed refresh and write confirmation never infer an empty policy from an unsupported endpoint. Omitted configuration retains existing behavior and permissions on Garage 2.0.0.
      Evidence: The focused Go tests checked old and unknown versions, denied cluster status, and a rollback during clear confirmation. The native Make run checked invalid configurations and old Garage with restricted tokens in both CLIs. The existing local acceptance suite passed 35 cases with one static-token skip. R-2 independently verified the result.
- [x] AC-04: The local native Garage worker proof expires an already-uploaded object matching a due date and the configured filters. Objects outside the prefix or at an excluded size boundary remain available after the scan completes and its object queue drains. A fresh incomplete upload remains listed and the live abort interval matches the configuration. Documentation explains permanent effects, safe prefixes, the worker schedule, in-flight work after policy changes and the multipart size restriction.
      Evidence: The native worker expired the matching objects after applying the configuration to pre-existing data. Once the queue drained, both size boundaries, the other prefix and the fresh upload remained. Both CLIs read back the configured abort interval. Registry docs validation and both example format checks passed in R-2.

## Test Plan

| Criterion | Proof |
| --- | --- |
| AC-01 | Add `make test-lifecycle` to exercise Terraform and OpenTofu against disposable native Garage 2.6.0. Read back the live policies and check supported wire shapes and ordering. Change between equivalent date spellings, verify zero lifecycle writes, then expect two no-change plans after refresh. |
| AC-02 | Seed an external policy, import the bucket unmanaged, apply an unrelated change and read back the unchanged policy. Adopt it and clear it. Seed a Garage-accepted rule with size bounds and an abort action externally. Verify managed-empty refresh exposes that drift, reapply the same explicit empty list, confirm live removal, and require a no-change plan. Relinquish ownership and verify the next external rule persists. Inspect lifecycle-only and combined payloads. Drop the settings response after successful writes during create and update. Confirm no replacement or second write after matching readback. Simulate failed readback and a combined readback with matching lifecycle but one mismatched accompanying setting. Require the recovery diagnostic and retain the known bucket ID. |
| AC-03 | Verify validation failures send no bucket writes. For explicit empty and nonempty lists, observe that unsupported, unknown and unauthorized status prevents both `CreateBucket` and `UpdateBucket`. Run both CLIs against native Garage 2.0.0 with a token scoped to the existing bucket operations for the omitted case. Assert omission sends no cluster-status request. Seed an S3 lifecycle policy on 2.0.0 and verify managed refresh rejects absent Admin readback. Exercise a capability change during clear confirmation and verify it rejects absent readback and retains the known state. Rerun `make testacc` for legacy bucket behavior. |
| AC-04 | In the disposable 2.6.0 fixture, seed matching and nonmatching existing objects and a fresh multipart upload. Apply a due date. Restart only the owned fixture after moving its daily worker checkpoint aside. Observe the new scan completion via `lifecycle-last-completed` and the local object insertion queue draining before verifying the target and controls. Read back the abort interval and verify the fresh upload remains. Validate the Registry documentation, scoped example and local Make target. |

## Tasks

- [x] T1 `internal/provider/resource_bucket.go`, `internal/provider/resource_bucket_lifecycle.go`, `internal/provider/resource_bucket_lifecycle_test.go`, `internal/provider/resource_bucket_cors_test.go` - Run `make testfilter FILTER=TestBucketLifecycle` before and after implementing lifecycle validation, state, capability checks and bucket writes. Run the existing CORS tests too (AC-01, AC-02, AC-03).
  - Evidence: `make testfilter FILTER=TestBucketLifecycle` failed before implementation because the ordered lifecycle attribute was absent. `make testfilter FILTER=TestBucket` then passed the lifecycle and CORS cases, including no writes on validation or capability failures and verified recovery after a lost response.
- [x] T2 `Makefile`, `testdata/check_bucket_lifecycle.py`, `testdata/check_bucket_cors.py`, `internal/provider/resource_bucket.go`, `internal/provider/resource_bucket_lifecycle.go`, `internal/provider/resource_bucket_lifecycle_test.go`, `docs/resources/bucket.md`, `examples/resources/garage_bucket/resource.tf` - Run `make test-lifecycle` on native Garage with both CLIs and exercise expiry and preservation after the worker finishes. Run `make testacc` and `make docs-validate` locally (AC-01, AC-02, AC-03, AC-04).
  - Evidence: `make test-lifecycle`, `make test-cors`, `make testacc`, `make test`, `make lint` and `make docs-validate` passed locally. The GoReleaser snapshot built all six configured archives. The Go vulnerability scanner found the same 13 advisory IDs on main.

## Open Questions

None.

## Review Log

| Date | Review | Kind | Commit | Model | Isolation | Outcome |
| --- | --- | --- | --- | --- | --- | --- |
| 2026-12-28 | R-1 | spec | `1de703a` | unknown | procedural | 7 should-fix |
| 2026-12-28 | R-1 | spec | `878809a1a8c8690fb2cf09e2f451ca6f8ed541a9` | n/a | n/a | accepted by owner |
| 2026-12-28 | R-2 | implementation | `6870d79465751e5029dc97db1fc774409043867e` | unknown | procedural | 4 met |

- R-1 F-01 applied. Documented worker time zones, cached policy and queued actions.
- R-1 F-02 applied. Added capability checks for absent managed readback and explicit routing requirements.
- R-1 F-03 applied. Preserved date equivalence for API comparisons and allowed a configuration-only state update.
- R-1 F-04 applied. Restricted the abort and size validation to desired configuration and covered external drift.
- R-1 F-05 applied. Required a verified second clear and combined settings mismatch recovery.
- R-1 F-06 applied. Added scoped-token cases and assertions for both bucket write operations.
- R-1 F-07 applied. Waited for the scan and object queue in Make and specified the same proof for the feature test.

### R-1

FINDING: F-01
KIND: factual
SEVERITY: should-fix
WHERE: Owner summary, Terraform configuration and validation, State, writes and recovery, AC-04 and its Test Plan row
EVIDENCE: The draft says clearing a policy stops future evaluation of its rules. Garage 2.6.0 caches the bucket record while scanning its objects and queues expiry and abort changes separately. After a successful clear or replacement, an active scan can still expire objects or abort uploads under the prior policy. The worker also uses the configured timezone for its daily pass and date eligibility, while it computes object and upload age from the UTC timestamp. [Garage 2.6.0 lifecycle worker](https://github.com/deuxfleurs-org/garage/blob/v2.6.0/src/model/s3/lifecycle_worker.rs#L210-L420)
PROPOSAL: State that clearing, disabling or replacing a rule changes the stored policy and can leave work from an active scan or queued operations in effect. Explain the worker's configurable schedule and distinguish stored-policy confirmation from worker completion.

FINDING: F-02
KIND: factual
SEVERITY: should-fix
WHERE: Owner summary, State, writes and recovery, AC-02 and AC-03 and their Test Plan rows
EVIDENCE: In an independent disposable Make run, Garage 2.0.0 accepted an Admin `lifecycleRules: []` request and returned responses without `lifecycleRules`, while the policy seeded through S3 remained in effect. The native 2.6.0 wire probe also returned a missing field after a successful clear. The proposed managed refresh and clear confirmation can therefore report an empty policy if an older backend serves the request, such as after a server rollback or a change behind a proxy. `internal/garage/client.gen.go:774` describes the cluster status response as a list of connected and layout nodes, which does not establish a proxy's backend inventory.
PROPOSAL: Specify how managed reads and write confirmation establish that the Admin endpoint supports lifecycle before interpreting an absent field as empty. Exercise a managed-empty refresh or clear against a backend that cannot report the S3 policy, while preserving the existing unmanaged permissions and request path.

FINDING: F-03
KIND: factual
SEVERITY: should-fix
WHERE: Terraform configuration and validation, AC-01 and its Test Plan row
EVIDENCE: The design promises no plan difference between two configured date spellings. Terraform requires the planned known string to match configuration. Framework semantic equality can preserve the prior spelling on refresh or the planned spelling after apply, but is not consulted to suppress an edit from one known configured string to another. AC-01 could reject a correct implementation that recognizes the same Garage date and sends no lifecycle update. [Terraform plan consistency rules](https://developer.hashicorp.com/terraform/plugin/framework/resources/plan-modification#terraform-data-consistency-rules), [Framework semantic equality](https://developer.hashicorp.com/terraform/plugin/framework/handling-data/types/custom#semantic-equality)
PROPOSAL: Keep date spelling equivalence for API comparison and refresh. If both input spellings remain supported, allow a configuration-only state update when the user changes spelling and prove that it sends no lifecycle write and converges on both CLIs.

FINDING: F-04
KIND: factual
SEVERITY: should-fix
WHERE: Terraform configuration and validation, State, writes and recovery, AC-02 and its Test Plan row
EVIDENCE: Garage accepts and returns rules with an abort action and size bounds, even though its abort worker ignores the bounds. A provider that applies its configuration validators when reading managed state could pass AC-02 with a supported external policy, then fail refresh and block clearing an out-of-band policy that uses this combination. [Garage 2.6.0 lifecycle rule conversion](https://github.com/deuxfleurs-org/garage/blob/v2.6.0/src/api/common/xml/lifecycle.rs#L99-L148)
PROPOSAL: Apply the stricter rule checks to desired configuration and keep refresh able to represent rules Garage returns, including this combination. Seed such a rule externally and verify that both CLIs can report and remove it.

FINDING: F-05
KIND: factual
SEVERITY: should-fix
WHERE: AC-02 Test Plan
EVIDENCE: The sequence detects drift while managed empty and then relinquishes ownership. A provider that displays the drift but skips writing `[]` when the current configuration remains empty can pass that sequence with the external rule still active. The response fault also leaves the intended combined settings intact, so it can pass if confirmation checks lifecycle alone and the mismatch case changes lifecycle alone.
PROPOSAL: Reapply the same empty configuration after inserting an external rule, check live removal, and require a subsequent no-change plan. In the combined-write fault case, return the expected lifecycle policy with one accompanying setting mismatched and require the recovery diagnostic.

FINDING: F-06
KIND: factual
SEVERITY: should-fix
WHERE: AC-03 Test Plan
EVIDENCE: The older-server CLI case can pass with a full-scope token even if the provider added `GetClusterStatus` permission as a requirement for an omitted policy. The proposed tests for denied status also do not identify which bucket write calls they observe.
PROPOSAL: Exercise both CLIs with a token scoped to the existing bucket operations and assert that omitted lifecycle makes no cluster-status request. For explicit `[]` and nonempty lifecycle, assert that unsupported or unreadable status prevents both `CreateBucket` and `UpdateBucket`.

FINDING: F-07
KIND: factual
SEVERITY: should-fix
WHERE: Background, AC-04 Test Plan
EVIDENCE: The scratch `check_wire.py:100` waits for the selected object's first 404, then immediately checks the controls. Garage queues each expiry or abort and records scan completion separately. A fixture can report the controls healthy while their deletion or abort is still pending. The fresh upload and interval readback prove preservation and configuration, while an implementation with an inactive abort worker could give the same result. [Garage 2.6.0 lifecycle worker](https://github.com/deuxfleurs-org/garage/blob/v2.6.0/src/model/s3/lifecycle_worker.rs#L150-L189)
PROPOSAL: Establish scan completion and settlement of queued object changes before checking the controls. Describe the multipart check as live policy readback and fresh-upload preservation unless the fixture also demonstrates a due upload being aborted.

### R-2

CRITERION: AC-01 Terraform and OpenTofu round-trip ordered lifecycle rules with a day- or date-based expiration, supported filters, a disabled rule and a prefix-only multipart abort rule on Garage 2.6.0. An equivalent expiration-date edit sends no lifecycle update and is followed by two no-change plans.
VERDICT: met
EVIDENCE: `make test-lifecycle` passed from an isolated export of `6870d79465751e5029dc97db1fc774409043867e` on native Garage 2.6.0 and 2.0.0. On 2.6.0, Terraform 1.17.2 and OpenTofu 1.13.9 round-tripped the ordered rules and filters. Each equivalent date edit issued zero bucket writes and was followed by two no-change plans.

CRITERION: AC-02 Existing and imported buckets keep external rules when the list is omitted. Removing the argument preserves the policy. An empty list clears it and still detects and repairs future drift, including a Garage-accepted rule with size bounds and an abort action. A lifecycle-only request preserves CORS, website and quota settings. Combined changes apply together, and confirmed readback after an ambiguous response keeps the original bucket ID.
VERDICT: met
EVIDENCE: `make test-lifecycle` passed at `6870d79465751e5029dc97db1fc774409043867e`. Both CLIs preserved external rules on import and relinquishment, exposed the legacy size-filtered abort rule, and repaired it by reapplying the empty list. Payload inspection confirmed a lifecycle-only clear and a combined lifecycle and quota update. Both CLIs retained the original bucket ID after dropped create and update responses. `make testfilter FILTER=TestBucket` confirmed that failed or mismatched readback retains prior state and reports recovery.

CRITERION: AC-03 Invalid actions, dates, age bounds and filter combinations fail before server writes. Explicit management, including an empty clear, reports an actionable error before bucket creation or update on an unsupported or unreadable server. Managed refresh and write confirmation never infer an empty policy from an unsupported endpoint. Omitted configuration retains existing behavior and permissions on Garage 2.0.0.
VERDICT: met
EVIDENCE: `make test-lifecycle` and `make testfilter FILTER=TestBucket` passed at `6870d79465751e5029dc97db1fc774409043867e`. Invalid rules and unsupported or denied capability checks failed before bucket writes. Both CLIs created and updated buckets on Garage 2.0.0 with a scoped token and made no cluster-status request while lifecycle was omitted. The rollback fixtures rejected absent lifecycle readback at refresh and during write confirmation. `make testacc` passed 35 acceptance tests on a disposable Garage 2.6.0 fixture with one existing static-token skip. The scratch wrapper used a longer HTTP timeout only while provisioning that fixture.

CRITERION: AC-04 The local native Garage worker proof expires an already-uploaded object matching a due date and the configured filters. Objects outside the prefix or at an excluded size boundary remain available after the scan completes and its object queue drains. A fresh incomplete upload remains listed and the live abort interval matches the configuration. Documentation explains permanent effects, safe prefixes, the worker schedule, in-flight work after policy changes and the multipart size restriction.
VERDICT: met
EVIDENCE: `make test-lifecycle` passed at `6870d79465751e5029dc97db1fc774409043867e`. After the native scan completed and its queue drained, the matching existing object was gone in both CLI-built buckets. Both excluded size boundaries, the other prefix and the fresh upload remained, and the live policy reported the configured abort interval. I checked the Registry documentation for each required behavior and observed `make docs-validate` and both CLIs' example formatting checks pass.

## Sources

- [Lifecycle issue #9](https://github.com/vhco-pro/terraform-provider-garage/issues/9) records the Terraform scope.
- [Garage 2.6.0 Admin bucket handler](https://github.com/deuxfleurs-org/garage/blob/v2.6.0/src/api/admin/bucket.rs#L405-L421) writes the lifecycle policy when supplied and clears it for an empty list.
- [Garage 2.6.0 lifecycle parser](https://github.com/deuxfleurs-org/garage/blob/v2.6.0/src/api/common/xml/lifecycle.rs#L99-L215) defines rule fields, filter conjunction and accepted expiration forms.
- [Garage 2.6.0 lifecycle worker](https://github.com/deuxfleurs-org/garage/blob/v2.6.0/src/model/s3/lifecycle_worker.rs#L283-L395) applies policy to complete objects and in-flight uploads. Only the object-expiration action checks object size.
- [Garage 2.6.0 date parser](https://github.com/deuxfleurs-org/garage/blob/v2.6.0/src/model/bucket_table.rs#L285-L297) accepts a calendar date or a midnight timestamp.
