import AppKit
import Darwin

struct Command: Encodable {
  var op: String
  var id: Int
  var version = 0
  var step = 0
  var final = false
  var edit = false
  var targets: [String] = []
}

struct ScreenBox: Decodable {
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
  let unresolved: Bool?
}

/// Only fixed target keys, revision numbers and transient marker geometry
/// cross the private pipes. Each worker owns exactly one sidecar grant.
@MainActor
final class Bridge {
  private let process = Process()
  private let input = Pipe()
  private let output = Pipe()
  private var reader: Task<Void, Never>?
  private var closed = false

  func start(edit: Bool, receive: @escaping (Event) -> Void, lost: @escaping () -> Void) throws {
    guard let dir = Bundle.main.executableURL?.deletingLastPathComponent() else {
      throw CocoaError(.fileNoSuchFile)
    }
    process.executableURL = dir.appendingPathComponent("live-chart-helper")
    process.arguments = edit ? ["--allow-chart-selection"] : []
    process.standardInput = input
    process.standardOutput = output
    // The UI must always be able to interrupt. A full pipe closes the
    // stream instead of blocking AppKit or queueing a late acceptance.
    let fd = input.fileHandleForWriting.fileDescriptor
    let flags = fcntl(fd, F_GETFL)
    guard flags >= 0, fcntl(fd, F_SETFL, flags | O_NONBLOCK) == 0 else {
      throw CocoaError(.fileWriteUnknown)
    }
    try process.run()
    reader = Task { [weak self, file = output.fileHandleForReading] in
      // Bound each line and process it before reading the next event.
      var line = Data()
      do {
        for try await byte in file.bytes {
          if byte == 10 {
            let event = try JSONDecoder().decode(Event.self, from: line)
            line.removeAll(keepingCapacity: true)
            guard let self, !self.closed else { return }
            if ["stopped", "unconfirmed"].contains(event.kind) { self.finish() }
            receive(event)
            if self.closed { return }
          } else {
            if line.count >= 2048 { break }
            line.append(byte)
          }
        }
      } catch {}
      if let self, !self.closed {
        self.finish()
        lost()
      }
    }
  }

  func send(_ command: Command) -> Bool {
    guard !closed else { return false }
    do {
      var data = try JSONEncoder().encode(command)
      data.append(10)
      guard data.count <= PIPE_BUF else { throw CocoaError(.fileWriteUnknown) }
      let sent = data.withUnsafeBytes { bytes in
        Darwin.write(input.fileHandleForWriting.fileDescriptor, bytes.baseAddress, bytes.count)
      }
      guard sent == data.count else { throw CocoaError(.fileWriteUnknown) }
      return true
    } catch {
      finish()
      return false
    }
  }

  func finish() {
    guard !closed else { return }
    closed = true
    try? input.fileHandleForWriting.close()
    reader?.cancel()
    reader = nil
  }
}
