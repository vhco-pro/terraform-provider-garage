# Maintenance for the local Garage provider migration rehearsal

## Definition

Outcome: Make the [Garage migration from jkossis/garage](https://github.com/vhco-pro/terraform-provider-garage/issues/15) repeatable through `make test-migration`.
Preserved contract: Exercise the two published providers and keep provider code, normal test targets and GitHub Actions triggers as they are.
Task base: 21ec5002ac89595c30e99559be73a30ed0f6256b.
Affected paths: Makefile, README.md, testdata/check_migration.py and this record.
Verification inputs: Garage 2.6.0, Terraform 1.17.2, OpenTofu 1.13.9, boto3 1.43.122, jkossis/garage 1.0.5 and vhco-pro/garage 0.1.5.
Proposed change: Use a native disposable Garage process and temporary CLI directories. Rehearse address replacement and fresh imports and require zero changes on both clients. Check key data, permissions, quotas, website settings and the original bucket object.
Required checks: Run the Make target with the pinned fixture environment. Change the target quota in a scratch copy and verify that the address replacement plan fails with exit 2. Review cleanup and secret handling.

## Evidence

Terraform and OpenTofu each reported three zero-change plans with the original credentials and object. The scratch quota change failed at the address replacement plan with exit 2. Python parsed the script and git diff --check passed.

## Reviews

### R-1

Target: d20b858688998d5f72b518541055fdbf995e0e73
Model: unknown
Isolation: procedural

```text
NO FINDINGS
```

## State

Locally complete. The reviewer reran both CLIs and verified that an intentional quota change failed the rehearsal and removed its temporary fixture.
