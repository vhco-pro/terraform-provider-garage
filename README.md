# terraform-provider-garage

Terraform provider for [Garage](https://garagehq.deuxfleurs.fr/), the self-hosted S3-compatible distributed object storage engine. Manages buckets, access keys, permissions, and cluster layout through the Garage admin API (v2).

## Setup

```hcl
terraform {
  required_providers {
    garage = {
      source = "vhco-pro/garage"
    }
  }
}

provider "garage" {
  endpoint = "http://garage.local:3903"
  token    = var.garage_admin_token
}
```

The endpoint and token can also be set via `GARAGE_ENDPOINT` and `GARAGE_TOKEN` environment variables.

## Resources

| Resource | Description |
|---|---|
| `garage_bucket` | S3 bucket |
| `garage_key` | API access key |
| `garage_key_write_only` | Predefined access key from Vault or other write-only inputs |
| `garage_bucket_alias` | Global or local bucket alias |
| `garage_bucket_permission` | Key-to-bucket permission grant |
| `garage_layout_node` | Cluster layout node assignment |
| `garage_admin_token` | Admin API token |

## Data Sources

| Data Source | Description |
|---|---|
| `garage_bucket` | Look up a single bucket |
| `garage_buckets` | List all buckets |
| `garage_key` | Look up a single access key |
| `garage_keys` | List all access keys |
| `garage_cluster_status` | Cluster status |
| `garage_cluster_health` | Cluster health |
| `garage_cluster_layout` | Cluster layout |
| `garage_node_info` | Node info |
| `garage_admin_token` | Look up a single admin token |
| `garage_admin_tokens` | List all admin tokens |

## Development

Requires a running Garage instance for acceptance tests. The included docker-compose file sets one up:

```shell
docker compose -f testdata/docker-compose.yml up -d

# unit tests
go test ./... -v

# acceptance tests
TF_ACC=1 GARAGE_ENDPOINT=http://localhost:3903 GARAGE_TOKEN=test-admin-token \
  go test ./... -v -timeout 30m
```

See the [registry docs](https://registry.terraform.io/providers/vhco-pro/garage/latest/docs) for full resource and data source documentation.

### Provider migration rehearsal

Run `GARAGE_BIN=/path/to/garage make test-migration` before updating the migration guide.
It needs a Garage 2.6.0 executable for your platform, Python 3 with boto3, Terraform and
OpenTofu on `PATH`, and access to both public registries. The rehearsal uses
`jkossis/garage` 1.0.5 and `vhco-pro/garage` 0.1.5.
The tested client versions are Terraform 1.17.2, OpenTofu 1.13.9 and boto3 1.43.122.

The command creates a fresh loopback Garage cluster and uses disposable local state.
It checks provider-address replacement and fresh imports for a bucket, a key and a
permission grant. A plan with any changes fails the check. It also checks that the
original credentials can read the original object. The process and test data are removed
when the command exits.
