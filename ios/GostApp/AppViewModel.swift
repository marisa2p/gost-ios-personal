import Foundation
import NetworkExtension
import SwiftUI

@MainActor
final class AppViewModel: ObservableObject {
    @Published var profiles: [GostProfile] = []
    @Published var activeProfileID: UUID?
    @Published var stats: GostStatsSnapshot = .empty
    @Published var activeServices: [GostActiveService] = []
    @Published var logs: [GostLogEntry] = []
    @Published var alertMessage: String?

    @Published var localRunning = false
    @Published var localTransitioning = false

    @Published var memoryLimitMB: Int {
        didSet {
            GostConstants.sharedDefaults.set(memoryLimitMB, forKey: GostConstants.memoryLimitMBKey)
        }
    }

    @Published var defaultLogLevel: String {
        didSet {
            GostConstants.sharedDefaults.set(defaultLogLevel, forKey: GostConstants.logLevelKey)
            localRunner.setLogLevel(defaultLogLevel)
            if vpnManager.status == .connected {
                Task {
                    _ = await vpnManager.sendIPC(GostIPCRequest(command: .setLogLevel, logLevel: defaultLogLevel))
                }
            }
        }
    }

    let vpnManager = VPNManager()
    private let store = ProfileStore()
    private let localRunner = LocalGostRunner()
    private var pollTask: Task<Void, Never>?

    init() {
        let savedMem = GostConstants.sharedDefaults.integer(forKey: GostConstants.memoryLimitMBKey)
        self.memoryLimitMB = savedMem > 0 ? savedMem : GostConstants.defaultMemoryLimitMB
        self.defaultLogLevel = GostConstants.sharedDefaults.string(forKey: GostConstants.logLevelKey) ?? GostConstants.defaultLogLevel

        let loaded = store.loadProfiles()
        self.profiles = loaded
        self.activeProfileID = store.loadActiveProfileID(fallback: loaded)

        localRunner.setLogHandler { [weak self] entry in
            Task { @MainActor in
                guard let self else { return }
                self.logs.append(entry)
                if self.logs.count > 500 {
                    self.logs.removeFirst(self.logs.count - 500)
                }
            }
        }

        startPolling()
    }

    deinit {
        pollTask?.cancel()
    }

    var activeProfile: GostProfile? {
        profiles.first(where: { $0.id == activeProfileID }) ?? profiles.first
    }

    var isActive: Bool {
        if localRunning { return true }
        return vpnManager.status == .connected
    }

    var isTransitioning: Bool {
        if localTransitioning { return true }
        switch vpnManager.status {
        case .connecting, .disconnecting, .reasserting:
            return true
        default:
            return false
        }
    }

    var statusTitle: String {
        if localTransitioning { return "Starting..." }
        if localRunning { return "Running (Local)" }
        switch vpnManager.status {
        case .connected: return "Connected (VPN)"
        case .connecting: return "Connecting..."
        case .reasserting: return "Reconnecting..."
        case .disconnecting: return "Disconnecting..."
        case .invalid: return "Invalid VPN Config"
        case .disconnected: return "Disconnected"
        @unknown default: return "Unknown"
        }
    }

    func toggleConnection() {
        if isActive {
            stopActive()
        } else {
            startActive()
        }
    }

    private func startActive() {
        guard let profile = activeProfile else {
            alertMessage = "Create or select a profile first."
            return
        }

        Task {
            do {
                try validateProfile(profile)
                if profile.mode.requiresVPN {
                    try await vpnManager.start(
                        profile: profile,
                        memoryLimitMB: memoryLimitMB,
                        logLevel: profile.logLevel.isEmpty ? defaultLogLevel : profile.logLevel
                    )
                } else {
                    localTransitioning = true
                    defer { localTransitioning = false }
                    try localRunner.start(
                        profile: profile,
                        memoryLimitMB: memoryLimitMB,
                        defaultLogLevel: defaultLogLevel
                    )
                    localRunning = true
                    refreshLocalSnapshot()
                }
            } catch {
                localRunning = localRunner.isRunning
                alertMessage = error.localizedDescription
            }
        }
    }

    private func stopActive() {
        if localRunning {
            do {
                try localRunner.stop()
            } catch {
                alertMessage = error.localizedDescription
            }
            localRunning = false
            stats = .empty
            activeServices = []
            return
        }
        vpnManager.stop()
    }

    func selectProfile(_ profile: GostProfile) {
        activeProfileID = profile.id
        store.saveActiveProfileID(profile.id)
    }

    func saveProfile(_ profile: GostProfile) {
        if let idx = profiles.firstIndex(where: { $0.id == profile.id }) {
            profiles[idx] = profile
        } else {
            profiles.append(profile)
            if activeProfileID == nil {
                activeProfileID = profile.id
                store.saveActiveProfileID(profile.id)
            }
        }
        store.saveProfiles(profiles)
    }

    func duplicateProfile(_ profile: GostProfile) {
        var copy = profile
        copy.id = UUID()
        copy.name = "\(profile.name) Copy"
        copy.updatedAt = Date()
        profiles.append(copy)
        store.saveProfiles(profiles)
    }

    func deleteProfiles(at offsets: IndexSet) {
        profiles.remove(atOffsets: offsets)
        if let activeProfileID, !profiles.contains(where: { $0.id == activeProfileID }) {
            self.activeProfileID = profiles.first?.id
            store.saveActiveProfileID(self.activeProfileID)
        }
        store.saveProfiles(profiles)
    }

    func restorePresets() {
        profiles = GostProfile.presets
        activeProfileID = profiles.first?.id
        store.saveProfiles(profiles)
        store.saveActiveProfileID(activeProfileID)
    }

    func exportProfilesJSON() -> String? {
        guard let data = store.exportJSON(profiles: profiles) else { return nil }
        return String(data: data, encoding: .utf8)
    }

    func importProfilesJSON(_ jsonText: String) {
        guard let data = jsonText.data(using: .utf8) else {
            alertMessage = "Invalid UTF-8 text."
            return
        }
        do {
            let imported = try store.importJSON(data: data)
            guard !imported.isEmpty else {
                alertMessage = "JSON array contains no profiles."
                return
            }
            profiles = imported
            activeProfileID = imported.first?.id
            store.saveProfiles(profiles)
            store.saveActiveProfileID(activeProfileID)
            alertMessage = "Imported \(imported.count) profile(s)."
        } catch {
            alertMessage = "Import failed: \(error.localizedDescription)"
        }
    }

    func clearLogs() {
        logs.removeAll()
        localRunner.clearLogs()
        if vpnManager.status == .connected {
            Task {
                _ = await vpnManager.sendIPC(GostIPCRequest(command: .clearLogs))
            }
        }
    }

    func validateYAML(_ yaml: String) throws {
        try LocalGostRunner.validateYAML(yaml)
    }

    func convertCLIToYAML(servicesSpec: String, nodesSpec: String) throws -> String {
        try LocalGostRunner.convertCLIToYAML(servicesSpec: servicesSpec, nodesSpec: nodesSpec)
    }

    private func validateProfile(_ profile: GostProfile) throws {
        if profile.configFormat == .yaml {
            try LocalGostRunner.validateYAML(profile.yamlConfig)
        } else {
            let yaml = try LocalGostRunner.convertCLIToYAML(
                servicesSpec: profile.servicesSpec,
                nodesSpec: profile.nodesSpec
            )
            try LocalGostRunner.validateYAML(yaml)
        }
    }

    private func startPolling() {
        pollTask = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(nanoseconds: 1_000_000_000)
                guard let self else { return }
                await self.pollOnce()
            }
        }
    }

    private func pollOnce() async {
        if localRunning {
            refreshLocalSnapshot()
            return
        }
        if vpnManager.status == .connected || vpnManager.status == .reasserting {
            if let statusResp = await vpnManager.sendIPC(GostIPCRequest(command: .getStatus)), statusResp.ok {
                self.stats = statusResp.stats ?? .empty
                self.activeServices = statusResp.services ?? []
            }
            if let logResp = await vpnManager.sendIPC(GostIPCRequest(command: .getLogs, logLimit: 250)),
               logResp.ok,
               let remoteLogs = logResp.logs {
                self.logs = remoteLogs
            }
        } else if stats.running {
            stats = .empty
            activeServices = []
        }
    }

    private func refreshLocalSnapshot() {
        localRunning = localRunner.isRunning
        stats = localRunner.fetchStats()
        activeServices = localRunner.fetchActiveServices()
    }
}
