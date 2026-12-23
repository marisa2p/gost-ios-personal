import Foundation

final class ProfileStore {
    private let fileURL: URL
    private let defaults: UserDefaults
    private let encoder: JSONEncoder
    private let decoder: JSONDecoder

    init(
        containerURL: URL = GostConstants.sharedContainerURL(),
        defaults: UserDefaults = GostConstants.sharedDefaults
    ) {
        self.fileURL = containerURL.appendingPathComponent(GostConstants.profilesFileName)
        self.defaults = defaults
        let enc = JSONEncoder()
        enc.outputFormatting = [.prettyPrinted, .sortedKeys]
        enc.dateEncodingStrategy = .iso8601
        self.encoder = enc
        let dec = JSONDecoder()
        dec.dateDecodingStrategy = .iso8601
        self.decoder = dec
    }

    func loadProfiles() -> [GostProfile] {
        guard let data = try? Data(contentsOf: fileURL),
              let decoded = try? decoder.decode([GostProfile].self, from: data),
              !decoded.isEmpty else {
            return GostProfile.presets
        }
        return decoded
    }

    func saveProfiles(_ profiles: [GostProfile]) {
        guard let data = try? encoder.encode(profiles) else { return }
        try? data.write(to: fileURL, options: [.atomic])
    }

    func loadActiveProfileID(fallback profiles: [GostProfile]) -> UUID? {
        if let raw = defaults.string(forKey: GostConstants.activeProfileIDKey),
           let id = UUID(uuidString: raw),
           profiles.contains(where: { $0.id == id }) {
            return id
        }
        return profiles.first?.id
    }

    func saveActiveProfileID(_ id: UUID?) {
        if let id {
            defaults.set(id.uuidString, forKey: GostConstants.activeProfileIDKey)
        } else {
            defaults.removeObject(forKey: GostConstants.activeProfileIDKey)
        }
    }

    func exportJSON(profiles: [GostProfile]) -> Data? {
        try? encoder.encode(profiles)
    }

    func importJSON(data: Data) throws -> [GostProfile] {
        let imported = try decoder.decode([GostProfile].self, from: data)
        return imported
    }
}
