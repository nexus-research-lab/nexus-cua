import AppKit

struct Command: Encodable {
  var op: String
  var id: Int
  var version = 0
  var step = 0
  var final = false
  var edit = false
  var targets: [String] = []
  var query: String?
}

struct ScreenBox: Codable {
  let x, y, width, height: Double

  // Core Graphics and AppKit use the same logical points, but their
  // vertical axes differ. The first screen anchors both coordinate systems.
  func frame(primaryTop: CGFloat) -> NSRect {
    NSRect(x: x, y: primaryTop - y - height, width: width, height: height)
  }
}

struct Marker: Decodable {
  let window, control: ScreenBox
}

struct Event: Decodable {
  let id, version, step: Int
  let kind: String
  let code, target: String?
  let marker: Marker?
  let current, unverified, unresolved: Bool?
}
