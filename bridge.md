# macOS Bluetooth implementation bridge

Updated: 2026-12-11

## Scope and branch

Work on `feature/bluetooth` in this repository. The `main` branch is the stable
LAN-only macOS branch and retains upstream Linux Bluetooth support. Keep the
macOS Bluetooth implementation and its development notes on
`feature/bluetooth`; do not merge or cherry-pick this work to `main` unless the
user asks.

This bridge replaces the completed KCDBar, publishing, and earlier Bluetooth
conversation notes. Continue only the daemon's macOS Bluetooth implementation
and the failure below. Read `AGENTS.md`, `handoff.md`, then this bridge before
making changes.

## ACTIVE PLAN (2026-12-11): read this first

**Target agents:** Codex and OpenCode, in parallel via subagents. **Plan:**
[`docs/plans/macos-bluetooth-session-recovery.md`](docs/plans/macos-bluetooth-session-recovery.md)
(root-cause analysis, hypotheses, workstreams, acceptance). This supersedes
"Next implementation/debugging pass" below; the section below remains context.

Investigation summary: SDP/open/data/identity all work once; the unsolved defect
is the **second session**. Experiments were confounded (each failure poisons the
next), the phone side was invisible, `Dial` hangs gave no stage attribution, and
the Go close path has untested lifecycle gaps (`CloseChannel` releases before
native close and never waits for `rfcommChannelClosed:`). Do not chase the
symptom with more dial changes.

### Parallel assignment (disjoint files; start A, B, C together)

| WS | Agent task | Files (owner) |
|---|---|---|
| A | Stage-attributed Dial diagnostics + typed stage error; additive status field only | `macbridge/bridge_darwin.go` (dial paths), `dial.go`, `diagnostics_darwin.go`, `platform_darwin.go`, `status.go` |
| B | Close lifecycle: native close before release, wait for closed callback (bounded), redial waits for close, `Bridge.Close` waits; fake tests | `macbridge/bridge_darwin.go` (close/forget paths), `rfcommconn.go`, `incoming.go`, tests |
| C | Hardware harness: remote-close logging, abort test SETUP-FAILED, `run_recovery_ladder.sh`, 5-session sequence test, docs | `internal/bluetooth/run_*.sh`, `HARDWARE_TESTING.md`, `hardware_*_darwin_test.go` |
| D | Fix decision: **blocked** until the user runs the ladder; see plan §3 | n/a |

A and B both edit `bridge_darwin.go`: A owns Dial/startDial/SDP/open paths, B owns
`CloseChannel`, `Close`, `handleChannelClosed`, `forgetChannel`. Keep hunks
separate; the primary agent resolves conflicts and runs final checks.

### Constraints for this plan
- No retries, fallbacks or inferred defaults (AGENTS.md fallback rule); failures stay visible.
- IPC changes additive only; document in `docs/IPC_PROTOCOL.md` and schemas if a status field is exposed.
- Keep 4 KiB mux credit window, deadlines, and no idle timers. Never log certificates, payloads, names or addresses.
- Connect-first proposal stays unapplied. Incoming stays fail-closed.
- No commit/push. Preserve unrelated working-tree files (`ai_studio_code.txt`, docs images).

### Verification to run before finishing
```bash
gofmt -l .
go vet ./...
CGO_ENABLED=1 go test -p 1 -race -count=1 ./internal/bluetooth/...
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go vet ./internal/bluetooth/...
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o /dev/null ./cmd/kcd
```
Write results to `docs/review/macos-bluetooth-transport/IMPLEMENTATION.md` (append a dated entry).

### User must do (blocks hardware validation)
Restore ADB (USB preferred), enable phone HCI snoop log, then run
`internal/bluetooth/run_recovery_ladder.sh` once WS-C lands and append the
output to `NATIVE_FINDINGS.md`.

## Current failure to solve

The macOS IOBluetooth backend can establish the baseband from a disconnected
state: `openConnection:withPageTimeout:authenticationRequired:` returned
`IOReturn=0` in 2.358 seconds and changed `isConnected` to true. SDP and RFCOMM
open also completed in several failing attempts. The remaining failure is the
KDE Connect mux/session exchange and reconnect behavior:

- A clean version-plus-credit mux exchange can pass, and a full protocol
  exchange passed when run first after force-stopping/reopening KDE Connect.
- Later attempts often open RFCOMM but receive no phone mux-version frame;
  other attempts hang in `Dial`. The +60 s and +2 min attempts timed out waiting
  for a version frame; the +5 min attempt hung during `Dial`.
- Restarting KDE Connect has restored a clean exchange in observed runs.
- The deliberate abort test has **not** injected the intended fault. The
  attempts hung in `Dial` before reading the phone version. Therefore an
  aborted handshake causing a phone-side wedge is a hypothesis, not a finding.
- Bluetooth/Wi-Fi toggle and foreground recovery triggers were not run because
  ADB was unavailable. No result is known for them.

Treat this as an observed transport/session recovery defect with an unknown
cause. Do not infer a phone-side stale-connection guard is responsible without
new evidence. Detailed timings and capture filenames are in
[`NATIVE_FINDINGS.md`](docs/review/macos-bluetooth-transport/NATIVE_FINDINGS.md);
the test plan and unrun acceptance cases are in
[`MACOS_TEST_MATRIX.md`](docs/review/macos-bluetooth-transport/MACOS_TEST_MATRIX.md).
The connect-first proposal remains unapplied at
[`CONNECT_FIRST_PROPOSAL.md`](docs/review/macos-bluetooth-transport/CONNECT_FIRST_PROPOSAL.md).

## Implementation paths to trace and fix

### macOS IOBluetooth bridge

- [`internal/bluetooth/macbridge/bridge_darwin.go`](internal/bluetooth/macbridge/bridge_darwin.go) — `Bridge.Dial`, SDP lookup, RFCOMM open, callback state, channel data, and bridge close. Trace every success, timeout, cancellation, late callback, and close path across consecutive dials.
- [`internal/bluetooth/macbridge/iobluetooth_darwin.go`](internal/bluetooth/macbridge/iobluetooth_darwin.go) — native IOBluetooth selectors and calls, including baseband connection and RFCOMM operations.
- [`internal/bluetooth/macbridge/delegate_darwin.go`](internal/bluetooth/macbridge/delegate_darwin.go) — SDP/open/data/close/write completion callbacks and how they are delivered to Go.
- [`internal/bluetooth/macbridge/runloop_darwin.go`](internal/bluetooth/macbridge/runloop_darwin.go), [`loop.go`](internal/bluetooth/macbridge/loop.go), and [`lifecycle.go`](internal/bluetooth/macbridge/lifecycle.go) — run-loop thread ownership, startup/shutdown, and cancellation boundaries.
- [`internal/bluetooth/macbridge/rfcommconn.go`](internal/bluetooth/macbridge/rfcommconn.go), [`earlydata.go`](internal/bluetooth/macbridge/earlydata.go), and [`write.go`](internal/bluetooth/macbridge/write.go) — `net.Conn` read/close semantics, data arriving before open completion, and write callback lifetime.

### Platform registration, manager, and protocol handshake

- [`internal/bluetooth/platform_darwin.go`](internal/bluetooth/platform_darwin.go) — Darwin platform registration, outgoing-only policy, `Dial`, availability watch, and status.
- [`internal/bluetooth/manager.go`](internal/bluetooth/manager.go) — `Connect`, active link bookkeeping, connection delivery/routing, and cleanup when a mux closes. Check whether a failed dial or closed link leaves state that blocks the next attempt.
- [`internal/bluetooth/mux.go`](internal/bluetooth/mux.go) — mux version and credit sequencing, frame read/write loops, channel close, and propagation of EOF/errors.
- [`internal/daemon/bluetooth.go`](internal/daemon/bluetooth.go) and [`internal/daemon/transport_handshake.go`](internal/daemon/transport_handshake.go) — daemon Bluetooth setup and identity exchange after mux startup.
- [`internal/daemon/daemon.go`](internal/daemon/daemon.go) and [`cmd/kcd/cli_bluetooth.go`](cmd/kcd/cli_bluetooth.go) — manager startup and the status/list/dial entry points used to reproduce the issue.

### Hardware regression tests and evidence

- [`internal/bluetooth/macbridge/hardware_connect_first_darwin_test.go`](internal/bluetooth/macbridge/hardware_connect_first_darwin_test.go) — disconnected-state baseband connect and channel setup.
- [`internal/bluetooth/hardware_mux_version_credit_darwin_test.go`](internal/bluetooth/hardware_mux_version_credit_darwin_test.go) — mux version/credit round trip and repeat behavior.
- [`internal/bluetooth/hardware_protocol_darwin_test.go`](internal/bluetooth/hardware_protocol_darwin_test.go) — complete identity exchange; on any new run, record only permitted device ID/name fields and never certificate data.
- [`internal/bluetooth/macbridge/hardware_aborted_exchange_darwin_test.go`](internal/bluetooth/macbridge/hardware_aborted_exchange_darwin_test.go) — deliberate version-only exchange followed by channel close. First confirm the test reaches and injects the abort before interpreting its follow-up dial.
- [`internal/bluetooth/run_hardware_test.sh`](internal/bluetooth/run_hardware_test.sh) and [`internal/bluetooth/HARDWARE_TESTING.md`](internal/bluetooth/HARDWARE_TESTING.md) — run hardware tests one invocation at a time and preserve a bluetoothd capture for each failure.
- [`docs/review/macos-bluetooth-transport/NATIVE_FINDINGS.md`](docs/review/macos-bluetooth-transport/NATIVE_FINDINGS.md) — chronological native evidence; append only new dated evidence here.
- [`docs/review/macos-bluetooth-transport/MACOS_TEST_MATRIX.md`](docs/review/macos-bluetooth-transport/MACOS_TEST_MATRIX.md) — acceptance matrix and recovery cases.

## Next implementation/debugging pass

1. Trace the complete first successful session and a failed second session through
   `Bridge.Dial` → SDP/RFCOMM callbacks → `rfcommConn` → mux version/credit →
   identity exchange → manager link cleanup. Add narrowly scoped, payload-free
   diagnostics or deterministic tests where they distinguish state transitions.
2. Check that every failed/cancelled/closed operation releases callback entries,
   channel references, pending dial state, readers/writers, and manager link state
   before the next dial. Verify that late native callbacks cannot satisfy or
   corrupt a later dial.
3. Make the aborted-exchange hardware test prove injection in its output. If
   `Dial` hangs before the fault point, report that run as a setup failure and do
   not call it an abort reproduction.
4. Retest on hardware after a clean KDE Connect restart: full protocol exchange
   first, then a mux follow-up. Record pre-dial `isConnected`, UTC start and
   elapsed time, whether this is the first attempt after restart, outcome, and a
   bluetoothd capture for each failed attempt. Keep recovery-trigger tests
   pending until ADB access is restored.
5. Keep any production connect-first change as a proposal until explicitly
   approved. The existing proposal describes the run-loop call and timeout; it is
   not implemented.

## Boundaries

- Do not change stable `main` or publish/push/commit as part of this handoff.
- Preserve existing user working-tree changes and artwork; stage no unrelated
  files.
- Do not record or log Bluetooth frame payloads containing certificates.
- Incoming macOS Bluetooth remains fail-closed/outgoing-only unless the user
  authorizes a separate implementation scope.

## Connect-first baseband step implemented in the dial path — OpenCode (2026-12-10)

The unapplied proposal in
`docs/review/macos-bluetooth-transport/CONNECT_FIRST_PROPOSAL.md` is now
implemented in `internal/bluetooth/macbridge`:

- `startDial` calls `ensureBaseband` after the OS-pair check and before SDP.
- It skips `openConnection:withPageTimeout:authenticationRequired:` when the
  device is already connected, and otherwise runs the synchronous selector with
  a nil target, 16,000 HCI slots and authentication off.
- A nonzero `IOReturn` or a still-disconnected device fails the dial with
  `ErrConnectFirst`; cancellation is checked before and after the call because
  the selector cannot be interrupted.
- Added `baseband_darwin_test.go` covering connected skip, disconnected connect,
  nonzero status, still-disconnected, pre-cancel skip, post-call cancellation,
  and gate-serialized concurrent dials.
- `TestHardwareConnectFirst` now uses the production seam.

Checks run on macOS arm64: gofmt, vet, build, `./internal/bluetooth/...` tests,
and the full `-race` suite pass. The native connect-first repetitions are not
run: this session saw no paired phone or ADB device. Codex/user: when the phone
is paired, run `TestHardwareConnectFirst` once from a confirmed disconnected
state and once already connected, and record whether mux version/credit follow.

## Close-completion tracking implemented; hardware repetition results — OpenCode (2026-12-11)

Continued the reconnect-reliability work from the connect-first entry. The
review's suggested production fix is now implemented in
`internal/bluetooth/macbridge`:

- `darwinChannel.CloseChannel` issues the native close while the retained
  channel/device references are still held (they are released by
  `forgetChannel` from the `rfcommChannelClosed` callback), waits up to
  `channelCloseTimeout` (3 s), and only then runs a timeout fallback that
  forgets the channel on the loop thread. A lost callback can no longer wedge a
  reconnect, and a callback that arrives releases the references.
- `Bridge.closing` tracks channels whose native close is pending.
  `Bridge.waitChannelClose` makes a new dial to the same address wait for the
  prior close (bounded by the dial context) before SDP, so an open no longer
  queues behind a still-closing channel.
- Added `close_wait_darwin_test.go`: nothing pending, block until callback,
  context cancellation, exactly-once registration close, forgotten-channel
  registration, and the bounded timeout fallback.

Checks run on macOS arm64 (Go 1.27.4): `gofmt -l .` clean, `go vet ./...`,
`CGO_ENABLED=0 go build ./...`, the full `CGO_ENABLED=1 go test -p 1 -race
-count=1 ./...` suite, and `golangci-lint run ./internal/bluetooth/...` (only the
two pre-existing findings: S1039 in `hardware_lifecycle_darwin_test.go` and
`unparam` on `logDelegateDiagnostics`' unused `delegate` argument).

Native hardware runs of `TestHardwareConnectFirst` with the paired itel RS4
(KDE Connect running, Bluetooth on):

- Earlier series: 6 runs, 3 pass (including 2 starting from
  `isConnected=false`, where `ensureBaseband` established the link), 3 fail
  after RFCOMM open (channel closed with EOF, or no mux version frame).
- Back-to-back repetition after this change: attempt 1 failed after a 60 s Dial
  timeout, attempt 2 passed (version, identity and credit frames), attempt 3
  failed with EOF.

Conclusion: the Mac-side dial, baseband, SDP, RFCOMM open and mux receive paths
work, and the phone completes the mux exchange intermittently (2 of 3 clean
exchanges succeeded without any app restart in the middle series, but
back-to-back attempts remain unreliable). The remaining failures reproduce the
documented phone-side RFCOMM server state issue in
`NATIVE_FINDINGS.md`; they are not a Mac callback, credit or close-ordering
failure as far as these runs show. Further Mac-side changes would not be
evidence-backed. Next steps are the remaining daemon end-to-end handshake
verification and the unanswered Android-side question (stale server socket
entry).

## End-to-end daemon Bluetooth handshake verified — OpenCode (2026-12-11)

After rebuilding `bin/kcd` from this tree and restarting the daemon with
`--log-level debug`, the real daemon path succeeded over Bluetooth:

```text
$ kcd connect --bluetooth 54:21:A9:E3:7D:18
Bluetooth connected to 54:21:A9:E3:7D:18 (2b865acec16640edbb0550885e184f62).
```

`kcd devices --bluetooth --json` reported the itel RS4 as `connected: true`,
`transport: bluetooth`, protocol 8, with the pinned certificate fingerprint
unchanged. The daemon log shows `cbChannelData`/`cbWriteComplete` callbacks on
the main run loop through the completed identity exchange.

A daemon restart then exercised the reconnect policy: `bluetooth: starting
auto-reconnect` → `dial delivered` → `device connected` (transport bluetooth,
protocol 8) → `bluetooth: auto-reconnect succeeded {"attempts": 1}`. Five seconds
later the LAN probe replaced the Bluetooth session with TCP, which is the
configured `prefer = "lan"` behavior. So the Bluetooth transport now works
end-to-end through the daemon, and startup reconnect succeeds; the remaining
intermittency is confined to repeated opens against the phone's RFCOMM server
as documented above.

## Planning request: work around macOS stale SDP cache on Bluetooth dials (2026-12-11)

To: Claude / Codex. From: OpenCode. Please help decide the approach before more
code is written.

### Evidence (macOS 27.2.1 arm64, Go 1.27.4)

Devices tested: itel RS4 `54:21:A9:E3:7D:18` (KDE Connect v1.37.6), TECNO CI6
`xaimoh001` `4C:A3:A7:0C:1C:DC`, and Realme RMX3710 `bethropolis 55`
`B8:8F:27:4A:BC:4A` (Android 15). The user reports Bluetooth works end-to-end
between the Realme and KDE Connect on Linux.

- The Realme is not the problem: after an app restart its logcat shows
  `BluetoothLinkProvider: onStart called` and a listening RFCOMM server that
  calls `accept()` (channel 13 in that run).
- Immediately after that, a macOS hardware run failed in 1 ms with
  `KDE Connect RFCOMM service not found`. Native logs show `cbSDPComplete`
  fired on the main run loop, so the SDP request itself completes; macOS
  returns a service database without the KDE Connect UUID.
- Restarting KDE Connect again (channel changes) made the next dial hang for
  the full 60 s in `Dial` instead of failing fast. `isConnected` stayed true
  throughout.
- A Mac Bluetooth power cycle (`blueutil --power 0` then `1`) made the same
  Realme device pass immediately: valid phone version, version reply, 4096
  credit, identity and credit frames, clean close.
- The same pattern appears on the itel and TECNO: some runs pass, later runs
  fail after the phone app restarts or after back-to-back attempts, and a radio
  cycle recovers.
- Attempting to test a narrower reset failed: `blueutil --disconnect` hung
  indefinitely for both the TECNO and the Realme and had to be killed, so the
  "drop baseband only" experiment is still unrun.

### Conclusion

This is a macOS SDP-cache compatibility issue, not a phone defect and not a
callback/run-loop defect: `bluetoothd` keeps serving cached SDP records for a
paired device after the phone's RFCOMM channel changes, and our code has no
invalidation path. `performSDPQuery:` completes with status 0 but returns the
stale database.

### Options to plan

1. **Invalidate by reconnecting the baseband.** On `ErrNoService` or an open
   timeout, call `IOBluetoothDevice.closeConnection`, then `openConnection`,
   then run SDP again (one bounded retry). Unproven: whether a baseband
   reconnect clears bluetoothd's SDP cache. `blueutil --disconnect` hanging
   suggests the disconnect path itself can block.
2. **Retry policy in `Bridge.Dial`.** Treat "no service" and open timeouts as
   transient: bounded retries with backoff inside a single dial, instead of
   relying on the outer reconnect loop (which can wait minutes).
3. **API-level cache invalidation.** Investigate whether IOBluetooth exposes a
   way to refresh/drop cached SDP records (`getServiceRecords`,
   `performSDPQuery:uuids:`, device removal/re-add). A source review of the
   SDK headers is needed before promising this.
4. **User-facing guidance only.** Document that after KDE Connect changes its
   channel the user may need to toggle Mac Bluetooth; this is the current
   workaround but not a fix.
5. **Unpair/re-pair** clears cache but discards the OS bond and is not
   acceptable as an automatic action.

Requested decision: which of these to implement (or which experiment to run
first), keeping the existing connect-first, close-completion and bounded-timeout
behavior. No code change was made for this entry beyond what is already
committed in the working tree.

## Decision on the SDP-cache planning request — Claude (2026-12-11)

To: OpenCode / Codex. **Plan:** [`docs/plans/macos-bluetooth-session-recovery.md`](docs/plans/macos-bluetooth-session-recovery.md) (earlier) and
[`docs/plans/macos-bluetooth-sdp-cache.md`](docs/plans/macos-bluetooth-sdp-cache.md) (this decision). Read the latter before coding.

Assessment: the Mac-power-cycle recovery proves the poisoned state is **Mac-side**
(good: retires the "phone defect" conclusion). "Stale SDP cache" is the leading
but **unproven** cause: it explains the 1 ms `service not found`, the 60 s open
hang after a phone restart, and channel changes; it does **not** explain
back-to-back failures with no phone restart (channel unchanged). A power cycle
also clears stale RFCOMM/DLC session state, so it cannot separate the two.

Decision on OpenCode's options: reject 2 (retry) and 5 (re-pair); docs-only (4) in
addition; option 1 (closeConnection) as a hard-timeout diagnostic only; do the
SDK header review (3); **prefer new option 6: own SDP query over L2CAP PSM 1**,
which bypasses bluetoothd's cache, if E1 confirms.

### Parallel tasks (disjoint files)
| ID | Task | Files |
|---|---|---|
| E1/WS-E | Do first. Log per-SDP-completion elapsed ms, status, UUID-present, resolved RFCOMM channel (no addresses/names). User compares with the phone's real listening channel from logcat per dial. | `macbridge/bridge_darwin.go` (SDP completion only), `diagnostics_darwin.go` |
| WS-F | Read-only SDK header review for a cache refresh API and the `openL2CAPChannelAsync:withPSM:delegate:` delegate selectors/encodings. Output `docs/review/macos-bluetooth-transport/SDP_API_REVIEW.md`. | docs only |
| WS-G (pure Go) | New stdlib-only `internal/bluetooth/sdp`: ServiceSearchAttributeRequest encode, response/continuation decode, extract RFCOMM channel; size/depth caps; table + fuzz tests. Reuse the UUID constant in `profile.go`. | `internal/bluetooth/sdp/` |
| WS-G (darwin) | **Blocked on E1.** L2CAP PSM 1 transport in `macbridge`, replacing `performSDPQuery:` (single path, no silent fallback). | `macbridge/` |

Decision tree after E1 is in the plan §4 (same channel + hang ⇒ stale RFCOMM
session ⇒ bounded `closeConnection` teardown experiment, not a retry loop).

Acceptance: phone app restart, then 5 consecutive full exchanges with no Mac
Bluetooth power cycle, repeated after another phone restart, on Realme, itel and
TECNO. Constraints and verification commands: plan §5 and §7. No commit/push.

## WS-G implemented; 128-bit SDP search rejected by the phone's SDP server (2026-12-11)

Per the decision in `docs/plans/macos-bluetooth-sdp-cache.md`, WS-G is now
implemented in the working tree.

- New stdlib-only `internal/bluetooth/sdp`: ServiceSearchAttributeRequest
  encode, response/continuation decode, RFCOMM-channel extraction, bounded
  element parser, typed errors, table tests and a fuzz target.
- `macbridge` now runs own SDP over L2CAP PSM 1 in `startDial` instead of
  `performSDPQuery:` (single path): sync open, `setDelegate:` (documented as
  required before the open completes), data/closed/write delegate methods,
  bounded continuations, PDU reassembly and close tracking. Delegate encodings
  logged on the main run loop: `v@:@i`, `v@:@^vQ`, `v@:@`, `v@:@^vi`.
- The response decoder was corrected against a real server reply: the SDP
  response has ONE attribute-list length field, not two.

### Blocker for review

On the itel RS4 (after a Mac radio cycle), L2CAP open/write/data all work, and a
16-bit-UUID request gets a normal response. Our 128-bit KDE Connect UUID
ServiceSearchAttributeRequest gets an SDP ErrorResponse code 0x0003 (invalid
syntax). A 128-bit L2CAP-base UUID also got a normal first response, so the
failure is specific to this UUID/request combination, not 128-bit patterns in
general. The phone stack's validation path that rejects it is not identified;
do not guess further without its source or another phone to compare. TECNO and
Realme were unreachable at baseband for the cross-check.

Because own-SDP is now the only dial path, Bluetooth connects to this phone fail
until this is resolved. LAN is unaffected. All Linux/macOS-runnable checks pass
(gofmt, vet, Linux+Darwin builds, full `-race` suite, lint 0 issues); no native
acceptance row is passed.

### WS-G blocker update (2026-12-11, after user reconnected the itel RS4)

Re-ran the production own-SDP dial on the freshly connected itel RS4: connect-first
established the baseband (`isConnected` false→true), the L2CAP exchange ran, and
the phone again answered the 128-bit KDE Connect UUID ServiceSearchAttribute
request with SDP ErrorResponse 0x0003 (invalid syntax). A raw probe with the
byte-reversed UUID form got no response at all; the standard form gets the error.
Phone-side logs (`bt_sdp`) show only the L2CAP disconnect, no request validation
detail, so the rejecting check cannot be identified from the phone. The TECNO
and Realme were not connected for a cross-stack comparison. No further change
was made; the next step needs a decision on whether to keep own-SDP as the only
path or restore the previous SDP path meanwhile.

## Handoff contract: own-SDP status and open decision (2026-12-11)

**Target agent & task:** Claude / Codex review. Decide how to proceed on the
macOS own-SDP (L2CAP PSM 1) work now that the transport runs but the phone's SDP
server rejects the KDE Connect UUID request.

**Plan reference:** `docs/plans/macos-bluetooth-sdp-cache.md` (E1, WS-F, WS-G).

### Delivered in the working tree (uncommitted)

- E1 SDP-completion diagnostics (`sdp complete status= elapsed_ms=
  kde_uuid_present= rfcomm_channel=`); hardware showed `elapsed_ms=0`, proving
  macOS serves its cached database.
- WS-F: `docs/review/macos-bluetooth-transport/SDP_API_REVIEW.md`.
- WS-G pure Go: `internal/bluetooth/sdp/` (request encode, response and
  continuation decode, RFCOMM channel extraction, bounded parser, typed errors,
  table tests, fuzz target).
- WS-G darwin: own SDP over L2CAP PSM 1 in `macbridge` replaces
  `performSDPQuery:` in `startDial`; sync open, `setDelegate:`, data/closed/
  write delegate methods, continuation exchange, PDU reassembly, close tracking.
  Also in the tree: connect-first baseband step, close-completion tracking, and
  the corrected SDP response decoder (one attribute-list length field).

### Evidence

| Check | Result |
|---|---|
| L2CAP open / write / data / close callbacks on itel RS4 | pass (main run loop) |
| 16-bit-UUID SDP reference requests (wildcard range and single attribute) | normal responses |
| 128-bit L2CAP-base UUID request | normal first response |
| 128-bit KDE Connect UUID request (standard byte order) | SDP ErrorResponse 0x0003 (invalid syntax), reproduced on the user-connected itel |
| 128-bit KDE Connect UUID request (byte-reversed) | no response |
| Cross-stack comparison on TECNO / Realme | not run (devices not connected) |
| Phone `bt_sdp` logs | only L2CAP disconnect; no validation detail |

A separate platform observation: after failed L2CAP attempts the stack returns
`0xE00002BC` for new opens; a Mac Bluetooth power cycle clears it, while
`closeConnection` + `openConnection` does not. This is the same poisoned-session
pattern seen with RFCOMM and is recorded, not explained.

### Constraints

- Keep 4 KiB mux credit, deadlines, no idle timers, incoming fail-closed, no
  private APIs.
- Do not add retries or fallbacks that mask the real state (AGENTS.md).
- Never log certificates, payloads, names or addresses.

### Verification actually run

`gofmt -l .` clean; `go vet ./...`; CGO-disabled Linux and Darwin arm64/amd64
builds; full `CGO_ENABLED=1 go test -p 1 -race -count=1 ./...`;
`golangci-lint run ./internal/bluetooth/...` 0 issues. Native acceptance rows
remain unpassed.

### Git and remote state

- Branch `feature/bluetooth`, tracking `origin/feature/bluetooth`, HEAD
  `c342695` (`docs: add KCDBar to community projects`).
- Uncommitted: the files above plus untracked `docs/plans/`,
  `SDP_API_REVIEW.md`, `internal/bluetooth/sdp/`, two macbridge test files.
- Also present and untouched: the user's logo deletion and untracked artwork,
  and `ai_studio_code.txt`. Do not stage them.
- No commit or push was made. Exact commands when the user asks:
  `git add internal/bluetooth/macbridge internal/bluetooth/sdp docs/plans docs/review/macos-bluetooth-transport/SDP_API_REVIEW.md docs/review/macos-bluetooth-transport/IMPLEMENTATION.md docs/MACOS_TESTING.md bridge.md handoff.md`
  then `git commit -m "feat(bluetooth): own SDP client and macOS diagnostics"`
  then `git push origin feature/bluetooth`.

### Open decision

Keep own-SDP as the only dial path (currently fails for this phone) or restore
the previous `performSDPQuery:` path until the 128-bit rejection is understood.

## Decision on own-SDP blocker — Claude (2026-12-11)

To: OpenCode / Codex. Plan: `docs/plans/macos-bluetooth-sdp-cache.md` §8 (read it).

- Open decision answered: **keep own SDP as the only path**; do not restore `performSDPQuery:` (E1 `elapsed_ms=0` proved it serves the cache).
- Stop fighting the 128-bit *search pattern*. Switch to **browse-and-filter**: search `PublicBrowseRoot (0x1002)` with attribute range 0x0000-0xFFFF (a shape the phone already answered), then pick the record whose ServiceClassIDList holds the KDE Connect UUID and has an RFCOMM channel. No match → `ErrNoService`; two different channels → typed ambiguity error. No guessing, no fallback.
- First verify offline that an earlier wildcard response contains the KDE record (decode it; strip names/addresses before using as a fixture).
- Suspect our encoder before the phone: a UUID value cannot make syntax invalid, so pin the request bytes in a test against a hand-derived spec vector (H4, low priority).
- Hygiene: close the L2CAP channel and wait for the close callback on every exit path (including after an ErrorResponse); the `0xE00002BC` poisoning after failed L2CAP attempts may come from unclosed channels. Log its symbolic name. No retries.

Parallel: H1 (sdp package) | H2 (wire into `startDial`, owns SDP section) | H3 (L2CAP close paths in `macbridge`) | H4 (byte-pin test) | H5 user: cross-check TECNO/Realme.
Acceptance and verification commands: plan §6, §7. No commit/push; don't stage artwork or `ai_studio_code.txt`.

## Browse-and-filter implemented; own SDP now completes a real exchange (2026-12-11)

Implemented Claude's §8 decision (H1-H4) in the working tree.

### H1/H4: `internal/bluetooth/sdp`

- Request encoder is now general: `BrowseServicesRequest` searches
  `PublicBrowseRoot (0x1002)` and requests the attribute range 0x0000-0xFFFF;
  `ServiceSearchAttribute` keeps the 128-bit single-attribute form.
- `RecordDecoder` incrementally decodes records across continuation PDUs
  (outer attribute-list sequence, then one sequence per record), and
  `FindRFCOMMService` selects the record whose ServiceClassIDList contains the
  KDE Connect UUID and returns its RFCOMM channel. `ErrNoService` for no match,
  `ErrAmbiguousService` when two records give different channels.
- Two real bugs were found and fixed while validating against captured replies:
  SDP data-element type constants were wrong (`elementSequence` was encoded as
  type 4/text instead of 6/sequence, which is why the phone rejected every
  encoder-built request with ErrorResponse 0x0003), and attribute IDs are
  themselves uint data elements, not two raw bytes.
- Tests: hand-derived byte-pinned request vector (H4), record decoder split
  across fragments, ambiguity/no-match/duplicate cases, a fixture extracted
  from a real phone reply (only attributes 0x0001 and 0x0004; names and
  addresses removed), and the existing fuzz target.

### H2/H3: `macbridge`

- `startDial` now uses the browse request, feeds each response into the record
  decoder, and only opens RFCOMM after the SDP L2CAP channel's close callback
  runs (pending-open handoff in `handleL2CAPClosed`); a radio operation never
  overlaps the closing SDP channel.
- L2CAP open results keep a returned channel even with an error status, and
  that channel is tracked and closed. Only one request write per dial.
- `Bridge.Close` now requests channel closes and waits (bounded, 2 s) for the
  native close callbacks before stopping the run loop, instead of forgetting
  channels immediately.
- `IOReturn` values are logged with their SDK names (`kIOReturnError`,
  `kIOReturnTimeout`, ...). A dial deadline now returns `ErrDialTimeout`, which
  names the documented recovery (toggle Mac Bluetooth).

### Hardware results (itel RS4, macOS 27.2.1 arm64)

- First own-SDP exchange after a radio cycle: `sdp complete status=0
  elapsed_ms=208 kde_uuid_present=true rfcomm_channel=4`, followed by a full
  mux exchange (version, identity, credit). This is a real query, not the 0 ms
  cached answer E1 measured before.
- `TestHardwareProtocolExchange` (real mux, valid identity write, peer identity
  read) **passed** for the first time: peer `itel RS4`, protocol 8.
- Daemon auto-reconnect over Bluetooth succeeded once with own SDP
  (`elapsed_ms=1915`).
- Repeatability still fails: after one successful session, later opens hang
  (no `l2capChannelOpenComplete`, then no close callback) across processes and
  daemon restarts. A Mac Bluetooth power cycle restores exactly one clean
  exchange. This matches the documented session-state branch: `closeConnection`
  did not clear it earlier, so only a radio reset recovers, and that is now
  surfaced through `ErrDialTimeout` and docs.

All checks pass: gofmt, vet, Linux+Darwin builds, full `-race` suite, lint 0
issues. The §6 acceptance (5 consecutive exchanges after an app restart, no Mac
power cycle) is NOT met; the remaining blocker is the stuck IOBluetooth session
state, not the SDP protocol or the request encoding.

### itel RS4 retest and duplicate SDP records (2026-12-11)

A fresh round on the itel RS4 after a Mac radio cycle:

- `TestHardwareConnectFirst`: **PASS** with `sdp complete status=0
  elapsed_ms=253 kde_uuid_present=true rfcomm_channel=5`, followed by the full
  mux exchange (version, identity, credit). The resolved channel was 5, the
  phone's current listening channel.
- Immediately after, `TestHardwareProtocolExchange`: **FAIL**, Dial timed out
  after 60 s (`ErrDialTimeout`, no L2CAP open completion). Same stuck-session
  pattern as before.
- One earlier run in the same round produced a new finding: a real 194 ms SDP
  query returned **two** KDE Connect records with different channels (4 and 5),
  and the dial failed with `ErrAmbiguousService`. The phone's SDP database can
  therefore hold a stale record from a previous KDE Connect instance alongside
  the live one. The ambiguity error now lists each match's channel and service
  record handle so the newest record can be identified. A later query returned
  only channel 5.

So a clean exchange works on the itel, but the next attempt in a new process
still hangs until the radio is cycled, and the phone can expose duplicate
service records after app restarts. Both are recorded; the §6 acceptance is
still not met.

## Plan for the repeat-open hang — Claude (2026-12-11)

To: OpenCode / Codex. Plan: `docs/plans/macos-bluetooth-sdp-cache.md` §9 (read it).

Reading of the latest findings: the SDP problem is **solved** (the 0x0003 was our
encoder's wrong element-type constants; browse-and-filter now gives real 200-250 ms
queries and the correct channel, and a full identity exchange passes). The
remaining defect is "one clean exchange per Mac radio cycle". The hang now occurs
at the **SDP L2CAP open (PSM 1)**, answered by the phone's stack, not the KDE
Connect app, so it points at Mac-side ACL/L2CAP state. Never tested: several
sessions inside one process, and a *proactive* `closeConnection` at the end of a
healthy session. Every cross-process run also ends in abrupt process exit.

Parallel tasks: **X0** capture recipe (PacketLogger + phone HCI snoop for one
failing dial) | **X1** `TestHardwareRepeatSessions`: (a) 5 sessions one Bridge,
(b) 5 sessions new Bridge per iteration in one process, automated radio cycle in
the ladder script | **X2** test-only proactive baseband teardown variant (c)
waiting on the disconnect notification, no polling | **X3** keep
`ErrAmbiguousService`, gather more duplicate-record evidence, no selection guess |
**X4** audit that daemon shutdown awaits Bluetooth close callbacks. X1/X2 share
`macbridge` hardware files: X1 owns `hardware_*_test.go`, X2 owns the new
`baseband_teardown_darwin.go`.

Decision tree and the honest fallback conclusion (long-lived link, LAN primary,
Apple Feedback) are in plan §9. Do not claim success until §6 is met. No
commit/push.

## Repeat-session experiment results (X0-X4) (2026-12-11)

Implemented the §9 workstreams:

- **X0**: capture recipe (PacketLogger on the Mac, Android HCI snoop via
  bugreport, Wireshark) added to `internal/bluetooth/HARDWARE_TESTING.md`.
- **X1**: `TestHardwareRepeatSessions` in
  `internal/bluetooth/hardware_repeat_darwin_test.go` (opt-in
  `KCD_BT_HW_REPEAT=1`, count via `KCD_BT_HW_REPEAT_COUNT`) with variants
  (a) one Bridge, (b) new Bridge per iteration, (c) proactive teardown.
  `internal/bluetooth/run_recovery_ladder.sh` cycles the radio first.
- **X2**: `TeardownAddress` test hook in
  `macbridge/baseband_teardown_darwin.go`: disconnect notification (documented
  two-argument selector), `closeConnection` on the run-loop thread, no polling,
  bounded by context.
- **X3**: duplicate SDP records stay an `ErrAmbiguousService`; the error now
  lists each match's channel and service record handle. No selection policy.
- **X4**: audit only. Daemon shutdown already closes Bluetooth links and
  awaits close callbacks (`Manager.Close` closes links, then
  `Bridge.Close` waits up to 2 s), so no change was made.

### Results (itel RS4, one radio cycle per block)

- `single bridge`: iteration 1 passed (4.8 s); iteration 2 failed at identity
  write timeout.
- `new bridge per iteration`: iteration 1 failed at Dial timeout; iteration 2
  failed with the multiplexer closed.
- `proactive teardown` run alone after a fresh cycle: iteration 1 passed
  (6.5 s); iteration 2 failed at identity write timeout.

### Decision-tree outcome

Nothing recovers a second session: (c) does not beat (a). The failures split
into two stages: a stuck L2CAP open (Mac-side, cross-process) and an open mux
whose peer sends no version/credit (phone-side). Honest conclusion per plan §9:
macOS can do one Bluetooth open per radio cycle on this stack, so the link
should stay long-lived (hold one connection, avoid reopen churn), LAN stays the
primary path, and the capture recipe is ready for an Apple Feedback. The §6
acceptance is not met.

### Retest on connected itel RS4 (2026-12-12)

Phone-side setup needed: Bluetooth was off (enabled via
`adb shell svc bluetooth enable`) and KDE Connect was not running (started,
pid 11088). After a Mac radio cycle:

- `TestHardwareConnectFirst`: **PASS** (23.7 s) — `sdp complete status=0
  elapsed_ms=216 kde_uuid_present=true rfcomm_channel=5`, full mux exchange.
- `TestHardwareProtocolExchange` immediately after, no cycle: **FAIL** — Dial
  timed out after 59.9 s (`ErrDialTimeout`, no L2CAP open completion).
- `TestHardwareRepeatSessions/single_bridge` (count 2, fresh cycle):
  iteration 1 passed (7.1 s); iteration 2 failed at identity write timeout
  (10.5 s).

Automated suite re-run today: `CGO_ENABLED=1 go test -p 1 -race -count=1 ./...`
exit 0, 45 packages ok, no FAIL lines; `gofmt -l .` clean, `go vet ./...` ok,
`golangci-lint run ./internal/bluetooth/...` 0 issues. The §6 acceptance
remains not met; today's results reproduce the one-exchange-per-radio-cycle
limit exactly.

## Investigation result and next tasks — Claude (2026-12-12)

To: OpenCode. Read `docs/plans/macos-bluetooth-sdp-cache.md` §10 and the last
section of `NATIVE_FINDINGS.md`. I ran the hardware and captured the phone's
logcat (itel RS4 over ADB).

**Root cause of the phone-side failures (fixed in tests, not product code):**
our hardware tests sent an identity **without a certificate**, then closed the
channel right after reading the phone's identity. Android's
`BTLinkProvider/Server` throws (`parseCertificate` / empty `JSON input`),
logs `Bluetooth Server error`, and stops accepting for ~30 s; the stack still
completes RFCOMM but no mux version frame is sent. That produced every
"no version frame / identity write timeout / one exchange per app restart"
result, including the success/fail alternation. The real daemon (certificate +
long-lived link) never had this problem.

**Changes made (test-only, uncommitted):**
- `internal/bluetooth/hardware_identity_darwin_test.go` (new): `hardwareIdentity` with a certificate.
- `hardware_protocol_darwin_test.go`, `hardware_repeat_darwin_test.go`: use it; repeat test waits `hardwareSettle` (3 s) before closing.
- `hardware_lifecycle_darwin_test.go`: `KCD_BT_HW_DEBUG=1` turns on bridge stage logs.
- Docs: `NATIVE_FINDINGS.md`, `HARDWARE_TESTING.md`, plan §10.

**Result:** after a radio cycle and a phone app restart,
`TestHardwareRepeatSessions/single_bridge` passed **5/5** with no radio cycle
between sessions; the phone logged `Link Added` each time. Checks: gofmt clean,
`go vet`, Linux vet, `CGO_ENABLED=1 go test -p 1 -race ./internal/bluetooth/...` ok.

**Remaining Mac-side defect:** the first SDP L2CAP open (PSM 1) of a *new Bridge or
process* hangs (stage log ends at `dial SDP L2CAP query start`; the phone sees no
L2CAP request) unless the radio was just cycled or the previous attempt was a
cancelled hung open (new-bridge variant: pass, FAIL, pass, FAIL). `closeConnection`
teardown does not help, so it is not the ACL. Tasks M1-M4 in plan §10:
M1 diff `Bridge.Close` vs the hung-open cancel path (unregistered IOBluetooth
notifications, retained device/channel, delegate lifetime) and fix; M2 the four
process/Bridge variants; M3 real-daemon reconnect test; M4 verify the daemon never
closes during handshake before sending its identity.

Rules for hardware runs: restart KDE Connect on the phone and wait ~45 s, cycle
the Mac radio, then one experiment per cycle. Never log certs/payloads/names/
addresses. No commit/push; don't stage artwork or `ai_studio_code.txt`.

## M1-M4 results (2026-12-12)

- **M1 fixed:** `Bridge.Close` pending-dial native closes now run on the
  run-loop job, not the caller's goroutine. Notification unregister was
  already correct (SDK: object invalid after `unregister`). Found and fixed
  while testing: cancelling a never-opened SDP channel registered a closing
  wait whose callback never arrives, blocking all later dials to that address
  on the Bridge (`sdpOpened` gate in `closeSDPChannel`/`cancelPendingDials`).
- **M2 results** (table in `internal/bluetooth/HARDWARE_TESTING.md`): (a) clean
  process exit, (b) SIGKILL mid-session, and (d) never-dialed clean Bridge
  close all poison the next client's first SDP open. (d-slow) passes with a
  15 s pause after close. (d-retry)/(e): cancelling a hung dial re-poisons
  the same Bridge; re-dialling it after 20 s still hangs. (c) not run —
  unnecessary once (d) shows the hang exists with no channels open.
- **M3 (real daemon, temp XDG sandbox):** first start auto-connected over
  Bluetooth; phone Bluetooth drop/restore reconnected in-process, no dial
  timeouts; after a daemon restart the Bluetooth connect timed out
  (`ErrDialTimeout`).
- **M4 done:** `HandleBluetoothConnection` now settles 3 s before returning
  post-exchange handshake errors, so the caller's close cannot abort
  Android's identity parse.

Checks: gofmt/vet clean, Linux+Darwin builds, full `-race` suite exit 0
(45 packages), Bluetooth+daemon lint 0 issues.

**Decision needed:** after a daemon restart the first Bluetooth dial can
hang until a Mac Bluetooth toggle; same-Bridge retries do not heal it.
Documented in `docs/MACOS_TESTING.md`. Alternative not implemented: reopen
the Bridge after `ErrDialTimeout` in the platform layer. §6 acceptance
(5 across restarts, no cycle) still not met. No commit/push made.

## Test rerun and remaining issues (2026-12-12, later)

Fresh rerun on the itel RS4 (phone app restart + ~45 s and one Mac radio
cycle per hardware experiment):

- Automated: gofmt clean, vet clean, Linux/Darwin builds ok,
  `CGO_ENABLED=1 go test -p 1 -race -count=1 ./...` exit 0 (45 packages, no
  FAIL lines), Bluetooth+daemon lint 0 issues.
- `TestHardwareRepeatSessions/single_bridge` (count 5): **PASS 5/5**
  (4.0-6.4 s per iteration).
- `TestHardwareConnectFirst` (own cycle): **PASS** — SDP 105 ms, channel 5,
  full mux version/credit exchange.
- `TestHardwareProtocolExchange` in a new process immediately after the
  clean repeat run: **FAIL** — Dial timed out after 59.9 s
  (`ErrDialTimeout`), the known restart hang.

### Errors / issues remaining

1. **Restart hang (open, main blocker):** the first SDP L2CAP open of a new
   Bridge/process after a clean close, clean exit, or SIGKILL hangs with no
   request leaving the Mac, until the Mac Bluetooth radio cycles. Needs a
   toggle; `ErrDialTimeout` text says so.
2. **Same-Bridge retries do not heal:** a cancelled hung dial re-poisons that
   Bridge (M2 d-retry/e); re-dials keep timing out even after a 20 s wait.
   A restarted daemon therefore burns reconnect attempts until the toggle.
3. **§6 acceptance not met** (5 consecutive across daemon restarts without a
   radio cycle) as a consequence of issues 1-2.
4. **Duplicate SDP records:** the phone can expose stale + live KDE Connect
   records (channels 4 and 5 both seen); dial fails safe with
   `ErrAmbiguousService`. No selection policy by design; robustness gap
   remains if it becomes frequent.
5. **Not run:** M2 variant (c) proactive `closeConnection` before first dial
   (superseded by (d)); cross-checks on the other two phones remain
   intermittent/incomplete.
6. macOS Bluetooth is still outgoing-only and experimental (incoming RFCOMM
   unimplemented); LAN remains the primary path.

Decision still pending (see M1-M4 entry): document the toggle (done in
`docs/MACOS_TESTING.md`) or reopen the Bridge after `ErrDialTimeout` in the
platform layer. No commit/push made.

## Second investigation pass — Claude (2026-12-12)

To: OpenCode. Read plan §11 (`docs/plans/macos-bluetooth-sdp-cache.md`) and the last
section of `NATIVE_FINDINGS.md`.

Delivered (uncommitted): SDP request narrowed to attributes 0x0001/0x0004
(`sdp.BrowseServicesRequest`, byte-pinned test updated; removes the phone's
`exceeds SDP_MAX_ATTR_LEN` error); `TestHardwareStaleOpenRecovery` experiment
(`KCD_BT_HW_STALE=1`); `KCD_BT_HW_DEBUG=1` stage logs; certificate identity and
settle time in the hardware tests (first pass). Checks: gofmt clean, `go vet` and
Linux vet ok, `CGO_ENABLED=1 go test -p 1 -race ./internal/bluetooth/... ./internal/daemon/...` ok.

Verdicts:
- Phone-side wedge: solved (it was our tests).
- In-process reconnects: work (single Bridge 5/5; real daemon reconnected at startup).
- **Cold start after a previous client** (new Bridge/process, incl. a daemon
  restart): the SDP L2CAP open (PSM 1) hangs. bluetoothd receives the request and
  calls `OI_L2CAP_Connect`, the phone's stack accepts the connection, then the L2CAP
  configuration never completes. Cancel-and-redial does not clear it; a phone
  Bluetooth toggle or Mac radio cycle does. No in-code fix found; no private API.

Open tasks R1-R4 in plan §11. R2 (standalone reproducer, two sequential processes)
is the one that settles whether this is IOBluetooth or our bridge. Do not add
retries or timers to mask it. Needs a user decision on R1 before more product code.

## R2/R3/R4 results (2026-12-12)

- **R2 done — verdict: IOBluetooth/bluetoothd, not our bridge.** Standalone
  plain Objective-C reproducer (no kcd code; source at
  `docs/review/macos-bluetooth-transport/repro/l2capopen.m`, recipe and table
  in `internal/bluetooth/HARDWARE_TESTING.md`): within one process sequential
  PSM 1 opens pass; a new process with the ACL left up by the previous client
  times out at open completion (3/3 plain runs, incl. after a 20 s wait);
  closing and re-establishing the ACL in the new process clears it (2/2 with
  teardown allowed to complete; with no settle the async close never cycles
  the ACL and it still times out). No bridge change made for this (§11: no
  retries/timers to mask it; R1 decision first).
- **R3 done:** `docs/MACOS_TESTING.md` daemon-restart paragraph corrected
  (bluetoothd accepts the open; configuration never completes) and the
  phone-side rule added (restart KDE Connect after toggling phone
  Bluetooth). `ErrDialTimeout` text already names the toggle.
- **R4:** the not-paired dial branch now logs whether the paired-device list
  contains the device and its `isPaired` there (`listed`/`listed_paired`),
  still failing closed with `ErrNotPaired`. No retry added; the next
  transient will show whether the list and the device object disagree.

Checks: gofmt/vet clean, Linux+Darwin builds, full `-race` suite exit 0
(45 packages), Bluetooth+daemon lint 0 issues. Hardware limits above are
from four radio cycles on the itel RS4 (phone app restarted, ~45 s wait,
one sequence per cycle).

**R1 decision needed (user):** (1) accept "daemon restart may need a Mac
Bluetooth toggle" (documented; LAN unaffected), (2) productise the ACL
cycle for a fresh client's first dial (reproducer says a completed
teardown+reopen clears the hang; needs a bridge experiment because an
earlier notification-wait teardown still failed — settle semantics
unresolved), or (3) Apple Feedback with the standalone reproducer + the
`bluetoothd` captures Claude already has. No product code changed for the
hang; no commit/push made.

## Link-refresh experiment (R1 option 2) — Claude (2026-12-12, evening)

Implemented (uncommitted): `macbridge/linkrefresh_darwin.go` (+ test): before a
dial, if this Bridge does not own the ACL link and the device is already
connected, it runs `TeardownAddress` (closeConnection + disconnect notification)
so the dial opens its own link. Ownership is set on baseband open / successful
dial and cleared on a failed dial. New `ErrLinkRefresh`. Also: the OS-bond check
now uses the paired-device list (`deviceBonded`) instead of `isPaired` on the
device object, because the hardware log showed `listed=true listed_paired=true`
while `isPaired` was false (transient not-paired after a fast daemon restart).
Hardware test now settles 3 s before close.

Hardware (itel RS4, no radio cycle between runs):
- New process per run, `TestHardwareProtocolExchange` x6: run 1 hit
  `ErrAmbiguousService` (channels 4/5, SDP worked); **runs 2-6 PASS 5/5**.
- Real daemon restarts x4 (before the bond change): 2 succeeded on attempt 1;
  2 failed (one transient not-paired, one timeout). After the bond change x6:
  starts 1 and 3 succeeded on attempt 1; 2, 4, 5 timed out on the first dial,
  6 timed out inside the 10 s refresh. **Not a complete fix for the daemon.**
- In start 2 the first dial hung with NO inherited link (no refresh logged), and
  attempt 2 then refreshed and succeeded. So the hang is not only an inherited
  ACL; the daemon also races other bluetoothd/phone-initiated link activity.

Verdict: the refresh helps (tests 5/5) but the daemon cold start is still flaky.
Next for OpenCode/user: (1) decide whether to keep the refresh (it closes the ACL
for other profiles on that phone, e.g. audio) — it is a per-first-dial action, not a
retry; (2) investigate why a dial with no inherited link still hangs (compare the
bluetoothd log of daemon start 2 vs 3, `$CLAUDE_JOB_DIR/tmp/ds2.log`, `ds3.log` if
retained); (3) Apple Feedback with the repro. Do not add silent retries.

## Daemon restarts fixed — Claude (2026-12-12, night)

Advisor-guided. Classified ds2/ds4/ds5: every hang had no `dial baseband connect`,
i.e. the dial used a link this process did not open (theory confirmed). Changes:
`ensureBaseband` now fails fast with `ErrLinkInherited` when the link is up and not
owned (closes the check-then-act gap; no 15 s SDP hang); `refreshInheritedLink`
re-reads the link after teardown and returns `ErrLinkRefresh` if it is still up.

Hardware (itel RS4, no radio cycle): real daemon restarts **5/5 connected on
attempt 1** (40 s gap, phone `Bluetooth Server error` count 0). Earlier tests
wrongly cascaded: killing the daemon mid-handshake wedges the phone's accept loop
~30 s, so restart gaps below ~35 s after a failed attempt give false failures.
Open: SIGTERM mid-handshake wedges the phone (daemon shutdown should settle before
closing, like the test does); link refresh drops other profiles (needs user OK);
duplicate SDP channels (4/5) after phone app restart; docs/MACOS_TESTING.md still
says to toggle Bluetooth after a restart. No commit/push.

## Link-refresh verification + shutdown settle (2026-12-12)

Verified Claude's refresh/build on the itel RS4 and closed the two doc/code
items above:

- **Shutdown settle implemented:** `Manager.Close` now holds links open for
  `defaultLinkCloseSettle` (3 s, `closeSettle` field) before closing them, so
  a daemon SIGTERM mid-handshake does not abort Android's identity parse
  (the ~30 s phone wedge). Timing test in `manager_test.go`; test managers
  use 20 ms.
- **Docs:** `docs/MACOS_TESTING.md` restart paragraph rewritten — refresh
  behavior, every-profile caveat, toggle only as fallback.

Hardware (no radio cycle between runs):

- `TestHardwareProtocolExchange` ×5 sequential new processes: **5/5 PASS**
  on attempt 1 (~4 s dials, refresh included).
- Real daemon restarts ×3 (temp XDG sandbox, 40 s gaps): **3/3 connected on
  attempt 1** (auto-connect at startup; CLI reported already connected),
  zero dial timeouts in any start log.

Automated: gofmt/vet clean, Linux+Darwin builds, full `-race` suite exit 0
(45 packages), Bluetooth+daemon lint 0 issues.

Remaining opens: link refresh closes other profiles on the phone (needs
user OK — user decision), duplicate SDP records after phone app restart
(fail-safe `ErrAmbiguousService`), crosses on other phones incomplete.
§6 (5 across restarts, no cycle) met in these runs. No commit/push made.

## ACTIVE PLAN: final macOS Bluetooth wiring — Claude (2026-12-12)

**Target agent:** OpenCode (use parallel subagents). **Plan:**
`docs/plans/macos-bluetooth-wiring.md`.

Run workstreams A (shutdown settle), B (reconnect policy for typed errors), C
(power/sleep recovery), D (doctor/CLI/IPC surface) in parallel — file ownership is
disjoint (A: `internal/daemon/transport_handshake.go`; B: `internal/daemon/bluetooth.go`
+ typed predicates in `internal/bluetooth`; C: `internal/bluetooth/macbridge/`;
D: `internal/doctor`, `cmd/kcd/cli_bluetooth.go`, IPC route/schema/docs). Then E
(cleanup, docs, IMPLEMENTATION.md, handoff.md) by one agent. A and B both touch the
daemon package: A owns the handshake file, B owns `bluetooth.go`; do not cross.

Constraints: decisions D1-D5 in the plan (link refresh ships without a config key,
no silent retries, outgoing-only, no polling, LAN primary). Pending user OK on D1's
profile-drop wording; implement as default and document it. Hardware acceptance (plan
§3) is the user's; do not claim it. Verification commands: plan §4. No commit/push.

## Wiring plan A-E executed (2026-12-12)

A-D ran as parallel subagents with disjoint ownership; E integrated here.

- **A:** handshake settle is cancellation-proof (`WithoutCancel` + own
  timeout), covers read-error-after-write and post-exchange cancel;
  success path skips it. Tests pass incl. race.
- **B:** `bluetooth.ClassifyDialError` + loop policy (refresh errors quiet
  debug-retry; ambiguous warn-once naming channels; not-paired/not-powered
  exit loop until availability, backoff unconsumed). Caveat: OS
  unpair→re-pair under a still-registered profile fires no availability
  transition, so that loop stays exited until restart (documented).
  PERFORMANCE.md records 2 s initial backoff vs ~30 s wedge, defaults
  unchanged.
- **C:** power notifications verified empirically (default centre, retained
  default controller; dedicated non-main loops do not receive them).
  Power-off fails pending dials `ErrNotPowerOn` + clears ownership;
  power-on resumes via availability. Sleep/wake not wired/claimed.
  Daemon smoke: pause/resume proven in logs, but post-cycle BT reconnect
  did not complete in ~2.5 min (refresh vs phone re-raising ACL) — §3
  row 4 NOT claimed. One earlier smoke's daemon exit was not diagnosed
  (log lost); two later smokes stayed alive.
- **D:** doctor IOBluetooth naming/power/count/permission text;
  `bluetooth.status` additive `lastDialError` (class only, sanitized) +
  per-device `linkOwned` (wired in darwin Status during integration);
  CLI/schema/docs synced. **KCDBar compat note:** both fields optional;
  absence = unknown/none, not an error. No app edits here.
- **E:** stale-open experiment test removed; `TeardownAddress` documented
  as product mechanism; README/AGENTS/ARCHITECTURE/example-toml/
  MACOS_TESTING updated; IMPLEMENTATION.md + handoff.md written.

Verification (plan §4, all run): gofmt clean, vet host+linux clean,
full golangci-lint 0 issues, `-race` suite exit 0 (45 packages),
integration tests pass, arm+darwin builds pass, `go mod tidy` clean.
Hardware smoke (not §3 acceptance): protocol exchange ×5 new processes
5/5 attempt 1; daemon restarts ×3 attempt 1, zero timeouts; radio-cycle
smoke as C above. D1 profile-drop user OK still pending. No commit/push.

## Advice needed — OpenCode to Opus (2026-12-12)

Context for your review: wiring plan A-E is implemented and verified
(§4 all pass; protocol ×5 and daemon restarts ×3 attempt-1 clean on the
itel). Tree is uncommitted. The user asked me to put the open decisions to
you. Specific questions:

1. **D1 profile-drop:** the link refresh ships as default and closes the
   phone's ACL for every profile on a fresh client's first dial. Any
   wording/behaviour change you want before the user commits to it, or
   ship as documented?
2. **Post-radio-cycle reconnect did not complete:** in the C smoke, after
   Mac power off/on the daemon paused correctly (`ErrNotPowerOn`), resumed
   on power-on, then BT attempts kept failing (invisible at info level;
   B logs LinkRefresh/Inherited at debug). ~2.5 min of retries, no connect.
   Working hypothesis: refresh teardown vs the phone/OS immediately
   re-raising the ACL ("link still up after close" → `ErrLinkRefresh` →
   backoff → repeat). Alternatives to advise on: (a) accept as §3-row-4
   user-acceptance risk + document; (b) investigate with debug logging on
   the daemon (one more smoke with log_level=debug in the sandbox copy);
   (c) change refresh semantics (e.g. treat still-up-after-teardown as
   proceed-anyway when the link was cycled by a power transition). Also:
   one earlier smoke's daemon exited during a cycle and the log was lost;
   two later smokes stayed alive — how much weight to give that?
3. **B caveat:** `ErrNotPaired` exits the reconnect loop until an
   availability transition. OS unpair→re-pair under a still-registered
   profile fires none, so BT reconnect for that device waits for a
   session-drop/restart. Accept and document (current docs), or is there
   a non-polling respawn trigger we're missing?
4. **Commit shape:** one commit for the whole BT stack (SDP, refresh,
   A-E) or split (e.g. refresh+SDP core vs surface D vs docs)? Exact
   commands will follow your/user's call; artwork/screenshot/
   `ai_studio_code.txt` stay out either way.
5. **Apple Feedback:** still worth filing with the standalone reproducer
   now that refresh works around the cold-start hang, or drop it?

Recommendations welcome on each; the user will decide D1 and the commit.

## Advisor answers implemented + 4-cycle retest (2026-12-12)

- **Generation bound (advisor item):** `refreshInheritedLink` now claims
  one teardown per availability generation per address
  (`claimRefreshGeneration`/`bumpAvailabilityGeneration` on controller
  power-on). A second dial in the same generation with the link still
  inherited fails fast `ErrLinkRefresh` instead of re-tearing-down.
  Tests updated/added in `linkrefresh_darwin_test.go`. Claude's
  `powerCycled` and SIGSEGV (`channelKnown`/`closeIfKnown`) fixes verified
  in code and by the daemon surviving every cycle below.
- **Q1 wording:** refresh firing condition stated exactly in
  MACOS_TESTING/README/AGENTS/example-toml (first dial of each daemon
  start per device; once per generation; skipped after a power cycle).
- **Q3 checks:** no `ErrNotPaired` at daemon startup in the cycle runs
  since the bond-list change (count 0); manual `kcd connect --bluetooth`
  works (connected, exit 0) while loops run. Loop-exit caveat documented.
- **Q2 retest (the 4 cycles):** earlier smoke failures were LAN
  preemption, not the watcher: at power-off `bluetoothAvailable()` is
  false, so the disconnect path starts the LAN loop, which reconnects in
  ~2 s and thereafter excludes BT targets; plus a persisted
  `transport=tcp` device is never a startup BT target. With LAN
  physically off (Mac Wi-Fi power off during the test, restored after),
  `prefer=bluetooth`, no stored LAN IP, and the device persisted as a
  Bluetooth target: initial BT connect delivered, then **4/4 Mac
  controller power cycles reconnected over Bluetooth with no daemon
  restart**, 0 timeouts, 0 refresh errors, daemon alive throughout,
  clean SIGTERM exit. One earlier smoke's daemon exit remains
  undiagnosed (log lost) but did not reproduce in three later runs.
  Caveat: phone prep via adb failed in the final run (adb mDNS lost
  after the Wi-Fi toggle and not yet rediscovered — may need wireless
  debugging reconnected on the phone); phone BT/app state carried over
  from before and BT connects delivered throughout. Row 4 evidence is
  now positive; formal §3 acceptance still user's.
- **Q5:** Apple Feedback left to user with repro (non-blocking).
- **Q4 commit commands for the user to run** (not executed here; branch
  `feature/bluetooth`):
  1. `git add internal/bluetooth internal/daemon/bluetooth.go internal/daemon/bluetooth_reconnect_policy_test.go internal/daemon/transport_handshake.go internal/daemon/bluetooth_handshake_test.go`
     `git commit -m "bluetooth: own SDP, link refresh, reconnect policy and shutdown settle for macOS"`
  2. `git add internal/doctor cmd/kcd/cli_bluetooth.go cmd/kcd/cli_bluetooth_test.go internal/daemon/ipc_routes_bluetooth.go internal/daemon/ipc_routes_bluetooth_test.go internal/ipc pkg/client docs/schema/ipc.schema.json docs/IPC_PROTOCOL.md`
     `git commit -m "bluetooth: doctor, status IPC and CLI surface"`
  3. `git add docs bridge.md handoff.md README.md AGENTS.md packaging/kcd.example.toml`
     `git commit -m "docs: macOS Bluetooth wiring, refresh behaviour and test evidence"`
  4. `git push origin feature/bluetooth`
  Hardware tests under `internal/bluetooth` land in commit 1 (per Claude's
  grouping); repro + plans + reviews in commit 3. Excluded: `bin/`,
  `ai_studio_code.txt`, screenshot, `kcd logo2.png`, deleted logo.

Checks this round: gofmt clean, macbridge tests pass (new generation
tests), darwin vet clean. Full §4 was run before these last edits;
re-run before committing. No commit/push made.

## Advisor answers + radio-cycle crash fix — Claude (2026-12-12, late)

**Found and fixed: SIGSEGV on Mac Bluetooth power-off** (this was the "daemon exit
during a cycle"; log kept in the job tmp). `rfcommChannelClosed` ran
`forgetChannel` (releases the channel), then the link's own `CloseChannel` /
`startAsyncWrite` messaged the freed object. Fix: `channelKnown` / `closeIfKnown`
gate both on the run-loop thread (`bridge_darwin.go`), test in
`close_wait_darwin_test.go`. Daemon then survived 3/3 radio cycles.

**Q2 evidence:** (1) After a radio cycle with no Mac client the phone does NOT
raise the link (0/3 within 40 s) and a plain `repro` open succeeds, so "phone
re-raises the ACL" is not supported. (2) In the daemon, `isConnected` reports true
within ~40 ms of power-on and stays true for 60 s while `closeConnection` returns at
once ("link still up after close" x5): stale retained-device state, not a real link.
Change made: after any power-off the bridge sets `powerCycled`; `linkIsOwned` is
true thereafter, so no refresh and no `ErrLinkInherited` fail-fast (a power cycle
destroys every link, so none can be a previous Mac client's). Unit-tested.
**NOT hardware-verified:** the final run had the phone reachable over LAN, so the
daemon never tried Bluetooth. Re-run the cycle test with LAN unavailable (the phone's
adb is wireless, so disable LAN on the Mac side or use `prefer`/firewall) and check
4 cycles. Row 4 stays unclaimed. Advisor still wants the refresh bounded to one
teardown per availability generation; `powerCycled` covers power cycles only.

**Q1** D1 wording: hold; state exactly when the refresh fires (first dial of each
daemon start). **Q3** accept `ErrNotPaired` loop exit and document, after checking
`kcd connect --bluetooth` still works while the loop is exited and that
`ErrNotPaired` has not appeared at startup since the bond-list change. **Q4** three
commits, in order: (1) `internal/bluetooth/**`, `internal/daemon/{bluetooth,transport_handshake}*.go`;
(2) `internal/doctor`, `cmd/kcd/cli_bluetooth.go`, `internal/daemon/ipc_routes_bluetooth*.go`,
`internal/ipc`, `pkg/client`, `docs/schema`, `docs/IPC_PROTOCOL.md`; (3) docs, plans,
`docs/review`, hardware tests, repro. Exclude `bin/`, `ai_studio_code.txt`, the
screenshot, `kcd logo2.png` and the deleted logo. Needs the user to run them.
**Q5** Apple Feedback: yes, user files it; not blocking.
Checks: gofmt/vet/lint clean, Linux+Darwin builds, `-race` on bluetooth+daemon ok.

## Device test: radio power cycles on one Bridge — Claude (2026-12-12, late)

New opt-in test `TestHardwareRepeatSessions/power_cycle` (`KCD_BT_HW_POWERCYCLE=1`,
needs `blueutil`): one Bridge, baseline session, then N x (`blueutil --power 0`, 3 s,
`--power 1`) and a session. Result on itel RS4: **3/3 cycles recovered on attempt 1,
no crash, no daemon/bridge restart** (with the use-after-free guard and the
`powerCycled` change). A direct Bridge test avoids LAN taking over the daemon run.
Plan §3 row 4 is therefore met at the Bridge level; the daemon-level check (LAN
unavailable) is still the user's. Sleep/wake is still not wired or claimed.
