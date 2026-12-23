import AppKit

/// Tests only this process. No visible windows, microphone, sidecar or system input.
@main
enum Offline {
  @MainActor
  static func checkChart() {
    _ = NSApplication.shared
    NSApp.setActivationPolicy(.prohibited)
    let editor = ChartEditor()
    editor.window.contentView?.layoutSubtreeIfNeeded()
    precondition(!editor.window.isVisible && editor.controls.count == 5)

    func checkChoices(_ selected: Set<String>) {
      for (key, button) in editor.controls {
        // AppKit exposes the accessible radio and value on the cell.
        guard let cell = button.cell else { preconditionFailure("missing control") }
        precondition(cell.isAccessibilityElement() && cell.isAccessibilityEnabled())
        precondition(cell.accessibilityRole() == .radioButton)
        precondition(
          cell.accessibilityTitle() == Request.label(key)
            || cell.accessibilityLabel() == Request.label(key))
        precondition((cell.accessibilityValue() as? NSNumber)?.boolValue == selected.contains(key))
        let frame = editor.window.convertToScreen(button.convert(button.bounds, to: nil))
        precondition(cell.accessibilityFrame().contains(NSPoint(x: frame.midX, y: frame.midY)))
      }
    }
    checkChoices(["line", "above"])
    editor.controls["bar"]?.performClick(nil)
    editor.controls["right"]?.performClick(nil)
    checkChoices(["bar", "right"])
    precondition(editor.style == "bar" && editor.legend == "right" && editor.edits == 2)
    precondition(!editor.window.isVisible)
  }

  @MainActor
  static func main() throws {
    checkChart()
    let cases: [(String, String?, Request)] = [
      ("不要改成柱形图", nil, .unknown), ("改成柱形图？", nil, .unknown),
      ("图例放右边或下面", "right", .unknown), ("帮我改成这个", nil, .unknown),
      ("柱形图在哪？", nil, .point("bar")), ("帮我改成这个", "bar", .select(["bar"])),
      ("改成柱形图，图例放下面。", nil, .select(["bar", "below"])),
      ("图例现在在哪？", nil, .current("legend")), ("现在是什么图", nil, .current("style")),
      ("等等，图例放右边", nil, .correctLegend("right")), ("等等", nil, .pause),
      ("停止", nil, .stop), ("清除标注", nil, .clear),
      ("改成柱形图" + String(repeating: " ", count: 520) + "不要", nil, .unknown),
    ]
    for (text, prior, expected) in cases {
      precondition(Request.parse(text, lastGuide: prior) == expected)
    }
    var plan = ChartPlan()
    let pair = Request.select(["bar", "below"])
    let right = Request.select(["right"])
    let correction = Request.correctLegend("right")
    precondition(plan.resolve(pair, final: true, canEdit: true) == pair)
    precondition(plan.resolve(correction, final: false, canEdit: true) == right)
    precondition(plan.resolve(correction, final: true, canEdit: true) == .select(["bar", "right"]))
    plan.clear()
    precondition(plan.resolve(correction, final: true, canEdit: true) == right)
    _ = plan.resolve(pair, final: true, canEdit: false)
    precondition(plan.resolve(correction, final: true, canEdit: true) == right)
    _ = plan.resolve(pair, final: true, canEdit: true)
    precondition(plan.resolve(right, final: true, canEdit: true) == right)
    _ = plan.resolve(pair, final: true, canEdit: true)
    _ = plan.resolve(.current("legend"), final: true, canEdit: true)
    precondition(plan.resolve(correction, final: true, canEdit: true) == right)

    let json =
      #"{"id":1,"version":3,"step":1,"kind":"preview","target":"right","marker":{"window":{"x":-930,"y":-110,"width":300,"height":600},"control":{"x":-900,"y":-100,"width":90,"height":30}}}"#
    let event = try JSONDecoder().decode(Event.self, from: Data(json.utf8))
    let box = event.marker!.control.frame(primaryTop: 800)
    precondition(box.minX == -900 && box.minY == 870 && box.maxY == 900)
    let ack = Command(op: "accept", id: event.id, version: event.version, step: event.step)
    let data = try JSONEncoder().encode(ack)
    let fields = try JSONSerialization.jsonObject(with: data) as! [String: Any]
    precondition(
      fields["id"] as? Int == 1 && fields["version"] as? Int == 3 && fields["step"] as? Int == 1)
    precondition(data.count < 512 && fields["marker"] == nil && fields["text"] == nil)
    print(
      "live-chart offline PASS phrases=\(cases.count) coordinates=true acknowledgement=true controls=5"
    )
  }
}
