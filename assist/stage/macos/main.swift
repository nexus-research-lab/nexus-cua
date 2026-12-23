// INPUT: bounded JSON lines on standard input.
// OUTPUT: one JSON reply per request on standard output.
// POS: helper process entry. It exits with its owner's pipe and opens no socket.
import AppKit

setbuf(stdout, nil)
signal(SIGPIPE, SIG_IGN)

func emit(_ reply: StageReply) {
  guard var data = try? JSONEncoder().encode(reply) else { return }
  data.append(0x0A)
  do { try FileHandle.standardOutput.write(contentsOf: data) } catch { exit(0) }
}

let app = NSApplication.shared
app.setActivationPolicy(.accessory)
let stage = MainActor.assumeIsolated { Stage(reply: emit) }

Thread.detachNewThread {
  var buffer = Data()
  var greeted = false
  while true {
    let chunk = FileHandle.standardInput.availableData
    if chunk.isEmpty { exit(0) }
    buffer.append(chunk)
    while let end = buffer.firstIndex(of: 0x0A) {
      let line = Data(buffer[buffer.startIndex..<end])
      buffer.removeSubrange(buffer.startIndex...end)
      do {
        let request = try StageRequest.decode(line)
        // The version is agreed before anything can be drawn.
        guard greeted || request.op == .hello else { exit(2) }
        greeted = true
        DispatchQueue.main.async { MainActor.assumeIsolated { stage.handle(request) } }
      } catch {
        struct Envelope: Decodable { let id: UInt64 }
        guard let id = (try? JSONDecoder().decode(Envelope.self, from: line))?.id else { exit(2) }
        emit(.init(id: id, ok: false, error: (error as? StageError ?? .invalid).rawValue))
      }
    }
    if buffer.count > StageRequest.maxLine { exit(2) }
  }
}
app.run()
