# macOS EasyTier bundle

The macOS packager embeds Core beside `Contents/Helpers/PairShellBackend`, so
the runtime discovers it without a user-supplied executable path. Node defaults
are supplied by the backend build; users do not configure environment variables.

Build `1.1.15` with the existing four packager arguments and
`PAIRSHELL_EASYTIER_BUNDLE_DIR` pointing to a prepared build-time directory:

```text
bundle-manifest.json
easytier-core-arm64
easytier-core-x86_64
licenses/easytier/LICENSE
licenses/easytier/COPYING.LESSER
licenses/easytier/COPYING
licenses/easytier/SOURCE.json
licenses/easytier/EasyTier-v2.6.4-source.tar.gz
```

`bundle-manifest.json` records `core_version: "2.6.4"` and SHA-256 values under
`files`, keyed by those relative paths. The script verifies every required input
before creating an output or invoking compiler tools; it does not download a
binary or substitute an unpinned system installation.

The two official Core slices are checked with `lipo`, combined into one
universal `Contents/Helpers/easytier-core`, then ad-hoc signed before the App.
`Contents/Resources/licenses/easytier` contains the source and license materials
plus `BUNDLED.json`, recording the post-sign Core hash, architectures and host
version output. All three executable payloads retain executable permissions.

The DMG verification checks UDIF/HFS+ integrity, the Applications link, ZIP/DMG
payload equality, three executable files, code-page/resource seals, Core's two
CPU slices, its post-sign hash and license/source material. Native Intel runtime
requires an Intel Mac or Rosetta; a universal header alone is not runtime proof.
This remains an ad-hoc development build rather than Apple notarization.

## 1.1.15 build evidence

Built on an Apple Silicon Mac running macOS 26.4 with the ordinary UID 501,
without changing an existing installation. The signed App's backend reports
`PairShell 1.1.15`; its bundled Core reports `2.6.4-8428a89d`.

The extracted App's bundled universal Core passed native No TUN byte transfer
and context-cancellation cleanup, and forced relay through the compiled-in Tokyo
node without a user-provided peer list. The public-relay sample completed in
2.94 seconds; that is one native acceptance sample, not an Internet success-rate
measurement. Additional pre-package samples covered local foreign-network relay.

`test-macos-dmg.py --version 1.1.15` passed all three binaries' code-page hashes,
App resource seals, architectures, source materials, executable modes and the
ZIP/DMG comparison. The DMG SHA-256 is
`993e33246770244a059cfe537347c74a6aa815f42b9d6b458b015b2e1765c5e9`.

Logs and a machine-readable summary are retained under the ignored
`.tools/mac-easytier-bundle/` directory. Intel runtime was not exercised because
this Mac lacks Rosetta. Gatekeeper migration, notarization and abrupt Unix parent
death/PID-reuse behavior remain separate acceptance work.
