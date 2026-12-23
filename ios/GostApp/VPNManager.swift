import Foundation
import NetworkExtension

@MainActor
final class VPNManager: ObservableObject {
    @Published private(set) var status: NEVPNStatus = .disconnected
    @Published private(set) var lastError: String?

    #if !GOST_PERSONAL_BUILD
    private var manager: NETunnelProviderManager?
    private var statusObserver: NSObjectProtocol?

    init() {
        statusObserver = NotificationCenter.default.addObserver(
            forName: .NEVPNStatusDidChange,
            object: nil,
            queue: .main
        ) { [weak self] note in
            guard let self else { return }
            if let connection = note.object as? NEVPNConnection,
               self.manager == nil || connection === self.manager?.connection {
                Task { @MainActor in
                    self.status = connection.status
                }
            }
        }
        Task { await reloadManager() }
    }

    deinit {
        if let statusObserver {
            NotificationCenter.default.removeObserver(statusObserver)
        }
    }

    func reloadManager() async {
        do {
            let managers = try await NETunnelProviderManager.loadAllFromPreferences()
            if let existing = managers.first(where: {
                ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == GostConstants.tunnelBundleID
            }) {
                self.manager = existing
                self.status = existing.connection.status
            } else {
                self.manager = nil
                self.status = .disconnected
            }
        } catch {
            self.lastError = error.localizedDescription
        }
    }

    func start(profile: GostProfile, memoryLimitMB: Int, logLevel: String) async throws {
        lastError = nil

        let manager = self.manager ?? NETunnelProviderManager()
        let proto = (manager.protocolConfiguration as? NETunnelProviderProtocol) ?? NETunnelProviderProtocol()
        proto.providerBundleIdentifier = GostConstants.tunnelBundleID
        proto.serverAddress = serverAddress(for: profile)

        let encoder = JSONEncoder()
        encoder.dateEncodingStrategy = .iso8601
        let profileData = try encoder.encode(profile)
        guard let profileJSON = String(data: profileData, encoding: .utf8) else {
            throw NSError(domain: "GostVPN", code: 1, userInfo: [NSLocalizedDescriptionKey: "Failed to encode profile JSON"])
        }

        proto.providerConfiguration = [
            GostConstants.providerProfileJSONKey: profileJSON,
            GostConstants.providerMemoryLimitMBKey: memoryLimitMB,
            GostConstants.providerLogLevelKey: logLevel
        ]

        manager.protocolConfiguration = proto
        manager.localizedDescription = "GOST v3 (\(profile.name))"
        manager.isEnabled = true

        try await manager.saveToPreferences()
        try await manager.loadFromPreferences()

        self.manager = manager
        try manager.connection.startVPNTunnel()
        self.status = manager.connection.status
    }

    func stop() {
        manager?.connection.stopVPNTunnel()
    }

    func sendIPC(_ request: GostIPCRequest) async -> GostIPCResponse? {
        guard let session = manager?.connection as? NETunnelProviderSession,
              let data = request.encoded(),
              status == .connected || status == .connecting || status == .reasserting else {
            return nil
        }

        return await withCheckedContinuation { continuation in
            do {
                try session.sendProviderMessage(data) { reply in
                    guard let reply else {
                        continuation.resume(returning: nil)
                        return
                    }
                    continuation.resume(returning: GostIPCResponse.decode(from: reply))
                }
            } catch {
                continuation.resume(returning: nil)
            }
        }
    }

    private func serverAddress(for profile: GostProfile) -> String {
        switch profile.mode {
        case .vpnGostTun:
            let addr = profile.tunSettings.serverAddress.trimmingCharacters(in: .whitespacesAndNewlines)
            return addr.isEmpty ? "GOST TUN" : addr
        case .vpnSystemProxy:
            return "\(profile.proxySettings.localHost):\(profile.proxySettings.httpPort)"
        case .localProxy:
            return "127.0.0.1"
        }
    }
    #else
    init() {}

    func reloadManager() async {}

    func start(profile: GostProfile, memoryLimitMB: Int, logLevel: String) async throws {
        throw NSError(
            domain: "GostPersonal",
            code: 1,
            userInfo: [NSLocalizedDescriptionKey: "VPN mode requires a paid Apple Developer account with Network Extension entitlement. Use Local Proxy mode in the Personal build."]
        )
    }

    func stop() {}

    func sendIPC(_ request: GostIPCRequest) async -> GostIPCResponse? { nil }
    #endif
}
