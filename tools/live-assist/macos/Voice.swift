import AVFoundation
import Speech

/// One explicit, bounded dictation. No network fallback, background listening,
/// transcript log or microphone access during startup and automated checks.
@MainActor
final class Voice {
  private let engine = AVAudioEngine()
  private var request: SFSpeechAudioBufferRecognitionRequest?
  private var recognition: SFSpeechRecognitionTask?
  private var deadline: Task<Void, Never>?
  private var silence: Task<Void, Never>?
  private var installed = false
  private var generation = 0

  func stop() {
    generation += 1
    deadline?.cancel()
    silence?.cancel()
    endAudio()
    recognition?.cancel()
    recognition = nil
  }

  private func endAudio() {
    if installed {
      engine.stop()
      engine.inputNode.removeTap(onBus: 0)
      installed = false
    }
    request?.endAudio()
    request = nil
  }

  func start(receive: @escaping (String, Bool) -> Void, failed: @escaping () -> Void) {
    stop()
    let token = generation
    Task { [self] in
      guard let recognizer = SFSpeechRecognizer(locale: Locale(identifier: "zh-CN")),
        recognizer.supportsOnDeviceRecognition
      else {
        failed()
        return
      }
      let speech = await withCheckedContinuation { continuation in
        SFSpeechRecognizer.requestAuthorization { continuation.resume(returning: $0) }
      }
      guard token == generation else { return }
      guard speech == .authorized else {
        failed()
        return
      }
      let microphone = await AVCaptureDevice.requestAccess(for: .audio)
      guard token == generation else { return }
      guard microphone, recognizer.isAvailable else {
        failed()
        return
      }
      let input = engine.inputNode
      let format = input.outputFormat(forBus: 0)
      guard format.channelCount > 0, format.sampleRate > 0 else {
        failed()
        return
      }
      let request = SFSpeechAudioBufferRecognitionRequest()
      request.requiresOnDeviceRecognition = true
      request.shouldReportPartialResults = true
      self.request = request
      input.installTap(onBus: 0, bufferSize: 1024, format: format) { buffer, _ in
        request.append(buffer)
      }
      installed = true
      recognition = recognizer.recognitionTask(with: request) { [weak self] result, error in
        let text = result?.bestTranscription.formattedString
        let final = result?.isFinal == true
        Task { @MainActor in
          guard let self, self.generation == token else { return }
          if let text, final {
            self.stop()
            receive(text, true)
          } else if error != nil {
            self.stop()
            failed()
          } else if let text {
            self.silence?.cancel()
            self.silence = Task {
              do { try await Task.sleep(for: .milliseconds(1400)) } catch { return }
              if self.generation == token { self.endAudio() }
            }
            receive(text, false)
          }
        }
      }
      do { try engine.start() } catch {
        stop()
        failed()
        return
      }
      deadline = Task {
        do { try await Task.sleep(for: .seconds(15)) } catch { return }
        if token == generation {
          stop()
          failed()
        }
      }
    }
  }
}
