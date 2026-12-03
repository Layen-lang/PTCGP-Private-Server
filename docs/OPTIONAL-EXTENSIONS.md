# Optional phone networking and local gameplay extensions

This review branch is based on upstream 1.8.1.5 and collects extensions developed
and exercised on a rooted ARM64 Android phone. Networking is opt-in; ordinary
ADB and loopback operation remain the default. The changes were developed with
AI assistance and include synthetic regression tests.

## Private Tailscale phone play

The optional `android.tailscale` configuration identifies one physical phone,
its Tailscale IPv4 address and the PC's Tailscale IPv4 address. Initial setup
still uses ADB and existing root access. A static ARM64 Go helper listens on the
phone's loopback port 443 and selects the current Android Tailscale VPN network
for its outgoing sockets. This preserves the loopback paths used by Android
startup services when the phone switches between Wi-Fi and mobile data.

The PC opens one raw TCP game bridge on its configured Tailscale address and
accepts only the configured phone's source address. TLS/SNI and HTTP/2 pass
through unchanged. Panel and administration endpoints remain on loopback.
The helper is integrated into the source build, release workflow and packaging.

The selected account remains reserved while its configured remote game host is
running, allowing the phone app to close and reopen without another desktop
Open account operation. Official, Stop and ending hosting release it.

Official/Stop restores Android integration and stops the owned relay and bridge.
Relay binary hashes and process command lines are checked; unreachable phones
retain deferred restoration. Tests cover target validation, allowed peers,
connection shutdown, restoration and closed-app account retention.

This proposes a deliberate exception to CONTRIBUTING.md's loopback-only service
convention: only the opt-in gameplay bridge binds a private tailnet address.
It adds no public Internet listener or router port-forwarding configuration.
The maintainer can review networking separately from the gameplay changes.

## Other included changes

- Simulated Wonder Pick trainers: two offers per hour, a rolling live window,
  refresh, normal challenge costs and persistent idempotent rewards.
- Optional reopening of Deluxe Pack: ex and Deluxe Pack: Mega purchase windows.
  The switch is reversible; original encrypted data is backed up and verified,
  and Official/Stop restores it. No game assets are included in this branch.
- Full deck presentation: preserve ordered individual slots, cover roles,
  language, expansion, cosmetics and sharing setting. Presentation is checked
  against authoritative stored card quantities before use. Includes a local
  utility for recovering missing metadata from a user's own successful saves.
- Post-opening hourglass/gold balances, including an explicit zero balance,
  accompany the small acquisition response so the phone refreshes its display.
- Explicit premium-stamina requests cannot silently consume normal stamina;
  disabling/re-enabling a pass preserves the paused recharge progress.
- Historical solo first-clear recovery and one-time conversion of the earlier
  local Premium schema, plus mission, pack gift and economy regression coverage.

## Validation and limits

The gameplay code has passed the complete Go suite, native importer tests and
regressions using locally installed 1.8.1 master data. A phone reached Home over
Tailscale, including a mobile-data-only session during development. Setup and
Official restoration were exercised on a physical Samsung Fold5. Prepared
source-sharing checks and build results are described in the accompanying
review package; no private test data or captures are supplied.

The phone helper currently targets ARM64. Root is supplied by the user; no
rooting software or boot-persistent service is added. Phone restart or profile
changes can require ADB setup again. The separate PvP engine connection from
1.8.1.5 still uses upstream's ADB tunnel; remote PvP engine transport is outside
this change. Broader device testing and agreement on the optional networking
policy would be useful before enabling this in a release.

All examples use placeholders or synthetic addresses. User saves, account
identifiers, captures, certificates, phone serials and private settings are not
part of the review branch or archive. VERSION is unchanged; proposed changes
are recorded under Unreleased.
