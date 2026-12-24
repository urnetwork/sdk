import SwiftUI
import UIKit
import URnetworkSdk

@main
struct MeasureApp: App {
    @StateObject private var measure = Measure()

    var body: some Scene {
        WindowGroup {
            VStack(spacing: 8) {
                Button("Measure everything") { measure.all(times: 3) }
                    .buttonStyle(.borderedProminent)
                    .disabled(measure.isRunning)
                Button("Copy the results") { UIPasteboard.general.string = measure.lines.joined(separator: "\n") }
                Button("Run one app without an end (\(measure.isHolding ? "running" : "off"))") { measure.hold() }
                Button("Taps while it runs: \(measure.taps)") { measure.taps += 1 }
                ScrollView {
                    Text(measure.lines.suffix(80).joined(separator: "\n"))
                        .font(.system(size: 10, design: .monospaced))
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
            }
            .padding()
        }
    }
}

/// One engine of the app's, and its messages in order.
private final class MeasuredEngine: NSObject, SdkGoAppEngineListenerProtocol, @unchecked Sendable {
    typealias Message = (head: [String: Any], bytes: Data)

    private var engine: SdkGoAppEngineProtocol?
    private let messages: AsyncStream<Message>
    private let arrived: AsyncStream<Message>.Continuation
    private var iterator: AsyncStream<Message>.Iterator

    init(host: SidecarGoAppEngineHost, page: Data, toolchain: Bool) {
        (messages, arrived) = AsyncStream.makeStream(of: Message.self)
        iterator = messages.makeAsyncIterator()
        super.init()
        engine = host.openGoAppEngine(page, toolchain: toolchain, listener: self)
    }

    func received(_ message: Data?) {
        guard let message else { return }
        let count = message.prefix(4).reversed().reduce(0) { $0 << 8 | Int($1) }
        let head = try? JSONSerialization.jsonObject(with: message.dropFirst(4).prefix(count)) as? [String: Any]
        arrived.yield((head ?? [:], Data(message.dropFirst(4 + count))))
    }

    func ended(_ reason: String?) {
        arrived.yield((["type": "gone", "reason": reason ?? ""], Data()))
        arrived.finish()
    }

    func next() async -> Message {
        await iterator.next() ?? (["type": "gone"], Data())
    }

    func send(_ head: [String: Any], _ bytes: Data = Data()) {
        guard let headBytes = try? JSONSerialization.data(withJSONObject: head) else { return }
        var message = withUnsafeBytes(of: UInt32(headBytes.count).littleEndian) { Data($0) }
        message.append(headBytes)
        message.append(bytes)
        engine?.send(message)
    }

    func close() {
        engine?.close()
    }
}

@MainActor
final class Measure: ObservableObject {
    @Published var lines: [String] = []
    @Published var taps = 0
    @Published var isRunning = false
    @Published var isHolding = false

    private let assets = Bundle.module.resourceURL!.appendingPathComponent("assets")
    private lazy var host = SidecarGoAppEngineHost(toolchain: assets.appendingPathComponent("goapp"))
    private var held: MeasuredEngine?
    private var worstWait = 0.0
    private var lastTick = CACurrentMediaTime()

    init() {
        var name = utsname()
        uname(&name)
        let machine = withUnsafeBytes(of: &name.machine) { String(decoding: $0.prefix { $0 != 0 }, as: UTF8.self) }
        say("phone", ["model": machine, "ios": UIDevice.current.systemVersion, "memoryMegabytes": ProcessInfo.processInfo.physicalMemory >> 20])
        // how long the app's own main thread ever waited
        Timer.scheduledTimer(withTimeInterval: 0.016, repeats: true) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self else { return }
                let now = CACurrentMediaTime()
                self.worstWait = max(self.worstWait, now - self.lastTick - 0.016)
                self.lastTick = now
            }
        }
    }

    func all(times: Int) {
        isRunning = true
        UIApplication.shared.isIdleTimerDisabled = true
        Task {
            for page in ["probe", "probe-open"] {
                await probe(page)
            }
            for _ in 0..<times {
                for name in names("files", ".wasm") where name != "endless" {
                    await run(name, file: assets.appendingPathComponent("files/\(name).wasm"))
                }
                await run("endless", file: assets.appendingPathComponent("files/endless.wasm"), stopAfter: 3)
            }
            for plan in names("plans", ".json") {
                if let file = await build(plan, times: times) {
                    for _ in 0..<times {
                        await run("\(plan)-built", file: file)
                    }
                }
            }
            say("all", ["times": times])
            isRunning = false
            UIApplication.shared.isIdleTimerDisabled = false
        }
    }

    /// Starts the endless program and leaves it running, or ends it. For Instruments: what the web engine's process takes, and
    /// that nothing goes on after the end. The URnetwork app closes the web view with the stop; here it goes five seconds
    /// later, which shows whether the stop alone ends the program.
    func hold() {
        if let held {
            held.send(["type": "stop"])
            self.held = nil
            isHolding = false
            Task {
                try? await Task.sleep(nanoseconds: 5_000_000_000)
                held.close()
            }
            return
        }
        let engine = MeasuredEngine(host: host, page: page(), toolchain: false)
        guard let file = try? Data(contentsOf: assets.appendingPathComponent("files/endless.wasm")) else { return }
        engine.send(["type": "start", "run": 1, "args": ["endless"], "areas": [Any]()], file)
        held = engine
        isHolding = true
    }

    private func names(_ folder: String, _ ending: String) -> [String] {
        let all = (try? FileManager.default.contentsOfDirectory(atPath: assets.appendingPathComponent(folder).path)) ?? []
        return all.filter { $0.hasSuffix(ending) }.map { String($0.dropLast(ending.count)) }.sorted()
    }

    private func page(_ name: String = "engine") -> Data {
        (try? Data(contentsOf: assets.appendingPathComponent("\(name).html"))) ?? Data()
    }

    /// A hostile page in the engine's place. It is given no server here, so
    /// only what it says counts.
    private func probe(_ name: String) async {
        let engine = MeasuredEngine(host: host, page: page(name), toolchain: false)
        engine.send(["type": "start", "run": 1, "args": ["9"]])
        while true {
            let (head, content) = await engine.next()
            if head["type"] as? String == "ready" { continue }
            var line = head
            line["name"] = name
            line["text"] = String(decoding: content, as: UTF8.self)
            let isOutput = head["type"] as? String == "output"
            say(isOutput ? "output" : "ended", line)
            if !isOutput { break }
        }
        engine.close()
    }

    private func run(_ name: String, file: URL, stopAfter: Double? = nil) async {
        guard let bytes = try? Data(contentsOf: file) else { return }
        worstWait = 0
        let engine = MeasuredEngine(host: host, page: page(), toolchain: false)
        let begun = CACurrentMediaTime()
        var stopped: Double?
        engine.send(["type": "start", "run": 1, "args": [name], "areas": [["ur.echo", ["echo"]] as [Any]]], bytes)
        while true {
            let (head, content) = await engine.next()
            switch head["type"] as? String {
            case "ready":
                say("ready", ["millis": millis(since: begun)])
            case "started":
                if let stopAfter {
                    Task {
                        try? await Task.sleep(nanoseconds: UInt64(stopAfter * 1_000_000_000))
                        stopped = CACurrentMediaTime()
                        engine.send(["type": "stop"])
                    }
                }
            case "output":
                say("output", ["name": name, "text": String(String(decoding: content, as: UTF8.self).prefix(400))])
            case "call":
                engine.send(["type": "answer", "run": 1, "id": head["id"] ?? 0, "code": 0], content)
            default:
                var line = head
                line["name"] = name
                line["wallMillis"] = millis(since: begun)
                line["stopMillis"] = stopped.map(millis(since:))
                line["worstMainThreadMillis"] = Int(worstWait * 1000)
                say("ended", line)
                engine.close()
                return
            }
        }
    }

    /// Builds one plan, `times` times in one engine: the first loads the compiler. Answers the last file it made.
    private func build(_ name: String, times: Int) async -> URL? {
        guard let content = try? Data(contentsOf: assets.appendingPathComponent("plans/\(name).json")),
              let plan = try? JSONSerialization.jsonObject(with: content) as? [String: Any],
              let steps = plan["steps"] as? [[String: Any]]
        else { return nil }
        worstWait = 0
        let engine = MeasuredEngine(host: host, page: page(), toolchain: true)
        defer { engine.close() }
        var result: URL?
        for round in 0..<times {
            var made: [String: Data] = [:]
            let whole = CACurrentMediaTime()
            for (index, step) in steps.enumerated() {
                let begun = CACurrentMediaTime()
                var files: [[String: Any]] = []
                var bytes = Data()
                for file in step["files"] as? [[String: Any]] ?? [] {
                    var entry: [String: Any] = ["path": file["path"] ?? ""]
                    let part = (file["text"] as? String).map { Data($0.utf8) } ?? (file["made"] as? String).flatMap { made[$0] }
                    if let part {
                        entry["byteCount"] = part.count
                        bytes.append(part)
                    } else {
                        entry["name"] = file["name"]
                    }
                    files.append(entry)
                }
                engine.send([
                    "type": "tool", "run": index + 1, "module": plan["module"] ?? "", "args": step["args"] ?? [Any](),
                    "environment": plan["environment"] ?? [Any](), "files": files, "outputs": step["outputs"] ?? [Any](),
                ], bytes)
                while true {
                    let (head, content) = await engine.next()
                    if head["type"] as? String == "ready" { continue }
                    if head["type"] as? String == "output" {
                        say("output", ["text": String(String(decoding: content, as: UTF8.self).prefix(400))])
                        continue
                    }
                    var at = 0
                    for output in head["outputs"] as? [[String: Any]] ?? [] {
                        if let path = output["path"] as? String, let count = output["byteCount"] as? Int {
                            made["\(index):\(path)"] = content.dropFirst(at).prefix(count)
                            at += count
                        }
                    }
                    var line = head
                    line["round"] = round
                    line["step"] = step["name"]
                    line["wallMillis"] = millis(since: begun)
                    say("step", line)
                    guard head["reason"] as? String == "exited", head["code"] as? Int == 0 else { return nil }
                    break
                }
            }
            let file = (plan["result"] as? String).flatMap { made[$0] }
            say("built", [
                "name": name, "round": round, "wallMillis": millis(since: whole), "byteCount": file?.count ?? -1,
                "worstMainThreadMillis": Int(worstWait * 1000),
            ])
            if let file {
                let url = FileManager.default.temporaryDirectory.appendingPathComponent("\(name).wasm")
                try? file.write(to: url)
                result = url
            }
        }
        return result
    }

    private func millis(since begun: Double) -> Int {
        Int((CACurrentMediaTime() - begun) * 1000)
    }

    private func say(_ what: String, _ value: [String: Any]) {
        var line = value
        line["what"] = what
        guard let encoded = try? JSONSerialization.data(withJSONObject: line, options: .sortedKeys) else { return }
        lines.append(String(decoding: encoded, as: UTF8.self))
    }
}
