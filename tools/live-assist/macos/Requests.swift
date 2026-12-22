import Foundation

/// A small allowlist for a reproducible fixture, not a language model.
/// Unknown, negated or ambiguous phrases never fall through to a write.
enum Request: Equatable {
  case point(String)
  case select([String])
  case pause, clear, stop, unknown

  static func parse(_ text: String, lastGuide: String?) -> Request {
    guard text.utf8.count <= 512 else { return .unknown }
    let punctuation = CharacterSet(charactersIn: "，。？！,.?!、").union(.whitespacesAndNewlines)
    let phrase = text.components(separatedBy: punctuation).joined()
    // Never convert a question about an edit into an instruction to edit.
    let question = text.contains("?") || text.contains("？")
    switch phrase {
    case "停止", "停下", "结束任务": return .stop
    case "清除", "清除标注", "清除指示": return .clear
    case "等等", "暂停", "我来": return .pause
    case "怎么改图表类型", "图表类型在哪", "在哪改图表类型", "柱形图在哪", "柱状图在哪", "指一下柱形图", "柱形图在哪里": return .point("bar")
    case "图例在哪", "图例在哪里", "图例位置在哪": return .point("above")
    case _ where question: return .unknown
    case "帮我改", "帮我改成这个", "选这个": return lastGuide.map { .select([$0]) } ?? .unknown
    case "改成折线图", "换成折线图": return .select(["line"])
    case "改成柱形图", "改成柱状图", "帮我改成柱形图", "换成柱形图": return .select(["bar"])
    case "改成柱形图图例放下面", "改成柱形图图例放在下方", "改成柱形图图例放下方",
      "改成柱形图图例放在下面", "改成柱状图图例放下面", "改成柱状图图例放下方", "帮我改成柱形图图例放下面":
      return .select(["bar", "below"])
    case "图例放下方", "图例放下面", "图例放在下面": return .select(["below"])
    case "图例放上方", "图例放上面": return .select(["above"])
    case "等等图例放右边", "等等改到右边", "图例放右边", "图例放右侧", "图例放在右边", "图例改到右边", "改到右边", "改放右边", "保留柱形图图例放右边":
      return .select(["right"])
    default: return .unknown
    }
  }

  static func label(_ key: String) -> String {
    switch key {
    case "line": return "折线图"
    case "bar": return "柱形图"
    case "above": return "图例在上方"
    case "below": return "图例在下方"
    case "right": return "图例在右侧"
    default: return "未知选项"
    }
  }
}

enum Pace: String, CaseIterable {
  case slow = "慢速"
  case normal = "标准"
  case fast = "快速"

  var delay: Duration {
    switch self {
    case .slow: return .milliseconds(3200)
    case .normal: return .milliseconds(1650)
    case .fast: return .milliseconds(550)
    }
  }
}
