# PairShell observation patch

Source: github.com/tailscale/tailcat v0.8.0, commit b9491c13c63925af4119aca70bd21b1691ff3d5b.
The upstream BSD-3-Clause LICENSE and production package sources are preserved.
Only root production Go files, go.mod, LICENSE and embedded README.md are copied;
commands, examples, upstream tests and build tooling are not vendored.

Local changes are confined to tailcat.go:

- Add opt-in EnableDiscoveryDebug fields on Client and Server, propagated to
  magicsock.SetDebugLoggingEnabled after engine creation. Defaults remain false.
- Emit count-only endpoint-advertisement accepted/failed observations when opted in.

PairShell enables this only with its structured diagnostic observer and filters
all logger format strings and arguments through an allowlist. Never forward raw
upstream logs: network maps and keys can contain admission or identity material.
No connection, endpoint selection, packet trust, cryptography or retry behavior
is changed. The root go.mod replaces the same pinned dependency with this copy;
no new dependency or version update is introduced. Rebase this small patch when
upgrading tailcat and rerun direct/DERP/SSH and redaction regression tests.
