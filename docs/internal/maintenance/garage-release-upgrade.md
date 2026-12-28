# Garage provider state-upgrade rehearsal

Run `GARAGE_BIN=/path/to/garage make test-upgrade` from the repository root.
Install Terraform, OpenTofu, Python 3 and boto3 first. The target downloads
v0.1.5 directly from the appropriate registry, builds the checked-out
provider, and installs it from a temporary filesystem mirror. The mirror
version 0.1.6 is a fixture label. The check uses local Garage state and
synthetic credentials, and removes its temporary files and server on exit.

The check creates a bucket with quotas and website settings, an access key,
and its bucket grant using the released provider. It writes an S3 object,
upgrades in the same Terraform state, refreshes state, checks the original
IDs and key, then requires a repeat plan with no changes. It lowers a quota
directly through Garage, requires detectable drift, lets the candidate
restore the quota, and verifies a subsequent no-op plan and the same S3
object using the original key.

Terraform 1.17.2 and OpenTofu 1.13.9 passed the check against Garage 2.0.0
and 2.6.0 on native single-node clusters. This adds the release upgrade
and quota drift check for [#13](https://github.com/vhco-pro/terraform-provider-garage/issues/13).
The multi-node and new bucket policy checks are tracked in the same issue
and depend on the layout and policy features. Use `make test-migration` to
rehearse a switch from jkossis/garage and import into a separate state.

## Three-node layout baseline

Run `GARAGE_BIN=/path/to/garage make test-layout` with Garage 2.6.0 and
Python 3 and boto3. The check starts three native loopback Garage processes with
replication factor three. It verifies an undersized stage is rejected
during preview, then stages all storage roles together and confirms
that all three nodes see a single increment of the active layout version.
This is the upstream fixture for #4. Add aggregate Terraform lifecycle,
drift and recovery checks when that resource is implemented.
