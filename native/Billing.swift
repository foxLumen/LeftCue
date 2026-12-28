// Go selects one build-time plan. Only the normalized combined observation
// crosses stdout. Never inspect the website data store.
import AppKit
import WebKit

private let wire = FileHandle(fileDescriptor: fcntl(STDOUT_FILENO, F_DUPFD_CLOEXEC, 3), closeOnDealloc: true)
private typealias Object = [String: Any]

private struct Site {
    // Persistent identifiers survive builds. Each site defaults to its own
    // store. Only an explicitly linked AI Studio read may use the Play store.
    let identifier: UUID
    let host: String
    let paths: Set<String>
    let loginHosts: Set<String>

    init(_ uuid: String, _ host: String, _ paths: Set<String>, _ login: Set<String>) {
        self.identifier = UUID(uuidString: uuid)!
        self.host = host
        self.paths = paths
        self.loginHosts = login
    }

    static let sites = [
        "grok": Site("C63669DF-8E03-40D9-BBAF-F7F5DF578DE7", "grok.com",
            ["/dashboard/my-settings", "/dashboard/billing", "/"],
            ["accounts.x.ai", "accounts.x.com", "x.com", "accounts.google.com", "appleid.apple.com"]),
        "chatgpt": Site("8469F828-582C-48F5-8ECA-309923DD696E", "chatgpt.com",
            ["/settings/account", "/settings/billing"],
            ["auth.openai.com", "auth0.openai.com", "accounts.google.com", "appleid.apple.com",
             "login.microsoftonline.com", "login.live.com"]),
        "play": Site("815DBB24-BC50-4D23-92A7-A830D2EE9454", "play.google.com",
            ["/store/account/subscriptions"], ["accounts.google.com"]),
        "gemini": Site("1BA43682-2661-4EB9-AEE2-07E76B24B1BD", "aistudio.google.com",
            ["/billing"], ["accounts.google.com"]),
        "deepseek": Site("B3D62A4B-E083-4FC2-AC9A-59788E218777", "platform.deepseek.com",
            ["/usage"], ["accounts.google.com", "auth.deepseek.com"]),
        "bigmodel": Site("F9239F3D-3841-45F7-A7D2-51905053FFE4", "bigmodel.cn",
            ["/usercenter/settings/account", "/finance-center/finance/overview"],
            ["account.bigmodel.cn", "open.weixin.qq.com"])
    ]

    func accepts(_ url: URL?, login: Bool, mainFrame: Bool, expectedPath: String) -> Bool {
        guard let url, url.scheme == "https", url.port == nil || url.port == 443,
              url.user == nil, url.password == nil, let domain = url.host else { return false }
        if host == "aistudio.google.com" {
            let path = url.path(percentEncoded: true)
            if !mainFrame && domain == "accounts.google.com" && path == "/ServiceLogin" { return true }
            if !mainFrame && domain == "payments.google.com" {
                if path == "/accounts/SetOSID" ||
                    path.range(of: #"^/gp/w/u/[0-9]{1,3}/(auth_warmup|embedded/prepaycredits)$"#, options: .regularExpression) != nil { return true }
                return path.range(of: #"^/payments/(u/[0-9]{1,3}/)?embedded_landing_page$"#, options: .regularExpression) != nil
            }
            if mainFrame && domain == host && expectedPath == "/billing" &&
                path.range(of: #"^/u/[0-9]{1,3}/billing$"#, options: .regularExpression) != nil { return true }
        }
        if !mainFrame {
            return domain == host || (login && loginHosts.contains(domain)) ||
                ["challenges.cloudflare.com", "www.google.com", "www.recaptcha.net"].contains(domain)
        }
        if login { return domain == host || loginHosts.contains(domain) }
        if host == "grok.com", expectedPath == "/" {
            return domain == host && url.path(percentEncoded: true) == "/" &&
                url.query(percentEncoded: true) == "_s=usage" && url.fragment == nil
        }
        return domain == host && paths.contains(expectedPath) && url.path(percentEncoded: true) == expectedPath
    }

    func requiresLogin(_ url: URL?) -> Bool {
        guard let url, let domain = url.host, accepts(url, login: true, mainFrame: true, expectedPath: "") else { return false }
        if loginHosts.contains(domain) { return true }
        let parts = url.pathComponents.map { $0.lowercased() }
        return parts.contains { ["login", "log-in", "signin", "sign-in", "sign_in", "auth", "oauth"].contains($0) }
    }
}

private struct Plan {
    enum Mode: String, Decodable { case connect, refresh, clear }
    struct Step: Decodable {
        let url: URL
        let script: String
        let weekly: String?
        let prepay: String?
        let credits: String?
        let summary: String?
        var path: String { url.path(percentEncoded: true) }
    }
    struct Recipe: Decodable {
        let steps: [Step]
        let combine: String
    }
    let source: String
    let mode: Mode
    let steps: [Step]?
    let combine: String?
    var viaPlay = false

    func validSite() -> Site? {
        guard let site = Site.sites[source] else { return nil }
        if mode == .clear { return site }
        guard let steps, (1...5).contains(steps.count), let combine,
              (1...65536).contains(combine.utf8.count) else { return nil }
        for step in steps {
            guard site.accepts(step.url, login: false, mainFrame: true, expectedPath: step.path),
                  step.url.fragment == nil, (1...196608).contains(step.script.utf8.count) else { return nil }
            for credits in [step.credits, step.summary].compactMap({ $0 }) {
                guard source == "gemini", (1...16384).contains(credits.utf8.count) else { return nil }
            }
            if let prepay = step.prepay {
                guard source == "gemini", (1...65536).contains(prepay.utf8.count) else { return nil }
            }
            if let weekly = step.weekly {
                guard source == "grok", step.url.absoluteString == "https://grok.com/dashboard/billing",
                      (1...16384).contains(weekly.utf8.count) else { return nil }
            }
            if let query = step.url.query {
                if source == "grok", step.path == "/", query == "_s=usage" { continue }
                guard ["gemini", "play"].contains(source),
                      query.range(of: #"^authuser=[0-9]{1,3}$"#, options: .regularExpression) != nil else { return nil }
            }
        }
        return site
    }

    #if !TESTING
    static func read() -> Plan? {
        var data = Data()
        let input = FileHandle.standardInput
        while let part = try? input.read(upToCount: 1024), !part.isEmpty {
            guard data.count + part.count <= 1024 else { return nil }
            data.append(part)
        }
        let decoder = JSONDecoder()
        guard let req = try? decoder.decode([String: String].self, from: data), req.count == 2,
              let source = req["source"], Site.sites[source] != nil,
              let wireMode = req["mode"] else { return nil }
        let viaPlay = wireMode == "refresh-play"
        guard !viaPlay || source == "gemini",
              let mode = Mode(rawValue: viaPlay ? "refresh" : wireMode) else { return nil }
        if mode == .clear { return Plan(source: source, mode: mode, steps: nil, combine: nil) }
        guard let recipe = try? decoder.decode([String: Recipe].self, from: bundledPlans)[source] else { return nil }
        return Plan(source: source, mode: mode, steps: recipe.steps, combine: recipe.combine, viaPlay: viaPlay)
    }
    #endif
}

// Apply the wire allowlist to intermediate samples as well as the final value.
// In particular no HTML, free-form labels, navigation URLs or IDs can escape.
private func validFields(_ object: Object, source: String) -> Bool {
    func matches(_ val: Any, _ pattern: String) -> Bool {
        guard let text = val as? String, text.utf8.count <= 254 else { return false }
        return text.range(of: pattern, options: .regularExpression) == text.startIndex..<text.endIndex
    }
    func validAmount(_ key: String, _ value: Any) -> Bool {
        switch key {
        case "currency": return matches(value, "CNY|USD")
        case "paidUntil", "grantUntil": return matches(value, #"20\d\d-\d\d-\d\d"#)
        case "noGrants": return value is NSNumber
        case "total", "paid", "grant", "frozen", "detailGrant": return value is NSNumber
        default: return false
        }
    }
    return !object.isEmpty && object.allSatisfy { key, val in
        switch key {
        case "source": return val as? String == source
        case "email": return matches(val, #"[a-zA-Z0-9_'.+%*-]+@[a-zA-Z0-9.-]+\.[a-zA-Z0-9-]+"#)
        case "tier": return matches(val, "premium|prolite|pro|go|plus|ultra")
        case "renewal": return matches(val, "auto|end")
        case "date", "resetDayUTC": return matches(val, #"20\d\d-\d\d-\d\d"#)
        case "clock": return matches(val, #"\d\d:\d\d:\d\d"#)
        case "resetLocal": return source == "grok" && matches(val, #"[0-6]-\d\d-\d\dT\d\d:\d\d(:\d\d)?"#)
        case "resetPrecision": return source == "grok" && matches(val, "minute")
        case "resetAtMs": return source == "grok" && val is NSNumber
        case "ownerKey": return matches(val, "[a-f0-9]{64}")
        case "used", "resetAt", "unbound": return val is NSNumber
        case "balances":
            guard let entries = val as? [Object], (1...2).contains(entries.count) else { return false }
            return entries.allSatisfy { $0["currency"] != nil && $0.allSatisfy(validAmount) }
        default: return false
        }
    }
}

// An account change during a refresh requires a new login. Never treat
// this as a missing meter or return the verified card for the prior owner.
private func grokConflict(_ mode: Plan.Mode, _ profile: Object?, _ reading: Object) -> Data? {
    guard let expected = profile?["email"] as? String, let current = reading["email"] as? String,
          expected.lowercased() != current.lowercased() else { return nil }
    return Data((mode == .refresh ? #""login_required""# : "null").utf8)
}

private func output(_ result: Data? = nil) -> Never {
    var line = result ?? Data("null".utf8)
    line.append(10)
    try? wire.write(contentsOf: line)
    exit(0)
}

@MainActor
private final class Billing: NSObject, NSApplicationDelegate, NSWindowDelegate, WKNavigationDelegate, WKUIDelegate, WKScriptMessageHandler {
    let plan: Plan
    let site: Site
    let steps: [Plan.Step]
    private static let world = WKContentWorld.world(name: "LeftCue.Billing")
    private var paymentFrame: WKFrameInfo?
    private var window: NSWindow?
    private var view: WKWebView?
    private var googleRoute: GoogleBillingRoute {
        GoogleBillingRoute(plan.viaPlay ? Site.sites["play"]!.identifier : site.identifier)
    }
    private let domain = NSTextField(labelWithString: "")
    private let hint = NSTextField(labelWithString: "")
    private let confirm = NSButton(title: "已登录，读取", target: nil, action: nil)
    private var signals: [DispatchSourceSignal] = []
    private var parent: DispatchSourceProcess?
    private var reading: Bool
    private var index = 0
    private var values: [Object] = []
    // A verified three-page billing result survives an unavailable
    // optional Usage view. Cancellation and identity mismatches still fail.
    private var verifiedBilling: Data?
    private var attemptedWeekly = false
    private var awaitingFirstBill = true
    private var poll: Task<Void, Never>?

    init(_ plan: Plan, _ site: Site) {
        self.plan = plan
        self.site = site
        self.steps = plan.steps ?? []
        self.reading = plan.mode == .refresh
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        for sig in [SIGTERM, SIGINT, SIGHUP] {
            signal(sig, SIG_IGN)
            let handler = DispatchSource.makeSignalSource(signal: sig, queue: .main)
            handler.setEventHandler { [weak self] in self?.finish() }
            handler.resume()
            signals.append(handler)
        }
        if getppid() > 1 {
            let observer = DispatchSource.makeProcessSource(identifier: getppid(), eventMask: .exit, queue: .main)
            observer.setEventHandler { [weak self] in self?.finish() }
            observer.resume()
            parent = observer
        }
        if plan.mode == .connect {
            // Do not expire a read that was just confirmed before the deadline.
            DispatchQueue.main.asyncAfter(deadline: .now() + 300) { [weak self] in
                guard let self, !self.reading else { return }
                self.finish(Data(#""login_timeout""#.utf8))
            }
        } else {
            timeout(plan.mode == .clear ? 15 : 45)
        }
        if plan.mode == .clear {
            clearSiteStore(site.identifier) { error in
                self.finish(error == nil ? Data("{}".utf8) : nil)
            }
            return
        }

        let config = WKWebViewConfiguration()
        let identifier = plan.viaPlay ? Site.sites["play"]!.identifier : site.identifier
        config.websiteDataStore = WKWebsiteDataStore(forIdentifier: identifier)
        if plan.source == "gemini" {
            // Only our isolated world can register the frame. No page data
            // crosses the message channel, including during interactive login.
            let register = """
            if (window !== window.top && window.parent === window.top &&
                location.origin === 'https://payments.google.com' &&
                window.name === 'payments-widget-containerIframe')
              window.webkit.messageHandlers.paymentFrame.postMessage(true)
            """
            let controller = config.userContentController
            controller.add(self, contentWorld: Self.world, name: "paymentFrame")
            controller.addUserScript(WKUserScript(source: register, injectionTime: .atDocumentEnd,
                                                  forMainFrameOnly: false, in: Self.world))
        }
        config.preferences.inactiveSchedulingPolicy = .none
        config.preferences.javaScriptCanOpenWindowsAutomatically = false
        config.preferences.isElementFullscreenEnabled = false
        config.mediaTypesRequiringUserActionForPlayback = .all
        installView(config)
        load()
        if plan.mode == .refresh, plan.source == "gemini" {
            // Keep the original 45-second deadline. A stalled Payments
            // frame gets one fresh document, never another login attempt.
            DispatchQueue.main.asyncAfter(deadline: .now() + 20) { [weak self] in
                guard let self, self.prepareGeminiRetry() else { return }
                self.load()
            }
        }
    }

    private func installView(_ config: WKWebViewConfiguration) {
        let web = WKWebView(frame: NSRect(x: 0, y: 0, width: 1120, height: 780), configuration: config)
        web.navigationDelegate = self
        web.uiDelegate = self
        view = web
        if !reading && plan.source != "play" { present(web) }
    }

    private func prepareGeminiRetry() -> Bool {
        guard plan.mode == .refresh, plan.source == "gemini", awaitingFirstBill,
              let web = view, matches(web.url) else { return false }
        awaitingFirstBill = false
        poll?.cancel()
        web.navigationDelegate = nil
        web.uiDelegate = nil
        web.stopLoading()
        paymentFrame = nil
        // Use the same store and isolated world. Drop the old document
        // entirely so that a delayed frame cannot supply the new amount.
        installView(web.configuration)
        return true
    }

    private func timeout(_ seconds: Int) {
        DispatchQueue.main.asyncAfter(deadline: .now() + .seconds(seconds)) { [weak self] in
            guard let self else { return }
            self.finish(self.verifiedBilling)
        }
    }

    private func present(_ web: WKWebView) {
        let panel = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1120, height: 834),
                             styleMask: [.titled, .closable, .resizable, .miniaturizable],
                             backing: .buffered, defer: false)
        window = panel
        panel.delegate = self
        panel.isReleasedWhenClosed = false
        panel.isRestorable = false
        panel.collectionBehavior = [.moveToActiveSpace]
        panel.title = "LeftCue · 连接官网 · " + site.host
        panel.contentMinSize = NSSize(width: 880, height: 560)
        guard let content = panel.contentView else { finish() }
        domain.font = .monospacedSystemFont(ofSize: 13, weight: .medium)
        domain.stringValue = site.host
        hint.textColor = .secondaryLabelColor
        hint.stringValue = plan.source == "deepseek" ? "登录后打开「设置」中的「账号管理」" : "请只登录一个账号，核对后再读取"
        if plan.source == "gemini" {
            hint.stringValue = "选择有余额的 Google 账号，核对结算账号。后续刷新自动沿用本次登录。"
        }
        confirm.target = self
        confirm.action = #selector(startReading)
        let cancel = NSButton(title: "取消", target: self, action: #selector(cancel))
        cancel.keyEquivalent = "\u{1b}"
        let bar = NSStackView(views: [domain, hint, NSView(), cancel])
        if plan.source == "play" {
            hint.stringValue = "登录后自动关闭此窗口，在后台读取 Google Play 订阅"
        } else {
            bar.addArrangedSubview(confirm)
        }
        bar.spacing = 14
        bar.alignment = .centerY
        for child in [bar, web] {
            child.translatesAutoresizingMaskIntoConstraints = false
            content.addSubview(child)
        }
        NSLayoutConstraint.activate([
            bar.leadingAnchor.constraint(equalTo: content.leadingAnchor, constant: 16),
            bar.trailingAnchor.constraint(equalTo: content.trailingAnchor, constant: -16),
            bar.topAnchor.constraint(equalTo: content.topAnchor),
            bar.heightAnchor.constraint(equalToConstant: 54),
            web.topAnchor.constraint(equalTo: bar.bottomAnchor),
            web.bottomAnchor.constraint(equalTo: content.bottomAnchor),
            web.leadingAnchor.constraint(equalTo: content.leadingAnchor),
            web.trailingAnchor.constraint(equalTo: content.trailingAnchor)
        ])

        let menu = NSMenu()
        let app = NSMenu()
        app.addItem(withTitle: "关闭", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        app.addItem(withTitle: "退出", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        let appItem = NSMenuItem()
        appItem.submenu = app
        menu.addItem(appItem)
        let edit = NSMenu(title: "编辑")
        for (title, key, action) in [("剪切", "x", "cut:"), ("复制", "c", "copy:"), ("粘贴", "v", "paste:"), ("全选", "a", "selectAll:")] {
            edit.addItem(withTitle: title, action: Selector(action), keyEquivalent: key)
        }
        let editItem = NSMenuItem()
        editItem.submenu = edit
        menu.addItem(editItem)
        NSApp.mainMenu = menu
        panel.center()
        NSApp.activate()
        panel.makeKeyAndOrderFront(nil)
        panel.orderFrontRegardless()
    }

    // Keep the website store and reader alive, never the sign-in panel.
    private func closeLogin() {
        guard let panel = window else { return }
        panel.delegate = nil
        view?.removeFromSuperview()
        panel.close()
        window = nil
        NSApp.setActivationPolicy(.prohibited)
    }

    @objc private func cancel() { finish() }
    func windowWillClose(_ notification: Notification) { finish() }
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply { finish() }

    private func finish(_ result: Data? = nil) -> Never {
        poll?.cancel()
        view?.navigationDelegate = nil
        view?.stopLoading()
        closeLogin()
        output(result)
    }

    private func matches(_ url: URL?) -> Bool {
        site.accepts(url, login: false, mainFrame: true, expectedPath: steps[index].path)
    }

    private func rejected(_ url: URL?) -> Never {
        if plan.mode == .refresh && site.requiresLogin(url) {
            finish(Data(#""login_required""#.utf8))
        }
        finish(verifiedBilling)
    }

    @objc private func startReading() {
        guard !reading, let view else { return }
        reading = true
        confirm.isEnabled = false
        timeout(45)
        // Preserve the selected Google account, or an already opened
        // DeepSeek account panel, when the user is on the exact first page.
        if matches(view.url) {
            if !view.isLoading { sample(view) }
        } else {
            load()
        }
    }

    private func load() {
        // Start only from a compiled route. Discard all arbitrary query
        // parameters, including billing identifiers, redirects and tokens.
        var target = steps[index].url
        if plan.source == "gemini", let selected = googleRoute.page, matches(selected) {
            target = selected
        }
        let request = URLRequest(url: target, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 20)
        guard view?.load(request) != nil else { finish(verifiedBilling) }
    }

    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
        let frame = message.frameInfo
        guard plan.source == "gemini", message.webView === view, !frame.isMainFrame,
              frame.securityOrigin.host == "payments.google.com",
              accepts(frame.request.url, mainFrame: false) else { return }
        paymentFrame = frame
    }

    private func observe(_ step: Plan.Step, on web: WKWebView) async -> Data? {
        guard let expression = step.prepay, let frame = paymentFrame else {
            return await evaluate(step.script, on: web)
        }
        let url = web.url
        guard let payment = try? await web.callAsyncJavaScript("return await " + expression,
                            arguments: [:], in: frame, contentWorld: Self.world) as? Object,
              frame === paymentFrame, web.url == url, payment.count == 3,
              payment["index"] is NSNumber, payment["paid"] is NSNumber, payment["user"] is String else { return nil }
        let result = await evaluate(step.script, on: web, arguments: ["payment": payment])
        return frame === paymentFrame && web.url == url ? result : nil
    }

    // The credit summary replaces the widget. Recheck its slot, amount,
    // main-frame identity and account digest before attaching an expiration.
    private func prepayExpiry(_ step: Plan.Step, on web: WKWebView, bill: Object) async -> String? {
        guard let summary = step.summary, let original = paymentFrame,
              let rows = bill["balances"] as? [Object], let amount = rows.first?["paid"] as? NSNumber,
              amount.doubleValue > 0, let url = web.url,
              let opened = try? await web.callAsyncJavaScript("return (" + summary + ")(true)",
                    arguments: [:], in: original, contentWorld: Self.world) as? Bool, opened else { return nil }
        var previous: String?
        for _ in 0..<24 {
            do { try await Task.sleep(for: .milliseconds(300)) } catch { return nil }
            guard web.url == url, let frame = paymentFrame else { return nil }
            guard frame !== original,
                  var detail = try? await web.callAsyncJavaScript("return (" + summary + ")(false)",
                        arguments: [:], in: frame, contentWorld: Self.world) as? Object,
                  let day = detail.removeValue(forKey: "paidUntil") as? String,
                  detail["paid"] as? NSNumber == amount else { previous = nil; continue }
            if previous != day { previous = day; continue }
            guard let data = await evaluate(step.script, on: web, arguments: ["payment": detail]),
                  frame === paymentFrame, web.url == url,
                  let confirmed = try? JSONSerialization.jsonObject(with: data) as? Object,
                  NSDictionary(dictionary: bill).isEqual(to: confirmed) else { finish() }
            return day
        }
        return nil
    }

    private func sample(_ web: WKWebView) {
        guard reading, matches(web.url) else { rejected(web.url) }
        poll?.cancel()
        hint.stringValue = "正在读取 \(index + 1) / \(steps.count)"
        poll = Task { @MainActor in
            var previous: Data?
            let step = steps[index]
            let start = ContinuousClock.now
            while !Task.isCancelled {
                do { try await Task.sleep(for: .milliseconds(750)) } catch { return }
                guard matches(web.url), !web.isLoading else { rejected(web.url) }
                let data = await observe(step, on: web)
                if Task.isCancelled { return }
                guard matches(web.url) else { rejected(web.url) }
                guard let data, let object = try? JSONSerialization.jsonObject(with: data) as? Object else {
                    previous = nil
                    continue
                }
                // Once a sample is present, both confirmations and any
                // optional expiry checks must stay on that same document.
                awaitingFirstBill = false
                if plan.source == "grok" {
                    if let conflict = grokConflict(plan.mode, values.first, object) { finish(conflict) }
                    // Identity comes first on Settings. Allow the weekly
                    // meter to finish loading within the optional deadline.
                    if step.path == "/", object["resetLocal"] == nil {
                        previous = nil
                        continue
                    }
                }
                // The Grok meter often renders after the renewal header.
                if plan.source == "grok", step.path == "/dashboard/billing", object["used"] == nil,
                   start.duration(to: .now) < .seconds(7) {
                    previous = nil
                    continue
                }
                if previous != data {
                    previous = data
                    continue
                }
                // One read per operation, outside the rendering poll. The
                // second profile must still match before accepting this card.
                var observation = object
                if let credits = step.credits, plan.source == "gemini" {
                    if let day = await prepayExpiry(step, on: web, bill: object),
                       var rows = object["balances"] as? [Object], rows.count == 1 {
                        rows[0]["paidUntil"] = day
                        observation["balances"] = rows
                    }
                    if Task.isCancelled { return }
                    guard let detail = await evaluate("(\(credits))(bill)", on: web, arguments: ["bill": observation]),
                          !Task.isCancelled, matches(web.url),
                          let enriched = try? JSONSerialization.jsonObject(with: detail) as? Object else { finish() }
                    observation = enriched
                }
                if let weekly = step.weekly, !attemptedWeekly, object["used"] != nil {
                    attemptedWeekly = true
                    let detail = await evaluate("(\(weekly))(bill)", on: web, arguments: ["bill": object])
                    if Task.isCancelled { return }
                    guard matches(web.url) else { rejected(web.url) }
                    if let detail, let enriched = try? JSONSerialization.jsonObject(with: detail) as? Object,
                       enriched["resetAt"] != nil {
                        observation = enriched
                    }
                }
                values.append(observation)
                if index + 1 < steps.count {
                    if plan.source == "grok", steps[index + 1].path == "/" {
                        // Confirm both profile reads before visiting Settings.
                        // The dashboard may already have exact reset seconds.
                        guard let combine = plan.combine,
                              let card = await evaluate("(\(combine))(values)", on: web, arguments: ["values": values]),
                              let bill = try? JSONSerialization.jsonObject(with: card) as? Object,
                              bill["source"] as? String == "grok", matches(web.url) else { finish() }
                        if Task.isCancelled { return }
                        guard bill["used"] != nil, bill["resetDayUTC"] != nil, bill["resetAt"] == nil else { finish(card) }
                        verifiedBilling = card
                        timeout(10)
                    }
                    index += 1
                    load()
                    return
                }
                guard let combine = plan.combine else { finish() }
                let result = await evaluate("(\(combine))(values)", on: web, arguments: ["values": values])
                if Task.isCancelled { return }
                guard matches(web.url) else { rejected(web.url) }
                guard let result,
                      let final = try? JSONSerialization.jsonObject(with: result) as? Object,
                      final["source"] as? String == plan.source else { finish() }
                if plan.mode == .connect, ["gemini", "play"].contains(plan.source), let url = web.url {
                    googleRoute.remember(url)
                }
                finish(result)
            }
        }
    }

    private func evaluate(_ expression: String, on web: WKWebView, arguments: Object = [:]) async -> Data? {
        guard !Task.isCancelled, reading, matches(web.url), !web.isLoading else { return nil }
        return await Self.isolated(expression, on: web, arguments: arguments,
                                   expected: "https://" + site.host + (web.url?.path(percentEncoded: true) ?? steps[index].path), source: plan.source)
    }

    static func isolated(_ expression: String, on web: WKWebView, arguments: Object = [:],
                         expected: String, source: String) async -> Data? {
        var args = arguments
        args["expected"] = expected
        // Check again inside the isolated world, including after an async
        // read. A same-document router can change paths without a delegate call.
        let code = """
        const eligible = () => window.top === window && location.origin + location.pathname === expected &&
          (expected !== 'https://grok.com/' || location.href === 'https://grok.com/?_s=usage');
        if (!eligible()) return null;
        const value = await (
          \(expression)
        );
        if (!eligible() || value == null || typeof value !== 'object' || Array.isArray(value)) return null;
        const json = JSON.stringify(value);
        return json && json.length <= 4096 ? json : null;
        """
        guard let string = try? await web.callAsyncJavaScript(code, arguments: args, in: nil, contentWorld: world) as? String,
              !Task.isCancelled, string.utf8.count <= 4096,
              let object = try? JSONSerialization.jsonObject(with: Data(string.utf8)) as? Object,
              validFields(object, source: source) else { return nil }
        return try? JSONSerialization.data(withJSONObject: object, options: .sortedKeys)
    }

    private func accepts(_ url: URL?, mainFrame: Bool) -> Bool {
        site.accepts(url, login: !reading, mainFrame: mainFrame, expectedPath: steps[index].path)
    }

    // Login is interactive on the website. The helper does not present
    // credential prompts or hand navigation over to another application.
    func webView(_ web: WKWebView, didReceive challenge: URLAuthenticationChallenge,
                 completionHandler: @escaping (URLSession.AuthChallengeDisposition, URLCredential?) -> Void) {
        let trust = challenge.protectionSpace.authenticationMethod == NSURLAuthenticationMethodServerTrust
        completionHandler(trust ? .performDefaultHandling : .cancelAuthenticationChallenge, nil)
    }

    func webView(_ web: WKWebView, requestMediaCapturePermissionFor origin: WKSecurityOrigin,
                 initiatedByFrame frame: WKFrameInfo, type: WKMediaCaptureType,
                 decisionHandler: @escaping (WKPermissionDecision) -> Void) {
        decisionHandler(.deny)
    }

    func webView(_ web: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping ([URL]?) -> Void) {
        completionHandler(nil)
    }

    func webView(_ web: WKWebView, decidePolicyFor action: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        guard let target = action.targetFrame, !action.shouldPerformDownload,
              accepts(action.request.url, mainFrame: target.isMainFrame) else {
            decisionHandler(.cancel)
            if !reading && (action.targetFrame == nil || action.targetFrame?.isMainFrame == true) {
                hint.stringValue = "不支持此跳转，请在当前窗口登录或取消后手填"
            }
            if reading && action.targetFrame?.isMainFrame == true { rejected(action.request.url) }
            return
        }
        decisionHandler(.allow)
    }

    func webView(_ web: WKWebView, decidePolicyFor response: WKNavigationResponse,
                 decisionHandler: @escaping (WKNavigationResponsePolicy) -> Void) {
        let allow = response.canShowMIMEType && accepts(response.response.url, mainFrame: response.isForMainFrame)
        decisionHandler(allow ? .allow : .cancel)
        if !allow && reading && response.isForMainFrame { rejected(response.response.url) }
    }

    func webView(_ web: WKWebView, didReceiveServerRedirectForProvisionalNavigation navigation: WKNavigation!) {
        if let url = web.url, !accepts(url, mainFrame: true) {
            web.stopLoading()
            rejected(url)
        }
    }

    func webView(_ web: WKWebView, didStartProvisionalNavigation navigation: WKNavigation!) {
        poll?.cancel()
        paymentFrame = nil
        domain.stringValue = "正在加载…"
    }

    func webView(_ web: WKWebView, didCommit navigation: WKNavigation!) {
        guard accepts(web.url, mainFrame: true) else { rejected(web.url) }
        domain.stringValue = web.url?.host ?? ""
        if !reading, plan.source == "play", window == nil, site.requiresLogin(web.url) {
            NSApp.setActivationPolicy(.regular)
            present(web)
        }
    }

    func webView(_ web: WKWebView, didFinish navigation: WKNavigation!) {
        guard accepts(web.url, mainFrame: true) else { rejected(web.url) }
        if !reading, plan.source == "play", matches(web.url) {
            closeLogin()
            startReading()
        } else if reading {
            sample(web)
        }
    }

    func webView(_ web: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        if reading { rejected(web.url) }
        hint.stringValue = "无法打开页面，请重试或取消"
        domain.stringValue = web.url?.host ?? site.host
    }

    func webView(_ web: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        if reading { rejected(web.url) }
        hint.stringValue = "页面加载失败，请重试或取消"
    }

    func webViewWebContentProcessDidTerminate(_ web: WKWebView) { finish() }
}

#if TESTING
// Simulate the redirect back to Play without signing out or showing a window.
private final class OfflinePlayView: WKWebView {
    override var url: URL? { URL(string: "https://play.google.com/store/account/subscriptions") }
}

private final class OfflineGeminiView: WKWebView {
    var address = URL(string: "https://aistudio.google.com/u/1/billing")
    override var url: URL? { address }
}

extension Billing {
    static func checkGeminiRetry() -> Bool {
        guard let site = Site.sites["gemini"] else { return false }
        let config = WKWebViewConfiguration()
        config.websiteDataStore = .nonPersistent()
        let web = OfflineGeminiView(frame: .zero, configuration: config)
        let step = Plan.Step(url: URL(string: "https://aistudio.google.com/billing")!,
                             script: "null", weekly: nil, prepay: nil, credits: nil, summary: nil)
        func make(_ mode: Plan.Mode) -> Billing {
            let reader = Billing(Plan(source: "gemini", mode: mode, steps: [step], combine: nil), site)
            reader.view = web
            return reader
        }
        let reader = make(.refresh)
        let observed = make(.refresh)
        observed.awaitingFirstBill = false
        guard !make(.connect).prepareGeminiRetry(), !observed.prepareGeminiRetry() else { return false }
        web.address = URL(string: "https://accounts.google.com/ServiceLogin")
        guard !reader.prepareGeminiRetry() else { return false }
        web.address = step.url
        guard reader.prepareGeminiRetry(), let next = reader.view, next !== web,
              next.configuration.websiteDataStore === web.configuration.websiteDataStore else { return false }
        reader.view = web
        return !reader.prepareGeminiRetry()
    }

    static func checkPlayReturn() -> Bool {
        guard let site = Site.sites["play"] else { return false }
        let config = WKWebViewConfiguration()
        config.websiteDataStore = .nonPersistent()
        let web = OfflinePlayView(frame: .zero, configuration: config)
        let step = Plan.Step(url: web.url!, script: "null", weekly: nil, prepay: nil, credits: nil, summary: nil)
        let reader = Billing(Plan(source: "play", mode: .connect, steps: [step], combine: nil), site)
        let panel = NSWindow(contentRect: .zero, styleMask: .titled, backing: .buffered, defer: false)
        panel.isReleasedWhenClosed = false
        panel.delegate = reader
        panel.contentView?.addSubview(web)
        reader.window = panel
        reader.view = web
        var closed = false
        let observer = NotificationCenter.default.addObserver(forName: NSWindow.willCloseNotification,
            object: panel, queue: nil) { _ in closed = true }
        defer {
            reader.poll?.cancel()
            NotificationCenter.default.removeObserver(observer)
        }
        reader.webView(web, didFinish: nil)
        return closed && reader.window == nil && web.superview == nil && reader.reading && reader.poll != nil
    }
}

// Built with a pair of offline sample scripts. This executable never reads stdin, creates a
// persistent store, opens a window or permits any network navigation.
@MainActor
private final class BillingFixture: NSObject, NSApplicationDelegate, WKNavigationDelegate {
    var view: WKWebView?

    func applicationDidFinishLaunching(_ notification: Notification) {
        DispatchQueue.main.asyncAfter(deadline: .now() + 15) { output() }
        guard Billing.checkGeminiRetry(), Billing.checkPlayReturn(), let studio = Site.sites["gemini"], let other = Site.sites["play"],
              studio.accepts(URL(string: "https://aistudio.google.com/u/1/billing"), login: false, mainFrame: true, expectedPath: "/billing"),
              !studio.accepts(URL(string: "https://aistudio.google.com/u/1/projects"), login: false, mainFrame: true, expectedPath: "/billing"),
              let widget = URL(string: "https://payments.google.com/payments/u/1/embedded_landing_page"),
              studio.accepts(widget, login: false, mainFrame: false, expectedPath: "/billing"),
              let detail = URL(string: "https://payments.google.com/gp/w/u/1/embedded/prepaycredits"),
              studio.accepts(detail, login: false, mainFrame: false, expectedPath: "/billing"),
              !studio.accepts(detail, login: false, mainFrame: true, expectedPath: "/billing"),
              !studio.accepts(detail.appendingPathComponent("other"), login: false, mainFrame: false, expectedPath: "/billing"),
              !studio.accepts(widget, login: true, mainFrame: true, expectedPath: "/billing"),
              !other.accepts(widget, login: true, mainFrame: false, expectedPath: ""),
              !studio.accepts(URL(string: "https://payments.google.com/payments/u/1/settings"), login: true, mainFrame: false, expectedPath: "/billing"),
              let site = Site.sites["grok"],
              site.accepts(URL(string: "https://grok.com/?_s=usage"), login: false, mainFrame: true, expectedPath: "/"),
              !site.accepts(URL(string: "https://grok.com/"), login: false, mainFrame: true, expectedPath: "/"),
              !site.accepts(URL(string: "https://grok.com/?_s=usage&more=1"), login: false, mainFrame: true, expectedPath: "/"),
              !validFields(["resetPrecision":"minute"], source:"play"),
              !validFields(["resetPrecision":"unknown"], source:"grok"),
              site.requiresLogin(URL(string: "https://grok.com/login")),
              !site.requiresLogin(URL(string: "https://other.invalid/login")),
              Set(Site.sites.values.map(\.identifier)).count == 6 else { output() }
        for route in ["http://grok.com/dashboard/billing", "https://grok.com:8443/dashboard/billing",
                      "https://grok.com.invalid/dashboard/billing", "https://grok.com/dashboard/billing/",
                      "https://grok.com@other.invalid/dashboard/billing", "https://grok.com/dashboard/bill%69ng"] {
            if site.accepts(URL(string: route), login: false, mainFrame: true, expectedPath: "/dashboard/billing") {
                output()
            }
        }
        let config = WKWebViewConfiguration()
        config.websiteDataStore = .nonPersistent()
        config.preferences.inactiveSchedulingPolicy = .none
        let web = WKWebView(frame: NSRect(x: 0, y: 0, width: 1024, height: 768), configuration: config)
        view = web
        web.navigationDelegate = self
        web.loadHTMLString("""
            <!doctype html><meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'">
            <span id="weekly">42</span><script>window.inPage = true;</script>
            <div aria-hidden="true"><button aria-label="Account menu Demo, demo@example.invalid" aria-haspopup="menu">Account</button></div>
            <div role="dialog">
              <h2>Settings</h2><button aria-current="true"><span>Usage</span></button>
              <h1>Usage</h1><h3>Weekly Premium Limit</h3><div role="separator"></div>
              <div><div><span><span>42%</span> <span>used</span></span><span>Resets Wed, Jan 1 at 12:45 AM</span></div>
              <div role="progressbar" aria-valuemin="0" aria-valuemax="100" aria-valuenow="42">42%</div></div>
            </div>
            """, baseURL: nil)
    }

    func webView(_ web: WKWebView, decidePolicyFor action: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        guard action.request.url?.absoluteString == "about:blank" else {
            decisionHandler(.cancel)
            output()
        }
        decisionHandler(.allow)
    }

    func webView(_ web: WKWebView, didFinish navigation: WKNavigation!) {
        Task { @MainActor in
            guard web.url?.absoluteString == "about:blank",
                  let page = try? await web.evaluateJavaScript("window.inPage === true") as? Bool, page,
                  let expected = try? await web.evaluateJavaScript("location.origin + location.pathname") as? String
            else { output() }
            let expression = """
                (async () => {
                    if (window.inPage || innerWidth < 1024 || innerHeight < 768) return null;
                    window.visits = (window.visits || 0) + 1;
                    return await Promise.resolve({used: Number(document.querySelector('#weekly').innerText)});
                })()
                """
            guard let first = await Billing.isolated(expression, on: web, expected: expected, source: "grok"),
                  let sample = try? JSONSerialization.jsonObject(with: first) as? Object,
                  await Billing.isolated(expression, on: web, expected: expected, source: "grok") == first,
                  await Billing.isolated(expression, on: web, expected: "wrong", source: "grok") == nil,
                  await Billing.isolated("({message:'rejected'})", on: web, expected: expected, source: "grok") == nil,
                  let combined = await Billing.isolated(
                    "(async (values) => window.visits === 2 ? { source: 'grok', used: values[0].used } : null)(values)",
                    on: web, arguments: ["values": [sample]], expected: expected, source: "grok"),
                  combined == Data(#"{"source":"grok","used":42}"#.utf8),
                  let hidden = try? await web.evaluateJavaScript("window.visits === undefined") as? Bool, hidden
            else { output() }
            let expressionUsage = "((location) => \(usageScript))({origin:'https://grok.com',pathname:'/',href:'https://grok.com/?_s=usage'})"
            let profile = ["email": "demo@example.invalid"]
            let changed = ["email": "other@example.invalid"]
            guard grokConflict(.refresh, profile, changed) == Data(#""login_required""#.utf8),
                  grokConflict(.connect, profile, changed) == Data("null".utf8),
                  grokConflict(.refresh, profile, ["email":"Demo@example.invalid"]) == nil,
                  grokConflict(.refresh, profile, ["used": 23]) == nil else { output() }
            var calendar = Calendar(identifier: .gregorian)
            calendar.timeZone = .current
            guard let instant = calendar.date(from: DateComponents(year: 2031, month: 1, day: 1, hour: 0, minute: 45)),
                  let item = await Billing.isolated(expressionUsage, on: web, expected: expected, source: "grok"),
                  let usage = try? JSONSerialization.jsonObject(with: item) as? Object,
                  usage["resetLocal"] as? String == "3-01-01T00:45" else { output() }
            let anchor = String(ISO8601DateFormatter().string(from: instant).prefix(10))
            let bill: Object = ["tier":"premium","renewal":"auto","date":"2031-05-01","used":42.5,"resetDayUTC":anchor]
            guard let data = await Billing.isolated("(\(mergeScript))(values)", on: web,
                      arguments: ["values": [profile, bill, profile, usage]], expected: expected, source: "grok"),
                  let combinedUsage = try? JSONSerialization.jsonObject(with: data) as? Object,
                  combinedUsage["resetPrecision"] as? String == "minute",
                  combinedUsage["resetAt"] as? Int == Int(instant.timeIntervalSince1970)
            else { output() }
            // Exercise the actual serialized code with an in-memory
            // Response. No network permission is granted to this fixture.
            let weekly = """
            (async () => {
              const location = { href: "https://grok.com/dashboard/billing" };
              const end = Date.now() + 43210321;
              const currentPeriod = { type:"USAGE_PERIOD_TYPE_WEEKLY",
                start:new Date(end-604800000).toISOString(), end:new Date(end).toISOString() };
              const fetch = async (url, options) => {
                if (options.method !== "GET" || url !== "https://grok.com/rest/grok/credits") throw Error();
                const data = JSON.stringify({config:{currentPeriod,creditUsagePercent:42.5}});
                return {url,status:200,headers:new Headers({"content-type":"application/json"}),body:new Response(data).body};
              };
              const result = await (\(weeklyScript))({...bill,resetDayUTC:currentPeriod.end.slice(0,10)});
              return result?.resetAtMs === end && result.resetAt === Math.floor(end/1000) ? result : null;
            })()
            """
            guard let detail = await Billing.isolated(weekly, on:web, arguments:["bill":bill],
                      expected:expected, source:"grok"),
                  let meter = try? JSONSerialization.jsonObject(with:detail) as? Object,
                  let exact = await Billing.isolated("(\(mergeScript))(values)", on:web,
                      arguments:["values":[profile,meter,profile]], expected:expected, source:"grok"),
                  let card = try? JSONSerialization.jsonObject(with:exact) as? Object,
                  card["resetAtMs"] as? Int != nil, card["resetDayUTC"] == nil,
                  card["date"] as? String == "2031-05-01" else { output() }
            output(Data(#"{"ok":true}"#.utf8))
        }
    }
}
#endif

// WebKit and AppKit diagnostics must never enter the helper's wire protocol.
_ = freopen("/dev/null", "w", stdout)
_ = freopen("/dev/null", "w", stderr)
signal(SIGPIPE, SIG_IGN)
MainActor.assumeIsolated {
    #if TESTING
    let app = NSApplication.shared
    app.setActivationPolicy(.prohibited)
    let billing = BillingFixture()
    #else
    guard let plan = Plan.read(), let site = plan.validSite() else { output() }
    let app = NSApplication.shared
    // A user-requested login should be reachable via the Dock and Cmd-Tab.
    // Silent reads stay windowless and never take focus.
    app.setActivationPolicy(plan.mode == .connect && plan.source != "play" ? .regular : .prohibited)
    let billing = Billing(plan, site)
    #endif
    app.delegate = billing
    withExtendedLifetime(billing) { app.run() }
}
output()
