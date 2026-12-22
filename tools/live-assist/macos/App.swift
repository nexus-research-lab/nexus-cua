import AppKit
import SwiftUI

@main
@MainActor
final class Lab: NSObject, NSApplicationDelegate, NSWindowDelegate {
  private lazy var editor = ChartEditor()
  private lazy var assistant = Assistant(editor, pointer: Pointer())
  private lazy var panel = NSPanel(
    contentRect: NSRect(x: 0, y: 0, width: 824, height: 162),
    styleMask: [.titled, .fullSizeContentView], backing: .buffered, defer: false)
  private let checking = CommandLine.arguments.contains("--self-test")
  private var check: Scenario?
  private var previousEsc: TimeInterval?
  private var monitor: Any?

  static func main() {
    signal(SIGPIPE, SIG_IGN)
    let app = NSApplication.shared
    let lab = Lab()
    app.delegate = lab
    app.setActivationPolicy(.regular)
    withExtendedLifetime(lab) { app.run() }
  }

  func applicationDidFinishLaunching(_ notification: Notification) {
    let window = editor.window
    panel.title = "Nexus Guidance"
    panel.titleVisibility = .hidden
    panel.titlebarAppearsTransparent = true
    panel.isMovableByWindowBackground = true
    panel.isReleasedWhenClosed = false
    panel.hidesOnDeactivate = false
    panel.contentView = NSHostingView(rootView: Controls(assistant: assistant))
    let screen = NSScreen.main?.visibleFrame ?? window.frame
    let origin = NSPoint(
      x: floor(screen.midX - window.frame.width / 2),
      y: floor(max(screen.minY, screen.midY - (window.frame.height + panel.frame.height + 12) / 2)))
    window.setFrameOrigin(origin)
    panel.setFrameOrigin(NSPoint(x: origin.x, y: window.frame.maxY + 12))
    window.delegate = self
    if checking {
      check = Scenario(assistant)
      check?.start()
    } else {
      installMenu()
    }
    window.makeKeyAndOrderFront(nil)
    panel.isFloatingPanel = true
    panel.makeKeyAndOrderFront(nil)
    NSApp.activate(ignoringOtherApps: true)
    monitor = NSEvent.addLocalMonitorForEvents(matching: [
      .leftMouseDown, .rightMouseDown, .keyDown, .scrollWheel,
    ]) { [weak self] event in
      guard let self else { return event }
      return self.intercept(event)
    }
    assistant.connect()
  }

  private func intercept(_ event: NSEvent) -> NSEvent? {
    if event.type == .keyDown && event.keyCode == 53 {
      if let last = previousEsc, event.timestamp - last < 1, !event.isARepeat {
        previousEsc = nil
        assistant.stop()
        return nil
      }
      if !event.isARepeat { previousEsc = event.timestamp }
    } else if event.window === editor.window {
      assistant.pause("已交还控制权，请继续操作或发出新指令")
    }
    return event
  }

  func windowDidChangeOcclusionState(_ notification: Notification) {
    if !editor.window.occlusionState.contains(.visible) {
      assistant.pause("图表已隐藏，等待新指令")
    }
  }

  func windowDidChangeScreen(_ notification: Notification) {
    assistant.pause("显示器已切换，请重新指示")
  }

  func windowWillMove(_ notification: Notification) {
    assistant.pause("图表已移动，等待新指令")
  }
  func windowWillMiniaturize(_ notification: Notification) {
    assistant.stop()
    panel.orderOut(nil)
  }
  func windowDidDeminiaturize(_ notification: Notification) {
    panel.makeKeyAndOrderFront(nil)
  }
  func applicationDidResignActive(_ notification: Notification) {
    assistant.pause("已切换应用，待执行步骤已取消")
  }
  func windowShouldClose(_ sender: NSWindow) -> Bool {
    NSApp.terminate(nil)
    return false
  }
  func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
    if assistant.phase == .stopped || assistant.phase == .unavailable { return .terminateNow }
    assistant.onExit = { NSApp.reply(toApplicationShouldTerminate: true) }
    assistant.stop()
    return .terminateLater
  }

  private func installMenu() {
    let menu = NSMenu()
    let app = NSMenuItem()
    app.submenu = NSMenu()
    app.submenu?.addItem(
      withTitle: "退出图表实验室", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
    menu.addItem(app)
    let edit = NSMenuItem()
    edit.submenu = NSMenu(title: "编辑")
    for (label, key, action) in [
      ("剪切", "x", #selector(NSText.cut(_:))), ("复制", "c", #selector(NSText.copy(_:))),
      ("粘贴", "v", #selector(NSText.paste(_:))), ("全选", "a", #selector(NSText.selectAll(_:))),
    ] {
      edit.submenu?.addItem(withTitle: label, action: action, keyEquivalent: key)
    }
    menu.addItem(edit)
    NSApp.mainMenu = menu
  }
}
