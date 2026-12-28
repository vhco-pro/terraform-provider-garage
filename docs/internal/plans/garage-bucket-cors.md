---
status: complete
branch: feat/garage-bucket-cors
status_description: "Local Make verification and independent implementation review passed."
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
out-of-band change to a managed policy appears as Terraform drift,
including when the desired policy is empty. The browser example uses the
global bucket alias. Garage 2.6.0 stores the optional max-age setting but
does not return an `Access-Control-Max-Age` preflight header.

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
and removed the policy when sent an empty list and omitted it from subsequent reads. Garage 2.0.0 returned
success for the write but omitted the submitted rules from readback.

## Scope

Manage the CORS origins, methods, allowed and exposed headers, optional
rule ID, and optional max age stored by Garage 2.6.0. Document the
different local-alias preflight behavior and use the global alias for
configured browser access. Keep the existing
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
differ. Refresh preserves null when the
policy is unmanaged. For a managed policy, a missing remote CORS field maps
to an empty list. A managed empty list remains owned by Terraform, so
rules added outside Terraform appear as drift. Existing state without this
attribute remains valid.

Before creating a bucket with explicit CORS or updating CORS, use
`GetClusterStatus` to confirm each potential Admin API node reports a
supported Garage version. Report a clear diagnostic if the token cannot
read cluster status, the server version is unknown or unsupported, or
Garage returns a different CORS result. Document the additional read
permission for managed CORS. Skip this check and avoid writing CORS
when it is unmanaged. Use the existing API client's bucket update path;
no additional S3 credential is needed.

Omit quota and website fields from a CORS-only update. Include a quota or
website setting when its own planned change is part of the same apply.
Apply the full explicit policy in one bucket update. If its response is
ambiguous, read the policy using the bucket ID before deciding whether the
requested change took effect. When readback confirms all requested
settings after bucket creation, retain the bucket state without forcing a
replacement plan. When readback is unavailable or differs, report the
known bucket ID and the uncertain operation without claiming success.
Document how to identify and recover the existing bucket and correct its
state before retrying. Existing state locking
serializes applies against the same state. Concurrent independent writers
can overwrite the entire policy, so one system should own CORS per
bucket. To roll back to an older provider, remove the new attribute from
configuration and use a state backup taken before adoption if required;
the Garage policy stays in place. Never use rollback as a policy-clear
operation.

## Acceptance Criteria

- [x] AC-01: An explicit CORS policy round-trips on Garage 2.6.0, preserves order and produces two no-change plans. A browser preflight through the global alias succeeds for an allowed origin and fails for a denied one.
      Evidence: `make test-cors` passed in Terraform and OpenTofu against native Garage 2.6.0. Chromium allowed the configured origin and blocked the denied origin through the global alias. Ordered rules round-tripped and both subsequent plans had zero changes.
- [x] AC-02: Existing and imported buckets with omitted CORS retain their live rules across adoption and unrelated changes. An explicit empty list clears the rules. Removing the argument after adoption preserves live rules. A second plan after clearing is empty. In both the managed-empty and managed-nonempty states, external changes appear as drift and can be repaired.
      Evidence: `make test-cors` preserved the external policy on import, a quota change and relinquishing management. It detected a rule-order change, repaired managed drift, cleared rules explicitly, and detected and removed rules added to a managed empty policy. The final plan had zero changes.
- [x] AC-03: With CORS omitted, an older Garage server and an existing token work as before. With CORS configured, an unsupported, unknown, or unreadable server version reports the cause before creating or updating a bucket, including when the configured list is empty.
      Evidence: `make test-cors` verified that Garage 2.0.0 rejected configured CORS before a create or update and still worked with CORS omitted on both CLIs. `make testfilter FILTER=TestBucketCORS` covered unreadable and unknown versions and absence of a version check for omitted CORS. `make testacc` passed 35 existing acceptance tests with the built-in static-token skip.
- [x] AC-04: A CORS-only apply omits quota and website writes and preserves the bucket ID and S3 objects. A combined change writes the explicitly changed settings together. After a lost response during create or update, a confirmed readback succeeds without proposing replacement. An unconfirmed result gives the existing bucket ID and recovery instructions.
      Evidence: `make testfilter FILTER=TestBucketCORS` checked CORS-only payloads and combined quota changes, and confirmed, mismatched and unavailable readbacks. `make test-cors` preserved the bucket ID, quota and S3 object and website access. Dropped responses after create and update converged to no-change plans on both CLIs. `make docs-validate` and the Terraform example format check passed.

## Test Plan

| Criterion | Proof |
| --- | --- |
| AC-01 | A local Make fixture drives Terraform and OpenTofu against native Garage 2.6.0. Read Admin API rule order and exercise the real browser S3 preflight through the global alias before running two detailed-exit-code plans. |
| AC-02 | Seed an external policy, import the bucket without CORS in Terraform, plan and change an unrelated field. Adopt control, change rules externally, observe drift, repair, relinquish control, then explicitly clear the policy. Require a zero-change plan, add rules externally, and verify that the empty configuration detects and removes them. Verify each live result. |
| AC-03 | Use native Garage 2.0.0 and 2.6.0, and a local HTTP fixture for denied status permissions and unknown versions. Assert that configured CORS fails without calling CreateBucket or UpdateBucket, including an empty list. Verify no version-check call for an omitted policy and replay the existing legacy bucket acceptance tests. |
| AC-04 | Check the bucket ID, quota, website response and object bytes. Assert that quota and website fields are absent from the CORS-only request, then apply CORS and an explicitly changed existing setting together. Drop the CORS update response during both a new bucket create and an update. Verify that confirmed readback produces a no-change plan and test actionable recovery from conflicting and unavailable readbacks. Verify the Registry documentation and example locally. |

## Tasks

- [x] T1 `internal/provider/resource_bucket.go`, `internal/provider/resource_bucket_cors_test.go` - Add managed CORS to normal bucket resource operations after local HTTP regression tests fail for missing behavior. Verify policy ownership, version rejection, the actual outgoing payload, and confirmed or uncertain write recovery (AC-01, AC-02, AC-03, AC-04).
  - Evidence: `make testfilter FILTER=TestBucketCORS` initially failed because the bucket schema had no CORS field. The same local command passed the capability, legacy payload, dry clear, combined quota update and ambiguous response regressions after implementation. `make lint` and the race-enabled `make test` suite passed.
- [x] T2 `Makefile`, `testdata/check_bucket_cors.py`, `docs/resources/bucket.md`, `examples/resources/garage_bucket/resource.tf` - Rehearse CORS, import and drift in Terraform and OpenTofu against native Garage. Check the browser preflight, S3 object and website behavior and validate the Registry example using local Make commands (AC-01, AC-02, AC-03, AC-04).
  - Evidence: `make test-cors` passed real Chromium preflight, import, drift, explicit clear, invalid rule checks, and recovery after lost create and update responses. The legacy Make acceptance suite, lint, race suite and Registry docs validation passed locally.

## Open Questions

None. The extra version-read permission applies only when CORS is managed
and is part of the proposed contract.

## Review Log

| Date | Review | Kind | Commit | Model | Isolation | Outcome |
| --- | --- | --- | --- | --- | --- | --- |
| 2026-12-28 | R-1 | spec | `4e16ddb10c655d3560d268fbb3c8f334f9b4db94` | unknown | procedural | Five advisory findings addressed |
| 2026-12-28 | R-1 | spec | `6211e5a24bd42be056da59d36bcaadf37e368b84` | n/a | n/a | accepted by owner |
| 2026-12-28 | R-2 | implementation | `4bc6fbb8c3c3911166b0e39e30355d6f6dec00a2` | unknown | procedural | Four criteria met |

### R-1

FINDING: F-01
KIND: factual
SEVERITY: should-fix
WHERE: Owner summary lines 23–28, Scope lines 59–63, Design lines 67–73, AC-01 and its proof.
EVIDENCE: On disposable Garage 2.6.0, the denied origin received HTTP 403 through the global alias and HTTP 200 with a wildcard allow-origin header through a configured local alias. The Admin API round-tripped `MaxAgeSeconds: 1800`, while the successful preflight had no `Access-Control-Max-Age` header. Testing only the global alias can pass while documentation overstates browser behavior for local aliases or max age. [Garage preflight handler](https://github.com/deuxfleurs-org/garage/blob/v2.6.0/src/api/common/cors.rs#L97-L185)
PROPOSAL: Scope the browser preflight proof and example to the global bucket alias. Document Garage’s local-alias behavior and distinguish storing max age from emitting a browser cache header.

FINDING: F-02
KIND: factual
SEVERITY: should-fix
WHERE: Owner summary lines 23–28, Design lines 67–80, AC-01 and AC-02 and their proofs.
EVIDENCE: After clearing a policy on native Garage 2.6.0, `GetBucketInfo` omitted `corsRules`. Terraform’s resource `Read` receives prior state. An implementation that maps every missing remote policy to Terraform null or treats an empty prior list as unmanaged can pass the AC-02 sequence, which ends at the clear. It can then show perpetual drift after a successful clear or miss a policy added externally when the configured list remains empty. [Terraform resource refresh](https://developer.hashicorp.com/terraform/plugin/framework/resources/read)
PROPOSAL: Define how refresh keeps an unmanaged null distinct from a managed empty list and maps an absent remote policy to empty when Terraform owns it. After an explicit clear, require a no-change plan, add rules externally, and verify that the empty configuration detects and removes them.

FINDING: F-03
KIND: factual
SEVERITY: should-fix
WHERE: Scope lines 59–62, Design lines 91–96, AC-04 and its proof.
EVIDENCE: `internal/provider/resource_bucket.go:281–314` always sends website and quota settings. If a CORS-only update reuses that request assembly, rewriting the same quota and website values passes the proposed before-and-after check. A separate operator’s legitimate change between plan and apply could be overwritten by the old values in that request.
PROPOSAL: Specify that a CORS-only update omits quota and website fields and assert the emitted payload in the proof. Exercise saving CORS and an explicitly changed existing setting together.

FINDING: F-04
KIND: factual
SEVERITY: should-fix
WHERE: Design lines 91–94, AC-04 and its proof.
EVIDENCE: Bucket creation and the subsequent bucket update are separate calls in `internal/provider/resource_bucket.go:164–234`. A create diagnostic after a lost CORS update response can mark the bucket for replacement even if the state still contains its ID. The proposed existing-bucket fault test would pass without exercising that recovery path. [Terraform create diagnostics](https://developer.hashicorp.com/terraform/plugin/framework/resources/create#caveats)
PROPOSAL: Distinguish a confirmed successful readback from a mismatched or unavailable readback. Test a lost update response immediately after bucket creation and verify that confirmed success yields no replacement plan. If the result cannot be confirmed, document how to identify and recover the existing bucket before applying again.

FINDING: F-05
KIND: factual
SEVERITY: should-fix
WHERE: Design lines 82–89, AC-03 and its proof.
EVIDENCE: The design places the version check before bucket creation. AC-03’s proof checks only the absence of a CORS write, so an implementation could call `CreateBucket` before discovering that the endpoint cannot manage CORS. It would leave an unintended bucket and still satisfy that proof.
PROPOSAL: Verify that an unsupported or unreadable version causes neither `CreateBucket` nor `UpdateBucket` on a CORS-configured request, including an explicit empty list. Verify that an omitted policy makes no version-check call.

### R-2

TARGET: 4bc6fbb8c3c3911166b0e39e30355d6f6dec00a2

CRITERION: AC-01 An explicit CORS policy round-trips on Garage 2.6.0, preserves order and produces two no-change plans. A browser preflight through the global alias succeeds for an allowed origin and fails for a denied one.
VERDICT: met
EVIDENCE: `make test-cors` passed in the exact source export with native Garage 2.6.0, Terraform, OpenTofu, and headless Chromium. The Admin API returned the configured rules in order. Chromium read the object from the allowed origin and blocked the denied origin through the global alias. Both engine runs produced two subsequent no-change plans.

CRITERION: AC-02 Existing and imported buckets with omitted CORS retain their live rules across adoption and unrelated changes. An explicit empty list clears the rules. Removing the argument after adoption preserves live rules. A second plan after clearing is empty. In both the managed-empty and managed-nonempty states, external changes appear as drift and can be repaired.
VERDICT: met
EVIDENCE: `make test-cors` preserved the external policy on import, an unrelated quota update, and relinquishing management in both engines. An explicit empty list cleared the live policy and the next plan had no changes. Both engines detected and repaired external changes to managed nonempty and managed empty policies. The focused Go tests also confirmed the omitted setting leaves CORS out of the legacy update payload.

CRITERION: AC-03 With CORS omitted, an older Garage server and an existing token work as before. With CORS configured, an unsupported, unknown, or unreadable server version reports the cause before creating or updating a bucket, including when the configured list is empty.
VERDICT: met
EVIDENCE: `make test-cors` confirmed in both engines that native Garage 2.0.0 accepted an omitted policy and rejected an explicit empty policy before creating a bucket or updating its quota. `make testfilter FILTER=TestBucketCORS` verified that unsupported versions, unknown versions and permission denial stop before the create request. The update path uses the same capability check before writing. My independent local `make testacc` passed 35 acceptance tests with one existing skip.

CRITERION: AC-04 A CORS-only apply omits quota and website writes and preserves the bucket ID and S3 objects. A combined change writes the explicitly changed settings together. After a lost response during create or update, a confirmed readback succeeds without proposing replacement. An unconfirmed result gives the existing bucket ID and recovery instructions.
VERDICT: met
EVIDENCE: `make testfilter FILTER=TestBucketCORS` verified the CORS-only and combined quota payloads and checked recovery diagnostics when a follow-up read disagreed or was unavailable. `make test-cors` preserved the bucket ID, live quota, S3 object and website access. Both engines kept the same bucket and produced no-change plans after confirmed readback of dropped CORS responses during create and update. Registry documentation validation, Terraform example formatting and lint passed independently.

## Sources

- [Garage Admin API specification](https://garagehq.deuxfleurs.fr/api/garage-admin-v2.json) documents CORS read and write fields and cluster status.
- [Garage 2.6.0 bucket update handler](https://github.com/deuxfleurs-org/garage/blob/v2.6.0/src/api/admin/bucket.rs#L383-L403) shows how the server distinguishes a missing policy from an empty list.
- [Garage policy rehearsal](https://github.com/vhco-pro/terraform-provider-garage/pull/24) records the observed 2.6.0 and 2.0.0 behavior.
