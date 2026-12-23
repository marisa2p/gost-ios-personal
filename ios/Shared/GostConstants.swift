import Foundation

enum GostConstants {
    static let gostVersion = "3.0.0-rc7"
    static let appBundleID = "com.gost.ios"
    static let tunnelBundleID = "com.gost.ios.PacketTunnel"
    static let appGroupID = "group.com.gost.ios"

    static let profilesFileName = "profiles.json"
    static let activeProfileIDKey = "gost.activeProfileID"
    static let memoryLimitMBKey = "gost.memoryLimitMB"
    static let defaultMemoryLimitMB = 36
    static let defaultLogLevel = "info"
    static let logLevelKey = "gost.logLevel"

    static let providerProfileJSONKey = "profileJSON"
    static let providerMemoryLimitMBKey = "memoryLimitMB"
    static let providerLogLevelKey = "logLevel"

    static let sharedLogsFileName = "tunnel.log.jsonl"
    static let maxSharedLogBytes = 256 * 1024

    #if GOST_PERSONAL_BUILD
    static let isPersonalBuild = true
    #else
    static let isPersonalBuild = false
    #endif

    static func sharedContainerURL() -> URL {
        #if !GOST_PERSONAL_BUILD
        if let url = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: appGroupID) {
            return url
        }
        #endif
        // Fallback (and primary path for Personal builds without App Group entitlements).
        let appSupport = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first
            ?? FileManager.default.temporaryDirectory
        let dir = appSupport.appendingPathComponent("GostIOS", isDirectory: true)
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        return dir
    }

    static var sharedDefaults: UserDefaults {
        #if GOST_PERSONAL_BUILD
        return .standard
        #else
        return UserDefaults(suiteName: appGroupID) ?? .standard
        #endif
    }
}
