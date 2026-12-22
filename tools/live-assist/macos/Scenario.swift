import AppKit

/// Opt-in acceptance script. No microphone, global keyboard or injected mouse
/// events. The overlay test uses the real sidecar. The offline test sends
/// the same fixed requests to controls in its own hidden window.
@MainActor
final class Scenario {
  private let assistant: Assistant
  private let mode: String
  private var editor: ChartEditor { assistant.editor }
  private enum Stage: String {
    case boot, point, moved, relocated, denied, edit, partial, earlyCorrection, bar, firstEdit, correction, right,
      verified, style, legend, noOp, takeover, stop, revoked
  }
  private var stage: Stage = .boot
  private var focus: NSWindow?
  private var markers = 0
  init(_ assistant: Assistant, mode: String = "overlay") {
    self.assistant = assistant
    self.mode = mode
  }

  func start() {
    assistant.pace = .fast
    assistant.didReceive = { [weak self] event in self?.step(event) }
    Task {
      try? await Task.sleep(for: .seconds(25))
      fail("deadline")
    }
  }

  private func fail(_ code: String) -> Never {
    let failure = "live-chart FAIL stage=\(stage.rawValue) code=\(code)"
    FileHandle.standardError.write(Data((failure + "\n").utf8))
    exit(1)
  }

  private func checkMarker(_ key: String) {
    guard let box = assistant.pointer.lastBox, assistant.pointer.ready(in: editor.window),
      assistant.pointer.passive, focus === NSApp.keyWindow,
      let button = editor.controls[key]
    else { fail("inactive_marker") }
    let frame = editor.window.convertToScreen(button.convert(button.bounds, to: nil))
    guard box.contains(NSPoint(x: frame.midX, y: frame.midY)) else { fail("coordinate_mapping") }
    markers += 1
  }

  private func step(_ event: Event) {
    if event.kind == "failed" || event.kind == "unconfirmed" { fail(event.code ?? event.kind) }
    switch (stage, event.kind) {
    case (.boot, "ready"):
      guard !assistant.edit else { fail("grant") }
      focus = NSApp.keyWindow
      stage = .point
      assistant.submit("柱形图在哪")
    case (.point, "guide"):
      checkMarker("bar")
      guard event.current != true, assistant.status.contains("选择") else { fail("guide_answer") }
      guard editor.edits == 0 else { fail("pointer_wrote") }
      stage = .moved
      editor.controls["bar"]?.setFrameOrigin(NSPoint(x: 12, y: 36))
    case (.moved, "invalidated"):
      guard event.code == "event" else { fail("missed_notification") }
      guard assistant.pointer.lastBox == nil, editor.edits == 0 else { fail("stale_marker") }
      editor.controls["bar"]?.setFrameOrigin(NSPoint(x: 0, y: 36))
      stage = .relocated
      assistant.submit("柱形图在哪")
    case (.relocated, "guide"):
      checkMarker("bar")
      stage = .denied
      assistant.submit("帮我改成这个")
    case (.denied, "readonly"):
      guard editor.edits == 0 else { fail("readonly_wrote") }
      stage = .edit
      assistant.changeMode()
    case (.edit, "stopped"): return
    case (.edit, "ready"):
      guard assistant.edit else { fail("grant_missing") }
      stage = .partial
      assistant.type("改成柱形图")
      assistant.update("改成柱形图", final: false)
    case (.partial, "guide"):
      checkMarker("bar")
      guard editor.edits == 0 else { fail("partial_wrote") }
      stage = .earlyCorrection
      assistant.update("改成柱形图，图例放右边", final: true)
    case (.earlyCorrection, "preview"):
      checkMarker("bar")
      guard editor.edits == 0 else { fail("early_write") }
      stage = .bar
      assistant.submit("等等，图例放下面")
    case (.bar, "preview"):
      checkMarker("bar")
      stage = .firstEdit
    case (.firstEdit, "matched"):
      guard editor.style == "bar", editor.legend == "above", editor.edits == 1 else {
        fail("first_edit")
      }
      stage = .correction
    case (.correction, "preview"):
      checkMarker("below")
      stage = .right
      assistant.submit("等等，图例放右边")
      guard assistant.pointer.lastBox == nil else { fail("old_marker") }
    case (.right, "preview"):
      checkMarker("right")
      stage = .verified
    case (.verified, "matched"):
      guard editor.style == "bar", editor.legend == "right", editor.edits == 2 else {
        fail("correction")
      }
      stage = .style
      assistant.submit("现在是什么图")
    case (.style, "guide"):
      checkMarker("bar")
      guard event.current == true, assistant.status == "当前是柱形图" else { fail("style_answer") }
      stage = .legend
      assistant.submit("图例现在在哪")
    case (.legend, "guide"):
      checkMarker("right")
      guard event.current == true, assistant.status == "当前图例在右侧" else { fail("legend_answer") }
      stage = .noOp
      assistant.submit("图例放右边")
    case (.noOp, "unchanged"):
      guard editor.edits == 2 else { fail("no_op_wrote") }
      stage = .takeover
      assistant.submit("改成折线图")
    case (.takeover, "preview"):
      checkMarker("line")
      assistant.pause()
      stage = .stop
      Task {
        try? await Task.sleep(for: .milliseconds(750))
        guard editor.edits == 2, assistant.pointer.lastBox == nil else { fail("pause") }
        assistant.submit("图例放下面")
      }
    case (.stop, "preview"):
      checkMarker("below")
      stage = .revoked
      assistant.stop()
    case (.revoked, "stopped"):
      guard assistant.pointer.lastBox == nil, event.unresolved != true,
        markers == 11, editor.edits == 2, editor.style == "bar", editor.legend == "right"
      else { fail("stop") }
      let result =
        "live-chart PASS mode=\(mode) markers=\(markers) edits=\(editor.edits) closed=true"
      FileHandle.standardError.write(Data((result + "\n").utf8))
      exit(0)
    default: fail("unexpected_" + event.kind)
    }
  }
}
