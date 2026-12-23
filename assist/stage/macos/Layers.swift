// INPUT: AppKit rectangles and short captions.
// OUTPUT: Core Animation layers for the agent pointer and annotations.
// POS: visual vocabulary. No window, timing or protocol state.
import AppKit

enum Ink {
  static let main = NSColor(srgbRed: 0.36, green: 0.33, blue: 0.95, alpha: 1)
  static let soft = main.withAlphaComponent(0.12)
}

func caption(_ text: String) -> CALayer {
  let font = NSFont.systemFont(ofSize: 12.5, weight: .medium)
  let string = NSAttributedString(string: text, attributes: [.font: font, .foregroundColor: NSColor.white])
  let fit = string.boundingRect(with: NSSize(width: 280, height: 200), options: [.usesLineFragmentOrigin, .usesFontLeading])
  let size = NSSize(width: ceil(fit.width) + 20, height: ceil(fit.height) + 11)
  let back = CALayer()
  back.bounds = CGRect(origin: .zero, size: size)
  back.backgroundColor = Ink.main.cgColor
  back.cornerRadius = min(12, size.height / 2)
  back.shadowOpacity = 0.22
  back.shadowRadius = 5
  back.shadowOffset = CGSize(width: 0, height: -2)
  let label = CATextLayer()
  label.string = string
  label.isWrapped = true
  label.contentsScale = NSScreen.screens.map(\.backingScaleFactor).max() ?? 2
  label.frame = CGRect(x: 10, y: 5, width: size.width - 20, height: size.height - 11)
  back.addSublayer(label)
  return back
}

/// The tip sits at the layer's position, so callers place it on the target.
func pointerLayer() -> CAShapeLayer {
  let path = CGMutablePath()
  path.addLines(between: [
    CGPoint(x: 0, y: 24), CGPoint(x: 0, y: 3.5), CGPoint(x: 5.2, y: 8.2), CGPoint(x: 8.6, y: 0.6),
    CGPoint(x: 12.4, y: 2.3), CGPoint(x: 9, y: 9.7), CGPoint(x: 16.2, y: 10.1),
  ])
  path.closeSubpath()
  let layer = CAShapeLayer()
  layer.bounds = CGRect(x: 0, y: 0, width: 17, height: 24)
  layer.anchorPoint = CGPoint(x: 0, y: 1)
  layer.path = path
  layer.fillColor = Ink.main.cgColor
  layer.strokeColor = NSColor.white.cgColor
  layer.lineWidth = 1.8
  layer.lineJoin = .round
  layer.shadowOpacity = 0.35
  layer.shadowRadius = 4
  layer.shadowOffset = CGSize(width: 0, height: -2)
  return layer
}

func rippleLayer(at point: CGPoint) -> CAShapeLayer {
  let layer = CAShapeLayer()
  layer.path = CGPath(ellipseIn: CGRect(x: -15, y: -15, width: 30, height: 30), transform: nil)
  layer.position = point
  layer.fillColor = Ink.soft.cgColor
  layer.strokeColor = Ink.main.cgColor
  layer.lineWidth = 2.5
  layer.opacity = 0
  return layer
}

/// `box` is in the canvas's own coordinates, measured from the bottom left.
func markLayer(_ shape: StageRequest.Shape, box: CGRect, text: String?, canvas: CGRect) -> CALayer {
  let group = CALayer()
  group.frame = CGRect(origin: .zero, size: canvas.size)
  let line = CAShapeLayer()
  line.lineWidth = 3
  line.lineJoin = .round
  line.lineCap = .round
  line.strokeColor = Ink.main.cgColor
  line.fillColor = Ink.soft.cgColor
  var anchor = box
  switch shape {
  case .ring:
    anchor = box.insetBy(dx: -max(8, box.width * 0.12), dy: -max(8, box.height * 0.18))
    line.path = CGPath(ellipseIn: anchor, transform: nil)
  case .box:
    anchor = box.insetBy(dx: -6, dy: -6)
    let radius = min(9, anchor.width / 2, anchor.height / 2)
    line.path = CGPath(roundedRect: anchor, cornerWidth: radius, cornerHeight: radius, transform: nil)
  case .spotlight:
    anchor = box.insetBy(dx: -8, dy: -8)
    let radius = min(12, anchor.width / 2, anchor.height / 2)
    let path = CGMutablePath()
    path.addRect(group.bounds)
    path.addRoundedRect(in: anchor, cornerWidth: radius, cornerHeight: radius)
    line.path = path
    line.fillRule = .evenOdd
    line.fillColor = NSColor.black.withAlphaComponent(0.42).cgColor
    line.strokeColor = nil
  case .arrow:
    // Come from whichever side has room, so the arrow never covers the target.
    let left = box.minX > 96, up: CGFloat = box.maxY + 80 < canvas.height ? 1 : -1
    let tip = CGPoint(x: left ? box.minX - 4 : box.maxX + 4, y: up > 0 ? box.maxY + 4 : box.minY - 4)
    let side: CGFloat = left ? -1 : 1
    let tail = CGPoint(x: tip.x + side * 62, y: tip.y + up * 52)
    let path = CGMutablePath()
    path.move(to: tail)
    path.addQuadCurve(to: tip, control: CGPoint(x: tip.x + side * 16, y: tail.y))
    path.move(to: CGPoint(x: tip.x + side * 15, y: tip.y + up * 5))
    path.addLine(to: tip)
    path.addLine(to: CGPoint(x: tip.x + side * 2, y: tip.y + up * 16))
    line.path = path
    line.fillColor = nil
    line.lineWidth = 4
    anchor = CGRect(x: min(tip.x, tail.x), y: min(tip.y, tail.y), width: 62, height: 52)
  case .label: line.path = nil
  }
  group.addSublayer(line)
  if let text, !text.isEmpty {
    let chip = caption(text)
    let size = chip.bounds.size
    var y = anchor.maxY + size.height / 2 + 8
    if y + size.height / 2 > canvas.height { y = anchor.minY - size.height / 2 - 8 }
    let x = min(max(anchor.midX, size.width / 2 + 6), canvas.width - size.width / 2 - 6)
    chip.position = CGPoint(x: x, y: max(size.height / 2 + 4, y))
    group.addSublayer(chip)
  }
  return group
}
