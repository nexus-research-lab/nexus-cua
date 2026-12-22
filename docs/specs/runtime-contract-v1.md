# Nexus Computer Use Runtime Contract v1

Status: normative for the `0.1.x` development line.

This document defines the product scope, native execution model, overload
behavior, and performance targets for the first releasable runtime. Protocol
wire shapes remain normative in `protocol-v1.md`.

## Product scope

Nexus Computer Use Runtime is a model-neutral native desktop execution engine
for Nexus and other bounded hosts. It provides:

- running application and top-level window discovery;
- bounded installed-application discovery and provenance-bound cold launch on
  drivers that negotiate the lifecycle capability;
- exact-window screenshots suitable for an external vision model;
- separately authorized read-only capture of one exact physical display for
  desktop overview and window selection;
- separately authorized bounded plain-text clipboard reads and guarded
  compare-and-replace writes;
- bounded accessibility snapshots with element roles, names, values, states,
  actions, hierarchy, and geometry;
- semantic invoke/text-value/numeric-range/focus/select/toggle/expand
  operations when the platform exposes the matching public pattern;
- system-routed top-level window move/resize and minimize/restore operations;
- foreground focus, click and bounded pointer-hold, pointer, keyboard, text,
  wheel, and drag operations;
- best-effort exact-target background pixel clicks with explicit delivery and
  no implicit foreground escalation;
- fresh-observation guards and deterministic post-action verification;
- private authenticated local IPC, an embeddable Rust API, and diagnostics CLI.

It does not contain model inference, OCR, a planning loop, browser DOM/CDP,
product approval UI, display-scoped mutation authority, or unrestricted
background input. A connected Agent Runtime owns model inference and its
planning loop.
Nexus exposes Computer Use to that runtime through a round-scoped CLI and
built-in Skill. The `v1` authority unit is one exact top-level window;
system-shell surfaces require a future explicit surface contract rather than a
silent widening of window authority.

## Capability truth

Capabilities describe the active driver, not an aspirational union. A driver
must omit an action when it cannot implement its semantics using the selected
public OS route. It must never silently turn a semantic background action into
a foreground click or activate a window without foreground authority.

Driver routes are explicit:

| Platform | Primary capture | Semantic route | System route | Background click route | Foreground route |
| --- | --- | --- | --- | --- | --- |
| macOS | ScreenCaptureKit | AXUIElement actions/attributes | AX window attributes | process-targeted CGEvent | system CGEvent |
| Windows | Windows.Graphics.Capture | UI Automation patterns | Win32 window APIs | exact-HWND client messages | SendInput |

The background route is currently negotiated only for `click_point`. It is a
delivery request, not a claim that every application accepts synthetic
background events. The driver never activates the target or substitutes the
foreground route. Callers verify through a fresh observation and request an
explicit foreground action only under separate host authority. Background
keyboard, scroll, drag, and pointer-move delivery remain unsupported until a
public route can preserve the same targeting and failure semantics.

Successful actions report both route and effect evidence. Bounds,
minimize/restore, exact process exit, and any foreground transition that the
driver actually reads back may report `confirmed/native_readback`. Event and
provider acceptance without an independent read-back reports
`unverified/dispatch_acceptance`, even when the native API returned success.
Drivers cannot manufacture a confirmed result from dispatch success, and the
runtime fails closed on an incoherent pair. Any mutation that may only have
partially executed remains an indeterminate error under the original request
identity rather than a partial-success result.

Foreground restoration is a separate host grant, not an automatic driver
preference. For temporary foreground input, the platform actor binds the exact
previous owner generation and restores it only while the guarded target still
owns foreground. It never steals focus back after a user or system switch.
Restoration failure does not rewrite successful action evidence: it is reported
truthfully in the closed `foreground_restoration` field. Explicit focus actions
intentionally retain focus and are never auto-restored.

Application termination uses the system route and remains observation-bound.
The macOS capture actor owns `NSRunningApplication` and requests `terminate`;
the Windows input actor revalidates the process creation time, posts `WM_CLOSE`
to the exact generation's current top-level windows, and waits on the process
handle. Both confirmation waits are bounded. Neither driver escalates to forced
termination, and a timeout is indeterminate rather than success.

Application launch is a trusted-host bootstrap mutation, not session input.
Installed discovery is bounded and produces short-lived opaque references tied
to a native registration identity and provenance. The runtime performs fresh
native revalidation, consumes the reference once, and never admits a
caller-authored executable path, argument vector, working directory, URL, or
PID. A successful launch returns a fresh running-generation discovery reference
that still requires normal session admission. Native launch and usable-window
confirmation stay on the platform actor and use bounded waits. Once the native
launch call is admitted, an unconfirmed result is indeterminate and must not be
replayed under a new request identity. macOS implements this route through
reviewed application bundles and `NSWorkspace`. Windows uses a dedicated COM
actor to scan bounded, non-reparse-point `.lnk` registrations in the user and
machine Start Menu roots, binds both shortcut and executable file generations,
resolves only local executable targets without Shell tracking/repair, and calls
`ShellExecuteExW` only after fresh revalidation. Unsupported or proxy targets
are omitted rather than widened into arbitrary command execution.

The macOS keyboard route targets the process bound to the selected application
generation only after the driver has confirmed that application is active. PID
routing closes a focus-change data-leak race; it does not grant background
input. Failure to establish foreground state fails before the requested key or
text event is posted.

Compatibility capture drivers, if shipped, have distinct capability and
diagnostic identities. Private APIs and executable third-party drivers are not
permitted.

## Native actor model

Each process owns bounded platform command buses and four long-lived roles:

- Capture actor: owns one-shot capture state on macOS and target-keyed frame
  pools, capture sessions, and GPU resources on Windows.
- Semantic actor: owns `AXUIElement` state on macOS or UI Automation COM MTA
  state on Windows. Native element objects never leave this actor.
- Input actor: serializes side effects and is the final delivery/foreground-
  authority enforcement point. It owns background clicks, foreground input,
  and, on Windows, no-activate window-system mutations; background and system
  calls do not inherit foreground keyboard or pointer authority.
- Clipboard actor: owns `NSPasteboard` on macOS or the Win32 clipboard owner
  window on Windows. It serializes bounded plain-text reads and guarded writes;
  native pasteboard handles and text buffers never leave this actor unwrapped.

The capture and semantic branches may run concurrently. One runtime-wide lane
admits at most one foreground mutation for the OS desktop. It uses fail-fast
admission rather than a pending queue; concurrent foreground work returns a
stable, retryable `busy/not_dispatched` before observation consumption or native
side effects. Native actor queues remain bounded for all routes.

## Runtime policy composition

Every public adapter reaches one immutable runtime policy stack before session
lookup or native dispatch. Optional managed and user JSON layers are each
deny-by-default; both must admit the operation, and the user layer cannot widen
the managed layer. Hard denies run before allows. Action rules can narrow text
bytes, key/click counts, delivery preference, pointer duration, and scroll
delta. Session creation cannot advertise an action kind absent from either
configured layer. Mutation denial is proven `not_dispatched` and never consumes
the guarded observation.

Configured files fail runtime construction when absent, unsafe, oversized,
malformed, or semantically invalid. They are loaded once with no hot-reload
path. Status surfaces expose only SHA-256 content digests. The detailed schema
and CLI flags are documented in [runtime dispatch policy](../runtime-policy.md).

## Target identity and observation coherence

A private target identity includes the process lifetime, native window
identity, and a driver generation. It is not just a PID, HWND, or window title.

Before session creation, the trusted policy host receives a discovery
descriptor and an opaque reference valid for at most 30 seconds. The runtime
binds that reference to its process epoch, the native process generation, and
the normalized executable or bundle identity. `open_session` performs a fresh
enumeration and fails with `stale_discovery` unless all three still match.
macOS provenance reports bundle identifier, executable path, and code-signing
identity when available; Windows reports normalized image path and available
publisher/signature state. Missing signature metadata is descriptive and does
not itself deny authority; the embedding host owns that policy decision.

Observation uses a two-phase coherence check:

1. Read target generation and geometry.
2. Capture requested pixels and semantic state in parallel.
3. Read generation and geometry again.
4. If they match, publish the coherent observation. If they differ, discard
   both results and retry exactly once; a second mismatch returns
   `stale_observation`.

Animation or a blinking cursor alone does not invalidate authority. Window
replacement, process restart, geometry/DPI change, semantic target-path change,
explicit OS invalidation, TTL expiry, or any successful mutation does.

Display overview is a separate read-only scope. `list_displays` projects fresh
opaque refs for exact physical displays, and `observe_display` revalidates the
selected native display identity and logical bounds before capture. A display
observation contains no element refs and is never inserted into the guarded
window-observation set, so no action can cite it. A caller must list and observe
the intended exact window before mutation. This permits lightweight access to
the user's real desktop without pretending it is a VM or widening window
authority.

Clipboard is a separate non-window scope. `read_clipboard` requires its own
session grant and returns at most the configured UTF-8 byte bound plus an opaque
`ClipboardRef`; the runtime retains only one native change marker per session,
not the text. `write_clipboard` additionally requires bounded-mode write
authority and the latest unconsumed ref. It consumes the ref before dispatch,
rejects an external native change as `stale_clipboard/not_dispatched`, replaces
plain text only, and returns a fresh guard after native read-back. Clipboard
text is redacted from debug output and forbidden from logs and artifacts.

## Coordinates

Window and accessibility bounds use `screen_points`: logical top-left screen
coordinates, possibly fractional or negative on secondary displays.

All pointer action points use finite `normalized` coordinates in inclusive
`0..1000`, including click, hold, move, scroll and both drag endpoints. Each
point is mapped by the runtime through the guarded screenshot's exact pixel
size and affine screen mapping; 1000 maps to the last pixel, never beyond the
surface. SDKs and adapters must not first convert these points into pixels.
Physical `screenshot_pixels` remain image/crop metadata, not action inputs.

Scroll requires a point and a fresh screenshot; element refs are rejected. Native dispatch hit-tests that point and rejects an unrelated
covering window before wheel input. Positive delta_y means down; positive
delta_x means right. Deltas express logical-pixel intent. Windows converts
using the configured wheel line/character count and a 16-logical-pixel unit;
page-scroll/disabled settings fail explicitly. Application wheel quantization
means dispatch acceptance is not proof of an exact scroll distance.

`mod` means Command on macOS and Control on Windows. `meta` retains its native
meaning (Command/Windows key); `cmd`/`ctrl`/`opt`/`esc`/`return`/`pageup`/`pagedown`
are normalized aliases. Windows rejects Command rather than silently sending
a Windows-key shortcut. Capabilities report `primary_modifier`. Character and
symbol shortcuts resolve against the current layout (macOS Unicode keyboard
layout, Windows target-thread `VkKeyScanExW`); unmodified single-character
input uses Unicode packets. `backspace` deletes backward and `delete` forward.

Guarded observations default to 120 seconds in runtime, service, and MCP.
`serve --max-observation-age-seconds` and the corresponding MCP option override
that bound; zero is invalid. Expiry does not bypass the native freshness check.

## Semantic snapshots

The default view is `interactive`: actionable, focusable, editable, selected,
or scrollable elements plus the minimum ancestor chain needed to preserve
hierarchy. `full` is an explicit diagnostic option and remains bounded.

Elements report `enabled` and `focused` as required booleans. `selected`,
`checked`, and `expanded` are nullable because a platform pattern may be absent
or a toggle may be indeterminate. Unsupported and mixed state is never coerced
to `false`. The `element_state` predicate selects by normalized role/name and
compares one closed state against a fresh semantic snapshot, so verification
does not reuse an observation-scoped element reference.

Traversal must:

- batch properties/patterns through `AXUIElementCopyMultipleAttributeValues`
  or a UI Automation cache request;
- be iterative rather than recursively consuming the process stack;
- enforce node, depth, string-byte, provider-call, and wall-time limits;
- report `complete=false` and a stable truncation reason when bounded;
- produce observation-scoped element references, never public native handles.

Traversal budgets are enforced whenever the native provider returns control to
its owning actor. Some operating-system accessibility calls cannot be safely
interrupted while they are inside a hung third-party provider. The sidecar
process boundary and the host's bounded reconciliation/termination policy are
the ultimate hard bound for that case.

The current implementation pulls fresh semantic state and performs an exact
element signature preflight before each action. A change in checked, selected
or expanded state, including a transition to or from unavailable, invalidates
the control before dispatch. Keyboard focus alone can change during a provider
read and is excluded. This preflight cannot recall input delivered before a
subsequent user change. On macOS selection uses a single supported AX
mechanism chosen before that check. A failed or timed-out write cannot
trigger a second attempt using another mechanism. Future notification caches may
reduce provider work, but notifications can only be freshness hints and can
never become authorization by themselves.

## Capture lifecycle

Windows window observations acquire a short capture lease and reuse a native pipeline.
The pool retains only the newest unconsumed frame, has an LRU target cap, and
drops idle pipelines through deadline-driven cleanup. macOS `0.1.x` uses the
public `SCScreenshotManager` one-shot route until a stream pool satisfies the
same geometry, memory, shutdown, and permission behavior.

Physical-display capture uses the same bounded artifact and encoding path but
not the window action-guard cache. macOS binds public ScreenCaptureKit display
objects and Windows creates a WGC item for a freshly enumerated monitor. Both
revalidate display identity and bounds and return one transient image; neither
route creates input authority.

Raw GPU/IOSurface/D3D buffers stay inside the capture actor. RGBA normalization,
PNG encoding, and SHA-256 hashing run on bounded compute workers. Artifacts use
runtime-chosen private paths and expire with the session. Each process owns a
random artifact generation below the host root and removes that generation on
graceful teardown; crash cleanup remains an explicit host-supervisor step.

An adapter that converts an artifact to an inline image should use the checked
single-use take operation. The runtime revalidates the registered artifact's
identity, owned canonical path, declared length, and SHA-256 digest, returns
bounded bytes, then removes the exact file and registration. Adapter responses
must not expose the runtime-local path. Any retained bytes remain subject to an
explicit aggregate memory bound and are cleared when their guarded observation
is superseded.

## Deadlines, cancellation, and idempotency

Every request has a bounded caller wait deadline. Admission creates the
idempotency record and detached execution: after that point the runtime records
the result rather than claiming cancellation. A caller that times out retries
the same `request_id`, optionally with a longer wait, to reconcile. Bounded
native queues return `busy` before their actor executes the command.

Explicit session close and session expiry revoke macOS action authority across
native queues. Actors recheck the runtime-issued guard before native mutations;
held pointer actions check between bounded input steps and release synthetic
buttons on interruption. Keyboard chords check before every key-down and release
only keys already pressed when interrupted. Closing a session acknowledges revocation, not completion of
all native cleanup, and cannot retract an event already posted to the OS.
Rejection before native dispatch is `session_unavailable` / `not_dispatched`;
revocation after any dispatch is `session_unavailable` / `indeterminate`.
Caller timeout alone does not revoke authority. A host emergency-stop UI remains
separate from this mechanism.

macOS foreground-enabled sessions install a passive session-level event tap at
admission. Native objects stay on its dedicated CF run-loop actor. The tap reads
event type and origin metadata plus fixed-size key/button down-state and modifier
flags, never characters, pointer coordinates or accessibility content. There is
no key/event history. Runtime-generated events carry a marker and source PID.
Outside input between dispatches records only the latest activity time and held
state. The runtime waits for two idle seconds (at most five seconds per request),
then rejects observations predating that input. A fresh observation within the
same grant permits a new action. Continued activity returns retryable
`busy/not_dispatched` with `wait_for_idle_then_observe`; it does not revoke the
grant or extend its deadline. Observation age starts before native capture.
Input racing with preflight is checked again at native dispatch. Once dispatch
begins, outside input latches takeover. Native actor clones retain a dispatch
lease until they finish, including when the caller's future is cancelled.
Other automation is conservatively treated as outside input too. The input source
explicitly permits physical input during both post-event suppression and drags.

Takeover returns `user_active` and forbids further actions in that session:
`not_dispatched` before dispatch, `indeterminate` after any native dispatch.
Read-only observations remain available for reconciliation. There is no timed
auto-resume; a host must issue fresh authority following explicit user intent.
The monitor has a 32-command queue and 256-session ceiling, retains no event
history, and polls inactive guards at 25 ms intervals while sessions are active. It
blocks without polling and removes the tap when no protected sessions remain.
Missing Input Monitoring permission rejects foreground session admission;
disabled taps or actor failure latch a non-retryable driver failure. Secure-input
fields may suppress keyboard events at the OS boundary and are not a supported
takeover-validation surface. Already delivered OS events cannot be recalled.

Every public failure names its mutation disposition. Runtime and driver
preflight failures are `not_dispatched`; a failure returned after admission to
the native mutation call defaults to `indeterminate` unless the owning actor
can prove it did not dispatch. `target_unresponsive` distinguishes a bounded
native-provider timeout from a disappeared target. An observation is read-only
and therefore never indeterminate. Supervisors may terminate an unresponsive
sidecar after an indeterminate result, but must never replay that mutation under
a new request ID.

`request_id` is an in-process idempotency key. Concurrent identical retries
join the first execution; completed retries replay the exact response. Reusing
the identity for a different canonical command fails closed. Completed
responses are retained for a configurable horizon of 10 minutes by default.
An unexpired completion is never evicted to admit new work; ledger capacity
returns `busy`. After the horizon, clients treat a missing result as
indeterminate and never retry a mutation under a new ID. After process restart
the ledger, runtime epoch, discovery references, and sessions are all invalid,
so a retried mutation cannot regain authority.

Session and discovery expiry are driven by one nearest-deadline scheduler, not
by incoming requests or active polling. Opening, closing, discovering, and
expiring work reschedules that deadline. Expired sessions reject immediately
and their artifacts are removed while the service is otherwise idle. Embedded
hosts call `Runtime::shutdown`; the sidecar stops admission, waits for admitted
runtime commands, shuts down the scheduler, and removes live session artifacts
before returning.

## Performance budgets

Budgets are measured on a release build after one warm-up, on a current
supported OS and ordinary desktop hardware. They are engineering gates, not API
promises for a hung third-party application.

| Operation | Warm p95 target | Hard behavior |
| --- | ---: | --- |
| IPC dispatch overhead | <= 3 ms | frame rejected above configured bound |
| Application/window discovery | <= 50 ms | fresh bounded OS enumeration |
| 1920x1080 window capture | <= 100 ms | newest-frame policy, one in flight/target |
| Interactive semantic snapshot (<=1000 nodes) | <= 120 ms | partial at 250 ms provider budget |
| Combined pixel + semantic observation | <= 180 ms | parallel branches, one coherence retry |
| Semantic action preflight + dispatch | <= 50 ms | serialized input actor |
| Foreground action preflight + dispatch | <= 60 ms | serialized input actor |

Additional budgets:

- idle CPU below 0.5% over five minutes with no active request;
- resource-soak RSS leak detection uses a 1 MiB net-growth noise floor for VM
  page and allocator settling; file and handle counts use no noise allowance;
- macOS memory gates use `proc_pid_rusage` physical footprint, excluding
  reclaimable purgeable capture backing; Windows uses process working set;
- no unbounded queue, tree, frame pool, artifact set, log field, or retry loop;
- 64 ordinary local connections and 64 distinct ordinary in-flight requests by
  default. Two additional one-shot connections accept only `close_session`
  when those sockets are occupied. Each has a one-second total lifetime and
  a frame limit of 32 KiB or the configured frame limit, whichever is smaller.
  A rejected or timed-out connection supplies no proof of revocation.
- When the dispatcher reaches either ordinary ceiling, a live session may
  still close. Extra in-flight and retained identities are each bounded by the
  configured session limit. A pending close for the same session cannot claim a
  second overflow slot. These entries count toward normal occupancy and expire
  under the same retention policy. No authority, policy, or identity check is
  skipped. Saturating the reserve can still reject a new close.
- at most 64 live capability sessions by default, with an embedding host able
  to select a smaller non-zero bound;
- discovery references live for at most 30 seconds, with at most 256
  applications per snapshot and 2,048 unexpired references by default;
- completed request results remain replayable for 10 minutes by default, and
  admission fails rather than evicting an unexpired ledger entry;
- at most four warm Windows target capture pipelines by default;
- at most two retained frames per pipeline;
- a 4K capture pipeline target below 128 MiB of resident GPU/CPU buffers;
- eight-hour release soak without monotonic handle, COM, IOSurface, GPU, file,
  or resident-memory growth.

Shared CI enforces formatting, strict lint, protocol/runtime contracts, and
native compilation on macOS and Windows. Before a release tag, maintained
hardware workers must also record benchmark distributions, compare them with a
pinned baseline, and pass the absolute p95 and soak gates above.

## Development completeness

The `0.1.x` line is not release-complete until hardware capture/action fixtures,
the eight-hour resource soak, benchmark baselines, and signed package smoke
tests pass on both operating systems. A warm macOS stream pool and AX
notification cache are performance optimizations, not protocol blockers; the
one-shot/fresh-read routes remain the correctness baseline.

## Nexus enablement boundary

Nexus decides whether Computer Use is enabled. Disabled means no model-facing
Computer Use capability and no host-issued session authority. Browser
enablement is independent:

- Computer Use on, Browser off: native desktop control works, including visible
  browser chrome as an ordinary app, but DOM/CDP/browser history/network tools
  do not.
- Computer Use off, Browser on: existing browser control remains unchanged.
- both on: the Skill routes web semantics to Browser and native application
  semantics to Computer Use; enabling one never silently grants the other.

### macOS capture wake-up (C5)

The capture actor blocks without warm streams. With warm streams it waits until
the earliest idle expiry or an incoming command. Session revocation updates the
shared ownership registry and sends a nonblocking prune notification; a full
queue is handled before the next queued command. Native stop completion latency
is separately measured, not guaranteed by the notification mechanism.

### Window discovery state (C1)

`WindowSummary.state` is the closed enum `normal | minimized | offscreen | unknown`,
replacing the old boolean. `set_window_minimized.minimized` remains an action
boolean. Discovery is independent of accessibility permission. On macOS, optional
AX enrichment covers at most the first 16 authorized windows in z-order within a
shared 750 ms budget. Failures preserve windows as unknown (or offscreen when
invisible). Screenshot-only observation works without AX permission; an invisible
target with no trustworthy state is rejected with restore/activation guidance.

### Static macOS streams (C2)

An active stream retains its last complete frame. Observation waits at most one
100 ms frame interval for a refresh before reusing that frame; native stop/error
notifications invalidate it immediately. Preflight uses the latest available frame
without a new-callback wait, alongside target identity/geometry validation. A
first-frame timeout after one second falls back to one-shot capture for that
request while retaining the stream. Blank or suspended samples discard the
buffer immediately. Observation may wait for a new complete frame within
one second of the original request. Persistent blank or suspended status
fails without fallback. Preflight rejects that status immediately.
A stopped/unavailable stream is removed and
a subsequent observation can rebuild it. This changes no public wire fields.

C7: `scroll` accepts an explicit normalized point and deltas only. The removed
`element_ref` field is rejected, even when null. Semantic scrolling is not
implemented; do not supply an element reference as a scroll target.

C8: Protocol/SDK normalized coordinates are finite numbers in `[0, 1000]`.
Fractional coordinates preserve crop/zoom precision; runtime rounds once at the
final pixel mapping. Dedicated model-facing normalized tools retain integer
inputs. NaN, infinity, negative, and out-of-range coordinates are rejected.

C11: one `list_windows` request performs one driver enumeration with the full
authorized application-key set (or its selected-app subset). Optional AX state
enrichment applies after scope filtering. Empty authority never means all apps.
The public request and SDK interfaces are unchanged.

C6: Foreground click, hold, scroll and both drag endpoints are checked on the
serialized input actor before pointer dispatch. macOS requests AppKit mouse-down hit testing on the main thread through a
bounded queue, then resolves ownership on the serialized input actor; Windows checks
the process owning WindowFromPoint, permitting same-process popups. Pointer
actions do not first raise the target and erase evidence of foreign occlusion.
Move-only and explicit background clicks are exempt from this foreground check.
Scroll first moves the cursor to its target. Unowned points fail not_dispatched
with observe_window guidance. Application-scene capture is a separate capability described below.

C4: `serve` and `mcp serve` accept `--max-image-edge` (default 1568, range 1..4096).
RuntimeConfig exposes the same model-image budget. macOS window streams and
one-shot window/display capture request that output size natively. The native
output queue retains only the latest pixel buffer and converts it on demand;
only owned Rust pixels leave that queue. At most one conversion is pending per
stream. PNG output is RGB, flattening transparency over white, and reports its
actual dimensions in ScreenshotMapping. Drivers without native resizing use a
bounded encoder-stage resize; Windows WGC still acquires native-size frames.
Public SDK request shapes are unchanged; map points using returned dimensions.

## Runtime action limits (C9)

`get_capabilities.action_limits` is a closed object containing the effective
`max_session_ttl_seconds`, `max_text_bytes`, `max_keys`, `max_scroll_delta`,
`max_pointer_duration_ms`, `max_window_coordinate`, `max_window_dimension`,
`max_range_value` and `max_click_count`. The session limit reflects the runtime
configuration; action values share the runtime validator's constants. Text
limits count UTF-8 bytes. Hosts should derive UI/schema bounds from this object
and cap session authority by their own remaining round duration. Capabilities
do not grant authority; the runtime still validates every request.

## macOS application scenes

`observe_application_scene` accepts the same input as `observe_window` and
returns `window_observed`. It requires a live session-scoped anchor window
and the `application_scene` capture capability. It does not require or grant
unfiltered display-capture authority. Platforms without isolated scene capture
return `unsupported`.

On macOS, the screenshot covers the display containing the anchor window's
center and includes only the anchor application's ScreenCaptureKit surfaces.
Its `screenshot.mapping.screen_bounds` is the coordinate authority;
`window_screen_bounds` and accessibility elements still describe the anchor.
Menus and popups owned by that application are included; cross-process helpers,
authentication dialogs, and other applications are excluded. A scene currently
covers one display. Move the anchor or choose another window for another display.

The scene fingerprint binds display identity, display bounds, anchor generation,
anchor geometry, and visual state. Session close invalidates its observations
and artifacts. Foreground pixel dispatch still checks native process ownership;
background clicks against scene observations return `unsupported` before dispatch.
Exact-window observation remains available for background delivery. No implicit
capture fallback can expose an unfiltered desktop.

MCP `observe_window` selects this operation with `application_scene=true`;
CLI `window observe` uses `--application-scene`. Go, Python and TypeScript expose
`ObserveApplicationScene`, `observe_application_scene`, and
`observeApplicationScene`, respectively.

Explicit macOS `focus_window` activation is the recovery path for inactive or
Stage Manager-transformed anchors. A geometry-only observation
(`include_screenshot=false`, `accessibility=disabled`) can guard it. Activation
revalidates the process generation on the native main thread; after native
admission, failure to settle or raise remains indeterminate. Read-only queries
never activate a window. AX state caching must not report a transformed thumbnail
as `normal` merely because the original AX window says `AXMinimized=false`.

macOS AX-to-CG association prefers an exact native window number from the optional
system identity bridge. A known mismatched number always rejects the candidate;
matching numbers allow independently supplied CG/AX titles to differ. Geometry
must still agree within the existing one-point tolerance. When the bridge is
unavailable, the strict title/geometry match remains required. Native window
numbers are internal driver metadata, never public refs or caller authority.

A blank/suspended ScreenCaptureKit frame invalidates cached pixels but may recover
within the existing bounded frame deadline. A stopped stream is rebuilt on the
next capture request. Persistent suspension is an error, never a stale-frame
success or permission to capture an unfiltered desktop.
