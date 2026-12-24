# Changelog

All notable changes to Nexus Computer Use Runtime will be documented in this
file.

## [Unreleased]

## [0.3.1] - 2026-12-24

Fixes for the live desktop operator on macOS. The wire identifier stays
`nexus.cua.v1`; pin the runtime and SDK from the same release.

### Fixed

- Keyboard input, shortcuts and paste now reach the macOS open and save panels.
  Another process draws these panels, so keys sent to the application landed in
  the document behind them. While such a panel has the focus, keys follow the
  system focus and stop if another application comes to the front.
  Bringing the target window forward no longer takes the keyboard away from an
  open panel.
- A background click on an open or save panel now fails as `unsupported` before
  anything is sent, instead of being silently ignored. `sdk/go/assist/operate`
  then uses the pointer at once.
- Launchable macOS applications are listed under the name the system shows, the
  same one a running application has, instead of the bundle's file name:
  `wpsoffice.app` is "WPS Office". `sdk/go/assist/operate` opens an app by either
  name.
- When a floating window of another app covers the target, the live operator now
  tells the planner that it can drag the app's window down to uncover it.

## [0.3.0] - 2026-12-23

Live desktop help for assistants on macOS: background clicks, whole-text paste
and an on-screen pointer. The wire identifier stays `nexus.cua.v1`; pin the
runtime and SDK from the same release.

### Added

- Add an optional macOS stage helper that shows an agent's own pointer and
  temporary rings, boxes, arrows, spotlights and labels. Any host can drive it
  over a small JSON-lines protocol, and Go hosts can use `sdk/go/assist`.
  Pointer arrival is acknowledged, so a host can show an action before sending
  it. The helper owns no permission, input or capture. macOS archives include
  it as `nexuscua-stage`, with its digest in `manifest.json`. `make stage`
  builds it from source.
- Add `sdk/go/assist/operate`, a model-neutral loop for live desktop help. A
  host submits a few steps against the latest picture. The operator checks each
  target, stops when the screen changes, waits while the user is working, and
  asks the host before steps that look like sending, paying or deleting. Its
  pictures are cropped to the app, including open menus and dialogs.
- Add `paste: true` to `type_text` on macOS. The text arrives in one piece, so
  input methods, completion and automatic indentation cannot change it. The
  clipboard is then put back in every format, including pictures and files.
- Background clicks on macOS now name their window, which AppKit requires, and
  accept application-scene observations, including open menus and dialogs. The
  system pointer stays where the user has it. Moving the pointer no longer
  interrupts background clicks or keyboard input. A foreground click, scroll or
  drag against a scene puts the pointer back afterwards.
- `sdk/go/assist/operate` clicks without the user's pointer. If an app does not
  react, it borrows the pointer once and remembers that app. It never repeats a
  click that may have worked, or one that needed a confirmation. Items of an
  open menu are always clicked with the pointer, which then returns.
- Background right and middle clicks now carry their button number, so Java
  applications such as JetBrains IDEs open their context menus. Foreground
  clicks move onto the target in two steps, which their list menus require.
- `press_keys` can tap one modifier alone on macOS, such as
  `["shift","shift"]` for a double Shift. An unsupported key now reports
  `not_dispatched` instead of `indeterminate`.

- Add bounded event-driven sampling and verified window image region
  updates to the Go live SDK. The macOS chart lab now withdraws guidance
  when controls move. Run `make live-frame-test-macos` for the dedicated
  read-only capture check on an unlocked Mac with Go 1.24+.
  On macOS, a blank stream sample invalidates old pixels immediately.
  Observation can wait for a fresh complete frame within the original
  one-second budget. Input preflight rejects blank frames immediately.

- Support opt-in, read-only region guidance on an exact window in the Go
  live SDK. Unchanged images produce no new frame. A fresh image and
  geometry check precede each outline. No coordinate action is issued.

- Add an opt-in macOS chart lab with a separate pointer, a small set of
  typed or locally dictated Chinese phrases, read-only guidance, explicit
  selection grants and interruptible two-step edits. It can re-read the
  selected style or legend and revise a plan before its first step. A hidden
  AppKit test runs the same steering script without desktop permissions.
  A lost mutation reply retires the example grant before read-only
  reconciliation. Run
  `make live-chart-macos` from source.

- Give trusted Go hosts a live session helper for read-only guidance,
  interruptible action previews, verified semantic changes and same-request
  reconciliation. The Go IPC client now also interrupts pending reads and
  writes when its context is canceled. Draft or speech onset can retire
  the prior turn immediately. Unfinished revisions can point but cannot
  write. Verification can recover from temporary window loss within its
  existing read budget. The Go host can also track up to eight named
  controls and receive only changed facts with no executable references.
  Build read-only or explicitly scoped semantic grants with `live.Manifest`
  and bind an existing SDK client or trusted host wrapper with `live.Bind`.

### Fixed

- Withhold new live edits after a native takeover, including delayed
  responses and takeovers discovered by reconciliation. Distinguish the
  chart's current selection from a proposed action and show when a new
  grant is needed.

- Revalidate checkbox, selection and disclosure state on the native actor
  before acting, including an intervening manual edit. macOS mixed checkbox
  values are reported as unavailable. The driver chooses a single selection
  mechanism before dispatch instead of retrying after an ambiguous AX error.

- Keep a bounded authenticated stop path for live sessions when ordinary
  local connections, running requests, or retained responses fill up. Closing
  a session preserves all previously admitted mutation evidence.

### Changed

- Build and check macOS arm64 on `macos-15`. GitHub no longer offers `macos-14`.

- Build macOS x86_64 release archives on Intel runners, with an artifact-only
  mode for supplementing an existing pinned release.

- Add Windows x64 release badges, platform download links and PowerShell
  checksum/diagnostic instructions to both READMEs; update the Python quickstart
  to reference the macOS and Windows v0.2.0 release.

## [0.2.0] - 2026-11-04

First release of the cross-platform runtime for macOS Apple Silicon and
Windows x64. The `nexus.cua.v1` wire contract is unchanged from the release
candidates.

### Changed

- Publish releases from a tag-triggered GitHub workflow that tests, builds,
  signs when credentials are configured, and publishes macOS arm64 and Windows
  x64 archives with `nexus.cua.release.v1` manifests, SBOMs, license files and
  `SHA256SUMS`. See `docs/releasing.md`.
- Remove the non-publishing, evidence-gated legacy candidate workflow.
- Stop logging serde messages for malformed local requests; they can quote
  rejected values such as typed text. Only the category and position remain.
- Let the protected-target validation probe test guarded input when elevated
  providers expose an image while withholding accessibility children.

### Fixed

- Disable Cargo tree colors during release packaging so forced-color CI output
  can be parsed when collecting dependency licenses and generating the SBOM.

## [0.2.0-rc.5] - 2026-11-03

Windows x64 and macOS Apple Silicon testing prerelease.

### Changed

- Rewrite the public README with English and Chinese entry points, a source
  quickstart, integration choices, current platform status, and a Nexus-family
  CUA product icon.
- Document that replaying an `observe_after` action returns the original
  observation, which may be superseded or missing its consumed screenshot.
- List `focus_window` in the Codex MCP `enabled_tools` example and
  `observe_application_scene` in the example runtime policy.

- Organize the macOS native fixture into a two-column test bench with grouped
  controls, separated pointer targets, and a full-width live state panel.
  Preserve accessibility identities and allow short windows to scroll.

### Fixed

- Clear a held key, button, or modifier on macOS once hardware state confirms
  its release, so a release missed by the event tap (for example under Secure
  Event Input) cannot keep foreground actions `busy` until every session closes.

- Enforce the issued MCP authority deadline without silently extending provider
  state. Close idle stdio/HTTP adapters on expiry or failed provider validation,
  and cancel sessions without queuing shutdown behind an admitted mutation.

- Carry Windows session cancellation into input/UI Automation actors and recheck
  authority at native dispatch. Stop bounded holds, drags and typing on revocation
  or takeover, release synthetic inputs, and preserve indeterminate outcomes.
- Monitor outside Windows input on an owned message pump with Raw Input, marked
  event filtering, held-input state and a fail-closed health watchdog. Input
  between actions waits for idle and requires a fresh observation under the same
  grant; input during dispatch latches takeover.
- Resolve Windows background single clicks through an exact-window UI Automation
  invoke when supported; otherwise address the bounded native child hierarchy.
  Message delivery stays unverified and never activates a foreground fallback.
- Add bounded Windows visual settling before requested post-action screenshots.
  Read failures remain separate from successful mutation evidence.

### Validation

- Add native Windows close, foreign-input, physical-input and between-action idle
  scenarios, including actual held-button release and latched takeover checks.
- Exercise post-action screenshots in the native focus path. The Windows fixture
  can explicitly hand foreground eligibility to its one configured test runtime.

## [0.2.0-rc.4] - 2026-11-03

macOS Apple Silicon testing prerelease; no change to the wire contract.

### Fixed

- Report failed AX window lookup before focus, resize, or restore as
  `not_dispatched`, so a Stage Manager thumbnail cannot create a false pending
  mutation. Missing AX window matches direct the caller to bounded focus
  recovery. Failures after any native dispatch remain indeterminate.

## [0.2.0-rc.3] - 2026-11-03

macOS Apple Silicon testing prerelease; no change to the wire contract.

### Fixed

- Preserve bounded macOS authority when outside input occurs between actions.
  Wait for two idle seconds (at most five seconds per request), then require a
  fresh observation instead of latching takeover while the model is thinking.
  Held inputs prevent idle. Input during native dispatch still cancels partial
  actions and requires a new host grant; stop, expiry and monitor failure remain
  terminal. Native actor jobs retain takeover coverage until they finish.

## [0.2.0-rc.2] - 2026-11-03

macOS Apple Silicon testing prerelease; no change to the wire contract.

### Fixed

- Match macOS accessibility windows using the native window ID when the optional
  system bridge is available, so differing CG/AX titles (including Chrome's
  profile picker) do not reject the same window. Geometry remains mandatory;
  mismatched IDs and Stage Manager thumbnail geometry are still rejected. Systems
  without the bridge retain the strict title/geometry fallback.
- Return explicit focus recovery when background capture rejects a suspended
  macOS window, including when capture fails before accessibility inspection.

## [0.2.0-rc.1] - 2026-11-03

macOS Apple Silicon testing prerelease. Local checks and bounded native tests
are not production signing, notarization, clean-machine or full release acceptance.

### Performance

- Revalidate warm macOS captures by copying only the existing 32×32 visual
  signature samples from the capture queue; full observations retain full image quality.
- Add capability-negotiated `observe_after` to actions and all three SDKs.
  It returns a fresh observation in one request, with bounded visual settling.
  A post-action read failure preserves the successful mutation result and
  appears separately as `observation_error`.


- Stop macOS foreground-enabled session actions on outside mouse or keyboard
  input. Passive monitoring ignores marked runtime events, latches `user_active`
  until a new host grant, releases held synthetic inputs, and fails closed if
  monitoring is unavailable. Explicitly permit physical input during synthetic
  holds and drags; foreground sessions now require Input Monitoring permission.

- Recheck macOS session authority on native dispatch actors and interrupt held
  pointer actions on session close or expiry, releasing synthetic buttons and
  reporting partial effects as indeterminate.

- Recover explicitly focused macOS Stage Manager windows through authorized
  activation and bounded geometry convergence; revalidate cached AX state before
  describing transformed windows as normal, and wait boundedly for transient
  suspended capture frames without reusing invalid pixels.

- Discover regular macOS applications independently of windows, including newly
  started and windowless applications; drain pending workspace notifications on
  the bounded main-thread request path without idle polling.
- Add capability-negotiated macOS application-scene observation through the
  protocol, CLI/MCP and three SDKs. The anchor display includes only the
  authorized application, including its menus and popups. Scene clicks require
  foreground delivery and retain native process ownership checks.

- Cache Windows UIA pattern properties with their patterns so range, toggle,
  selection and expansion metadata are available without extra provider reads.
- Refresh Windows capture sessions after mutations, including pointer moves that
  do not change captured pixels; bound frame draining to the two-buffer pool.
- Fail native capture validation promptly on driver errors and limit transient
  observation retries to three, retaining phase and request diagnostics.

- Fix C6 macOS pointer ownership for Dock/Stage Manager pass-through surfaces
  using bounded main-thread AppKit hit testing instead of rectangle ordering.

- C9: advertise effective session and action bounds through a closed capability
  object shared with runtime validation and all three SDKs.

- C12: validate current Windows monitor topology, PMv2 awareness and WGC support;
  add a content-free native interop diagnostic without legacy capture fallback.

- Make the remote conformance fixture honor bounded reconciliation waits so
  worker-epoch rotation cannot race an unfinished disconnected mutation. Confirm
  response framing before dropping the test connection to establish admission.

### Added

- Add session-owned macOS ScreenCaptureKit window streams with bounded frame
  retention, idle eviction, and ownership revocation on session close/expiry.
  Application-scene capture and native recording-indicator acceptance remain open.

- Add a bounded Windows interactive fixture validation runner with isolated
  transport authority and transient screenshot cleanup.
- Added the standalone `pelican-bike.html` SVG animation demo, with a coastal
  scene, an animated pelican cyclist, and pause, replay, and speed controls.
- Added the single fail-closed `scripts/run_codex_acceptance` entry point and
  `make codex-acceptance` target for macOS Apple Silicon. It binds the current
  commit, exact candidate and runner digests, pinned signing identity, fixed
  prompt, three machine-readable Codex attempts, MCP tool policy, and cleanup
  before writing an accepted summary.

### Changed

- C4: Convert macOS stream pixels on demand, cap model images at a configurable 1568-pixel long edge by default, and encode RGB PNGs with accurate mappings.

- C6: Check foreground pointer ownership on the input actor for click, hold, scroll and drag, allow same-process popups, and move the macOS cursor before scrolling.

- C11: Enumerate native windows once per request, filtering the complete authorized application set before optional state queries.

- C8: Preserve fractional normalized coordinates through SDKs and zoom projection; round only when resolving the final pixel and reject nonfinite values.

- C7: Remove ignored scroll element references from the protocol and all SDKs; reject old requests instead of silently ignoring the target.

- C2: Reuse complete frames on running static streams, invalidate stopped streams via delegate, and fall back to one-shot capture while waiting for a first stream frame.

- C1: Keep macOS discovery available without AX, bound optional state enrichment, and replace window minimized booleans with explicit state in all SDKs.

- C10: Reject the ineffective observation-age option on request and mutation reconciliation; configure it on serve or MCP.

- C5: Wake macOS capture on commands, session revocation, or stream expiry instead of polling while idle.

- Reset the test-only v1 pointer contract to `NormalizedPoint` (0..1000) in
  runtime, MCP/CLI and all SDKs. Scroll now requires an explicit target point
  and checks native ownership before wheel dispatch; rebuild old test clients.
- Unify runtime/service/MCP observation lifetime at 120 seconds and expose
  `serve --max-observation-age-seconds`.
- Correct macOS forward delete, add portable `mod` and common key aliases,
  set Windows navigation extended-key/scancode flags, and pace Unicode input
  without splitting surrogate pairs. Windows scroll conversion uses system
  wheel settings instead of multiplying logical pixels by 120.
- Restore Windows source CI independently of interactive release evidence.
- The macOS release candidate now reads the same Developer ID and notarization
  secrets as Nexus (`MACOS_DEVELOPER_ID_CERTIFICATE_BASE64`,
  `MACOS_DEVELOPER_ID_CERTIFICATE_PASSWORD`, `MACOS_DEVELOPER_ID_APPLICATION`,
  `APPLE_NOTARY_APPLE_ID`, `APPLE_NOTARY_TEAM_ID`, `APPLE_NOTARY_PASSWORD`) and
  generates its temporary keychain password per run instead of requiring a
  secret.
- Added the manual `macOS signing preflight` workflow. It imports the Developer
  ID certificate, checks the configured identity and team, signs and verifies a
  throwaway binary, and authenticates notary credentials without publishing.
- Windows native evidence and candidate signing jobs remain disabled until a
  maintained Windows runner exists; set the repository variable
  `NEXUS_CUA_WINDOWS_ENABLED=true` to re-enable them.

- SDK window selectors now accept the opaque `window_ref` returned by
  `list_windows` before falling back to exact or unique title matches.

- MCP adapters now clear expired or reaped runtime sessions from their local
  active-session state, so status cannot report a dead session as active.

- The current execution snapshot is macOS Apple Silicon first. Windows x64
  implementation and platform evidence remain in the global M0–M6 contract
  and are assigned to a separate continuation.

- Registered adapters now revalidate their authenticated provider grant before
  native execution. The local provider checks the current MAC-authenticated
  registration, rejects removal or tampering, and renews the same bounded
  challenge near expiry without changing its request namespace or runtime/worker
  binding.
- CLI operation failures now return nonzero exit status while preserving the
  complete runtime/MCP response on stdout. Execution failures emit a stable,
  payload-free `nexus.cua.cli-error.v1` report on stderr; unknown outcomes never
  imply that a mutation was not dispatched. Service logs also use stderr.
- Added the host-bound CLI adapter service and Agent-facing
  `session/app/window/display/clipboard/action/verify` command families. They
  derive an internal capability only after exact host/profile authentication,
  accept no endpoint or token, use bounded stdin for generic mutation inputs,
  and expose authoritative current schemas through `session catalogue`.
  Service stop requests are instance-bound; registration loss, explicit stop,
  or grant TTL expiry shuts the service down, and authority revocation waits for
  its authenticated state to be cleaned up.
- Generated the single-interface CLI Skill beside the MCP Skill from the same
  shared operating contract and canonical catalogue, with binding-specific
  digests, packaging checks, and official Skill validation. The CLI Skill never
  contains human authority commands or an MCP fallback.
- Moved CLI and HTTP capability derivation behind the registered provider,
  including exact parent-host and adapter-profile checks, so the installed
  Agent command path cannot derive a cross-profile transport capability.
- Added the human-only `nexuscua authority plan/apply/status/revoke` lifecycle
  for the separate CLI registration profile. Plans are OS-secret authenticated
  and ten-minute bounded; plan/apply require real terminals; apply revalidates
  the exact host executable; status cross-checks receipt and registration; and
  revoke persists an authenticated intent before removing capability material,
  reporting `revoked` only after registration is unavailable.
- Serialized registration and authenticated integration-state mutation with
  owner-private cross-process file locks and added reclaimable hard limits of
  128 registrations and 512 plan/receipt/revocation records.
- Added the first-class `nexuscua version [--json]` command and made every HTTP
  MCP tuning argument explicitly HTTP-only; stdio rejects those options instead
  of silently ignoring them.
- Pinned every external GitHub Action to a lowercase 40-character commit SHA
  and added a zero-dependency workflow gate, with positive and negative tests,
  to prevent floating tags from returning.
- Made distribution staging reject evidence-by-presence. Accepted candidate
  manifests must bind the exact native, remote-transport, and Codex summaries;
  their contracts, revision/platform/runtime identity, evidence class, complete
  remote matrix, three Codex business passes, fault reconciliation, cleanup,
  and policy-violation state are validated before and after payload copying.
  Homebrew/WinGet generation now streams and bounds the candidate archive,
  rejects unsafe members without extracting them, requires an exact embedded
  manifest, and applies the same semantic gate to the archived payload.
- Added real MCP transport conformance across a connected rmcp stdio client and
  Streamable HTTP JSON/request-scoped SSE exchanges. The tests compare complete
  tool definitions, reject a legacy authenticated GET endpoint, inject
  post-admission timeout/cancellation/disconnection, reconcile the original
  mutation ID, and prove one native dispatch and effect per intent. HTTP now
  bounds accepted TCP connections, I/O inactivity, absolute connection life,
  and authenticated request duration; a real loopback slow-body test proves
  capacity reclamation and cancellation-driven shutdown.
- Added closed unbound, MCP, and downstream Nexus install profiles plus
  no-download npm meta/platform staging and exact-archive Homebrew/WinGet
  generators. Channel staging rejects legacy or digest-mismatched payloads,
  npm packages have no lifecycle scripts, and source checks execute real local
  `npm pack` operations without publishing.
- Classified the existing sign-after-test workflow as `unaccepted_legacy`,
  added an explicit engineering/release candidate selector, and bound its
  evidence requirement, manifest, archive names, and artifact names to that
  selector. It remains intentionally ineligible for M6 acceptance.
- Replaced the native evidence release boolean with the
  `nexus.cua.native-evidence.v2` engineering/release class contract. Summaries
  now bind every raw report, runner manifest, source revision, and tested
  runtime digest; enforcement and release-candidate validation reject class
  downgrade. The hardware workflow keeps release-only operator probes separate
  and requires idle plus engineering soaks before the additional release soak.
- Unified the source-build product entrypoint as `nexuscua`; MCP now starts via
  `nexuscua mcp serve`, reports the `nexuscua` handshake identity, and publishes
  only unprefixed tool leaves. The unpublished old binary/tool names have no
  compatibility aliases.
- Added the current stateless Streamable HTTP MCP transport beside stdio in the
  shared server core. It defaults to loopback with an OS-assigned port, requires
  Bearer authentication before MCP dispatch, rejects browser Origin requests,
  bounds bodies/in-flight calls, and exposes no legacy HTTP+SSE route.
- Added explicit stable `request_id` inputs to every MCP mutation, the read-only
  `reconcile_mutation` tool, and `nexuscua mutation reconcile`. Both adapter
  paths use the same bounded dispatcher ledger and return runtime epoch,
  admission, disposition, dispatch/effect evidence, and fresh-observation state
  without redispatching the original mutation.
- Added a canonical operation catalogue, shared Computer Use operating
  contract, and generated `nexuscua-computer-use` MCP and CLI Skills with
  version/binding digest metadata and CI drift checks.
- Added one Windows PowerShell source quality gate covering the same Rust,
  generated-contract, documentation, release-helper, native-harness, Go,
  Python, and TypeScript checks as `make check`; Windows CI now invokes it
  directly. Markdown validation is shared through a zero-dependency Python
  implementation.
- Added the model-neutral authenticated authority-provider challenge/grant
  contract. Grants are closed, short-lived, debug-redacted, and bound to the
  registration, fresh adapter nonce, runtime/worker epoch, principal/work
  scope, and mutation request namespace before tool publication. The generic
  unsigned authority-file flag was removed; source dogfood must opt into an
  explicitly named unsigned-development fixture route.
- Added the OS-backed registered authority provider and production
  `nexuscua mcp launch --registration` entrypoint. Registration files are
  owner-private and HMAC-authenticated, registration secrets live in macOS
  Keychain or Windows DPAPI-protected storage, every launch revalidates the
  exact parent-host executable, and challenge replay or registration tampering
  fails closed before MCP tool publication. Registered Streamable HTTP derives
  its Bearer capability from the protected secret instead of argv or config.
- Added a fail-closed Codex stdio integration assistant with exact-alias
  inspection, short-lived authenticated plans, real-terminal confirmation,
  whole-config stale checks, generated single-binding Skill installation,
  authenticated receipts, exact-owned removal, and rollback after uncertain
  host writes. Host output and plan payloads are bounded and zeroized, while
  Codex configuration receives only `nexuscua mcp launch --registration <id>`.
- Replaced tag-triggered GitHub release publication with a manual,
  artifact-only release-candidate workflow. Candidates now fail closed on
  same-revision macOS and Windows x64 native evidence, exact tested-runtime
  digests, distribution signatures, macOS notarization, SPDX SBOMs, manifests,
  clean-host signed-runtime smoke evidence, and archive checksums. Release
  workflow dependencies are pinned to immutable action revisions.
- Native hardware evidence now exercises a universal macOS runtime and retains
  only sanitized summaries, signing metadata, and exact tested executables;
  tokens, screenshots, accessibility content, and fixture logs are excluded
  from uploaded artifacts.

- Corrected the Nexus integration boundary: the Agent Runtime owns reasoning
  and the agent loop, Nexus owns its CLI/Skill broker and managed sidecar
  installation, and optional CLI/Skill or MCP adapters remain above the core
  host contract.
- Session manifests now select short-lived trusted-host discovery references;
  session creation revalidates runtime epoch, process generation, and native
  executable identity before granting authority.
- Session and discovery expiry now use a nearest-deadline scheduler, including
  idle artifact deletion and an explicit graceful runtime shutdown path.
- Request reconciliation now retains completed results for a configurable
  10-minute default horizon and rejects capacity instead of evicting an
  unexpired result.
- Errors now carry a required mutation disposition. Failures proven before
  native dispatch report `not_dispatched`; admitted native failures and caller
  deadlines report `indeterminate` until reconciled under the same request ID.
- Windows permission status now reports global desktop grants as not applicable
  and treats UIPI or secure-desktop input rejection as an explicit permission
  failure instead of success.
- macOS foreground keyboard dispatch now confirms application activation and
  routes complete modifier/key sequences to the bound process, preventing a
  focus race from leaking typed content to an unrelated application.
- Go and Python trusted-host helpers now resolve applications and windows by
  exact identity first and reject ambiguous substring matches instead of
  selecting platform helpers or hidden windows by enumeration order.
- Adopted Nexus Computer Use Runtime as the canonical project name while
  retaining `nexus-cua`, crate names, environment variables, and
  `nexus.cua.v1` as the technical domain namespace.
- Separated runtime session/reference projection from command orchestration and
  consolidated platform-neutral observation integrity helpers.
- Reframed the documentation around one Nexus-first core with independent
  ecosystem integration surfaces and an explicit delivery roadmap.

### Fixed

- The packaged `nexus-cua` CLI crate now embeds its own copy of the Skill
  catalogue, and `make package-verify` covers `nexus-cua-provider`, so the
  published crate graph builds outside the repository checkout.
- MCP screenshot responses no longer expose runtime-local artifact paths. The
  adapter now atomically verifies and consumes each PNG from disk, retains only
  a 32 MiB aggregate-bounded in-memory cache for normalized actions and zoom,
  and therefore leaves no screenshot bytes behind when an MCP client kills the
  stdio child without a graceful shutdown.
- macOS background single-left-click now first performs a bounded AX hit test
  and native press on an actionable control before falling back to the public
  process-routed event path. The route never uses private SkyLight APIs or
  silently activates the target, and canvas fallbacks remain explicitly
  unverified.
- ScreenCaptureKit callback failures now retain a bounded native error domain,
  code, and localized description, making platform capture failures
  diagnosable without logging screenshot content.
- Corrected the macOS exact-window RGBA row orientation so MCP image pixels and
  screenshot coordinates share the required top-left origin.
- Normalized the macOS lifetime physical-footprint sample conservatively when
  the kernel's reported peak lags the current sample, preventing a flaky
  release-evidence assertion without lowering the memory budget.

### Added

- Added a bounded two-process remote gateway conformance harness using
  temporary mutual TLS. It verifies certificate and gateway authentication,
  exact lease/epoch affinity, path-free checksum-bound artifacts,
  post-admission disconnect reconciliation, epoch replay rejection, and frame
  limits, then emits a credential-free `nexus.cua.remote-transport.v1`
  evidence summary bound to the tested executable and source revision.
- Added separately authorized bounded plain-text clipboard read and guarded
  replacement across the protocol, runtime, native macOS and Windows actors,
  MCP adapter, and Go, Python, and TypeScript SDKs. Writes require a fresh
  single-use opaque change guard, stale external changes fail before dispatch,
  and clipboard text is redacted and never retained by the runtime.
- Added a separately authorized read-only physical-display scope across the
  protocol, runtime, macOS ScreenCaptureKit, Windows WGC, MCP, Go, Python, and
  native harness. Display observations use opaque refs and bounded transient
  PNGs but are structurally ineligible as action guards. A real Codex MCP run
  enumerated the development host's three displays and captured the unique
  primary display without exposing a filesystem path or invoking an action.
- Added Windows x64 MSVC full-workspace cross-check and strict platform Clippy
  evidence. Native Windows hardware and Codex evidence remain separate gates.
- Added an official zero-runtime-dependency Node.js/TypeScript trusted-host
  client with complete typed protocol coverage, local Unix-socket/Windows-pipe
  framing, private token-file checks, closed error/evidence validation,
  display operations, sensitive-text redaction, and same-request launch/action
  reconciliation. It shares the 16-operation compatibility corpus with Go and
  Python and has strict declaration compile tests.
- Added a host-selected MCP `vision` tool profile for visual models with flat,
  closed schemas for normalized drag, text, key, scroll, semantic invoke, and
  text and numeric value replacement actions. The profile hides the complex generic action
  union, retains the same runtime authority boundary, and has schema-size,
  unknown-field, and union-complexity regression tests. Added current Kimi,
  GLM, and DeepSeek harness guidance without adding provider code to the core.
- Added observation-bound numeric range metadata and `set_range_value` across
  the protocol, runtime, MCP, Go, and Python surfaces. macOS uses settable AX
  numeric value attributes and Windows uses UI Automation RangeValuePattern;
  disabled, read-only, non-finite, and out-of-range requests fail before native
  dispatch.
- Added the optional `nexus-cua-host` crate with bounded least-loaded desktop
  worker placement, finite lease/epoch affinity, fail-fast capacity, an
  authenticated length-prefixed remote stream contract, same-worker request
  reconciliation, and path-free checksum-bound screenshot tickets. Added
  separate direct network/filesystem environment policy descriptors and an
  optional snapshot/reset/clone provider interface; the real local desktop
  implementation truthfully returns unsupported for machine lifecycle.
- Added immutable deny-by-default managed and user runtime policy layers at the
  common SDK/IPC/CLI/MCP dispatch boundary. Both layers must pass, hard denies
  override allows, bounded action-argument rules narrow sessions, mutation
  denial is `not_dispatched`, and status exposes only startup-snapshot hashes.
- Added host-authorized foreground restoration for temporary pointer and
  keyboard input. macOS and Windows bind the exact prior foreground process
  generation, restore it only while the guarded target still owns foreground,
  and report a closed restoration outcome without overriding a later user or
  system focus change. A runtime-wide fail-fast foreground lane now returns
  `busy/not_dispatched` under contention instead of queueing workers.
- Added closed action effect evidence. Successful mutations now distinguish
  `confirmed/native_readback` from `unverified/dispatch_acceptance`; the runtime
  rejects incoherent pairs, SDKs decode them as closed values, and partial or
  uncertain native execution remains an indeterminate error rather than a
  misleading success.

- Added bounded installed-application discovery and single-use,
  provenance-bound cold launch authority. The public protocol accepts only an
  opaque short-lived launch reference and activation ceiling, revalidates the
  native registration, rejects ambiguous already-running identities, and
  returns a fresh running-generation discovery reference. macOS implements the
  route through `NSWorkspace`; Windows uses a bounded dedicated COM actor and
  freshly revalidated local Start Menu executable shortcuts.
- Added dedicated MCP launch-discovery and launch tools. The adapter can start
  with no running authorized application, cold-launch only an exact identity
  fixed by the host policy, and rebuild its bounded session around the new
  process generation without exposing paths, arguments, PIDs, or sidecar
  credentials.

- Added an explicit `background`/`foreground` delivery preference for guarded
  pixel clicks. Background clicks do not require foreground authority, never
  activate the target, and never silently escalate: macOS posts to the exact
  process and Windows posts client-coordinate button messages to the exact
  window. Delivery is reported as `background`; callers must observe to verify
  application effect and may request a fresh foreground action only when the
  host separately authorized it.
- Added separately authorized `set_window_bounds` and
  `set_window_minimized` actions for top-level move/resize and
  minimize/restore. macOS uses bounded AX window attributes and Windows uses
  no-activate Win32 window APIs; both report a distinct `system` delivery route
  and invalidate guarded observations.
- Added separately authorized, observation-bound `terminate_application`.
  macOS requests cooperative `NSRunningApplication` exit and Windows posts
  `WM_CLOSE` only after process-generation revalidation; both use bounded
  confirmation, report the `system` route, invalidate matching observations
  across sessions, and never escalate to a forced kill.

- Added a bounded local `nexus-cua-mcp` stdio adapter for Codex and other MCP
  hosts. It embeds the runtime without exposing sidecar credentials, resolves a
  host-authored application/action ceiling at startup, returns verified PNG
  image blocks, and preserves fresh-observation and indeterminate-mutation
  semantics.
- Added a bounded top-left `0..1000` normalized click tool to the MCP adapter so
  visual-model coordinates remain stable when a client resizes HiDPI images.
- Added bounded MCP zoom views with opaque crop references and server-side
  coordinate back-mapping, allowing provider-neutral visual models to inspect
  small targets without learning runtime pixel-scale math.
- Added a dedicated `nexus_cua_terminate_application` MCP tool so lifecycle
  authority stays explicit and visual agents never provide native process IDs.

- Added selected, checked, and expanded accessibility facts on macOS AX and
  Windows UI Automation snapshots, plus a closed fresh `element_state`
  verification predicate in the Rust, Go, and Python contracts.
- Defined the execution-environment boundary for local user desktops, remote
  desktop workers, optional VM isolation, direct network/filesystem policy, and
  truthful snapshot/reset/clone capability reporting.
- Added a model-neutral `press_point` action backed by bounded, serialized
  `CGEvent`/`SendInput` mouse-down and mouse-up sequences. The matching native
  fixture changes state only after a real hold and is part of release evidence;
  no cross-request raw button-down authority is exposed.

- Official typed Go, Python, and TypeScript clients with private Unix-socket/Windows
  named-pipe transports, closed protocol values, opaque identifiers, token-file
  ownership, and same-request mutation reconciliation.
- Cross-language compatibility-fixture tests, opt-in live-sidecar tests, a
  15-minute Python fixture quickstart, Go embedding/supervision examples, and
  SDK CI/package verification.

- Committed `nexus.cua.v1` request/response schemas, exhaustive compatibility
  fixtures, schema-drift CI, Markdown link checks, and a compatibility policy.
- Transport-authenticated application discovery with runtime-local opaque refs,
  public macOS code-signing/Windows Authenticode provenance summaries, and
  stable `stale_discovery` recovery.
- Initial model-neutral Computer Use protocol and runtime architecture.
- Authenticated bounded local IPC, request idempotency, CLI diagnostics, and
  development Makefile workflows.
- Native actor, coordinate, observation coherence, and performance contracts
  for macOS and Windows.
- Native macOS `ScreenCaptureKit`/`AXUIElement`/`CGEvent` and Windows
  `Windows.Graphics.Capture`/UI Automation/`SendInput` drivers.
- Bounded accessibility traversal, exact window-generation identities,
  visual stale-state guards, and private transient PNG artifacts.
- Concurrent request joining and post-timeout reconciliation under stable
  idempotency keys.
- A single automatic observation-coherence retry, bounded PNG worker pool, and
  per-session screenshot retention limit.
- Minimum-Rust macOS and Windows CI gates.
- Manual definitions for signed, notarized, SBOM-bearing universal macOS and
  Windows x64 candidate packages with SHA-256 checksums; no publication step
  exists and no official package has been published.
- Publishable version-pinned Rust crates and an exact-window v1 schema without
  dormant desktop or background-input grants.
- Stable executable-path fallback identities for macOS applications without a
  bundle identifier.
- Bounded non-password accessibility values on macOS and Windows, with secure
  text fields redacted before they cross the native actor boundary.
- Structured request-wait and detached-execution latency events without command
  payloads or typed text.
- Bounded request identities, active sessions, and application-allowlist memory.
- Per-process artifact generations that are removed on graceful runtime
  teardown without deleting their host-owned root.
- Crash-recoverable artifact-generation leases that let a restarted sidecar
  remove only orphaned transient generations while preserving live runtimes.
- Deterministic native AppKit and WPF fixtures plus a standalone public-protocol
  harness covering real capture, semantics, input, staleness, lifecycle,
  occlusion, minimization, and window-generation replacement.
- Controlled hung-provider fixtures, stable `target_unresponsive` failures,
  denied/revoked permission probes, Windows protected-target validation, and a
  release evidence aggregator that binds raw reports to runner/source/runtime
  identity.
- Release-runner benchmark, idle/engineering/release soak, resource sampling,
  sidecar-restart probes, 1080p/4K fixture profiles, and a self-hosted native
  hardware evidence workflow.
- Product integration contract for Nexus CLI/Skill consumption and independent
  Computer Use/Browser enablement.
- Bounded IPC connections and in-flight requests, plus an owner-and-SYSTEM-only
  Windows named-pipe DACL.
- Native Unix-socket and Windows named-pipe end-to-end CI smoke coverage.
- Bounded transport tokens with one shared CLI token-file decoder.
- `make smoke` for the native local IPC end-to-end check.
- Fail-closed minimized-window capture and process-generation-keyed Windows WGC
  frame caching with a bounded unchanged-frame fallback.
- Current Node 24 GitHub Actions and grouped weekly dependency updates.
