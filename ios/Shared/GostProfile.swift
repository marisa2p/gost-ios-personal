import Foundation

enum GostRunMode: String, Codable, CaseIterable, Identifiable {
    case localProxy
    case vpnSystemProxy
    case vpnGostTun

    var id: String { rawValue }

    var title: String {
        switch self {
        case .localProxy:
            return "Local Proxy"
        case .vpnSystemProxy:
            return "VPN System Proxy"
        case .vpnGostTun:
            return "VPN GOST TUN"
        }
    }

    var shortBadge: String {
        switch self {
        case .localProxy:
            return "LOCAL"
        case .vpnSystemProxy:
            return "VPN+PROXY"
        case .vpnGostTun:
            return "VPN+TUN"
        }
    }

    var summary: String {
        switch self {
        case .localProxy:
            return "Runs gost services directly inside the app process on local ports. No VPN entitlement required."
        case .vpnSystemProxy:
            return "Starts NEPacketTunnelProvider with NEProxySettings routing system HTTP/HTTPS traffic through your local gost listener and chain."
        case .vpnGostTun:
            return "Bridges raw IPv4/IPv6 packets between iOS NEPacketTunnelFlow and gost's L3 tun handler to a remote gost tun server."
        }
    }

    var requiresVPN: Bool {
        self != .localProxy
    }

    static var availableCases: [GostRunMode] {
        #if GOST_PERSONAL_BUILD
        return [.localProxy]
        #else
        return allCases
        #endif
    }
}

enum GostConfigFormat: String, Codable, CaseIterable, Identifiable {
    case cli
    case yaml

    var id: String { rawValue }

    var title: String {
        switch self {
        case .cli:
            return "CLI (-L / -F)"
        case .yaml:
            return "YAML"
        }
    }
}

struct GostTunSettings: Codable, Equatable {
    var localAddress: String = "10.0.0.2"
    var subnetMask: String = "255.255.255.0"
    var serverAddress: String = "198.51.100.1"
    var mtu: Int = 1350
    var dnsServers: String = "1.1.1.1,8.8.8.8"
    var includedRoutes: String = "0.0.0.0/0"
    var excludedRoutes: String = "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"
    var enableIPv6: Bool = false
    var ipv6Address: String = "fd00::2"
    var ipv6PrefixLength: Int = 64
}

struct GostProxySettings: Codable, Equatable {
    var localHost: String = "127.0.0.1"
    var httpPort: Int = 8080
    var enableHTTP: Bool = true
    var enableHTTPS: Bool = true
    var excludeSimpleHostnames: Bool = true
    var exceptionList: String = "localhost,127.0.0.1,*.local,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"
}

struct GostProfile: Codable, Identifiable, Equatable {
    var id: UUID
    var name: String
    var mode: GostRunMode
    var configFormat: GostConfigFormat
    var servicesSpec: String
    var nodesSpec: String
    var yamlConfig: String
    var logLevel: String
    var apiAddr: String
    var proxySettings: GostProxySettings
    var tunSettings: GostTunSettings
    var updatedAt: Date

    init(
        id: UUID = UUID(),
        name: String,
        mode: GostRunMode = .vpnSystemProxy,
        configFormat: GostConfigFormat = .cli,
        servicesSpec: String = "",
        nodesSpec: String = "",
        yamlConfig: String = "",
        logLevel: String = "info",
        apiAddr: String = "",
        proxySettings: GostProxySettings = GostProxySettings(),
        tunSettings: GostTunSettings = GostTunSettings(),
        updatedAt: Date = Date()
    ) {
        self.id = id
        self.name = name
        self.mode = mode
        self.configFormat = configFormat
        self.servicesSpec = servicesSpec
        self.nodesSpec = nodesSpec
        self.yamlConfig = yamlConfig
        self.logLevel = logLevel
        self.apiAddr = apiAddr
        self.proxySettings = proxySettings
        self.tunSettings = tunSettings
        self.updatedAt = updatedAt
    }

    static var presets: [GostProfile] {
        #if GOST_PERSONAL_BUILD
        return allPresets.filter { !$0.mode.requiresVPN }
        #else
        return allPresets
        #endif
    }

    private static let allPresets: [GostProfile] = [
        GostProfile(
            name: "Local HTTP + SOCKS5",
            mode: .localProxy,
            configFormat: .cli,
            servicesSpec: "http://127.0.0.1:8080\nsocks5://127.0.0.1:1080",
            nodesSpec: "",
            yamlConfig: """
services:
- name: local-http
  addr: 127.0.0.1:8080
  handler:
    type: http
  listener:
    type: tcp
- name: local-socks5
  addr: 127.0.0.1:1080
  handler:
    type: socks5
  listener:
    type: tcp
""",
            logLevel: "info"
        ),
        GostProfile(
            name: "Local HTTP → Relay+TLS",
            mode: .localProxy,
            configFormat: .cli,
            servicesSpec: "http://127.0.0.1:8080",
            nodesSpec: "relay+tls://user:pass@example.com:443?secure=true&serverName=example.com",
            yamlConfig: """
services:
- name: local-http
  addr: 127.0.0.1:8080
  handler:
    type: http
    chain: upstream
  listener:
    type: tcp
chains:
- name: upstream
  hops:
  - name: hop-0
    nodes:
    - name: relay-0
      addr: example.com:443
      connector:
        type: relay
        auth:
          username: user
          password: pass
      dialer:
        type: tls
        tls:
          secure: true
          serverName: example.com
""",
            logLevel: "info"
        ),
        GostProfile(
            name: "VPN via Relay+TLS",
            mode: .vpnSystemProxy,
            configFormat: .cli,
            servicesSpec: "http://127.0.0.1:8080",
            nodesSpec: "relay+tls://user:pass@example.com:443?secure=true&serverName=example.com",
            yamlConfig: """
services:
- name: vpn-http
  addr: 127.0.0.1:8080
  handler:
    type: http
    chain: upstream
  listener:
    type: tcp
chains:
- name: upstream
  hops:
  - name: hop-0
    nodes:
    - name: relay-0
      addr: example.com:443
      connector:
        type: relay
        auth:
          username: user
          password: pass
      dialer:
        type: tls
        tls:
          secure: true
          serverName: example.com
""",
            logLevel: "info"
        ),
        GostProfile(
            name: "VPN via SOCKS5+WS",
            mode: .vpnSystemProxy,
            configFormat: .cli,
            servicesSpec: "http://127.0.0.1:8080",
            nodesSpec: "socks5+ws://user:pass@example.com:8080?path=/ws",
            yamlConfig: """
services:
- name: vpn-http
  addr: 127.0.0.1:8080
  handler:
    type: http
    chain: ws-chain
  listener:
    type: tcp
chains:
- name: ws-chain
  hops:
  - name: hop-0
    nodes:
    - name: ws-node
      addr: example.com:8080
      connector:
        type: socks5
        auth:
          username: user
          password: pass
      dialer:
        type: ws
        metadata:
          path: /ws
""",
            logLevel: "info"
        ),
        GostProfile(
            name: "GOST L3 TUN Client",
            mode: .vpnGostTun,
            configFormat: .cli,
            servicesSpec: "tun://127.0.0.1:0/198.51.100.1:8421?net=10.0.0.2/24&mtu=1350&keepAlive=true&ttl=10s",
            nodesSpec: "",
            yamlConfig: """
services:
- name: tun-client
  addr: 127.0.0.1:0
  handler:
    type: tun
    metadata:
      keepAlive: true
      ttl: 10s
  listener:
    type: tun
    metadata:
      net: 10.0.0.2/24
      mtu: 1350
  forwarder:
    nodes:
    - name: tun-server
      addr: 198.51.100.1:8421
""",
            logLevel: "info",
            tunSettings: GostTunSettings(
                localAddress: "10.0.0.2",
                subnetMask: "255.255.255.0",
                serverAddress: "198.51.100.1",
                mtu: 1350,
                dnsServers: "1.1.1.1,8.8.8.8",
                includedRoutes: "0.0.0.0/0",
                excludedRoutes: "198.51.100.1/32,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"
            )
        ),
        GostProfile(
            name: "TCP Port Forwarder",
            mode: .localProxy,
            configFormat: .cli,
            servicesSpec: "tcp://127.0.0.1:9000/127.0.0.1:8080",
            nodesSpec: "",
            yamlConfig: """
services:
- name: tcp-fwd
  addr: 127.0.0.1:9000
  handler:
    type: tcp
  listener:
    type: tcp
  forwarder:
    nodes:
    - name: target-0
      addr: 127.0.0.1:8080
""",
            logLevel: "info"
        )
    ]
}
