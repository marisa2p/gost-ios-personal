import Foundation
import Gostcore
import NetworkExtension

private final class TunnelLogBridge: NSObject, GostcoreLogHandlerProtocol {
    func onLog(_ level: String?, message: String?) {
        let lvl = (level ?? "info").uppercased()
        let msg = message ?? ""
        NSLog("[GOST:%@] %@", lvl, msg)
    }
}

private final class TunnelPacketWriterBridge: NSObject, GostcorePacketWriterProtocol {
    private weak var packetFlow: NEPacketTunnelFlow?

    init(packetFlow: NEPacketTunnelFlow) {
        self.packetFlow = packetFlow
    }

    func writePacket(_ packet: Data?) throws {
        guard let packet, !packet.isEmpty, let flow = packetFlow else { return }
        let version = packet[packet.startIndex] >> 4
        let proto: Int32
        switch version {
        case 4:
            proto = AF_INET
        case 6:
            proto = AF_INET6
        default:
            return
        }
        flow.writePackets([packet], withProtocols: [NSNumber(value: proto)])
    }
}

final class PacketTunnelProvider: NEPacketTunnelProvider {
    private var engine: GostcoreEngine?
    private var logBridge: TunnelLogBridge?
    private var packetWriterBridge: TunnelPacketWriterBridge?
    private var isStopping = false
    private let stateQueue = DispatchQueue(label: "com.gost.ios.tunnel.state")

    override func startTunnel(options: [String: NSObject]?, completionHandler: @escaping (Error?) -> Void) {
        guard let proto = protocolConfiguration as? NETunnelProviderProtocol,
              let configDict = proto.providerConfiguration,
              let profileJSON = configDict[GostConstants.providerProfileJSONKey] as? String,
              let profileData = profileJSON.data(using: .utf8) else {
            completionHandler(tunnelError("Missing GostProfile in providerConfiguration"))
            return
        }

        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = .iso8601
        guard let profile = try? decoder.decode(GostProfile.self, from: profileData) else {
            completionHandler(tunnelError("Failed to decode GostProfile JSON"))
            return
        }

        let memoryLimitMB = (configDict[GostConstants.providerMemoryLimitMBKey] as? Int)
            ?? GostConstants.defaultMemoryLimitMB
        let logLevel = (configDict[GostConstants.providerLogLevelKey] as? String)
            ?? profile.logLevel

        guard let engine = GostcoreNewEngine() else {
            completionHandler(tunnelError("Failed to create GostcoreEngine"))
            return
        }
        let logBridge = TunnelLogBridge()
        engine.setLogHandler(logBridge)
        engine.setLogLevel(logLevel.isEmpty ? GostConstants.defaultLogLevel : logLevel)
        engine.setMemoryLimitMB(memoryLimitMB)

        let writerBridge = TunnelPacketWriterBridge(packetFlow: packetFlow)
        if profile.mode == .vpnGostTun {
            engine.setPacketWriter(writerBridge)
        }

        self.engine = engine
        self.logBridge = logBridge
        self.packetWriterBridge = writerBridge
        self.stateQueue.sync { self.isStopping = false }

        let networkSettings = buildNetworkSettings(for: profile)

        // Start local gost proxy before applying NEProxySettings in vpnSystemProxy mode
        // so the HTTP/HTTPS listener is already bound when system traffic switches over.
        if profile.mode == .vpnSystemProxy {
            do {
                try startEngine(engine, profile: profile, logLevel: logLevel)
            } catch {
                completionHandler(error)
                return
            }
        }

        setTunnelNetworkSettings(networkSettings) { [weak self] error in
            guard let self else {
                completionHandler(error)
                return
            }
            if let error {
                try? self.engine?.stop()
                completionHandler(error)
                return
            }

            if profile.mode == .vpnGostTun {
                do {
                    try self.startEngine(engine, profile: profile, logLevel: logLevel)
                    self.startPacketReadLoop(engine: engine)
                } catch {
                    completionHandler(error)
                    return
                }
            }
            completionHandler(nil)
        }
    }

    override func stopTunnel(with reason: NEProviderStopReason, completionHandler: @escaping () -> Void) {
        stateQueue.sync { self.isStopping = true }
        try? engine?.stop()
        engine?.setPacketWriter(nil)
        engine = nil
        packetWriterBridge = nil
        completionHandler()
    }

    override func sleep(completionHandler: @escaping () -> Void) {
        completionHandler()
    }

    override func wake() {}

    override func handleAppMessage(_ messageData: Data, completionHandler: ((Data?) -> Void)?) {
        guard let completionHandler else { return }
        guard let request = try? JSONDecoder().decode(GostIPCRequest.self, from: messageData) else {
            completionHandler(GostIPCResponse(ok: false, error: "Invalid IPC request").encoded())
            return
        }

        guard let engine else {
            completionHandler(GostIPCResponse(ok: false, error: "Tunnel engine is not active").encoded())
            return
        }

        switch request.command {
        case .getStatus:
            let stats = decodeStats(engine.getStatsJSON())
            let services = decodeServices(engine.getActiveServicesJSON())
            completionHandler(GostIPCResponse(ok: true, stats: stats, services: services).encoded())

        case .getLogs:
            let limit = request.logLimit ?? 250
            let logs = decodeLogs(engine.getRecentLogsJSON(limit))
            completionHandler(GostIPCResponse(ok: true, logs: logs).encoded())

        case .clearLogs:
            engine.clearLogs()
            completionHandler(GostIPCResponse(ok: true).encoded())

        case .setLogLevel:
            if let level = request.logLevel {
                engine.setLogLevel(level)
            }
            completionHandler(GostIPCResponse(ok: true).encoded())
        }
    }

    private func startEngine(_ engine: GostcoreEngine, profile: GostProfile, logLevel: String) throws {
        switch profile.configFormat {
        case .yaml:
            try engine.startYAML(profile.yamlConfig)
        case .cli:
            let apiAddr = profile.apiAddr.trimmingCharacters(in: .whitespacesAndNewlines)
            try engine.startCLI(
                withOptions: profile.servicesSpec,
                nodesSpec: profile.nodesSpec,
                logLevel: logLevel,
                apiAddr: apiAddr
            )
        }
    }

    private func startPacketReadLoop(engine: GostcoreEngine) {
        packetFlow.readPackets { [weak self] packets, _ in
            guard let self else { return }
            let stopping = self.stateQueue.sync { self.isStopping }
            if stopping { return }

            for packet in packets {
                do {
                    try engine.injectPacket(packet)
                } catch {
                    // Drop individual packet on transient queue backpressure without killing the tunnel.
                    NSLog("[GOST:WARN] injectPacket failed: %@", error.localizedDescription)
                }
            }
            self.startPacketReadLoop(engine: engine)
        }
    }

    private func buildNetworkSettings(for profile: GostProfile) -> NEPacketTunnelNetworkSettings {
        switch profile.mode {
        case .vpnSystemProxy, .localProxy:
            let remote = profile.proxySettings.localHost.isEmpty ? "127.0.0.1" : profile.proxySettings.localHost
            let settings = NEPacketTunnelNetworkSettings(tunnelRemoteAddress: remote)

            let ipv4 = NEIPv4Settings(addresses: ["198.18.0.1"], subnetMasks: ["255.255.255.252"])
            settings.ipv4Settings = ipv4
            settings.mtu = 1500

            let proxy = NEProxySettings()
            let server = NEProxyServer(address: remote, port: profile.proxySettings.httpPort)
            proxy.httpEnabled = profile.proxySettings.enableHTTP
            proxy.httpServer = profile.proxySettings.enableHTTP ? server : nil
            proxy.httpsEnabled = profile.proxySettings.enableHTTPS
            proxy.httpsServer = profile.proxySettings.enableHTTPS ? server : nil
            proxy.excludeSimpleHostnames = profile.proxySettings.excludeSimpleHostnames
            let exceptions = splitCSV(profile.proxySettings.exceptionList)
            if !exceptions.isEmpty {
                proxy.exceptionList = exceptions
            }
            proxy.matchDomains = [""]
            settings.proxySettings = proxy
            return settings

        case .vpnGostTun:
            let tun = profile.tunSettings
            let remote = tun.serverAddress.isEmpty ? "198.51.100.1" : tun.serverAddress
            let settings = NEPacketTunnelNetworkSettings(tunnelRemoteAddress: remote)
            settings.mtu = NSNumber(value: max(576, min(tun.mtu, 9000)))

            let localIP = tun.localAddress.isEmpty ? "10.0.0.2" : tun.localAddress
            let mask = tun.subnetMask.isEmpty ? "255.255.255.0" : tun.subnetMask
            let ipv4 = NEIPv4Settings(addresses: [localIP], subnetMasks: [mask])

            let included = splitCSV(tun.includedRoutes).compactMap { parseIPv4Route($0) }
            ipv4.includedRoutes = included.isEmpty ? [NEIPv4Route.default()] : included

            let excluded = splitCSV(tun.excludedRoutes).compactMap { parseIPv4Route($0) }
            if !excluded.isEmpty {
                ipv4.excludedRoutes = excluded
            }
            settings.ipv4Settings = ipv4

            if tun.enableIPv6 && !tun.ipv6Address.isEmpty {
                let prefix = NSNumber(value: max(0, min(tun.ipv6PrefixLength, 128)))
                let ipv6 = NEIPv6Settings(addresses: [tun.ipv6Address], networkPrefixLengths: [prefix])
                ipv6.includedRoutes = [NEIPv6Route.default()]
                settings.ipv6Settings = ipv6
            }

            let dnsList = splitCSV(tun.dnsServers)
            if !dnsList.isEmpty {
                settings.dnsSettings = NEDNSSettings(servers: dnsList)
            }
            return settings
        }
    }

    private func parseIPv4Route(_ cidr: String) -> NEIPv4Route? {
        let parts = cidr.split(separator: "/", maxSplits: 1).map(String.init)
        guard parts.count == 2,
              let prefix = Int(parts[1]),
              (0...32).contains(prefix) else {
            return nil
        }
        let maskUInt: UInt32 = prefix == 0 ? 0 : (~UInt32(0) << (32 - prefix))
        let mask = [
            (maskUInt >> 24) & 0xff,
            (maskUInt >> 16) & 0xff,
            (maskUInt >> 8) & 0xff,
            maskUInt & 0xff
        ].map(String.init).joined(separator: ".")
        return NEIPv4Route(destinationAddress: parts[0], subnetMask: mask)
    }

    private func splitCSV(_ raw: String) -> [String] {
        raw.split(separator: ",")
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }
    }

    private func decodeStats(_ raw: String) -> GostStatsSnapshot? {
        guard let data = raw.data(using: .utf8) else { return nil }
        return try? JSONDecoder().decode(GostStatsSnapshot.self, from: data)
    }

    private func decodeServices(_ raw: String) -> [GostActiveService]? {
        guard let data = raw.data(using: .utf8) else { return nil }
        return try? JSONDecoder().decode([GostActiveService].self, from: data)
    }

    private func decodeLogs(_ raw: String) -> [GostLogEntry]? {
        guard let data = raw.data(using: .utf8) else { return nil }
        return try? JSONDecoder().decode([GostLogEntry].self, from: data)
    }

    private func tunnelError(_ message: String) -> NSError {
        NSError(
            domain: GostConstants.tunnelBundleID,
            code: 1,
            userInfo: [NSLocalizedDescriptionKey: message]
        )
    }
}
