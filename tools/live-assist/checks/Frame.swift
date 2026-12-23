import AppKit

private final class Patch: NSView {
  var changed = false
  override func draw(_ dirtyRect: NSRect) {
    (changed ? NSColor.white : NSColor.black).setFill()
    bounds.fill()
  }
}

/// Dedicated capture fixture. The only change is a small square inside the
/// sample chart. The parent can request it once. No AX or desktop input.
@main
@MainActor
final class FrameCheck: NSObject, NSApplicationDelegate {
  private let editor = ChartEditor()

  static func main() {
    let app = NSApplication.shared
    let fixture = FrameCheck()
    app.delegate = fixture
    app.setActivationPolicy(.regular)
    withExtendedLifetime(fixture) { app.run() }
  }

  func applicationDidFinishLaunching(_ notification: Notification) {
    let window = editor.window
    window.center()
    window.makeKeyAndOrderFront(nil)
    NSApp.activate(ignoringOtherApps: true)
    let center = NSPoint(x: window.frame.midX, y: window.frame.midY)
    let local = window.convertPoint(fromScreen: center)
    let square = Patch(frame: NSRect(x: local.x - 12, y: local.y - 12, width: 24, height: 24))
    window.contentView?.addSubview(square)
    Task {
      do { try await serve(square, in: window) } catch { exit(1) }
    }
  }

  private func serve(_ square: Patch, in window: NSWindow) async throws {
    for _ in 0..<20 {
      if window.isKeyWindow && window.occlusionState.contains(.visible) { break }
      try await Task.sleep(for: .milliseconds(100))
    }
    guard window.isKeyWindow, window.occlusionState.contains(.visible) else { exit(1) }
    try await Task.sleep(for: .milliseconds(600))
    FileHandle.standardOutput.write(Data([1]))
    for try await byte in FileHandle.standardInput.bytes {
      guard byte == 1, !square.changed else { exit(1) }
      square.changed = true
      square.needsDisplay = true
      window.displayIfNeeded()
      try await Task.sleep(for: .milliseconds(300))
      FileHandle.standardOutput.write(Data([2]))
    }
    exit(0)
  }
}
