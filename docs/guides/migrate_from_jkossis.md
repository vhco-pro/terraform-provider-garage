---
page_title: "Migrate from jkossis/garage"
description: |-
  Rehearse a Garage Terraform provider migration without replacing the bucket, access key, or permissions.
---

# Migrate from jkossis/garage

You can switch an existing Garage bucket, access key, and bucket permission
from `jkossis/garage` to `vhco-pro/garage` by changing the provider address
in state. You can also import the same Garage resources into an empty state.

The local rehearsal covered `jkossis/garage` 1.0.5 and `vhco-pro/garage` 0.1.5
against Garage 2.6.0 with Terraform 1.17.2 and OpenTofu 1.13.9. It checked a
bucket with quotas and website settings, an access key, and the key's read
and write grant. Both migration paths produced plans with zero changes, and
the original access key still read the same S3 object.

## Update the configuration

Save the original configuration and lock file, and back up your state in
a restricted location. State can contain the S3 access key secret. Keep
state files, logs, and saved plans out of version control.

Keep the existing resource addresses, Garage Admin API endpoint, and
credentials. Change the provider source in `required_providers`.

```hcl
terraform {
  required_providers {
    garage = {
      source  = "vhco-pro/garage"
      version = "0.1.5"
    }
  }
}
```

Update any website settings in `garage_bucket` blocks.

| Setting in jkossis/garage | Setting in vhco-pro/garage |
| --- | --- |
| `website_enabled` | `website_access` |
| `website_index_document` | `index_document` |
| `website_error_document` | `error_document` |

Keep the existing values for `global_alias`, `max_size`, and `max_objects`.
Keep the existing grant flags and key name as well.

## Rehearse the state change on a copy

Use the following commands in a scratch directory with the updated
configuration and a local backend. Omit any remote backend configuration
from the scratch copy. Initialize it before copying your backed-up state
into the directory as `terraform.tfstate`.

Run with Terraform.

```sh
terraform init -input=false
cp /secure/path/garage-backup.tfstate terraform.tfstate
terraform state replace-provider -backup=before-swap.tfstate \
  registry.terraform.io/jkossis/garage registry.terraform.io/vhco-pro/garage
terraform plan -detailed-exitcode -input=false
```

Run with OpenTofu.

```sh
tofu init -input=false
cp /secure/path/garage-backup.tfstate terraform.tfstate
tofu state replace-provider -backup=before-swap.tfstate \
  registry.opentofu.org/jkossis/garage registry.opentofu.org/vhco-pro/garage
tofu plan -detailed-exitcode -input=false
```

The state command changes every reference to the source provider in that state.
Review the full plan. Exit code 0 means the plan has no changes. Exit code 2
means it has proposed changes, and exit code 1 means an error occurred. If the
plan proposes any update or replacement, stop and compare the configuration
and resource IDs with the backup. The migration itself needs no apply after
a zero-change plan.

For a shared or remote backend, pause automation and other state writers
before the handover. Use your backend's locking, backup, and recovery
procedures, then run a fresh plan against the authoritative state. If you
need to roll back, restore the original state, configuration, and lock file
together under the same change window.

## Alternative with an empty state

Use a separate empty state for the rehearsal. After initialising it with
the new provider and the matching resource declarations, import by Garage
bucket ID, access key ID, and the two IDs joined with a slash for the grant.

```sh
terraform import garage_bucket.test "$BUCKET_ID"
terraform import garage_key.app "$KEY_ID"
terraform import garage_bucket_permission.app "$BUCKET_ID/$KEY_ID"
terraform plan -detailed-exitcode -input=false
```

Use the equivalent `tofu` commands for OpenTofu. Substitute the resource
addresses from your configuration. Keep a single authoritative state for
the handover so only one configuration manages each Garage resource.
Verify application access with the existing key before resuming automation.

## Reproduce the rehearsal

From the repository checkout, with Terraform, OpenTofu, Garage 2.6.0,
Python 3, and boto3 available, run the migration check.

```sh
GARAGE_BIN=/path/to/garage make test-migration
```

The test creates its own local Garage cluster, acquires both released
providers from the registries, and cleans up the fixture when it finishes.
