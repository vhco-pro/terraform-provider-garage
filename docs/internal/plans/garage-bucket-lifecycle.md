---
status: draft
status_description: "Draft for owner review after one advisory review."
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
objects. Once an object expires or an upload is aborted, restoring the
Terraform configuration cannot recover it. The example uses a dedicated
prefix, a retention period in positive days, and a separate prefix-only
multipart cleanup rule. Garage 2.6.0 applies object size bounds to completed
objects and ignores those bounds when processing upload aborts. The provider
will reject size bounds on any rule with an abort action so a narrower-looking
rule cannot abort a broader set of uploads.

Managing the policy requires Garage 2.6.0 or a compatible later 2.x release
and an Admin API token that can read `GetClusterStatus`. An unsupported node
or unreadable cluster status stops a managed write before a bucket is created
or updated. Existing configurations with the lifecycle field omitted keep
their existing token requirements. Acceptance authorizes implementation and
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
while leaving the lifecycle field absent from readback.

A local Make rehearsal against disposable native Garage 2.6.0 and 2.0.0
confirmed the version difference. On 2.6.0 the two rules round-tripped, an
unrelated quota change preserved them, and an empty collection cleared them.
A non-midnight expiration time was rejected. In a separate pass of the native
lifecycle worker, a due date expired a matching existing object. An object
at the excluded size boundary, an object under another prefix, and a fresh
incomplete upload survived the pass. These checks exercised Garage's API
and worker. The Terraform feature tests below remain to be implemented.

## Scope

Expose rule status, optional rule ID, key-prefix and strict object-size
filters, expiration after a positive number of days or at a UTC calendar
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
in the bucket. Reject an abort action combined with either size bound.
Operators who need size-limited expiration and prefix-based upload cleanup
use separate rules.

An expiration takes exactly one of `days` or `date`. An abort action takes
`days_after_initiation`. Validate days in the range from 1 to 2,147,483,647
before converting to Garage's integer payload. Accept calendar dates as
`YYYY-MM-DD` or `YYYY-MM-DDT00:00:00Z`; validate the calendar and compare
the two spellings by date. Expose a consistent state representation without
causing a plan difference for an equivalent configured date. Invalid rules
fail before bucket creation or update.

Garage scans lifecycle rules in a background pass. For day-based expiry
and abort actions, Garage counts days from the UTC day after the relevant
object version or upload timestamp. Absolute dates apply on or after the
configured calendar day according to the worker's schedule. A past date
can make existing matching objects eligible during the next pass. Disabled
rules remain stored and skip evaluation. The docs example starts with a
narrow prefix and a day-based retention period, and explains that clearing
the policy stops future evaluation of its rules without recovering expired
objects or aborted uploads.

### State, writes and recovery

Reuse the bucket Admin API, version guard and readback approach from CORS.
Omitting lifecycle leaves it unmanaged and sends no lifecycle field. Import
starts unmanaged. Refresh maps missing remote policy to empty when Terraform
owns the policy, while unmanaged state remains null. An explicit empty list
is still managed, so Terraform detects a rule added externally after a
clear. Removing the argument relinquishes control without clearing Garage.

Check cluster support once before creating a bucket with explicit lifecycle
rules or changing a lifecycle policy. A managed request requires each
potential Garage API node to report a usable 2.6 or later compatible 2.x
version. An omitted policy does not trigger a new version check. Document
the Admin API scope required for managed lifecycle. The provider continues
to use the existing Admin API endpoint and token.

Send only changed settings in a lifecycle-only update. Include CORS,
website, or quota fields when their own planned changes are part of the same
apply. Keep unmodified policies out of the request. When adopting a policy
that already matches the explicit configuration, record ownership without
issuing a lifecycle write. Terraform state locking serializes applies to one
state. Use one owner per bucket policy across independently managed states,
since the Admin API replaces a whole policy and has no per-rule lock.

After a lost or ambiguous update response, read the known bucket once and
compare all settings the request attempted to change. Confirm the result
only when readback matches. After bucket creation, retain the confirmed
bucket ID even if the policy update cannot be verified. Give the operator
the ID and recovery steps before retrying. Use the existing identity and
import path for state recovery. To roll back to an older provider, relinquish
the new argument before downgrading and restore a compatible state backup
when necessary. Keep the existing policy in Garage until deliberately
cleared or changed.

## Acceptance Criteria

- [ ] AC-01: Terraform and OpenTofu round-trip ordered lifecycle rules with a day- or date-based expiration, supported filters, a disabled rule and a prefix-only multipart abort rule on Garage 2.6.0. An equivalent expiration-date spelling and two repeat plans produce zero policy changes.
- [ ] AC-02: Existing and imported buckets keep external rules when the list is omitted. Removing the argument preserves the policy. An empty list clears it and still detects and repairs future drift. A lifecycle-only request preserves CORS, website and quota settings. Combined changes apply together, and confirmed readback after an ambiguous response keeps the original bucket ID.
- [ ] AC-03: Invalid actions, dates, age bounds and filter combinations fail before server writes. Explicit management, including an empty clear, reports an actionable error before bucket creation or update on an unsupported or unreadable server. Omitted configuration retains existing behavior and permissions on Garage 2.0.0.
- [ ] AC-04: The local native Garage worker proof expires an already-uploaded object matching a due date and the configured filters. Objects outside the prefix or at an excluded size boundary remain available, and a fresh incomplete upload remains listed. Documentation explains permanent effects, safe prefixes, the worker schedule and the multipart size restriction.

## Test Plan

| Criterion | Proof |
| --- | --- |
| AC-01 | Add `make test-lifecycle` to exercise Terraform and OpenTofu against disposable native Garage 2.6.0. Read back the live policies, check all supported wire shapes and ordering, and run detailed-exit-code plans after refresh. |
| AC-02 | Seed an external policy, import the bucket unmanaged, apply an unrelated change and read back the unchanged policy. Adopt it, introduce external drift, clear it, detect drift while managed empty, and relinquish ownership. Inspect the wire payload and exercise a combined bucket update. Drop the settings response after a successful Garage write during both bucket creation and an update. Verify no replacement or second write after confirmed readback. Simulate failed or mismatched readback and verify the recovery diagnostic. |
| AC-03 | Use local focused Go tests to validate range, filter, action and date combinations and assert no resulting writes. Test unsupported, unknown and unauthorized cluster-status results. Run both CLI cases against native Garage 2.0.0 for omitted and explicit lifecycle configurations, and rerun `make testacc` for legacy bucket behavior. |
| AC-04 | In the disposable 2.6.0 fixture, seed matching and nonmatching existing objects and a fresh multipart upload. Apply a due date, then run a native worker pass by restarting the owned fixture after moving its daily worker checkpoint aside. Verify the selected object becomes unavailable and the control objects and upload remain. Verify the abort interval in the live API without waiting days to age the upload. Validate the Registry documentation, safe example and local Make target. |

## Tasks

None yet. Write the implementation tasks after owner acceptance.

## Open Questions

None. The draft asks the owner to accept the whole-policy behavior and the
restriction on size-filtered multipart abort rules.

## Review Log

| Date | Review | Kind | Commit | Model | Isolation | Outcome |
| --- | --- | --- | --- | --- | --- | --- |

## Sources

- [Lifecycle issue #9](https://github.com/vhco-pro/terraform-provider-garage/issues/9) records the Terraform scope.
- [Garage 2.6.0 Admin bucket handler](https://github.com/deuxfleurs-org/garage/blob/v2.6.0/src/api/admin/bucket.rs#L405-L421) writes the lifecycle policy when supplied and clears it for an empty list.
- [Garage 2.6.0 lifecycle parser](https://github.com/deuxfleurs-org/garage/blob/v2.6.0/src/api/common/xml/lifecycle.rs#L99-L215) defines rule fields, filter conjunction and accepted expiration forms.
- [Garage 2.6.0 lifecycle worker](https://github.com/deuxfleurs-org/garage/blob/v2.6.0/src/model/s3/lifecycle_worker.rs#L283-L395) applies policy to complete objects and in-flight uploads. Only the object-expiration action checks object size.
- [Garage 2.6.0 date parser](https://github.com/deuxfleurs-org/garage/blob/v2.6.0/src/model/bucket_table.rs#L285-L297) accepts a calendar date or a midnight timestamp.
