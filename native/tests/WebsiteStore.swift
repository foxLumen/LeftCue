// Offline test only. A separate test bundle uses two fresh stores.
// Neither an identifier nor a URL can be supplied by the dashboard.
import AppKit
import WebKit

@MainActor
private final class Fixture: NSObject, WKNavigationDelegate {
    private var view: WKWebView?
    private let origin = URL(string: "https://leftcue.invalid/")!

    func run() {
        guard Bundle.main.bundleIdentifier == testBundle else { exit(1) }
        let action = CommandLine.arguments.last
        if action == "cleanup" {
            clearSiteStore(firstStore) { firstError in
                clearSiteStore(otherStore) { secondError in
                    exit(firstError == nil && secondError == nil ? 0 : 1)
                }
            }
            return
        }
        let route = GoogleBillingRoute(action == "isolated" ? otherStore : firstStore)
        if action == "write" {
            for bad in ["https://other.invalid/u/1/billing", "http://aistudio.google.com/u/1/billing",
                        "https://aistudio.google.com/u/0001/billing", "https://aistudio.google.com/u/1/billing?authuser=2",
                        "https://aistudio.google.com/billing?authuser=1&authuser=1",
                        "https://aistudio.google.com/billing?authuser=bad",
                        "https://aistudio.google.com/u/1/projects"] {
                guard GoogleBillingRoute.slot(URL(string: bad)!) == nil else { exit(1) }
            }
            guard GoogleBillingRoute.slot(URL(string: "https://play.google.com/store/account/subscriptions?authuser=2")!) == "2" else { exit(1) }
            route.remember(URL(string: "https://aistudio.google.com/u/1/billing?billing=example&pli=1")!)
        }
        if action == "read" || action == "write" {
            guard route.page?.absoluteString == "https://aistudio.google.com/u/1/billing" else { exit(1) }
        } else {
            guard route.page == nil else { exit(1) }
        }
        let config = WKWebViewConfiguration()
        config.websiteDataStore = WKWebsiteDataStore(forIdentifier: action == "isolated" ? otherStore : firstStore)
        config.preferences.inactiveSchedulingPolicy = .none
        let page = WKWebView(frame: .zero, configuration: config)
        view = page
        page.navigationDelegate = self
        page.loadHTMLString("<meta http-equiv=\"Content-Security-Policy\" content=\"default-src 'none'\">", baseURL: origin)
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        let script: String
        switch CommandLine.arguments.last {
        case "write": script = "localStorage.setItem('marker','fixture'); localStorage.marker === 'fixture'"
        case "read": script = "localStorage.marker === 'fixture'"
        case "isolated", "cleared": script = "localStorage.getItem('marker') === null"
        default: exit(1)
        }
        webView.evaluateJavaScript(script) { value, error in
            guard error == nil, value as? Bool == true else { exit(1) }
            guard CommandLine.arguments.last == "write" else { exit(0) }
            // Let WebKit's storage process persist the marker before exiting.
            DispatchQueue.main.asyncAfter(deadline: .now() + 1) { exit(0) }
        }
    }
}

MainActor.assumeIsolated {
    let app = NSApplication.shared
    app.setActivationPolicy(.prohibited)
    let fixture = Fixture()
    DispatchQueue.main.asyncAfter(deadline: .now() + 15) { exit(1) }
    DispatchQueue.main.async { fixture.run() }
    withExtendedLifetime(fixture) { app.run() }
}
