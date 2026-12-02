# EasyTier live synthetic probe provider

`internal/easytier.Open` supplies a disposable No TUN byte stream for the
authenticated live comparison runner. It does not select PairShell's business
transport, execute remote user commands, install a client driver/service, or download binaries at runtime.

## Configuration

Starting in PairShell 1.1.15, released clients include official Core 2.6.4 beside
the backend and automatically use the operator-owned Tokyo discovery/relay:
`tcp://167.104.165.174:11010` and `udp://167.104.165.174:11010`.
End users need no environment variables or separate installation. The variables
below are optional operator overrides, not user setup requirements. Windows
ships only the No TUN executable, without installing the upstream driver files.
macOS combines the official arm64/x86_64 slices and signs the combined helper.
Pinned archives, hashes, licenses and exact upstream source accompany the build.

- `PAIRSHELL_EASYTIER_CORE`: trusted local path to an EasyTier Core executable.
  When unset, look for `easytier-core.exe` (Windows) or `easytier-core` beside the
  running PairShell executable. Development `.tools` binaries are never discovered
  automatically or distributed by this change.
- `PAIRSHELL_EASYTIER_PEERS`: comma-separated operator-controlled discovery/relay
  URLs, using TCP, UDP, WS or WSS and explicit ports. Both endpoints configure their
  own trusted node list when overriding the compiled defaults. Explicit invalid lists are reported as unavailable.
  Peer-supplied URLs cannot replace this list in production.

The provider first exchanges only capability booleans over the parent runner's
authenticated, confidential signal channel. A missing Core or node configuration
on either endpoint returns `errors.Is(err, easytier.ErrUnavailable)` at both ends,
before launching either Core. It never waits for the full connect timeout simply
because one endpoint lacks configuration.

## Session boundary

Each invocation creates a random 128-bit network name and 256-bit network secret.
The customer sends these and its dedicated local probe port exclusively through
the authenticated signal channel; they must not be logged by the caller. The
first bytes on the resulting stream contain role-specific HMAC-SHA256 proofs
bound to the parent session secret, session ID and fresh network name. A local
TCP connection alone is insufficient to impersonate the probe peer.

The customer accepts only its synthetic stream through a `127.0.0.1:0` listener.
The merchant's Core port forward binds only `127.0.0.1`. Core uses independent
random TCP/UDP tunnel listeners to allow P2P traffic, a unique loopback management
RPC port, and a TCP whitelist containing only the customer synthetic port. It
does not advertise subnets or enable an exit node, DNS takeover, UDP broadcast
relay or UPnP. No TUN and smoltcp are enabled and device binding is disabled.
Overlay IPv4 addresses are local to each independently keyed network.
An empty `relay_network_whitelist` and `disable_relay_data = true` explicitly
prevent either client from becoming an unrelated network's transit relay.
This does not prevent the clients from using the configured shared relay;
the real foreign-network relay fixture verifies that path with P2P disabled.

Core v2.6.4 does not offer an RPC-disable switch. Its RPC listener is IPv4-only
(`127.0.0.1`), with an explicit IPv6-only `::1/128` RPC source whitelist. Thus no
actual IPv4 client can use the management RPC to read the network key or alter
the generated configuration. The probe provider does not need management RPC.

Private temporary directories and config files use the repository `securefile`
helpers: current-user-only protected DACLs on Windows and 0700/0600 permissions
on Unix. Arguments contain only a config path, RPC address and fixed switches;
network secrets are absent. Inherited `ET_*` variables are removed so a user's
ambient Core configuration cannot override the generated probe config.

## Lifetime and cleanup

Setup has a 30-second budget and cannot outlive the parent context. An established
probe is capped at two hours even if its caller fails to cancel. Cleanup is
idempotent, closes the synthetic stream and customer listener, stops Core, waits
for exit and removes the generated private directory. Unexpected Core exit also
triggers cleanup. Initial local port-forward acceptance is retried until the
overlay path is usable; success requires an authenticated byte exchange.

On Windows Core is created suspended, assigned to a `KILL_ON_JOB_CLOSE` Job,
then resumed. Closing the app's process handles after an abrupt app death reclaims
Core without a process-start escape window. Job Objects do not remove files:
an abrupt owning-process death may leave its private config until an external
supervisor or later cleanup policy removes it. This change does not claim to have
implemented a global stale-config scavenger.

On Unix a fixed `/bin/sh` guardian watches the original app PID and caps Core at
two hours; paths and commands are positional arguments, not interpolated shell
code. Context cancellation kills the isolated process group. The guardian removes
its config after Core exits. Abrupt parent detection is best effort: fast PID
reuse can delay detection until the two-hour cap. macOS arm64 ordinary-user
No TUN traffic, normal cancellation/cleanup and the bundled default public relay
were exercised on the signed 1.1.15 App's Core. Intel runtime, abrupt Unix parent
death/PID reuse and Gatekeeper migration remain unverified.

## Verification

Unit tests cover restricted configuration, invalid URL/config injection,
descriptor bounds, session/network/role HMAC binding, cancelled setup, and one
endpoint informing its peer that it is unavailable.

Real Core tests opt in with `PAIRSHELL_TEST_EASYTIER_CORE`. They use an unexported
loopback-only fixture option, never a production bypass. On Windows, official
`v2.6.4` was exercised with both No TUN Core processes, verified bytes, context
cancellation and repeated cleanup. A separate child-owner fixture was killed
abruptly and the Core process was observed to exit through its Job; the fixture
explicitly checks that config cleanup remains the outer supervisor's duty.
The matching CLI's `node config` command against an already listening RPC port
is denied/no response within a two-second client budget; the test captures and
checks output without printing any key or config. Initial abandoned proxy
connections are retried within the same setup budget; a three-message HMAC
handshake confirms the remote participant received the response.

```powershell
$env:PAIRSHELL_TEST_EASYTIER_CORE = (Resolve-Path .tools/easytier-validation/bin/easytier-windows-x86_64/easytier-core.exe).Path
go test ./internal/easytier -v -count=3 -timeout=45s
go vet ./internal/easytier
```

Tested compatibility detail: in Core v2.6.4, `-r 127.0.0.1:0` still attempts the
default management port 15888 and conflicts between Core processes. This provider
therefore reserves a distinct explicit loopback RPC port before each launch.
As with the local forwarding port, another local process may race the brief
reserve/launch interval; this is a bounded startup failure, not permission to
bind a broader address.
