# Nexus Computer Use Runtime Go client

This module is the official typed Go client for a separately installed,
version-pinned Nexus Computer Use Runtime sidecar. It does not download or
start executable code and it does not expose the sidecar transport token.

Create a client from an explicit local endpoint and host-private token file,
then use trusted discovery to build a bounded session. The
[`examples/observe`](examples/observe/main.go) program demonstrates the complete
read-only path without raw protocol JSON or platform process identifiers.
`SelectApplication` and `SelectWindow` prefer exact identities (including the
opaque `window_ref` returned by `ListWindows`) and reject ambiguous substring
matches instead of trusting platform enumeration order.

Mutation calls return an `ActionRequest`. If the wait becomes indeterminate,
retain that value and call `ReconcileAction` with a longer timeout. Never create
a second mutation request to recover from an indeterminate result.

Clipboard access is separately authorized. `ReadClipboard` returns redacted
sensitive text plus a fresh opaque guard. Pass that guard and a `SensitiveText`
value to `WriteClipboard`; retain its `ClipboardRequest` for same-request
reconciliation, and read again after any stale or consumed guard.

## Agent pointer and annotations

The optional [assist package](assist/doc.go) starts a separately built helper that
draws an agent pointer and temporary marks. It needs no runtime client. Build the
helper on macOS with `make stage`, then see the
[stage protocol](../../docs/specs/assist-stage-v1.md) for limits and an example.
Treat drawing errors as presentation failures: they must not change whether an
authorized action runs.

## Live guidance and verified changes

The optional [live package](live/session.go) works with one **dedicated** grant
and one exact window. Start with a read-only grant for guidance. A different
grant requires a new binding. The host owns consent, including any distinction
between previewing and actually changing a setting.

Use `live.Manifest(app.DiscoveryRef, ttlSeconds)` to propose a **read-only**
grant. For editing, supply only the explicitly approved subset of
`ActionSelectElement`, `ActionToggleElement`, `ActionSetExpanded` or
`ActionSetRangeValue` after the TTL. Duplicates and other actions fail
closed. The helper never requests foreground input, display capture or
clipboard access. It does not contact the runtime. Revalidate the selected
application and cap the remaining consent lifetime to the negotiated limit
before opening the session. No TTL remains if less than a second is left.

`Bind` accepts a `*cua.Client` or a host implementing the four methods of
[`live.Client`](live/session.go). A wrapper must preserve the original
indeterminate error and request identity, support read-only
`ReconcileMutation`, and allow concurrent `CloseSession` while a mutation
is pending. A method that resubmits an action is unsuitable for this lookup.

```go
// After discovery, OpenSession, ListWindows and GetCapabilities.
session, err := live.Bind(client, live.Binding{
    SessionID: opened.SessionID,
    WindowRef: window.WindowRef,
    ObserveAfter: capabilities.ObserveAfter,
})
if err != nil { return err }
defer session.Stop(context.Background())
turn, err := session.Begin(ctx)
if err != nil { return err }
marker, err := turn.Guide(live.Target{Role: "checkbox", Name: "Enable Feature"})
if err != nil { return err }
// Render marker.Control in top-left logical screen points. Clear it on
// cancellation, target change or timeout. Never inject input to point.
```

- Use `Begin` for each new instruction. Cancel any display timer with
  `turn.Context()` and ignore stale presentation callbacks. `Pause` cancels the
  remaining steps. It does not withdraw a native action already in progress.
- With an independently authorized bounded session, call
  `turn.Prepare(live.Checked(target, true))`, present `preview.Marker()`, and
  call `preview.Apply()` once when authorized. Other goals include
  `Selected`, `Expanded` and `Range`. Apply re-observes even when the goal
  was already satisfied. An exact role and name, complete interactive tree,
  unchanged geometry, readable state and supported semantic action are
  required. Never rely on this matcher for visually identical replacements
  in a different document. The host must invalidate the intent on context loss.
- Inspect the receipt even on error. A state match with no dispatch is a
  successful no-op. A delivered action with no match is unverified. After
  dispatch, at most six state checks run within 1.5 seconds, counting any
  embedded observation. A retryable busy or temporarily unavailable window
  can use the remaining read budget on the **same** reference. The SDK does
  not refocus, replace the window, or repeat the mutation.
- If `Pending()` returns an ID, preserve it in private host bookkeeping.
  `Reconcile` only queries the original mutation. Pending or unknown outcomes
  block further edits. Never send a replacement action to resolve uncertainty.
- `errors.Is(err, live.ErrNewGrant)` means the binding has lost edit
  authority. The original typed runtime error is preserved. Native takeover,
  lost input monitoring or a dead session prevent subsequent edit previews,
  including after a new instruction. Reconciliation can also reveal takeover.
  The SDK still permits readback under any remaining runtime authority.
  A transient busy response does not latch takeover. Never reopen or resume
  automatically. Obtain explicit authority and bind a fresh session.
- Invoke `Stop` with an independent context from the host stop handler. This
  closes local admission immediately, cancels outstanding I/O and requests
  runtime revocation outside the work lane. Cancellation of a socket alone
  cannot stop an admitted action. A failed close is unconfirmed. Dispose of
  the dedicated sidecar under supervisor policy if necessary.

### Interrupting with draft or voice input

Call `StartInput` **at onset**, before waiting for a transcript or model.
Retain its pointer with that particular utterance. Use increasing revisions
starting at one, including a new number for the final result. The example
assumes the host already mapped each phrase to a target.

```go
input, err := session.StartInput(ctx)
if err != nil { return err }
partial, err := input.Revise(1, false)
if err != nil { return err }
marker, err := partial.Guide(target) // Prepare returns ErrProvisional.
if err != nil { return err }
_ = marker // Render only while partial.Context() is current.
final, err := input.Revise(2, true) // Retires the partial and seals input.
if err != nil { return err }
// Only if the user requested this change and the host permits it:
preview, err := final.Prepare(live.Selected(target))
if err != nil { return err }
_ = preview // Present, then Apply once as above.
```

A stale, repeated, or post-final revision returns `ErrSuperseded` without
disturbing a newer turn. Begin, Pause, Stop and a new input retire the old
stream. A final transcript is never a grant. The session holds a single
stream identity and revision number. It does not collect audio or text.

### Following a displayed control

Use `tracker, err := turn.Track(targetA, targetB)` for a small, explicitly
chosen set of controls in the same window. Each `tracker.Next()` makes one
interactive read and returns a `*Delta` or an error. There is no background
loop. The chart example samples only while a final hint is on screen.

- Select one to eight distinct role/name pairs. Indexes are local to that
  tracker in caller order. No AX strings, image data, or actionable refs
  appear in the projection. Treat the remaining UI state as private.
- A nil update means unchanged. A non-nil update with `Base == 0` replaces
  the entire view. Otherwise replace each listed control only if the
  receiver's revision equals `Base`. On a gap, discard the tracker and start
  another. Omitted flags mean unavailable. Numeric fields default to zero
  and only apply when `HasRange` is true.
- Frame changes cause a full refresh. On incomplete, ambiguous or missing
  controls clear the display. After an error the next successful sample is
  a fresh baseline. New input, pause and stop invalidate the previous turn.
- Like Guide, tracking supersedes any outstanding preview. Stop polling
  before preparing a change. The SDK still reads an interactive AX/UIA tree
  locally. This projection reduces presentation or model payloads only.
  Limit the sampling interval and total count to the host's request budget.

### Watching for changes

Use a single consumer for each view. After the first successful sample,
bind notifications for this exact window and instruction to `watch.Notify`.
Unsubscribe when the marker goes away. An event is just a wakeup. Always
read current state through the authorized turn.

```go
watch, err := turn.Watch(4*time.Second, 800*time.Millisecond, 8)
if err != nil { return err }
// Register watch.Notify with the host's event source for this view.
for {
    ok, err := watch.Wait()
    if err != nil || !ok { return err } // withdraw the marker
    change, err := tracker.Next()
    if err != nil { return err }
    if change == nil { continue }
    // Apply to the matching baseline only while turn.Context() is live.
}
```

- At most one pending signal survives while a read or consumer is busy.
  A burst costs one fresh read when the consumer returns. Intermediate states
  may be skipped. Do not use this to prove delivery or safety of an action.
- A watch permits 1–120 follow-ups over at most one minute. The fallback
  interval is at least 100 ms. Notifications may wake the consumer earlier.
  Expiry limits admission, not in-flight read duration. No goroutine, timer
  or capture runs between calls. Pause, stop and replacement interrupt Wait.
- The macOS lab uses AppKit control notifications. Other hosts must supply
  their own event source. No system-wide AX or UIA subscription is installed.

### Local image regions

With explicit window capture enabled (below), use
`frames, err := turn.TrackFrames(loadPNG)`, then `frames.Next()` for the
initial image and after each wake. The trusted loader receives a context
and artifact metadata. Confine reads to the supervisor's private root,
bound the read to the announced size plus an EOF check, and never log
paths or content. See the [macOS fixture](examples/live-chart/regions_darwin_test.go).
This loader is separate from the control tracker. Do not interleave
capture with action previews.

- Encoded duplicates skip file access and decoding. New PNGs are checked
  for length, SHA-256, dimensions and format before decompression. Limits
  are 64 MiB encoded, 16,777,216 pixels, 16,384 per axis, non-interlaced
  8-bit RGB or RGBA. Only 64 × 64 tile hashes survive between reads.
- A delta lists at most 32 merged, half-open rectangles in top-left image
  pixels. The frame itself stays private. `Base == 0` means replace the
  whole view, including after geometry changes, errors, loss of the turn's
  baseline, excessive fragmentation or changed encoding with identical
  pixels. On a receiver gap start a new tracker. Clear stale markers on
  change, error or cancellation. The loader must honor the context.
- These rectangles help a trusted consumer limit downstream processing.
  They cannot authorize clicks. The local runtime still captures and encodes
  a full PNG per sample. No crop, upload, or animation filtering is implicit.

### Read-only guidance over a canvas

When the target has no usable control bounds, the trusted host can opt into
**exact-window** images by setting `Binding.AllowWindowCapture`. Leave it off
unless the user has permitted capture and the runtime supports
`CaptureModeWindow`. This local opt-in grants no additional runtime authority.
The chart lab leaves it off. No scene or display fallback runs.

```go
frame, err := turn.NextFrame()
if err != nil { return err } // Withdraw the earlier marker on failure.
if frame == nil { return nil } // Same encoded image, mapping and dimensions.
// Only the trusted host consumes frame.Artifact(). Read it immediately
// under the private supervisor root and check its byte length and digest.
// Assume an authorized visual analysis supplied the two normalized corners.
marker, err := frame.Outline(
    cua.NormalizedPoint{X: 250.5, Y: 300},
    cua.NormalizedPoint{X: 480, Y: 550},
)
if err != nil { return err }
_ = marker // Render a passive highlight if the turn and surface remain current.
```

- One poll requests one screenshot with accessibility disabled. This uses
  the runtime's existing transient artifact budget even on an unchanged
  image. Set a sampling limit, stop when idle and retain only the latest
  result. No background worker, file read or model call runs here.
- The turn remembers one digest and mapping. A new baseline is always
  emitted after an error, intervening semantic observation or change of
  geometry, image content or resolution. Duplicate suppression compares
  exact PNG metadata. It does not ignore animation or a blinking caret.
- `Outline` uses two inclusive top-left-origin corners in `[0,1000]` and
  performs one fresh capture. A changed image or mapping invalidates the
  result, even if a later sample returns to the old content. Both corners
  can describe the same pixel. New input, stop and pause invalidate the
  old frame. A capture invalidates any pending semantic preview.
- The host must still check visibility and clear its overlay on context
  changes. A match cannot establish document identity, detect changes
  between samples or authorize a click. Never log paths, hashes, images or
  raw accessibility content. Verify and redact the artifact before sharing
  permitted content with a model.

### Opt-in native smoke test

On macOS build and open a fresh [native fixture](../../fixtures/native/README.md)
and start a dedicated local sidecar. The following test changes only its
checkbox and slider and restores the initial values on success. The test
verifies the original grant is gone. Run from `sdk/go` with private endpoint
and token **file path** environment variables.

```sh
NEXUS_CUA_LIVE_ENDPOINT="$endpoint" NEXUS_CUA_LIVE_TOKEN_FILE="$token_file" \
  NEXUS_CUA_LIVE_FIXTURE=1 go test ./live -run '^TestNative' -v -count=1
```

Diagnostics time geometry lookup, Apply through verified checkbox state, local
instruction replacement and acknowledged close in microseconds. They exclude
voice, inference, rendering and the preview interval. No AX content is printed.
