import Foundation
import Gostcore

final class LocalLogBridge: NSObject, GostcoreLogHandlerProtocol {
    private let onEntry: (GostLogEntry) -> Void

    init(onEntry: @escaping (GostLogEntry) -> Void) {
        self.onEntry = onEntry
    }

    func onLog(_ level: String?, message: String?) {
        let entry = GostLogEntry(
            timestamp: ISO8601DateFormatter().string(from: Date()),
            level: level ?? "info",
            message: message ?? ""
        )
        onEntry(entry)
    }
}

final class LocalGostRunner {
    private let engine: GostcoreEngine
    private var logBridge: LocalLogBridge?

    init() {
        guard let created = GostcoreNewEngine() else {
            fatalError("Failed to initialize GostcoreEngine")
        }
        self.engine = created
    }

    var isRunning: Bool {
        engine.isRunning()
    }

    func start(profile: GostProfile, memoryLimitMB: Int, defaultLogLevel: String) throws {
        engine.setMemoryLimitMB(memoryLimitMB)
        let effectiveLevel = profile.logLevel.isEmpty ? defaultLogLevel : profile.logLevel
        engine.setLogLevel(effectiveLevel)

        switch profile.configFormat {
        case .yaml:
            try engine.startYAML(profile.yamlConfig)
        case .cli:
            let apiAddr = profile.apiAddr.trimmingCharacters(in: .whitespacesAndNewlines)
            try engine.startCLI(
                withOptions: profile.servicesSpec,
                nodesSpec: profile.nodesSpec,
                logLevel: effectiveLevel,
                apiAddr: apiAddr
            )
        }
    }

    func stop() throws {
        try engine.stop()
    }

    func setLogHandler(_ handler: @escaping (GostLogEntry) -> Void) {
        let bridge = LocalLogBridge(onEntry: handler)
        self.logBridge = bridge
        engine.setLogHandler(bridge)
    }

    func setLogLevel(_ level: String) {
        engine.setLogLevel(level)
    }

    func fetchStats() -> GostStatsSnapshot {
        let raw = engine.getStatsJSON()
        guard let data = raw.data(using: .utf8),
              let decoded = try? JSONDecoder().decode(GostStatsSnapshot.self, from: data) else {
            return .empty
        }
        return decoded
    }

    func fetchActiveServices() -> [GostActiveService] {
        let raw = engine.getActiveServicesJSON()
        guard let data = raw.data(using: .utf8),
              let decoded = try? JSONDecoder().decode([GostActiveService].self, from: data) else {
            return []
        }
        return decoded
    }

    func fetchRecentLogs(limit: Int = 250) -> [GostLogEntry] {
        let raw = engine.getRecentLogsJSON(limit)
        guard let data = raw.data(using: .utf8),
              let decoded = try? JSONDecoder().decode([GostLogEntry].self, from: data) else {
            return []
        }
        return decoded
    }

    func clearLogs() {
        engine.clearLogs()
    }

    static func validateYAML(_ yaml: String) throws {
        var error: NSError?
        let ok = GostcoreValidateYAML(yaml, &error)
        if !ok {
            throw error ?? NSError(
                domain: "Gostcore",
                code: -1,
                userInfo: [NSLocalizedDescriptionKey: "Invalid gost YAML configuration"]
            )
        }
    }

    static func convertCLIToYAML(servicesSpec: String, nodesSpec: String) throws -> String {
        var error: NSError?
        let yaml = GostcoreConvertCLIToYAML(servicesSpec, nodesSpec, &error)
        if let error {
            throw error
        }
        return yaml
    }
}
