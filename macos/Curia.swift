import AppKit
import Carbon.HIToolbox
import UserNotifications
import WebKit

struct LaunchError: Error { let message: String }

// A thin window around `curia serve`'s web UI. Every screen is the web app's own;
// this file only starts it, loads the one-time login URL and keeps other links out.
final class AppDelegate: NSObject, NSApplicationDelegate, WKNavigationDelegate, WKUIDelegate, WKScriptMessageHandler, UNUserNotificationCenterDelegate {
    private let window = NSWindow(
        contentRect: NSRect(x: 0, y: 0, width: 1100, height: 760),
        styleMask: [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView],
        backing: .buffered, defer: false)
    private let webView = WKWebView(frame: .zero, configuration: WKWebViewConfiguration())
    private var origin: URL?  // the Curia UI's login URL; scheme, host and port decide "same origin"
    private var needs: Int?  // the last count the web page posted; nil until the first one, so launch never notifies
    private var quickPanel: NSPanel?
    private var quickView: WKWebView?
    private var keyMonitor: Any?

    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.mainMenu = makeMenu()
        webView.navigationDelegate = self
        webView.uiDelegate = self
        webView.configuration.userContentController.add(self, name: "pickFolder")  // New session's "Choose a folder"
        webView.configuration.userContentController.add(self, name: "curia")  // {needs, title} from app.js
        UserDefaults.standard.register(defaults: ["notifications": true])
        UNUserNotificationCenter.current().delegate = self
        UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound]) { _, _ in }
        registerQuickSpeakHotKey()
        window.title = "Curia"
        // No white title bar: the page runs to the top edge and the traffic lights sit over its sidebar
        // (like VS Code or Obsidian). The page adds room for them when <html> has class mac-app.
        window.titlebarAppearsTransparent = true
        window.titleVisibility = .hidden
        webView.configuration.userContentController.addUserScript(WKUserScript(
            source: "document.documentElement.classList.add('mac-app')", injectionTime: .atDocumentStart, forMainFrameOnly: true))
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

    // The web page posts {needs: Int, title: String[, path: String]} after each refresh: badge the Dock,
    // and notify when the count rises (the first post only sets the baseline).
    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
        if message.name == "pickFolder" { return pickFolder() }
        guard let body = message.body as? [String: Any], let n = body["needs"] as? Int else { return }
        NSApp.dockTile.badgeLabel = n > 0 ? String(n) : nil
        let before = needs
        needs = n
        guard let before, n > before, UserDefaults.standard.bool(forKey: "notifications") else { return }
        let content = UNMutableNotificationContent()
        content.title = n == 1 ? "Curia: 1 item needs you" : "Curia: \(n) items need you"
        content.body = body["title"] as? String ?? ""
        content.sound = .default
        content.userInfo = ["path": body["path"] as? String ?? "/sessions"]
        UNUserNotificationCenter.current().add(UNNotificationRequest(identifier: UUID().uuidString, content: content, trigger: nil))
    }

    // The native folder panel; the chosen path goes back to the page's curiaFolder, JSON-encoded so no quoting can break it.
    private func pickFolder() {
        let panel = NSOpenPanel()
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.allowsMultipleSelection = false
        panel.prompt = "Choose"
        panel.beginSheetModal(for: window) { [weak self] response in
            guard response == .OK, let path = panel.url?.path,
                  let data = try? JSONSerialization.data(withJSONObject: [path]),
                  let arr = String(data: data, encoding: .utf8) else { return }
            self?.webView.evaluateJavaScript("curiaFolder(\(arr)[0])")
        }
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                withCompletionHandler handler: @escaping (UNNotificationPresentationOptions) -> Void) {
        handler([.banner, .sound])
    }

    // A click brings the window forward and opens the item's path (same origin only).
    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
                                withCompletionHandler handler: @escaping () -> Void) {
        let path = response.notification.request.content.userInfo["path"] as? String ?? "/sessions"
        if let origin, path.hasPrefix("/"), !path.hasPrefix("//"), let url = URL(string: path, relativeTo: origin) {
            webView.load(URLRequest(url: url))
        }
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        handler()
    }

    // Quick-speak: Control-Option-Space (Option-Space is taken by Alfred and Raycast for many people) opens a
    // small floating panel with /say?compact=1. Carbon's RegisterEventHotKey needs no accessibility permission.
    private func registerQuickSpeakHotKey() {
        var spec = EventTypeSpec(eventClass: OSType(kEventClassKeyboard), eventKind: UInt32(kEventHotKeyPressed))
        InstallEventHandler(GetApplicationEventTarget(), { _, _, ref in
            let me = Unmanaged<AppDelegate>.fromOpaque(ref!).takeUnretainedValue()
            DispatchQueue.main.async { me.toggleQuickPanel() }
            return noErr
        }, 1, &spec, Unmanaged.passUnretained(self).toOpaque(), nil)
        var hotKey: EventHotKeyRef?
        RegisterEventHotKey(UInt32(kVK_Space), UInt32(controlKey | optionKey), EventHotKeyID(signature: 0x43555249, id: 1),
                            GetApplicationEventTarget(), 0, &hotKey)
    }

    private func toggleQuickPanel() {
        if let panel = quickPanel, panel.isVisible { closeQuickPanel(); return }
        guard let origin, var parts = URLComponents(url: origin, resolvingAgainstBaseURL: false) else { return }
        parts.path = "/say"
        parts.query = "compact=1"
        parts.fragment = nil
                let view = WKWebView(frame: .zero, configuration: WKWebViewConfiguration())  // the default data store is shared, so the login cookie is too
        view.navigationDelegate = self
        view.load(URLRequest(url: parts.url!))
        let panel = NSPanel(contentRect: NSRect(x: 0, y: 0, width: 460, height: 360),
                            styleMask: [.titled, .closable, .utilityWindow], backing: .buffered, defer: false)
        panel.title = "Say something"
        panel.level = .floating
        panel.isReleasedWhenClosed = false
        panel.contentView = view
        panel.center()
        quickPanel = panel
        quickView = view
        panel.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        keyMonitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak self] event in
            if event.keyCode == UInt16(kVK_Escape), self?.quickPanel?.isKeyWindow == true { self?.closeQuickPanel(); return nil }
            return event
        }
    }

    private func closeQuickPanel() {
        if let m = keyMonitor { NSEvent.removeMonitor(m); keyMonitor = nil }
        quickPanel?.orderOut(nil)
        quickPanel = nil
        quickView = nil
    }

    // The panel closes once the held message is sent (the web's confirm POST finished loading).
    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        if webView === quickView, sentInPanel, webView.url?.path == "/say" { sentInPanel = false; closeQuickPanel() }
    }

    private var sentInPanel = false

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
        if webView === quickView, let url = action.request.url {
            if action.request.httpMethod == "POST", url.path == "/say/confirm" { sentInPanel = true }
            // The web's redirects go to plain /say; keep the panel compact.
            if url.path == "/say", url.query == nil, var parts = URLComponents(url: url, resolvingAgainstBaseURL: false) {
                parts.query = "compact=1"
                decisionHandler(.cancel)
                webView.load(URLRequest(url: parts.url!))
                return
            }
        }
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
