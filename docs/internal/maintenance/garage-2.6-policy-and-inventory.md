# Garage 2.6 bucket policy and inventory checks

These observations were made against disposable native Garage 2.0.0 and
2.6.0 clusters. They describe the upstream API behavior for the Terraform
work tracked in issues #8 through #11.

## Bucket policy updates

- Garage 2.6.0 stored and returned CORS origins, methods, headers and max age,
  lifecycle prefix and expiry rules, and ordered website routing rules using
  the Admin API and its existing bearer token.
- A configured origin passed S3 preflight. An unlisted origin received HTTP
  403. The denial response contained a wildcard CORS header, so check the
  HTTP outcome as well as the header in the acceptance test.
- The configured path prefix returned a 302 from the website endpoint to the
  expected replacement prefix. Updating quotas and then updating the website
  index without a routing field preserved the existing policies and routing.
  An empty policy array cleared its own rules while preserving quota settings.
- Garage 2.0.0 returned a successful status when sent the new fields but
  omitted all three from readback. The provider needs a supported-server
  check or an explicit failure on the missing requested result. An HTTP
  success alone cannot establish that the policy was applied.

The proposed Terraform contract for
[CORS #8](https://github.com/vhco-pro/terraform-provider-garage/issues/8),
[lifecycle #9](https://github.com/vhco-pro/terraform-provider-garage/issues/9),
and [website routing #10](https://github.com/vhco-pro/terraform-provider-garage/issues/10)
is that an omitted field leaves that policy unmanaged and an explicit empty
collection clears it. Preserve order where Garage evaluates rules in order.
Validate lifecycle expiry and incomplete-upload settings before applying.
Require proof that imported state and existing website/quota writes preserve
externally managed settings, with a second no-op plan. Exercise CORS through
a browser preflight and website routing through the website listener.

## Inventory and layout history

With two items per page, the first item returned from the second request
matched the last ID of the first page for both `ListBucketsInfo` and
`ListKeysInfo`. Subsequent IDs advanced. The detailed key responses
contained no access key secret. The
[upstream key handler](https://github.com/deuxfleurs-org/garage/blob/v2.6.0/src/api/admin/key.rs#L51-L73)
also calls the key-info helper with secret disclosure disabled.

For [#11](https://github.com/vhco-pro/terraform-provider-garage/issues/11),
use separate detailed inventory data sources so existing list shapes remain
compatible. Paginate in stable ID order, discard the repeated cursor item
when it is still present, detect lack of progress, and retain the context
deadline. Omit secret fields at the Terraform schema boundary, including if
a server sends one. Test a boundary-page deletion and explain that concurrent
writes can change the inventory between pages. Verify the supported Garage
version before enabling the detailed endpoints. Keep statistics and worker
settings out until their stable fields and concrete consumers are defined.
