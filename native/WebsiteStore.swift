import WebKit

// A profile can have more than one Google login. Keep only a numeric
// navigation hint for this reader's own store. A slot is never an identity
// and cannot substitute for the verified email and billing account.
struct GoogleBillingRoute {
    private let key: String

    init(_ store: UUID) {
        key = "googleSlot." + store.uuidString
    }

    private static func valid(_ s: String) -> Bool {
        (1...3).contains(s.utf8.count) && s.utf8.allSatisfy { (48...57).contains($0) }
    }

    static func slot(_ url: URL) -> String? {
        guard url.scheme == "https", url.user == nil, url.password == nil,
              url.port == nil || url.port == 443 else { return nil }
        let path = url.path(percentEncoded: true)
        var index: String?
        switch url.host {
        case "aistudio.google.com":
            if path != "/billing" {
                let parts = path.components(separatedBy: "/")
                guard parts.count == 4, parts[0] == "", parts[1] == "u",
                      valid(parts[2]), parts[3] == "billing" else { return nil }
                index = parts[2]
            }
        case "play.google.com":
            guard path == "/store/account/subscriptions" else { return nil }
        default: return nil
        }
        let selectors = URLComponents(url: url, resolvingAgainstBaseURL: false)?
            .queryItems?.filter { $0.name == "authuser" } ?? []
        if selectors.isEmpty { return index }
        guard selectors.count == 1, let selected = selectors.first?.value,
              valid(selected), index == nil || index == selected else { return nil }
        return selected
    }

    func remember(_ url: URL) {
        if let slot = Self.slot(url) {
            UserDefaults.standard.set(slot, forKey: key)
        } else {
            forget()
        }
    }

    func forget() {
        UserDefaults.standard.removeObject(forKey: key)
    }

    var page: URL? {
        guard let slot = UserDefaults.standard.string(forKey: key), Self.valid(slot) else { return nil }
        return URL(string: "https://aistudio.google.com/u/\(slot)/billing")
    }
}

// A clear-only process has no page. Initialize WebKit's main run loop first:
// calling remove as the first WebKit operation can crash before its callback.
// Keep the empty view alive without opening the store being removed.
@MainActor
func clearSiteStore(_ id: UUID, completion: @escaping @MainActor (Error?) -> Void) {
    GoogleBillingRoute(id).forget()
    let setup = WKWebViewConfiguration()
    setup.websiteDataStore = .nonPersistent()
    let bootstrap = WKWebView(frame: .zero, configuration: setup)
    WKWebsiteDataStore.remove(forIdentifier: id) { error in
        withExtendedLifetime(bootstrap) { completion(error) }
    }
}
