// INPUT: validated requests, displays and front-to-back window bounds.
// OUTPUT: a click-through agent pointer and annotations above every app.
// POS: display only. It reads no content, needs no desktop permission and sends no input.
import AppKit

@MainActor
private final class Canvas {
  let panel: NSPanel
  let frame: NSRect
  let root = CALayer()
  let pointer = pointerLayer()
  let bubble = CALayer()

  init(screen: NSScreen, capturable: Bool) {
    frame = screen.frame
    panel = NSPanel(contentRect: frame, styleMask: [.borderless, .nonactivatingPanel], backing: .buffered, defer: false)
    panel.setFrame(frame, display: false)
    panel.level = .screenSaver
    panel.backgroundColor = .clear
    panel.isOpaque = false
    panel.hasShadow = false
    panel.ignoresMouseEvents = true
    panel.hidesOnDeactivate = false
    panel.isReleasedWhenClosed = false
    panel.sharingType = capturable ? .readOnly : .none
    panel.collectionBehavior = [.canJoinAllSpaces, .stationary, .fullScreenAuxiliary, .ignoresCycle]
    let view = NSView(frame: NSRect(origin: .zero, size: frame.size))
    view.layer = root
    view.wantsLayer = true
    view.setAccessibilityElement(false)
    panel.contentView = view
    pointer.opacity = 0
    pointer.zPosition = 10
    bubble.opacity = 0
    bubble.zPosition = 9
    root.addSublayer(bubble)
    root.addSublayer(pointer)
  }

  func local(_ point: CGPoint) -> CGPoint { CGPoint(x: point.x - frame.minX, y: point.y - frame.minY) }
}

@MainActor
final class Stage {
  private struct Mark { let rect: CGRect; let window: CGRect?; let expires: ContinuousClock.Instant; let layers: [CALayer] }

  private var canvases: [Canvas] = []
  private var capturable = false
  private var marks: [String: Mark] = [:]
  private var order: [String] = []
  private var position: CGPoint?
  private var pointerExpires: ContinuousClock.Instant?
  private var arrival: (id: UInt64, task: Task<Void, Never>)?
  private var watch: Task<Void, Never>?
  private var monitor: Any?
  private let reply: (StageReply) -> Void

  init(reply: @escaping (StageReply) -> Void) {
    self.reply = reply
    NotificationCenter.default.addObserver(forName: NSApplication.didChangeScreenParametersNotification,
                                           object: nil, queue: .main) { [weak self] _ in
      Task { @MainActor in self?.reset() }
    }
  }

  func handle(_ request: StageRequest) {
    do {
      switch request.op {
      case .hello:
        capturable = request.capturable ?? false
        reset()
        reply(.init(id: request.id, ok: true, version: StageRequest.version))
      case .cursor: move(request)
      case .draw:
        try draw(request)
        reply(.init(id: request.id, ok: true))
      case .clear:
        if let key = request.key { remove(key) } else { clear() }
        reply(.init(id: request.id, ok: true))
      }
    } catch {
      reply(.init(id: request.id, ok: false, error: (error as? StageError ?? .invalid).rawValue))
    }
  }

  // MARK: Pointer

  private func move(_ request: StageRequest) {
    supersede()
    show()
    let target = appKit(CGPoint(x: request.x!, y: request.y!))
    let visible = pointerExpires != nil
    // A first appearance starts beside the target instead of crossing the desktop.
    let start = visible ? position! : CGPoint(x: target.x - 90, y: target.y + 60)
    let calm = NSWorkspace.shared.accessibilityDisplayShouldReduceMotion
    let seconds = calm ? 0 : request.duration_ms.map { Double($0) / 1_000 } ?? Geometry.duration(from: start, to: target)
    position = target
    pointerExpires = .now + .milliseconds(request.ttl_ms ?? 6_000)
    for canvas in canvases {
      let from = canvas.local(start), to = canvas.local(target)
      let chip = request.text.flatMap { $0.isEmpty ? nil : caption($0) }
      transaction {
        canvas.pointer.position = to
        canvas.pointer.opacity = 1
        canvas.pointer.transform = request.held == true ? CATransform3DMakeScale(0.86, 0.86, 1) : CATransform3DIdentity
        canvas.bubble.sublayers?.forEach { $0.removeFromSuperlayer() }
        if let chip {
          chip.anchorPoint = CGPoint(x: 0, y: 1)
          chip.position = CGPoint(x: 18, y: -20)
          canvas.bubble.addSublayer(chip)
        }
        canvas.bubble.position = to
        canvas.bubble.opacity = chip == nil ? 0 : 1
      }
      if seconds > 0 {
        let flight = CAKeyframeAnimation(keyPath: "position")
        flight.path = Geometry.path(from: from, to: to)
        flight.duration = seconds
        flight.timingFunction = CAMediaTimingFunction(controlPoints: 0.35, 0, 0.15, 1)
        canvas.pointer.add(flight, forKey: "flight")
        canvas.bubble.add(flight, forKey: "flight")
      }
      if !visible {
        let fade = CABasicAnimation(keyPath: "opacity")
        fade.fromValue = 0
        fade.duration = 0.12
        canvas.pointer.add(fade, forKey: "fade")
      }
    }
    // The reply marks arrival, so the host can act exactly when the pointer lands.
    let id = request.id, press = request.press ?? 0
    arrival = (id, Task { [weak self] in
      if seconds > 0 { do { try await Task.sleep(for: .milliseconds(Int(seconds * 1_000))) } catch { return } }
      guard let self, self.arrival?.id == id else { return }
      self.arrival = nil
      if press > 0 { self.ripple(at: target, count: press) }
      self.reply(.init(id: id, ok: true))
    })
    keepWatch()
  }

  private func supersede() {
    guard let arrival else { return }
    arrival.task.cancel()
    self.arrival = nil
    reply(.init(id: arrival.id, ok: false, error: StageError.superseded.rawValue))
  }

  private func ripple(at point: CGPoint, count: Int) {
    for canvas in canvases {
      for index in 0..<count {
        let ring = rippleLayer(at: canvas.local(point))
        canvas.root.addSublayer(ring)
        let grow = CABasicAnimation(keyPath: "transform.scale")
        grow.fromValue = 0.3
        grow.toValue = 1.5
        let fade = CAKeyframeAnimation(keyPath: "opacity")
        fade.values = [0.95, 0]
        let group = CAAnimationGroup()
        group.animations = [grow, fade]
        group.duration = 0.42
        group.beginTime = CACurrentMediaTime() + Double(index) * 0.12
        ring.add(group, forKey: "press")
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.6 + Double(index) * 0.12) { ring.removeFromSuperlayer() }
      }
      let dip = CAKeyframeAnimation(keyPath: "transform.scale")
      dip.values = [1, 0.8, 1]
      dip.duration = 0.18
      canvas.pointer.add(dip, forKey: "dip")
    }
  }

  // MARK: Annotations

  private func draw(_ request: StageRequest) throws {
    let key = request.key!, rect = request.rect!.rect, window = request.window?.rect
    if let window, !Geometry.current(rect, in: window, windows: Self.windows(), ignoring: getpid()) {
      remove(key)
      throw StageError.hidden
    }
    guard marks[key] != nil || marks.count < StageRequest.maxMarks else { throw StageError.limit }
    remove(key)
    show()
    let box = appKit(rect)
    var layers: [CALayer] = []
    for canvas in canvases where canvas.frame.intersects(box) {
      let local = CGRect(origin: canvas.local(box.origin), size: box.size)
      let layer = markLayer(request.shape!, box: local, text: request.text, canvas: canvas.frame)
      let fade = CABasicAnimation(keyPath: "opacity")
      fade.fromValue = 0
      fade.duration = 0.16
      layer.add(fade, forKey: "appear")
      canvas.root.addSublayer(layer)
      layers.append(layer)
    }
    guard !layers.isEmpty else { throw StageError.hidden }
    marks[key] = Mark(rect: rect, window: window, expires: .now + .milliseconds(request.ttl_ms ?? 8_000), layers: layers)
    keepWatch()
  }

  private func remove(_ key: String) {
    marks.removeValue(forKey: key)?.layers.forEach { $0.removeFromSuperlayer() }
    hideIfIdle()
  }

  private func clear() {
    supersede()
    marks.values.forEach { $0.layers.forEach { $0.removeFromSuperlayer() } }
    marks.removeAll()
    hidePointer()
    hideIfIdle()
  }

  private func hidePointer() {
    pointerExpires = nil
    position = nil
    transaction { canvases.forEach { $0.pointer.opacity = 0; $0.bubble.opacity = 0 } }
  }

  // MARK: Lifetime

  /// Runs only while something is visible.
  private func keepWatch() {
    if monitor == nil {
      // Clicking or scrolling can change content without moving the window.
      monitor = NSEvent.addGlobalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown, .scrollWheel]) { [weak self] _ in
        Task { @MainActor in self?.dropBound() }
      }
    }
    guard watch == nil else { return }
    watch = Task { [weak self] in
      while !Task.isCancelled {
        do { try await Task.sleep(for: .milliseconds(150)) } catch { return }
        guard let self else { return }
        self.sweep()
      }
    }
  }

  private func sweep() {
    let now = ContinuousClock.now
    let windows = marks.values.contains { $0.window != nil } ? Self.windows() : []
    for (key, mark) in marks {
      let gone = mark.window.map { !Geometry.current(mark.rect, in: $0, windows: windows, ignoring: getpid()) } ?? false
      if gone || now >= mark.expires { remove(key) }
    }
    if let pointerExpires, now >= pointerExpires, arrival == nil { hidePointer(); hideIfIdle() }
  }

  private func dropBound() {
    for (key, mark) in marks where mark.window != nil { remove(key) }
  }

  private func show() {
    if canvases.isEmpty { canvases = NSScreen.screens.map { Canvas(screen: $0, capturable: capturable) } }
    canvases.forEach { $0.panel.orderFrontRegardless() }
  }

  private func hideIfIdle() {
    guard marks.isEmpty, pointerExpires == nil else { return }
    watch?.cancel()
    watch = nil
    if let monitor { NSEvent.removeMonitor(monitor) }
    monitor = nil
    canvases.forEach { $0.panel.orderOut(nil) }
  }

  /// Displays changed, so every stored coordinate is suspect.
  private func reset() {
    clear()
    canvases.forEach { $0.panel.close() }
    canvases = []
  }

  private func appKit(_ point: CGPoint) -> CGPoint {
    Geometry.appKit(point, primaryHeight: NSScreen.screens.first?.frame.height ?? 0)
  }

  private func appKit(_ rect: CGRect) -> CGRect {
    Geometry.appKit(rect, primaryHeight: NSScreen.screens.first?.frame.height ?? 0)
  }

  private func transaction(_ change: () -> Void) {
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    change()
    CATransaction.commit()
  }

  /// Bounds need no screen recording permission. Titles are never read.
  private static func windows() -> [StageWindow] {
    let list = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID)
      as? [[String: Any]] ?? []
    return list.compactMap { info in
      guard info[kCGWindowLayer as String] as? Int == 0, let pid = info[kCGWindowOwnerPID as String] as? Int32,
            let value = info[kCGWindowBounds as String] as? NSDictionary,
            let bounds = CGRect(dictionaryRepresentation: value) else { return nil }
      return StageWindow(pid: pid, bounds: bounds)
    }
  }
}
