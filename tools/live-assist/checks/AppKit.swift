import AppKit

/// A fixture-only sink for the in-process AppKit test. The interactive binary
/// never links this class. No drawing, synthetic keyboard input, or focus.
@MainActor
private final class GeometryProbe: GuidanceSurface {
  private(set) var lastBox: NSRect?
  private var frame: NSRect?
  var passive: Bool { NSApp.keyWindow == nil }

  func clear() {
    lastBox = nil
    frame = nil
  }

  func ready(in owner: NSWindow) -> Bool {
    passive && lastBox != nil && !owner.isVisible && !owner.isMiniaturized && owner.frame == frame
  }

  func show(_ marker: Marker, in owner: NSWindow, preview: Bool) -> Bool {
    clear()
    guard let screen = NSScreen.screens.first else { return false }
    let expected = marker.window.frame(primaryTop: screen.frame.maxY)
    let control = marker.control.frame(primaryTop: screen.frame.maxY)
    guard abs(owner.frame.minX - expected.minX) < 1, abs(owner.frame.minY - expected.minY) < 1,
      abs(owner.frame.width - expected.width) < 1, abs(owner.frame.height - expected.height) < 1,
      owner.frame.contains(control)
    else { return false }
    lastBox = control
    frame = owner.frame
    return ready(in: owner)
  }
}

/// The test runner owns the other end of these two private pipes. The
/// production Process bridge and this fixture are built in separate binaries.
@MainActor
final class Bridge {
  static weak var active: Bridge?
  var receive: ((Event) -> Void)?

  func start(edit: Bool, receive: @escaping (Event) -> Void, lost: @escaping () -> Void) throws {
    precondition(Bridge.active == nil)
    Bridge.active = self
    self.receive = receive
    try Self.write(Command(op: "open", id: 0, edit: edit))
  }

  static func write(_ value: some Encodable) throws {
    var data = try JSONEncoder().encode(value)
    data.append(10)
    precondition(data.count <= 2048)
    try FileHandle.standardOutput.write(contentsOf: data)
  }

  func send(_ command: Command) -> Bool {
    do {
      try Self.write(command)
      return true
    } catch { return false }
  }

  func finish() {
    if Bridge.active === self { Bridge.active = nil }
    receive = nil
  }
}

private struct Sample: Encodable {
  struct Choice: Encodable {
    let box: ScreenBox
    let checked: Bool
  }
  let op = "sample"
  let window: ScreenBox
  var controls = [String: Choice]()
}

/// Only the cells in the hidden chart respond to this test adapter. No
/// OS-wide AX access, network, screenshots, microphone or stored input.
@main
@MainActor
final class AppKitCheck: NSObject, NSApplicationDelegate {
  private lazy var editor = ChartEditor()
  private lazy var assistant = Assistant(editor, pointer: GeometryProbe())
  private lazy var scenario = Scenario(assistant, mode: "hidden-appkit")

  static func main() {
    signal(SIGPIPE, SIG_IGN)
    let app = NSApplication.shared
    let fixture = AppKitCheck()
    app.delegate = fixture
    app.setActivationPolicy(.prohibited)
    withExtendedLifetime(fixture) { app.run() }
  }

  func applicationDidFinishLaunching(_ notification: Notification) {
    editor.window.contentView?.layoutSubtreeIfNeeded()
    scenario.start()
    assistant.connect()
    Task {
      var line = Data()
      do {
        for try await byte in FileHandle.standardInput.bytes {
          if byte == 10 {
            try handle(JSONDecoder().decode(Event.self, from: line))
            line.removeAll(keepingCapacity: true)
          } else {
            precondition(line.count < 2048)
            line.append(byte)
          }
        }
      } catch {}
      exit(1)
    }
  }

  private func handle(_ event: Event) throws {
    precondition(!editor.window.isVisible && NSApp.keyWindow == nil)
    if event.kind == "inspect" || event.kind == "press" {
      if event.kind == "press" {
        guard let key = event.target, let button = editor.controls[key] else { exit(1) }
        button.performClick(nil)
      }
      let top = NSScreen.screens.first!.frame.maxY
      func box(_ rect: NSRect) -> ScreenBox {
        ScreenBox(x: rect.minX, y: top - rect.maxY, width: rect.width, height: rect.height)
      }
      var sample = Sample(window: box(editor.window.frame))
      for (key, button) in editor.controls {
        guard let cell = button.cell, cell.accessibilityRole() == .radioButton,
          cell.isAccessibilityEnabled(),
          let value = cell.accessibilityValue() as? NSNumber
        else { exit(1) }
        sample.controls[key] = .init(box: box(cell.accessibilityFrame()), checked: value.boolValue)
      }
      try Bridge.write(sample)
      return
    }
    guard let bridge = Bridge.active, let receive = bridge.receive else { exit(1) }
    if event.kind == "stopped" { bridge.finish() }
    receive(event)
  }
}
