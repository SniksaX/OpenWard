# Changelog

All notable changes to OpenWard are documented in this file.

## 0.4.0 - 2026-12-10

### Added

- GitHub Actions CI: backend `go vet` / `go test` / `go test -race` and a frontend static-export build with a loopback-address gate.

### Fixed

- Sanitize peer names so stored control characters can no longer inject lines into the generated `wg0.conf`; new peers must also match a strict name allowlist.
- Reject unauthenticated request bodies over 1 MiB with `413` and add a 20s `ReadTimeout` to the HTTP server to stop slow-body requests.
- Check `rows.Err()` in the peer listing queries so a mid-iteration error is reported instead of silently truncating `wg0.conf`.
- Make `SyncWgConfig` writes serialized and durable: one package mutex, a unique `0600` temp file in the target directory, `fsync` before rename, and temp cleanup on error.
- Build the frontend with `NEXT_PUBLIC_API_URL=` so a local `.env.local` cannot leak a dev API URL into the static export.

## v0.3.0

- First tagged release.
