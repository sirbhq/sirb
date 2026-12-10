# AWS and GCP Cloud Machines go through the user's `aws` and `gcloud`; Hetzner goes over its REST API

sirb creates, stops and deletes AWS and GCP Cloud Machines by running the user's own `aws` and `gcloud` binaries with `--output json` / `--format json`, never an SDK, in the same way it uses the system `ssh` (ADR-0004). The profile or project the user names at `sirb cloud add` is passed on every call, so SSO, MFA, role assumption and `gcloud auth` keep working as the user already set them up, and sirb stores no AWS or GCP credential: not in its config, not in the keychain. Hetzner has no CLI login and its API is small (create, get, delete, list, a server type's price), so sirb calls it with `net/http` and an API token from the keychain. We rejected the AWS and Google Go SDKs: they are large dependencies, they would make sirb read the user's credentials files and refresh SSO tokens itself, and they cannot be tested without a network. The CLIs can be tested with a fake binary that answers from a script (`fakeCLI` in the tests).

## Consequences

- AWS and GCP users need `aws` (v2) or `gcloud` installed and logged in. `sirb cloud add aws|gcp` checks the login and the region or zone and says in one line what is missing and what to run.
- sirb parses the CLIs' JSON. A CLI that changes a field name breaks that adapter; the adapter tests pin the fields sirb reads, and `go test -tags cloud` (real accounts, under $0.05 per provider) is the smoke test after a CLI upgrade.
- A Hetzner token can create and delete anything in its project, so `sirb cloud add hetzner` asks for a separate project named `sirb` and a Read & Write token, and sirb only deletes servers labelled `sirb`. The token is in the keychain; a Hetzner Cloud Machine's helper gets it once over ssh stdin to delete its own server when Idle, and it is never written to that server's disk.
- Every instance sirb creates carries the label `sirb`, so `List` never returns, and sirb never deletes, anything else in the account.
- Another provider is a new adapter behind the same `Provider` interface. DigitalOcean and Azure follow in a later wave.
