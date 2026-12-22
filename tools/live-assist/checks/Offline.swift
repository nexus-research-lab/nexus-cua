import Foundation

/// No NSApplication, microphone, permission prompt, sidecar or real desktop.
@main
enum Offline {
  static func main() throws {
    let cases: [(String, String?, Request)] = [
      ("不要改成柱形图", nil, .unknown), ("改成柱形图？", nil, .unknown),
      ("图例放右边或下面", "right", .unknown), ("帮我改成这个", nil, .unknown),
      ("柱形图在哪？", nil, .point("bar")), ("帮我改成这个", "bar", .select(["bar"])),
      ("改成柱形图，图例放下面。", nil, .select(["bar", "below"])),
      ("等等，图例放右边", nil, .select(["right"])), ("等等", nil, .pause),
      ("停止", nil, .stop), ("清除标注", nil, .clear),
      ("改成柱形图" + String(repeating: " ", count: 520) + "不要", nil, .unknown),
    ]
    for (text, prior, expected) in cases {
      precondition(Request.parse(text, lastGuide: prior) == expected)
    }
    let json =
      #"{"id":1,"version":3,"step":1,"kind":"preview","target":"right","marker":{"window":{"x":-930,"y":-110,"width":300,"height":600},"control":{"x":-900,"y":-100,"width":90,"height":30}}}"#
    let event = try JSONDecoder().decode(Event.self, from: Data(json.utf8))
    let box = event.marker!.control.frame(primaryTop: 800)
    precondition(box.minX == -900 && box.minY == 870 && box.maxY == 900)
    let ack = Command(op: "accept", id: event.id, version: event.version, step: event.step)
    let data = try JSONEncoder().encode(ack)
    let fields = try JSONSerialization.jsonObject(with: data) as! [String: Any]
    precondition(
      fields["id"] as? Int == 1 && fields["version"] as? Int == 3 && fields["step"] as? Int == 1)
    precondition(data.count < 512 && fields["marker"] == nil && fields["text"] == nil)
    print("live-chart offline PASS phrases=\(cases.count) coordinates=true acknowledgement=true")
  }
}
