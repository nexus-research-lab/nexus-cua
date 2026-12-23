# Assist stage protocol v1

`nexus.assist.stage.v1` lets a host show an agent's own pointer and temporary
marks over the desktop. It is the optional layer above the runtime. A host may
use the runtime without it, or use it with another executor.

The helper is a display. It has no model, session, permission request, input
injection, screen capture, socket or file access. **A mark or pointer arrival is
never evidence of consent, delivery or effect.** The runtime does not know that
a stage exists, and a missing stage must never block, allow or alter an action.

Status: macOS 14 or later, source build with `make stage`. It is not part of the
v0.2.0 release archives. Windows has no helper yet.

## Transport

The host starts the helper and owns its standard input and output. Each line is
one JSON object, up to 16 KiB. Each request has an unsigned `id`, and each
request gets one reply `{"id":…,"ok":true}` or
`{"id":…,"ok":false,"error":"…"}`. Replies can arrive out of order. The helper
exits when its input closes, so marks cannot outlive the host.

The first request must be `hello`. A line without a readable `id`, an oversized
line or a request before `hello` ends the process.

## Operations

| `op` | Fields | Reply |
| --- | --- | --- |
| `hello` | `version` (1), `capturable` (default false) | Immediately, with `version` |
| `cursor` | `x`, `y`, `duration_ms` (0–2000), `press` (0–3 clicks), `held`, `text`, `ttl_ms` | When the pointer has arrived |
| `draw` | `key`, `shape`, `rect`, optional `window`, `text`, `ttl_ms` | When the mark is on screen |
| `clear` | optional `key`. Without it, the pointer and all marks go | Immediately |

Shapes are `ring`, `box`, `spotlight`, `arrow` and `label`. A `label` requires
text. Drawing an existing `key` replaces that mark. Coordinates are logical
points from the top left of the main display and may be negative on other
displays.

Limits: 24 marks, 160 characters of text, 60 seconds per `ttl_ms`.

| Error | Meaning |
| --- | --- |
| `invalid` | Missing or out-of-range field, or a mark outside its window |
| `unsupported` | Unknown protocol version |
| `limit` | A size, count or lifetime limit was exceeded |
| `hidden` | The bound window is covered, moved, or off screen |
| `superseded` | A newer pointer move replaced this one |

## Lifetime of a mark

A mark with a `window` disappears when that window moves, resizes, is covered or
closes, when the user clicks or scrolls, or when its lifetime ends. A host that
tracks a control must clear its mark when the control changes. The overlay never
takes focus or receives clicks. Screen capture excludes it unless `capturable`
is set, which is meant for demos and tests.

## Go hosts

Package [`sdk/go/assist`](../../sdk/go/assist/doc.go) starts the helper and
implements this protocol. `Point` returns on arrival, so a host can show where an
action will land **before** it sends the action:

```go
stage, err := assist.Start(ctx, assist.Options{Path: helperPath})
if err != nil {
	return err
}
defer stage.Close()
// Optional presentation: ignore the error and continue with the authorized action.
_ = stage.Point(ctx, assist.Pointer{X: 640, Y: 420, Text: "Export", Press: 1})
```
