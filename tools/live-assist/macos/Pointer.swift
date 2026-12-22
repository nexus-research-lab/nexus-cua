import AppKit

/// Separate child panel. The highlight neither activates the app nor sends a
/// synthetic move event. Never place a marker over another application's UI.
@MainActor
final class Pointer: GuidanceSurface {
  private let panel = NSPanel(
    contentRect: .zero, styleMask: [.borderless, .nonactivatingPanel],
    backing: .buffered, defer: false)
  private(set) var lastBox: NSRect?
  private var frameAtPresentation: NSRect?

  func ready(in owner: NSWindow) -> Bool {
    panel.isVisible && passive && panel.parent === owner && lastBox != nil
      && owner.isVisible && !owner.isMiniaturized && owner.isOnActiveSpace
      && owner.frame == frameAtPresentation && owner.occlusionState.contains(.visible)
      && NSApp.isActive
  }
  var passive: Bool { panel.ignoresMouseEvents && !panel.isKeyWindow }

  init() {
    panel.backgroundColor = .clear
    panel.isOpaque = false
    panel.hasShadow = false
    panel.ignoresMouseEvents = true
    panel.hidesOnDeactivate = true
    panel.sharingType = .none
    panel.isReleasedWhenClosed = false
  }

  func clear() {
    panel.parent?.removeChildWindow(panel)
    panel.orderOut(nil)
    lastBox = nil
    frameAtPresentation = nil
  }

  func show(_ marker: Marker, in owner: NSWindow, preview: Bool) -> Bool {
    clear()
    guard let primary = NSScreen.screens.first, owner.isVisible, !owner.isMiniaturized,
      owner.isOnActiveSpace, owner.occlusionState.contains(.visible)
    else { return false }
    let box = marker.control.frame(primaryTop: primary.frame.maxY)
    let expected = marker.window.frame(primaryTop: primary.frame.maxY)
    guard abs(owner.frame.minX - expected.minX) < 1, abs(owner.frame.minY - expected.minY) < 1,
      abs(owner.frame.width - expected.width) < 1, abs(owner.frame.height - expected.height) < 1,
      box.width > 0, box.height > 0, owner.frame.contains(box),
      NSScreen.screens.contains(where: { $0.frame.contains(box) })
    else { return false }
    let frame = box.insetBy(dx: -14, dy: -12).union(
      NSRect(x: box.maxX - 6, y: box.minY - 32, width: 38, height: 40))
    panel.setFrame(frame, display: false)
    let ink = preview ? NSColor.systemOrange : NSColor.systemBlue
    let outline = NSView(frame: NSRect(origin: .zero, size: frame.size))
    let ring = NSView(frame: box.offsetBy(dx: -frame.minX, dy: -frame.minY).insetBy(dx: -7, dy: -5))
    ring.wantsLayer = true
    ring.layer?.cornerRadius = 10
    ring.layer?.borderWidth = 2
    ring.layer?.borderColor = ink.cgColor
    ring.layer?.backgroundColor = ink.withAlphaComponent(0.10).cgColor
    outline.addSubview(ring)
    let cursor = NSImageView(frame: NSRect(x: frame.width - 37, y: 1, width: 32, height: 32))
    cursor.image = NSImage(systemSymbolName: "cursorarrow", accessibilityDescription: nil)
    cursor.imageScaling = .scaleProportionallyUpOrDown
    cursor.contentTintColor = ink
    cursor.wantsLayer = true
    cursor.layer?.shadowColor = NSColor.white.cgColor
    cursor.layer?.shadowOpacity = 1
    cursor.layer?.shadowRadius = 2
    cursor.layer?.shadowOffset = .zero
    outline.addSubview(cursor)
    panel.contentView = outline
    owner.addChildWindow(panel, ordered: .above)
    panel.orderFront(nil)
    panel.displayIfNeeded()
    lastBox = box
    frameAtPresentation = owner.frame
    return ready(in: owner)
  }
}
