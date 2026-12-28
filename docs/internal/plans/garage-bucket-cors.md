---
status: draft
status_description: "Draft for owner review. The Garage wire behavior was verified locally."
issue: https://github.com/vhco-pro/terraform-provider-garage/issues/8
goal: "Manage Garage bucket CORS rules in Terraform without changing externally managed rules when the configuration omits them."
covers:
  - internal/provider/resource_bucket.go
  - internal/garage/client.go
  - internal/garage/client.gen.go
  - internal/garage/openapi/spec.json
  - docs/resources/bucket.md
  - examples/resources/garage_bucket/resource.tf
  - testdata/
  - Makefile
---

# Plan: Manage Garage bucket CORS rules

## Context

### Owner summary

Add an optional `cors_rules` attribute to `garage_bucket` for operators who
want Terraform to manage browser access to a bucket. An omitted or null
value leaves existing rules alone, including after import or when removing
the attribute from configuration. An explicit empty list clears the
rules. A nonempty ordered list manages the entire CORS policy. An
out-of-band change to a managed policy appears as Terraform drift.

Use the current Admin API token on Garage 2.6.0 or a compatible later
version. Managing CORS adds a read-only cluster-version check because
Garage 2.0.0 accepted an update containing the new field without applying
it. Existing bucket configurations that omit the new attribute keep
working against the older API and do not require new token permissions.
Acceptance authorizes implementation and local verification of this
contract. Merging and releasing remain separate.

### Background

Bucket operators currently must maintain CORS separately from the other
settings in `garage_bucket`. A forgotten policy can block browser
preflight, while a separately managed policy can drift from an operator's
configuration. Continuing to document manual S3 CORS management requires
two sources of configuration and leaves Terraform unable to detect drift.
The Admin API can already write and read these rules through the existing
provider connection, so one optional field can track the policy alongside
the bucket.

The current bucket resource sends website and quota settings in
`UpdateBucket` but has no CORS schema. The vendored Garage 2.6.0 OpenAPI
schema exposes `corsRules` on both `UpdateBucketRequestBody` and
`GetBucketInfoResponse`. In a disposable cluster, 2.6.0 stored the rules,
honored an allowed preflight, rejected an unlisted origin with HTTP 403,
and removed the policy when sent an empty list. Garage 2.0.0 returned
success for the write but omitted the submitted rules from readback.

## Scope

Manage the CORS origins, methods, allowed and exposed headers, optional
rule ID, and optional max age supported by Garage 2.6.0. Keep the existing
bucket identity, state import, quota and website behavior. This feature
does not manage lifecycle policies or website redirects. Operators who
continue to manage CORS through the S3 API leave the field omitted.

## Design

Model `cors_rules` as an optional ordered list of nested objects with
`allowed_origins` and `allowed_methods` required on each item. Include
optional `allowed_headers`, `expose_headers`, `id`, and
`max_age_seconds`. Validate method names, list sizes, age bounds, and
origin/header formats against Garage's rules. Preserve first-match rule
order. Normalize optional subfields consistently before comparing
live rules with configuration.

The provider writes the field only when explicitly configured. Omission
after previously managing rules relinquishes control without sending an
empty list or changing the live policy. Import starts unmanaged. During
the first plan or apply on an imported bucket with explicit rules, compare
the live policy with the configuration and apply the requested set if they
differ. Existing state without this attribute remains valid.

Before creating a bucket with explicit CORS or updating CORS, use
`GetClusterStatus` to confirm each potential Admin API node reports a
supported Garage version. Report a clear diagnostic if the token cannot
read cluster status, the server version is unknown or unsupported, or
Garage returns a different CORS result. Document the additional read
permission for managed CORS. Skip this check and avoid writing CORS
when it is unmanaged. Use the existing API client's bucket update path;
no additional S3 credential is needed.

Preserve unrelated policy fields on CORS-only updates. Apply the full
explicit policy in one bucket update. If the response is ambiguous, keep
the bucket ID and reconcile a fresh read of the policy before deciding
whether the requested change took effect. Existing state locking
serializes applies against the same state. Concurrent independent writers
can overwrite the entire policy, so one system should own CORS per
bucket. To roll back to an older provider, remove the new attribute from
configuration and use a state backup taken before adoption if required;
the Garage policy stays in place. Never use rollback as a policy-clear
operation.

## Acceptance Criteria

- [ ] AC-01: An explicit CORS policy round-trips on Garage 2.6.0, preserves order and produces two no-change plans. A browser preflight succeeds for an allowed origin and fails for a denied one.
- [ ] AC-02: Existing and imported buckets with omitted CORS retain their live rules across adoption and unrelated changes. An explicit empty list clears the rules. Removing the argument after adoption preserves live rules. Managed drift is visible and repairable.
- [ ] AC-03: With CORS omitted, an older Garage server and an existing token work as before. With CORS configured, an unsupported, unknown, or unreadable server version stops before the write and reports the cause.
- [ ] AC-04: A CORS-only apply preserves quotas, website behavior, bucket ID and an existing S3 object. A lost response or mismatched readback produces an actionable diagnostic without claiming the policy was applied.

## Test Plan

| Criterion | Proof |
| --- | --- |
| AC-01 | A local Make fixture drives Terraform and OpenTofu against native Garage 2.6.0. Read Admin API rule order and exercise the real browser S3 preflight before running two detailed-exit-code plans. |
| AC-02 | Seed an external policy, import the bucket without CORS in Terraform, plan and change an unrelated field. Adopt control, change rules externally, observe drift, repair, relinquish control, then explicitly clear the policy. Verify each live result. |
| AC-03 | Use native Garage 2.0.0 and 2.6.0, and a local HTTP fixture for denied status permissions and unknown versions. Check absence of a CORS write and replay the existing legacy bucket acceptance tests. |
| AC-04 | Check the bucket ID, quota, website response and object bytes before and after the CORS apply. Drop a loopback Admin API response after accepting a write and exercise a conflicting readback. Verify the Registry documentation and example locally. |

## Tasks

None yet. Write the implementation tasks after owner acceptance.

## Open Questions

None. The extra version-read permission applies only when CORS is managed
and is part of the proposed contract.

## Review Log

| Date | Review | Kind | Commit | Model | Isolation | Outcome |
| --- | --- | --- | --- | --- | --- | --- |

## Sources

- [Garage Admin API specification](https://garagehq.deuxfleurs.fr/api/garage-admin-v2.json) documents CORS read and write fields and cluster status.
- [Garage 2.6.0 bucket update handler](https://github.com/deuxfleurs-org/garage/blob/v2.6.0/src/api/admin/bucket.rs#L383-L403) shows how the server distinguishes a missing policy from an empty list.
- [Garage policy rehearsal](https://github.com/vhco-pro/terraform-provider-garage/pull/24) records the observed 2.6.0 and 2.0.0 behavior.
