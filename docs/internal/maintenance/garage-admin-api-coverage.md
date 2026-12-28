# Garage Admin API v2 coverage

This inventory describes the six resources and ten data sources in the
Garage 2.6.0 client refresh. An API operation counts as wired when
`internal/provider` calls it. Generated client methods alone confer no
Terraform capability. The table covers all 51 operations in the pinned
specification, including `/check`, `/health`, and `/metrics`.

The vendored input is [Garage Admin API v2](https://garagehq.deuxfleurs.fr/api/garage-admin-v2.json)
at SHA-256 `604c9fdedf8a5cc37e84c10fdcf53c8e082b154c8493477798c5017514324923`.
See [client generation and test evidence](garage-2.6-client.md).

## Wired operations

| API operations | Terraform surface and field coverage |
| --- | --- |
| `CreateBucket`, `GetBucketInfo`, `UpdateBucket`, `DeleteBucket` | `garage_bucket` manages the global alias, website enablement and index/error documents, and both quotas. It reads ID, creation time, object/byte counts, and unfinished upload counters. The same-named data source reads bucket details and grants. Inline local alias creation, CORS, lifecycle, and routing follow the rows below. |
| `AddBucketAlias`, `RemoveBucketAlias` | `garage_bucket_alias` manages global or access-key-local aliases. Bucket creation exposes the initial global alias. The standalone resource provides the local alias path. |
| `AllowBucketKey`, `DenyBucketKey` | `garage_bucket_permission` models the bucket ID, key ID, and read/write/owner flags. `GetBucketInfo` supplies the read of recorded grants. |
| `CreateKey`, `ImportKey`, `GetKeyInfo`, `UpdateKey`, `DeleteKey` | `garage_key` manages name, expiration/never-expires, and the create-bucket permission. It reads the key ID, sensitive secret, creation time, and expired state. Predefined ID and secret use Garage's import operation. The same-named data source reads details; bucket grants have their own Terraform resource. |
| `ListBuckets`, `ListKeys` | `garage_buckets` and `garage_keys` use the existing unparameterized requests and keep their current state shapes. New pagination and detail queries belong to [#11](https://github.com/vhco-pro/terraform-provider-garage/issues/11). |
| `UpdateClusterLayout`, `ApplyClusterLayout`, `RevertClusterLayout` | `garage_layout_node` manages one node ID, zone, nullable capacity, and tags. Version reads come from `GetClusterLayout`. Batched roles, staging ownership, zone redundancy and safe failure recovery need a contract in [#4](https://github.com/vhco-pro/terraform-provider-garage/issues/4). Apply statistics are not Terraform attributes. |
| `GetClusterLayout`, `GetClusterHealth`, `GetClusterStatus`, `GetNodeInfo` | `garage_cluster_layout`, `garage_cluster_health`, `garage_cluster_status`, and `garage_node_info` expose the existing topology, health, and node attributes. New detailed node fields and resync queue length need a compatibility and state-size review under [#11](https://github.com/vhco-pro/terraform-provider-garage/issues/11). |
| `CreateAdminToken`, `GetAdminTokenInfo`, `GetCurrentAdminTokenInfo`, `UpdateAdminToken`, `DeleteAdminToken`, `ListAdminTokens` | `garage_admin_token` manages name, scope, and expiration/never-expires. It reads identity, creation/expiry and the sensitive create response. `garage_admin_token` and `garage_admin_tokens` data sources expose token metadata. |

`UpdateBucket` and `GetBucketInfo` already have the new wire types for
`corsRules` ([#8](https://github.com/vhco-pro/terraform-provider-garage/issues/8)),
`lifecycleRules` ([#9](https://github.com/vhco-pro/terraform-provider-garage/issues/9)),
and website `routingRules` ([#10](https://github.com/vhco-pro/terraform-provider-garage/issues/10)).
Those fields were absent from the vendored 2.2.0 schema. The provider needs
explicit management, preserve-versus-clear semantics, and tests for each.
Website updates also need a test that verifies unrelated quotas and routing
settings survive. None of these features requires adding an S3 credential
solely to reach the new Garage 2.6 Admin API fields.

## Unwired operations

| API operations | Disposition |
| --- | --- |
| `ListBucketsInfo`, `ListKeysInfo`, `GetClusterLayoutHistory` | [#11](https://github.com/vhco-pro/terraform-provider-garage/issues/11). Paginate explicitly, omit key secrets, and preserve the existing simple list types and old-server behavior. |
| `GetClusterStatistics`, `GetNodeStatistics`, `ListWorkers`, `GetWorkerInfo`, `GetWorkerVariable` | Evaluate stable, bounded, non-secret read-only fields in [#11](https://github.com/vhco-pro/terraform-provider-garage/issues/11). Keep operational telemetry in Garage unless a Terraform use case needs it. |
| `PreviewClusterLayoutChanges` | Evaluate as a validation step in [#4](https://github.com/vhco-pro/terraform-provider-garage/issues/4) when the provider can establish which staged changes it owns. |
| `ConnectClusterNodes`, `ClusterLayoutSkipDeadNodes` | Operator actions. Connecting peers belongs to cluster provisioning. Skipping dead nodes is an explicit recovery action with cluster-wide effects. |
| `CleanupIncompleteUploads`, `CreateMetadataSnapshot`, `GetBlockInfo`, `InspectObject`, `LaunchRepairOperation`, `ListBlockErrors`, `PurgeBlocks`, `RetryBlockResync`, `SetWorkerVariable` | One-off maintenance, recovery, or diagnostics. Keep these out of routine Terraform applies and refresh. Scheduled lifecycle policies have their own declarative field. |
| `CheckDomain`, `Health`, `Metrics` | Leave domain checks, health probes and scraping to monitoring. The `garage_cluster_health` data source uses the distinct `GetClusterHealth` operation. |

## API and compatibility evidence

| Garage | Check | Result |
| --- | --- | --- |
| 2.0.0 | Terraform 1.17.2, local single-node cluster with explicit layout bootstrap | 35 acceptance tests passed, with the current-token data source skipped for a static admin token. |
| 2.2.0 | Previous vendored OpenAPI compared with refreshed input | 49 previous operations, no removals, and new `ListBucketsInfo` and `ListKeysInfo` operations in 2.6.0. |
| 2.6.0 | Terraform 1.17.2, local single-node cluster | 35 acceptance tests passed, with the same current-token skip. Terraform's parsed provider schemas matched before and after the refresh. |

The full release-to-candidate OpenTofu state upgrade and multi-node, drift
and S3 checks are tracked in [#13](https://github.com/vhco-pro/terraform-provider-garage/issues/13).
Transport, retries, and response redaction are tracked in
[#12](https://github.com/vhco-pro/terraform-provider-garage/issues/12).
S3 object operations are outside the Admin API count.
