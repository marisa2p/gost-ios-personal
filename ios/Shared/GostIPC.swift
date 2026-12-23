import Foundation

struct GostStatsSnapshot: Codable, Equatable {
    var running: Bool = false
    var bytesIn: UInt64 = 0
    var bytesOut: UInt64 = 0
    var requestsTotal: UInt64 = 0
    var requestsInFlight: Int64 = 0
    var handlerErrors: UInt64 = 0
    var chainErrors: UInt64 = 0
    var servicesCount: Int64 = 0
    var heapAllocBytes: UInt64 = 0
    var sysBytes: UInt64 = 0
    var goroutines: Int = 0
    var uptimeSeconds: Int64 = 0

    static let empty = GostStatsSnapshot()
}

struct GostActiveService: Codable, Identifiable, Equatable {
    var id: String { "\(name)-\(addr)-\(listener)-\(handler)" }
    var name: String
    var addr: String
    var listener: String
    var handler: String
}

struct GostLogEntry: Codable, Identifiable, Equatable {
    var id: String { "\(timestamp)-\(level)-\(message)" }
    var timestamp: String
    var level: String
    var message: String
}

enum GostIPCCommand: String, Codable {
    case getStatus
    case getLogs
    case clearLogs
    case setLogLevel
}

struct GostIPCRequest: Codable {
    var command: GostIPCCommand
    var logLimit: Int?
    var logLevel: String?
}

struct GostIPCResponse: Codable {
    var ok: Bool
    var error: String?
    var stats: GostStatsSnapshot?
    var services: [GostActiveService]?
    var logs: [GostLogEntry]?
}

extension GostIPCRequest {
    func encoded() -> Data? {
        try? JSONEncoder().encode(self)
    }
}

extension GostIPCResponse {
    func encoded() -> Data? {
        try? JSONEncoder().encode(self)
    }

    static func decode(from data: Data) -> GostIPCResponse? {
        try? JSONDecoder().decode(GostIPCResponse.self, from: data)
    }
}

enum GostFormatters {
    static func byteCount(_ bytes: UInt64) -> String {
        let formatter = ByteCountFormatter()
        formatter.countStyle = .binary
        formatter.allowsNonnumericFormatting = false
        return formatter.string(fromByteCount: Int64(min(bytes, UInt64(Int64.max))))
    }

    static func uptime(_ seconds: Int64) -> String {
        let hrs = seconds / 3600
        let mins = (seconds % 3600) / 60
        let secs = seconds % 60
        if hrs > 0 {
            return String(format: "%02d:%02d:%02d", hrs, mins, secs)
        }
        return String(format: "%02d:%02d", mins, secs)
    }
}
