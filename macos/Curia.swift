import AppKit
import WebKit

struct LaunchError: Error { let message: String }

// A thin window around `curia serve`'s web UI. Every screen is the web app's own;
// this file only starts it, loads the one-time login URL and keeps other links out.
final class AppDelegate: NSObject, NSApplicationDelegate, WKNavigationDelegate, WKUIDelegate {
    private let window = NSWindow(
        contentRect: NSRect(x: 0, y: 0, width: 1100, height: 760),
        styleMask: [.titled, .closable, .miniaturizable, .resizable],
        backing: .buffered, defer: false)
    private let webView = WKWebView(frame: .zero, configuration: WKWebViewConfiguration())
    private var origin: URL?  // the Curia UI's login URL; scheme, host and port decide "same origin"

    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.mainMenu = makeMenu()
        webView.navigationDelegate = self
        webView.uiDelegate = self
        window.title = "Curia"
        window.isReleasedWhenClosed = false
        window.contentView = webView
        window.center()  // the saved frame, when there is one, replaces this
        window.setFrameAutosaveName("CuriaMain")
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        launch()
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { true }
    func applicationSupportsSecureRestorableState(_ app: NSApplication) -> Bool { true }

    // shortcut: quitting leaves `curia serve` running, because the terminal UI and phones share it; change this to stop it here when the app should own its lifetime.

    @objc func launch() {
        show("Starting Curia...")
        DispatchQueue.global(qos: .userInitiated).async {
            let result = Self.curiaWebURL()
            DispatchQueue.main.async { self.didLaunch(result) }
        }
    }

    private func didLaunch(_ result: Result<URL, LaunchError>) {
        switch result {
        case .success(let url):
            origin = url
            webView.load(URLRequest(url: url))
        case .failure(let error):
            show("Curia did not start.\n\n\(error.message)\n\nChoose View > Reload (Cmd-R) to try again.")
        }
    }

    // Runs `curia web --url-only` in the owner's login shell, so PATH has tmux and git. A login shell
    // skips ~/.zshrc, where `go install`'s bin directory is often added, so that is appended too.
    // CURIA_BIN, when set, is the curia binary to run (the tests use a stub).
    private static func curiaWebURL() -> Result<URL, LaunchError> {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/bin/zsh")
        process.arguments = ["-lc", """
            PATH="$PATH:${GOBIN:-${GOPATH:-$HOME/go}/bin}"; "${CURIA_BIN:-curia}" web --url-only
            """]
        let out = Pipe(), err = Pipe()
        process.standardOutput = out
        process.standardError = err
        do { try process.run() } catch { return .failure(LaunchError(message: error.localizedDescription)) }
        let stdout = out.fileHandleForReading.readDataToEndOfFile()
        let stderr = err.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        if process.terminationStatus != 0 {
            let text = String(decoding: stderr, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
            let fallback = "curia web --url-only exited with status \(process.terminationStatus)."
            return .failure(LaunchError(message: text.isEmpty ? fallback : text))
        }
        let line = String(decoding: stdout, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
        guard let url = URL(string: line), ["http", "https"].contains(url.scheme ?? ""), url.host != nil else {
            return .failure(LaunchError(message: "curia web --url-only printed no URL: \(line)"))
        }
        return .success(url)
    }

    // A plain page in the window (the status and the failure text).
    private func show(_ text: String) {
        let escaped = text.replacingOccurrences(of: "&", with: "&amp;").replacingOccurrences(of: "<", with: "&lt;")
        webView.loadHTMLString("""
            <meta name="color-scheme" content="light dark">
            <body style="font: 14px -apple-system, sans-serif; margin: 32px">
            <pre style="font: inherit; white-space: pre-wrap">\(escaped)</pre></body>
            """, baseURL: nil)
    }

    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        decisionHandler(route(action.request.url) ? .allow : .cancel)
    }

    // target=_blank links follow the same rule as any other navigation.
    func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration,
                 for action: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        if route(action.request.url) { webView.load(action.request) }
        return nil
    }

    // Same origin stays in the window; any other web link opens in the default browser.
    private func route(_ url: URL?) -> Bool {
        guard let url else { return false }
        if url.scheme == "about" { return true }  // the status and failure pages
        if let origin, url.scheme == origin.scheme, url.host == origin.host, url.port == origin.port { return true }
        if url.scheme == "http" || url.scheme == "https" { NSWorkspace.shared.open(url) }
        return false
    }

    private func makeMenu() -> NSMenu {
        let menu = NSMenu()
        menu.addItem(submenu("Curia", [
            item("About Curia", #selector(NSApplication.orderFrontStandardAboutPanel(_:))),
            .separator(),
            item("Quit Curia", #selector(NSApplication.terminate(_:)), "q"),
        ]))
        menu.addItem(submenu("Edit", [
            item("Undo", NSSelectorFromString("undo:"), "z"),
            item("Redo", NSSelectorFromString("redo:"), "Z"),
            .separator(),
            item("Cut", NSSelectorFromString("cut:"), "x"),
            item("Copy", NSSelectorFromString("copy:"), "c"),
            item("Paste", NSSelectorFromString("paste:"), "v"),
            item("Select All", NSSelectorFromString("selectAll:"), "a"),
        ]))
        menu.addItem(submenu("View", [
            item("Reload", #selector(launch), "r", target: self),
        ]))
        return menu
    }

    private func submenu(_ title: String, _ items: [NSMenuItem]) -> NSMenuItem {
        let menu = NSMenu(title: title)
        items.forEach { menu.addItem($0) }
        let parent = NSMenuItem()
        parent.submenu = menu
        return parent
    }

    private func item(_ title: String, _ action: Selector, _ key: String = "", target: AnyObject? = nil) -> NSMenuItem {
        let item = NSMenuItem(title: title, action: action, keyEquivalent: key)
        item.target = target
        return item
    }
}

let app = NSApplication.shared
let delegate = AppDelegate()
app.delegate = delegate
app.setActivationPolicy(.regular)
app.run()
