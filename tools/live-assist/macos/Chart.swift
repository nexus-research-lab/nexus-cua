import AppKit
import SwiftUI

/// A real AppKit editing surface. Only the radio actions update the chart.
/// No SDK calls, command parser or automation state live in this view.
@MainActor
final class ChartEditor: NSObject, ObservableObject {
  @Published private(set) var style = "line"
  @Published private(set) var legend = "above"
  var onControlChange: (() -> Void)?
  private(set) var edits = 0
  private(set) var controls: [String: NSButton] = [:]
  let window = NSWindow(
    contentRect: NSRect(x: 0, y: 0, width: 824, height: 416),
    styleMask: [.titled, .closable, .miniaturizable],
    backing: .buffered, defer: false)

  override init() {
    super.init()
    window.title = "Nexus Chart Lab"
    window.isReleasedWhenClosed = false
    window.backgroundColor = .windowBackgroundColor
    let content = NSView(frame: NSRect(x: 0, y: 0, width: 824, height: 416))
    let chart = NSHostingView(rootView: SalesChart(editor: self))
    chart.frame = NSRect(x: 20, y: 20, width: 578, height: 376)
    content.addSubview(chart)
    content.addSubview(
      group(
        "图表类型", choices: [("line", "折线图"), ("bar", "柱形图")],
        action: #selector(changeStyle), y: 256))
    content.addSubview(
      group(
        "图例位置", choices: [("above", "图例在上方"), ("below", "图例在下方"), ("right", "图例在右侧")],
        action: #selector(changeLegend), y: 66))
    window.contentView = content
  }

  private func group(_ title: String, choices: [(String, String)], action: Selector, y: CGFloat)
    -> NSView
  {
    let container = NSView(frame: NSRect(x: 626, y: y, width: 182, height: 132))
    let heading = NSTextField(labelWithString: title)
    heading.font = .systemFont(ofSize: 14, weight: .semibold)
    heading.frame = NSRect(x: 0, y: 109, width: 168, height: 21)
    container.addSubview(heading)
    for (index, pair) in choices.enumerated() {
      let (key, label) = pair
      let button = NSButton(radioButtonWithTitle: label, target: self, action: action)
      button.identifier = NSUserInterfaceItemIdentifier(key)
      button.font = .systemFont(ofSize: 14)
      button.frame = NSRect(x: 0, y: 71 - 35 * index, width: 142, height: 23)
      button.state = index == 0 ? .on : .off
      button.postsFrameChangedNotifications = true
      NotificationCenter.default.addObserver(
        self, selector: #selector(controlMoved(_:)),
        name: NSView.frameDidChangeNotification, object: button)
      controls[key] = button
      container.addSubview(button)
    }
    return container
  }

  @objc private func controlMoved(_ notification: Notification) {
    onControlChange?()
  }

  @objc private func changeStyle(_ button: NSButton) {
    guard let value = button.identifier?.rawValue else { return }
    style = value
    edits += 1
    onControlChange?()
  }

  @objc private func changeLegend(_ button: NSButton) {
    guard let value = button.identifier?.rawValue else { return }
    legend = value
    edits += 1
    onControlChange?()
  }
}

private struct SalesChart: View {
  @ObservedObject var editor: ChartEditor
  private let series: [[Double]] = [[25, 38, 34, 53, 56, 71], [18, 24, 20, 33, 39, 48]]
  private let inks = [
    Color(red: 0.16, green: 0.39, blue: 0.91), Color(red: 0.10, green: 0.64, blue: 0.55),
  ]

  var body: some View {
    VStack(alignment: .leading, spacing: 16) {
      HStack(alignment: .firstTextBaseline) {
        Text("上半年销售额").font(.system(size: 23, weight: .semibold))
        Spacer()
        Text("示例数据 · 万元").foregroundStyle(.secondary)
      }
      if editor.legend == "above" { legend }
      HStack(spacing: 16) {
        plot
        if editor.legend == "right" { legend.fixedSize() }
      }
      if editor.legend == "below" { legend }
    }
    .padding(26)
    .background(Color(nsColor: .textBackgroundColor), in: RoundedRectangle(cornerRadius: 18))
    .accessibilityElement(children: .ignore)
    .accessibilityLabel("上半年销售额示例图表")
  }

  private var legend: some View {
    let layout =
      editor.legend == "right"
      ? AnyLayout(VStackLayout(alignment: .leading, spacing: 12))
      : AnyLayout(HStackLayout(spacing: 18))
    return layout {
      ForEach(0..<2) { i in
        HStack(spacing: 6) {
          Circle().fill(inks[i]).frame(width: 9, height: 9)
          Text(i == 0 ? "线上" : "门店").font(.system(size: 13))
        }
      }
    }
  }

  private var plot: some View {
    Canvas { context, size in
      let h = size.height - 32
      let dx = (size.width - 30) / 6
      for i in 0...4 {
        let y = 10 + h * CGFloat(i) / 4
        var grid = Path()
        grid.move(to: CGPoint(x: 28, y: y))
        grid.addLine(to: CGPoint(x: size.width, y: y))
        context.stroke(grid, with: .color(.secondary.opacity(0.18)), lineWidth: 1)
        context.draw(
          Text("\(80 - 20 * i)").font(.caption).foregroundStyle(.secondary), at: CGPoint(x: 9, y: y)
        )
      }
      for i in 0..<6 {
        let x = 30 + (CGFloat(i) + 0.5) * dx
        context.draw(
          Text("\(i+1)月").font(.caption).foregroundStyle(.secondary),
          at: CGPoint(x: x, y: size.height - 6))
      }
      for (index, values) in series.enumerated() {
        var path = Path()
        let ink = GraphicsContext.Shading.color(inks[index])
        for (i, value) in values.enumerated() {
          let x = 30 + (CGFloat(i) + 0.5) * dx
          let height = h * value / 80
          let y = 10 + h - height
          if editor.style == "bar" {
            let bar = CGRect(
              x: x + (index == 0 ? -0.29 : 0.02) * dx, y: y, width: dx * 0.27, height: height)
            context.fill(Path(roundedRect: bar, cornerRadius: 4), with: ink)
          } else {
            let point = CGPoint(x: x, y: y)
            if i == 0 { path.move(to: point) } else { path.addLine(to: point) }
            context.fill(
              Path(ellipseIn: CGRect(x: x - 4, y: y - 4, width: 8, height: 8)), with: ink)
          }
        }
        context.stroke(path, with: ink, lineWidth: 2.5)
      }
    }
  }
}
