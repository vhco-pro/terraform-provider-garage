# Repository instructions

Follow the [VH & Co engineering conventions](https://github.com/vhco-pro/docs/blob/848ec80bfa75c4c959ec2fd53474b6014a3d4739/AGENTS.md) at the pinned revision.
For provider changes, read the Go, Terraform and OpenTofu, testing and delivery conventions.
Feature plans follow the shared feature-document convention.

## Local checks

Run `make build`, `make test` and `make lint` on provider changes.
Run `make testacc` with a disposable Garage endpoint when checking behavior against Garage.
Keep migration, compatibility and other expensive rehearsals behind explicit local Make targets.
Record the command and result for the release or guide that relies on it.
