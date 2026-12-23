import AppKit
import Darwin

// A single-use accessory, not a public CLI. Only the private pipe inherited
// from LeftCue may receive a result. The ordinary streams never receive it.
private let resultFD: Int32 = 3

private func isPipe(_ fd: Int32) -> Bool {
    var info = stat()
    return fstat(fd, &info) == 0 && info.st_mode & S_IFMT == S_IFIFO
}

private enum Service: String {
    case deepseek, bigmodel, gemini
    var name: String {
        switch self {
        case .deepseek: return "DeepSeek"
        case .bigmodel: return "智谱国内站"
        case .gemini: return "Google Gemini"
        }
    }
    var scope: String {
        switch self {
        case .deepseek: return "只查询 api.deepseek.com 的余额。"
        case .bigmodel: return "请选「模型标准 API」的 Key。只查询 open.bigmodel.cn 的账户报表，此接口未列入公开 API 文档。"
        case .gemini: return "普通 Gemini API Key 不支持同步预付余额。"
        }
    }
    var saveNotice: String {
        self == .gemini ? scope : "保存后可在对应账号中选择这把密钥。"
    }
}

private func validAlias(_ value: String) -> Bool {
    value.unicodeScalars.count <= 64 &&
        value.rangeOfCharacter(from: .controlCharacters.union(.newlines)) == nil
}

// A nil card label means save only. The old binding request still requires
// the full, unambiguous card label and cannot authorize a Gemini key.
private func parseRequest(_ payload: String) -> (Service, String?)? {
    if payload.hasPrefix("save:"), let service = Service(rawValue: String(payload.dropFirst(5))) {
        return (service, nil)
    }
    guard let divider = payload.firstIndex(of: "\n"),
          let service = Service(rawValue: String(payload[..<divider])), service != .gemini else { return nil }
    let label = String(payload[payload.index(after: divider)...])
    guard validAlias(label), !label.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return nil }
    return (service, label)
}

private func request() -> (Service, String?)? {
    guard isPipe(STDIN_FILENO), isPipe(resultFD),
          fcntl(resultFD, F_SETFD, FD_CLOEXEC) == 0,
          let data = try? FileHandle.standardInput.read(upToCount: 300),
          let payload = String(data: data, encoding: .utf8) else { return nil }
    return parseRequest(payload)
}

private func validInput(_ key: String, alias: String) -> Bool {
    let bytes = key.utf8
    guard (1...512).contains(bytes.count), bytes.allSatisfy({ (33...126).contains($0) }),
          validAlias(alias), !alias.contains(key) else { return false }
    // A second credential pasted in the public alias must not reach review.
    let credential = #"sk-[a-zA-Z0-9_-]{16,}|AIza[a-zA-Z0-9_-]{12,}|(^|[^a-zA-Z0-9_.@-])[a-zA-Z0-9_-]{8,}\.[a-zA-Z0-9_-]{6,}($|[^a-zA-Z0-9_.@-])"#
    return alias.range(of: credential, options: .regularExpression) == nil
}

private func keyPreview(_ bytes: [UInt8]) -> String {
    guard bytes.count > 4 else { return "••••" }
    return String(decoding: bytes.prefix(2), as: UTF8.self) + "••••" + String(decoding: bytes.suffix(2), as: UTF8.self)
}

@MainActor
private final class KeySetup: NSObject, NSTextFieldDelegate {
    let service: Service
    let field = NSSecureTextField()
    let label: NSTextField?
    let submit: NSButton
    var alias: String { label?.stringValue.trimmingCharacters(in: .whitespaces) ?? "" }

    init(service: Service, saveOnly: Bool, submit: NSButton) {
        self.service = service
        self.label = saveOnly ? NSTextField() : nil
        self.submit = submit
        super.init()
        label?.delegate = self
        label?.placeholderString = "别名（选填，最多 64 个字符）"
        label?.setAccessibilityLabel("密钥别名（选填）")
        field.delegate = self
        field.placeholderString = "输入 \(service.name) API Key"
        field.setAccessibilityLabel("\(service.name) API Key")
        submit.isEnabled = false
    }

    func controlTextDidChange(_ notification: Notification) {
        submit.isEnabled = validInput(field.stringValue, alias: alias)
    }

    @objc func pasteKey() {
        field.selectText(nil)
        (field.currentEditor() as? NSTextView)?.pasteAsPlainText(nil)
    }

    func accessory() -> NSView {
        let paste = NSButton(title: "粘贴", target: self, action: #selector(pasteKey))
        let line = NSStackView(views: [field, paste])
        line.spacing = 6
        field.setContentHuggingPriority(.defaultLow, for: .horizontal)
        field.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        let stack = NSStackView(views: [line])
        stack.orientation = .vertical
        stack.spacing = 10
        stack.alignment = .leading
        if let label {
            stack.addArrangedSubview(label)
            label.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
        }
        stack.frame = NSRect(x: 0, y: 0, width: 380, height: label == nil ? 38 : 72)
        line.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
        return stack
    }
}

private enum PromptResult: Int32 {
    case accepted = 0, failed = 1, canceled = 2
}

@MainActor
private func confirm(_ service: Service, _ card: String?) -> PromptResult {
    let parent = getppid()
    guard parent > 1 else { return .failed }
    let app = NSApplication.shared
    app.setActivationPolicy(.regular)
    // Route explicit paste/select shortcuts through AppKit's secure editor.
    let menu = NSMenu()
    let appItem = NSMenuItem()
    appItem.submenu = NSMenu()
    menu.addItem(appItem)
    let edit = NSMenu(title: "编辑")
    edit.addItem(withTitle: "粘贴", action: #selector(NSText.paste(_:)), keyEquivalent: "v")
    edit.addItem(withTitle: "全选", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
    let editItem = NSMenuItem()
    editItem.submenu = edit
    menu.addItem(editItem)
    app.mainMenu = menu
    app.finishLaunching()
    let alert = NSAlert()
    let saveOnly = card == nil
    if let card {
        alert.messageText = "LeftCue · 连接\(service.name)余额"
        alert.informativeText = """
        输入或粘贴 \(String(reflecting: card)) 对应的 API Key。

        \(service.scope)手填的密钥仅保存在本机钥匙串，解除授权时移除。
        """
    } else {
        alert.messageText = "LeftCue · 新增 \(service.name) API Key"
        alert.informativeText = "密钥仅存入本机钥匙串。\(service.saveNotice)\n\n别名会在账号设置中显示，请勿填写密钥。"
    }
    let submit = alert.addButton(withTitle: "下一步")
    alert.addButton(withTitle: "取消").keyEquivalent = "\u{1b}"
    let setup = KeySetup(service: service, saveOnly: saveOnly, submit: submit)
    let field = setup.field
    alert.accessoryView = setup.accessory()
    alert.window.initialFirstResponder = field
    alert.window.isRestorable = false
    defer { withExtendedLifetime(setup) {} }
    let watchdog = Timer(timeInterval: 1, repeats: true) { _ in
        if getppid() != parent { exit(1) }
    }
    RunLoop.main.add(watchdog, forMode: .common)
    defer {
        watchdog.invalidate()
        field.stringValue = ""
    }
    app.activate()
    guard alert.runModal() == .alertFirstButtonReturn else { return .canceled }
    let alias = setup.alias
    guard getppid() == parent, validInput(field.stringValue, alias: alias) else { return .failed }
    var bytes = Array(field.stringValue.utf8)
    defer { bytes.withUnsafeMutableBytes { _ = $0.initializeMemory(as: UInt8.self, repeating: 0) } }
    field.stringValue = ""
    let title = card ?? alias
    let target = service.name + (title.isEmpty ? "" : " · \(title)")
    let review = NSAlert()
    review.messageText = saveOnly ? "保存这把 API Key？" : "确认绑定手填密钥？"
    let action = saveOnly
        ? "仅保存到本机钥匙串，不绑定账号、不替换现有密钥，也不查询余额。\(service.saveNotice)"
        : "确认后用该密钥查询余额。查询成功后保存到本机钥匙串，供手动和自动刷新使用。"
    review.informativeText = """
    \(target)
    \(keyPreview(bytes))

    \(action)
    """
    let cancel = review.addButton(withTitle: "取消")
    cancel.keyEquivalent = "\u{1b}"
    let confirm = review.addButton(withTitle: saveOnly ? "确认保存" : "确认绑定")
    confirm.keyEquivalent = ""
    review.window.defaultButtonCell = nil
    review.window.isRestorable = false
    guard review.runModal() == .alertSecondButtonReturn else { return .canceled }
    guard getppid() == parent else { return .failed }
    if saveOnly {
        let header = Array((alias + "\n").utf8)
        guard header.withUnsafeBytes({ write(resultFD, $0.baseAddress, $0.count) == $0.count }) else { return .failed }
    }
    let written = bytes.withUnsafeBytes { write(resultFD, $0.baseAddress, $0.count) == $0.count }
    return written ? .accepted : .failed
}

MainActor.assumeIsolated {
    #if TESTING
    // No window, Keychain access or network. Exercise both request modes.
    precondition(parseRequest("save:deepseek")?.0 == .deepseek)
    precondition(parseRequest("save:bigmodel")?.0 == .bigmodel)
    precondition(parseRequest("save:gemini")?.0 == .gemini)
    precondition(parseRequest("save:gemini")?.1 == nil)
    precondition(parseRequest("gemini\nCard") == nil)
    precondition(parseRequest("deepseek\nCard")?.1 == "Card")
    precondition(parseRequest("deepseek\n") == nil && parseRequest("save:deepseek\nCard") == nil)
    precondition(validInput("fixture", alias: "") && validInput("fixture", alias: "测试"))
    precondition(!validInput("", alias: "测试") && !validInput("fixture", alias: "fixture"))
    precondition(!validInput("sample", alias: "sk-testonly-fake-example-01"))
    precondition(!validInput("sample", alias: "fakeexample.secret02"))
    precondition(!validInput("sample", alias: "AIza-gemini-unit-fixture-03"))
    precondition(Service.gemini.saveNotice.contains("不支持同步预付余额"))
    precondition(!validInput("fixture", alias: "test\n") && !validInput("fixture", alias: String(repeating: "A", count: 65)))
    precondition(keyPreview(Array("fixture".utf8)) == "fi••••re" && keyPreview(Array("abcd".utf8)) == "••••")
    #else
    guard let (service, alias) = request() else { exit(1) }
    exit(confirm(service, alias).rawValue)
    #endif
}
