# Garage provider release readiness

## Before merging a release candidate

- Determine the intended version from GitVersion and review the release notes
  against the previous stable tag. Include breaking changes, required operator
  steps, the supported Garage versions, and a link to the migration guide when
  those are part of the release. The snapshot version is a local build label.
- Run `make build`, `make lint`, `make test`, and the applicable local acceptance
  targets. Use disposable clusters for state upgrades, imports, drift, and S3
  workloads. Check the [compatibility work in #13](https://github.com/vhco-pro/terraform-provider-garage/issues/13)
  and run the Registry docs validator and Pages build if docs changed.
- Review the [pinned CI/version caller](../../../.github/workflows/ci.yml),
  [preview caller](../../../.github/workflows/preview.yml), and
  [pinned release caller](../../../.github/workflows/release.yml).
  A merge to the default branch can start a release after existing checks pass.
  Adding `release:preview` can start a prerelease for the current PR head.
  Approve the release or preview before taking either action.
- Confirm the repository license with the owner before describing this
  standalone repository as open source. The repository root has no license file and GitHub reports no detected license.

## Local release rehearsal

Run in a clean checkout of the exact candidate.

```sh
goreleaser check
goreleaser release --snapshot --clean --skip=sign,publish
```

Check the output for amd64 and arm64 archives for Linux, macOS, and Windows.
Verify each archive and the Terraform registry manifest against the generated
SHA-256 list. The local snapshot exercises the build and packaging path.
The shared workflow handles the actual GitVersion tag, signing and publication.

## After an authorized release

- Compare the Git tag, GitHub release, and workflow run to the approved commit.
  Verify the detached SHA-256 manifest signature with the registered public key
  in an isolated keyring. Run `sha256sum --strict -c` over the six archives and
  Registry manifest, then test each archive's integrity.
- In disposable directories, pin the released version of `vhco-pro/garage` and
  run `terraform init` and `tofu init` using direct Registry installation
  without a plugin cache or an override. Verify that each registry supplies
  a signing key and that each CLI verifies the signature.
- Repeat the documented upgrade and a no-op plan on that release. Check the
  Pages route after a guide change, then use the verified route in public copy.

## Evidence from the v0.1.5 readiness check

- The pinned shared version workflow at `3b78b04d` runs GitVersion with the
  dry-run flag off only on the default branch or the exact head of a labelled
  preview PR. The pinned release workflow at `311467ed` checks out the tag,
  verifies it, and calls the shared GoReleaser signing and publishing action.
- GoReleaser built a local 0.1.6 snapshot with all six archives at Vault PR
  commit `70a9f38`. The rehearsal used no signing key and published no tag.
- The six published v0.1.5 archives and Terraform registry manifest matched
  the signed SHA-256 list. Each archive passed an integrity check. Terraform
  Linux amd64 verified key `D61B8A7F2C06BAB6` on a fresh Registry install.
- OpenTofu Linux amd64 installed v0.1.5 and reported skipped signature
  validation. Its download endpoint listed zero keys while
  [OpenTofu registry PR #7603](https://github.com/opentofu/registry/pull/7603)
  was open. Recheck after the registry publishes the key.
- Use the tested versions in the [migration guide PR](https://github.com/vhco-pro/terraform-provider-garage/pull/19)
  and the [compatibility inventory PR](https://github.com/vhco-pro/terraform-provider-garage/pull/18)
  when preparing the release notes.

## v0.1.6 release evidence

The first approved main merge published
[v0.1.6](https://github.com/vhco-pro/terraform-provider-garage/releases/tag/v0.1.6)
from commit `a02cf4dd`. All six archives and the Registry manifest passed
integrity checks against the signed SHA-256 list. The Terraform Registry
returned the Linux amd64 package metadata with a signing key. The OpenTofu
download endpoint for that version initially returned HTTP 404. The
[migration guide](https://vhco-pro.github.io/terraform-provider-garage/docs/guides/migrate_from_jkossis/)
was deployed from the next merge and rendered in Chromium and Firefox.
