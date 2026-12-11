import Foundation
import Security

public struct StoredTokens: Codable, Sendable, Equatable {
    public var accessToken: String
    public var refreshToken: String
    public var expiresAt: Date
    public init(accessToken: String, refreshToken: String, expiresAt: Date) {
        self.accessToken = accessToken; self.refreshToken = refreshToken; self.expiresAt = expiresAt
    }
}

public protocol TokenStore: Sendable {
    func load() -> StoredTokens?
    func save(_ tokens: StoredTokens)
    func clear()
    /// A stable per-install device id (Keychain, survives reinstall on the same device where allowed).
    func deviceID() -> String
}

/// Keychain-backed token storage (kSecClassGenericPassword, after-first-unlock, this device only).
public final class KeychainTokenStore: TokenStore, @unchecked Sendable {
    private let service: String
    private let lock = NSLock()

    public init(service: String = "com.example.squelch.session") { self.service = service }

    public func load() -> StoredTokens? {
        guard let d = read("tokens") else { return nil }
        return try? JSONDecoder().decode(StoredTokens.self, from: d)
    }

    public func save(_ tokens: StoredTokens) {
        if let d = try? JSONEncoder().encode(tokens) { write("tokens", d) }
    }

    public func clear() { delete("tokens") }

    public func deviceID() -> String {
        lock.lock(); defer { lock.unlock() }
        if let d = read("device_id"), let s = String(data: d, encoding: .utf8) { return s }
        let id = UUID().uuidString.lowercased()
        write("device_id", Data(id.utf8))
        return id
    }

    private func base(_ account: String) -> [String: Any] {
        [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: service, kSecAttrAccount as String: account]
    }

    private func read(_ account: String) -> Data? {
        var q = base(account)
        q[kSecReturnData as String] = true
        q[kSecMatchLimit as String] = kSecMatchLimitOne
        var out: CFTypeRef?
        return SecItemCopyMatching(q as CFDictionary, &out) == errSecSuccess ? out as? Data : nil
    }

    private func write(_ account: String, _ data: Data) {
        delete(account)
        var q = base(account)
        q[kSecValueData as String] = data
        q[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        SecItemAdd(q as CFDictionary, nil)
    }

    private func delete(_ account: String) { SecItemDelete(base(account) as CFDictionary) }
}

public final class InMemoryTokenStore: TokenStore, @unchecked Sendable {
    private let lock = NSLock()
    private var tokens: StoredTokens?
    private let id: String
    public init(tokens: StoredTokens? = nil, deviceID: String = "test-device-0001") { self.tokens = tokens; self.id = deviceID }
    public func load() -> StoredTokens? { lock.lock(); defer { lock.unlock() }; return tokens }
    public func save(_ t: StoredTokens) { lock.lock(); tokens = t; lock.unlock() }
    public func clear() { lock.lock(); tokens = nil; lock.unlock() }
    public func deviceID() -> String { id }
}
