import AppKit
import SwiftUI

/// A presentation owns the current marker and checks the surface again
/// before acknowledging a preview. Only the interactive lab draws a pointer.
@MainActor
protocol GuidanceSurface: AnyObject {
  var lastBox: NSRect? { get }
  var passive: Bool { get }
  func clear()
  func show(_ marker: Marker, in owner: NSWindow, preview: Bool) -> Bool
  func ready(in owner: NSWindow) -> Bool
}

@MainActor
final class Assistant: ObservableObject {
  enum Phase { case connecting, ready, stopping, stopped, unavailable }
  @Published private(set) var phase: Phase = .stopped
  @Published private(set) var edit = false
  @Published private(set) var listening = false
  @Published private(set) var draft = ""
  @Published private(set) var status = "准备连接本机服务"
  @Published private(set) var receipt = ""
  @Published var pace: Pace = .normal

  let editor: ChartEditor
  let pointer: any GuidanceSurface
  private let voice = Voice()
  private var bridge: Bridge?
  private var displayTimer: Task<Void, Never>?
  private var expiry: Task<Void, Never>?
  private var watchdog: Task<Void, Never>?
  private var id = 0
  private var version = 0
  private var composing = false
  private var lastGuide: String?
  private var plan = ChartPlan()
  private var nextMode: Bool?
  private var uncertain = false
  var didReceive: ((Event) -> Void)?
  var onExit: (() -> Void)?

  init(_ editor: ChartEditor, pointer: any GuidanceSurface) {
    self.editor = editor
    self.pointer = pointer
  }

  func connect(edit: Bool = false) {
    guard phase == .stopped, !uncertain else { return }
    self.edit = edit
    phase = .connecting
    status = "正在核对图表窗口…"
    let worker = Bridge()
    bridge = worker
    do {
      try worker.start(
        edit: edit, receive: { [weak self] event in self?.receive(event) },
        lost: { [weak self] in self?.fail() })
    } catch { fail() }
  }

  func changeMode() {
    guard phase == .ready else { return }
    let mode = !edit
    stop(reopen: mode)
  }

  private func send(_ command: Command) {
    if bridge?.send(command) != true { fail() }
  }

  private func clear() {
    editor.onControlChange = nil
    displayTimer?.cancel()
    pointer.clear()
  }

  private func abandonInput() {
    clear()
    voice.stop()
    listening = false
    composing = false
    draft = ""
    id += 1
    version = 0
  }

  func pause(_ message: String = "已暂停，可以继续提问") {
    guard phase == .ready else { return }
    abandonInput()
    plan.clear()
    lastGuide = nil
    send(Command(op: "pause", id: id))
    if phase == .ready { status = message }
  }

  func stop(reopen: Bool? = nil) {
    nextMode = reopen
    if reopen == nil { lastGuide = nil }
    guard phase == .ready || phase == .connecting else { return }
    abandonInput()
    plan.clear()
    expiry?.cancel()
    phase = .stopping
    status = "正在撤销本次授权…"
    send(Command(op: "stop", id: id))
    watchdog?.cancel()
    watchdog = Task {
      do { try await Task.sleep(for: .seconds(6)) } catch { return }
      if phase == .stopping { fail() }
    }
  }

  private func fail() {
    let wasConnecting = phase == .connecting
    abandonInput()
    plan.clear()
    expiry?.cancel()
    watchdog?.cancel()
    bridge?.finish()
    bridge = nil
    phase = .unavailable
    nextMode = nil
    if !wasConnecting {
      status = "连接中断，授权撤销未确认。请退出实验室。"
    } else if !status.hasPrefix("无法") {
      status = "无法连接示例，请检查本机服务和系统权限。"
    }
    onExit?()
  }

  // This runs on the first keystroke or microphone activation, before
  // parsing, waiting for the recognizer or obtaining a new preview.
  private func onset() {
    abandonInput()
    composing = true
    send(Command(op: "begin", id: id))
    if phase == .ready { status = "已打断旧步骤，等待新指令" }
  }

  func type(_ text: String) {
    guard phase == .ready else { return }
    if !composing || listening { onset() }
    guard text.utf8.count <= 512 else {
      pause("示例指令过长，已取消")
      return
    }
    draft = text
    clear()
  }

  func submit(_ text: String) {
    guard phase == .ready else { return }
    if !composing || listening { onset() }
    update(text, final: true)
  }

  func dictate() {
    guard phase == .ready else { return }
    if listening {
      pause("已静音，未提交口述")
      return
    }
    onset()
    guard phase == .ready else { return }
    listening = true
    status = "正在准备或聆听普通话 · 再按一次静音"
    voice.start(
      receive: { [weak self] text, final in
        self?.update(text, final: final)
      },
      failed: { [weak self] in
        self?.pause("本机听写不可用或已超时，请使用文字")
      })
  }

  func update(_ text: String, final: Bool) {
    guard phase == .ready, composing else { return }
    clear()
    version += 1
    draft = final ? "" : String(text.prefix(128))
    if final {
      listening = false
      composing = false
    }
    var cmd = Command(op: "revise", id: id, version: version, final: final)
    let request = Request.parse(text, lastGuide: lastGuide)
    switch plan.resolve(request, final: final, canEdit: edit) {
    case .stop:
      stop()
      return
    case .pause where final:
      pause()
      return
    case .clear where final:
      pause("已清除标注并取消待执行步骤")
      return
    case .current(let group):
      if final { lastGuide = nil }
      cmd.query = group
    case .point(let target):
      if final { lastGuide = nil }
      cmd.targets = [target]
    case .select(let targets):
      cmd.targets = targets
      cmd.edit = true
    default:
      // An interim correction with no target still retires the old hint.
      if final {
        pause("示例未识别这句话，请使用下方示例")
        return
      }
    }
    status = final ? "正在定位控件…" : "正在聆听，未定稿只指示"
    send(cmd)
  }

  private func receive(_ event: Event) {
    defer { didReceive?(event) }
    switch event.kind {
    case "ready":
      guard phase == .connecting else { return }
      phase = .ready
      status = edit ? "允许修改本示例图表，可以随时改口" : "只读指引，试试「柱形图在哪」"
      expiry = Task {
        do { try await Task.sleep(for: .seconds(570)) } catch { return }
        stop()
      }
      return
    case "stopped":
      watchdog?.cancel()
      bridge = nil
      phase = .stopped
      edit = false
      uncertain = uncertain || event.unresolved == true
      status = uncertain ? "已停止，仍有动作待核实。请先检查图表。" : "已停止，授权已撤销"
      if let onExit {
        onExit()
      } else if let mode = nextMode, !uncertain {
        nextMode = nil
        connect(edit: mode)
      }
      return
    case "unconfirmed":
      fail()
      return
    case "failed" where phase == .connecting:
      status = "无法绑定图表窗口，请检查系统权限 (\(event.code ?? "unknown"))"
      return
    case "grant_required":
      if event.unverified == true {
        receipt = "上一步已发出，重新授权前请先核对图表"
      } else if event.code == "user_active" {
        receipt = "你已接管，继续修改需要重新授权"
      } else {
        receipt = "本次授权已失效，请重新开始"
      }
      stop()
      return
    case "retired":
      uncertain = event.unresolved == true
      if uncertain {
        receipt = "上一步结果未知，已锁定修改"
      } else if event.code == "not_dispatched" {
        receipt = "上一步没有执行"
      } else {
        receipt = "已尝试修改，请核对图表"
      }
      stop()
      return
    case "interrupted":
      receipt = "已尝试修改，请核对图表"
    case "matched": receipt = "上次核对 · " + Request.label(event.target ?? "")
    case "unchanged": receipt = Request.currentValue(event.target ?? "") + "，无需修改"
    default: break
    }
    guard phase == .ready, event.id == id, event.version == version else { return }
    clear()
    switch event.kind {
    case "expired":
      status = "指示已收起，可以继续提问"
    case "invalidated":
      lastGuide = nil
      status = "控件已变化，指示已收起"
    case "failed":
      plan.clear()
      lastGuide = nil
      status = "未能确认目标，已暂停 (\(event.code ?? "unknown"))"
    case "readonly": status = "当前只读，允许修改后请重新发出指令"
    case "guide", "preview": present(event)
    case "matched", "unchanged":
      plan.clear()
      lastGuide = nil
      status = "已核对，随时可以改口"
    case "interrupted": status = "动作未核实，未自动重试"
    default: break
    }
  }

  private func present(_ event: Event) {
    let preview = event.kind == "preview"
    guard let marker = event.marker, let target = event.target,
      pointer.show(marker, in: editor.window, preview: preview)
    else {
      pause("图表已移动或不可见，请重新指示")
      return
    }
    if !preview && !composing {
      lastGuide = target
      editor.onControlChange = { [weak self] in
        self?.send(Command(op: "changed", id: event.id, version: event.version))
      }
    }
    if preview {
      status = Request.preview(target) + "，随时可以改口"
    } else if event.current == true {
      status = Request.currentValue(target)
    } else {
      status = "这里可以选择「" + Request.label(target) + "」"
    }
    let delay = preview ? pace.delay : .seconds(4)
    displayTimer = Task {
      do { try await Task.sleep(for: delay) } catch { return }
      guard phase == .ready, id == event.id, version == event.version else { return }
      if !preview {
        clear()
        status = "指示已收起，可以继续提问"
        return
      }
      guard pointer.ready(in: editor.window) else {
        pause("图表已隐藏，操作取消")
        return
      }
      plan.clear()
      status = "正在修改并核对结果…"
      send(Command(op: "accept", id: id, version: version, step: event.step))
    }
  }

  var canRestart: Bool { phase == .stopped && !uncertain }
}
