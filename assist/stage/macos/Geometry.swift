// INPUT: points in top-left logical coordinates and front-to-back window bounds.
// OUTPUT: pointer paths, AppKit coordinates and whether a mark still belongs on screen.
// POS: pure math shared by the stage and its offline checks.
import CoreGraphics
import Foundation

struct StageWindow { let pid: Int32; let bounds: CGRect }

enum Geometry {
  /// Longer trips take longer, but no trip delays the action it announces much.
  static func duration(from: CGPoint, to: CGPoint) -> Double {
    let distance = hypot(to.x - from.x, to.y - from.y)
    return distance < 2 ? 0 : min(0.42, 0.14 + distance / 4_200)
  }

  /// A gentle bow reads as a hand movement and keeps start and end visible.
  static func path(from: CGPoint, to: CGPoint) -> CGPath {
    let dx = to.x - from.x, dy = to.y - from.y
    let distance = max(hypot(dx, dy), 0.001)
    let bow = min(60, distance * 0.12) * (dx >= 0 ? 1 : -1)
    let middle = CGPoint(x: (from.x + to.x) / 2 + dy / distance * bow, y: (from.y + to.y) / 2 - dx / distance * bow)
    let path = CGMutablePath()
    path.move(to: from)
    path.addQuadCurve(to: to, control: middle)
    return path
  }

  /// AppKit measures from the bottom of the primary display.
  static func appKit(_ point: CGPoint, primaryHeight: CGFloat) -> CGPoint {
    CGPoint(x: point.x, y: primaryHeight - point.y)
  }

  static func appKit(_ rect: CGRect, primaryHeight: CGFloat) -> CGRect {
    CGRect(x: rect.minX, y: primaryHeight - rect.maxY, width: rect.width, height: rect.height)
  }

  /// The marked spot must still belong to its unmoved, uncovered window.
  static func current(_ mark: CGRect, in window: CGRect, windows: [StageWindow], ignoring pid: Int32) -> Bool {
    let center = CGPoint(x: mark.midX, y: mark.midY)
    guard let top = windows.first(where: { $0.pid != pid && $0.bounds.contains(center) })?.bounds else { return false }
    return abs(top.minX - window.minX) <= 2 && abs(top.minY - window.minY) <= 2 &&
      abs(top.width - window.width) <= 2 && abs(top.height - window.height) <= 2
  }
}
