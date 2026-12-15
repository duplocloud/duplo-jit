## 2026-12-15

### Added
- `duplo-jit helpdesk-k8s`: a new subcommand that gets just-in-time Kubernetes credentials from the Duplo AI Helpdesk backend, for use as a kubeconfig exec plugin. It takes `--workspace-id` and exactly one of these targets (DUPLOAI-5684):
  - `--cluster-id` for a whole cluster.
  - `--scope-id`, with optional `--namespace`, for a scope.
  - `--namespace-id` with `--env-id` and `--rg-id` for a namespace. Add `--read-only` to get the namespace's read-only ServiceAccount.
- `helpdesk-k8s` signs in the same way as `k8s --interactive`. It uses `--token` if given, then `DUPLO_JIT_TOKEN`, then a token cached from an earlier login, and with `--interactive` it opens a browser login. A cached or browser token that gets a 401 is cleared and tried once more. A token given with `--token` or `DUPLO_JIT_TOKEN` fails on a 401 without a retry.
- The subcommand name can be left out: an invocation that passes `--workspace-id` runs `helpdesk-k8s`.
- Credentials are cached per target, so a kubectl call does not request new ones each time. Before a cached credential is reused, it is checked against the cluster using the credential's own CA. A 403 still counts as a valid token, because namespace tokens have no access outside their namespace. A credential that comes without an expiry time is cached for 10 minutes.

## 2026-11-12

### Changed
- Upgraded to Go 1.27 and to the latest AWS SDK, Kubernetes `client-go` and `apimachinery`, and `golang.org/x` modules. `govulncheck` reports no known vulnerabilities. Building from source now needs Go 1.27 or later.

### Removed
- The 32-bit Windows ARM archive (`windows_arm`). Go 1.27 has no `windows/arm` port, so releases carry `windows_386`, `windows_amd64` and `windows_arm64` only.

## 2026-08-28

### Fixed
- `duplo-jit aws --admin`/`--duplo-ops` now honor `--tenant`: the returned `Region` and console URL open in the selected tenant's region instead of the master account's default region (DUPLO-43460).

### Changed
- `duplo-jit aws --admin`/`--duplo-ops` with `--tenant` resolves the tenant before reading the credential cache (the tenant name is part of the cache key), so a cache hit can still prompt for Duplo login when the cached Duplo token has expired, as the `--tenant`-only path already does. The tenant's region comes from `v3/features/tenant/{id}`; if that lookup fails, or the tenant has no region configured, or the console URL's region cannot be rewritten, the master default region is kept and a warning is written to stderr. Credentials produced after a failed lookup are not cached, so the next invocation retries it.
- `make test` now runs `go test ./...`.

## 2026-02-24

### Added
- Opt-in auth cooldown to prevent browser tab spam when multiple processes request interactive credentials simultaneously. Set `DUPLO_JIT_AUTH_COOLDOWN=true` (or a duration like `30m`) to enable. Thanks to @scholzie for the original contribution in #52.

### Changed
- Upgraded all direct and indirect Go module dependencies.

## 2024-02-14

### Added
- Introduced a new section in the README for Homebrew installation, enhancing the accessibility of the tool for macOS users.

## 2024-01-24

### Fixed
- Improved error message format when a tenant is missing or not allowed.
- Prevented appending a nil error object to fatal error messages.