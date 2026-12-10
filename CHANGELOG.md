# Changelog

All notable changes to OpenWard are documented in this file.

## Unreleased

### Fixed

- Sanitize peer names so stored control characters can no longer inject lines into the generated `wg0.conf`; new peers must also match a strict name allowlist.
- Reject unauthenticated request bodies over 1 MiB with `413` and add a 20s `ReadTimeout` to the HTTP server to stop slow-body requests.

## v0.3.0

- First tagged release.
