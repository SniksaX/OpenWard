# Changelog

All notable changes to OpenWard are documented in this file.

## Unreleased

### Fixed

- Sanitize peer names so stored control characters can no longer inject lines into the generated `wg0.conf`; new peers must also match a strict name allowlist.

## v0.3.0

- First tagged release.
