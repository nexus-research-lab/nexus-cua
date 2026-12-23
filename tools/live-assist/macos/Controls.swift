import SwiftUI

struct Controls: View {
  @ObservedObject var assistant: Assistant

  var body: some View {
    VStack(alignment: .leading, spacing: 12) {
      HStack(spacing: 10) {
        Image(systemName: "cursorarrow.rays").font(.title3.weight(.medium)).foregroundStyle(.tint)
        Text("图表助手").font(.headline)
        if assistant.phase == .ready {
          Text(assistant.edit ? "仅可修改示例图表" : "只读指引").foregroundStyle(.secondary)
        }
        Spacer()
        if assistant.canRestart {
          Button("重新开始") { assistant.connect() }
        } else {
          Toggle(
            "允许改图表", isOn: Binding(get: { assistant.edit }, set: { _ in assistant.changeMode() })
          )
          .toggleStyle(.switch).disabled(assistant.phase != .ready)
          Picker("动作速度", selection: $assistant.pace) {
            ForEach(Pace.allCases, id: \.self) { pace in Text(pace.rawValue).tag(pace) }
          }.labelsHidden().fixedSize().help("调整每一步指示到执行之间的时间")
          Button("清除") { assistant.pause("已清除标注并取消待执行步骤") }.disabled(assistant.phase != .ready)
          Button(role: .destructive) {
            assistant.stop()
          } label: {
            Label("停止", systemImage: "stop.fill")
          }
          .disabled(assistant.phase == .stopped || assistant.phase == .unavailable)
        }
      }
      HStack(spacing: 8) {
        TextField("试试「图例现在在哪」，回车提交", text: Binding(get: { assistant.draft }, set: assistant.type))
          .textFieldStyle(.roundedBorder)
          .disabled(assistant.listening)
          .onSubmit { assistant.submit(assistant.draft) }
        Button {
          assistant.dictate()
        } label: {
          Label(
            assistant.listening ? "静音" : "口述",
            systemImage: assistant.listening ? "mic.slash.fill" : "mic")
        }.tint(assistant.listening ? .red : .accentColor).help("仅使用本机普通话识别，最长 15 秒")
        Button("提交") { assistant.submit(assistant.draft) }.buttonStyle(.borderedProminent)
          .disabled(assistant.draft.isEmpty || assistant.listening)
      }.controlSize(.large).disabled(assistant.phase != .ready)
      HStack(spacing: 8) {
        ForEach(["柱形图在哪", "帮我改成这个", "改成柱形图，图例放下面", "等等，图例放右边", "图例现在在哪", "改成折线图"], id: \.self) {
          phrase in
          Button(phrase) { assistant.submit(phrase) }
        }
      }.controlSize(.small).disabled(assistant.phase != .ready)
      HStack(spacing: 8) {
        Circle().fill(
          assistant.phase == .ready ? (assistant.listening ? Color.red : .green) : Color.secondary
        ).frame(width: 7, height: 7)
        Text(assistant.status)
        Spacer()
        Text(assistant.receipt).foregroundStyle(.secondary)
      }.font(.callout).lineLimit(1)
    }.padding(.horizontal, 20).padding(.vertical, 16).frame(width: 824, height: 162)
  }
}
