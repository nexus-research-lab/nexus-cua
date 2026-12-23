// INPUT: one JSON line from the process that owns the pipe.
// OUTPUT: a validated drawing request in top-left logical screen points.
// POS: nexus.assist.stage.v1 contract. It carries no element refs, sessions or actions.
import CoreGraphics
import Foundation

enum StageError: String, Error { case invalid, unsupported, limit, hidden, superseded }

struct StageRect: Codable, Equatable {
  let x, y, width, height: Double
  var rect: CGRect { CGRect(x: x, y: y, width: width, height: height) }
  var valid: Bool {
    [x, y, width, height].allSatisfy { $0.isFinite && abs($0) <= 100_000 } && width > 0 && height > 0
  }
}

struct StageRequest: Decodable {
  static let version = 1
  static let maxLine = 16_384
  static let maxMarks = 24
  static let maxText = 160

  enum Operation: String, Decodable { case hello, cursor, draw, clear }
  enum Shape: String, Decodable { case ring, box, spotlight, arrow, label }

  let id: UInt64
  let op: Operation
  // hello
  let version: Int?
  let capturable: Bool?
  // cursor
  let x, y: Double?
  let duration_ms: Int?
  let press: Int?
  let held: Bool?
  // draw
  let key: String?
  let shape: Shape?
  let rect: StageRect?
  let window: StageRect?
  // shared
  let text: String?
  let ttl_ms: Int?

  static func decode(_ line: Data) throws -> StageRequest {
    guard line.count <= maxLine else { throw StageError.limit }
    let value: StageRequest
    do { value = try JSONDecoder().decode(StageRequest.self, from: line) } catch { throw StageError.invalid }
    try value.validate()
    return value
  }

  private func validate() throws {
    guard (text?.count ?? 0) <= Self.maxText, (key?.utf8.count ?? 0) <= 512,
          ttl_ms.map({ (1...60_000).contains($0) }) ?? true else { throw StageError.limit }
    switch op {
    case .hello:
      guard version == Self.version else { throw StageError.unsupported }
    case .cursor:
      guard let x, let y, x.isFinite, y.isFinite, abs(x) <= 100_000, abs(y) <= 100_000,
            duration_ms.map({ (0...2_000).contains($0) }) ?? true,
            press.map({ (0...3).contains($0) }) ?? true else { throw StageError.invalid }
    case .draw:
      guard let key, !key.isEmpty, shape != nil, let rect, rect.valid, window?.valid ?? true else {
        throw StageError.invalid
      }
      if shape == .label, text?.isEmpty ?? true { throw StageError.invalid }
      if let window, !window.rect.insetBy(dx: -1, dy: -1).contains(rect.rect) { throw StageError.invalid }
    case .clear: break
    }
  }
}

struct StageReply: Encodable {
  let id: UInt64
  let ok: Bool
  var version: Int?
  var error: String?
}
