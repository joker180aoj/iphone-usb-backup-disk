import AppKit
import SwiftUI

struct FreeSpace: Decodable {
    let phoneTotal, phoneFree, diskTotal, diskFree: UInt64
}
struct Folders: Decodable {
    let wechat, qq: UInt64?
}
struct ImageUsage: Decodable {
    let bytes: UInt64
    let estimated: Bool
}
func amount(_ n: UInt64?) -> String {
    guard let n else { return "—" }
    if n < 1000 { return "\(n) B" }
    let unit = n >= 1_000_000_000 ? "GB" : n >= 1_000_000 ? "MB" : "KB"
    let v = Double(n) / (unit == "GB" ? 1e9 : unit == "MB" ? 1e6 : 1e3)
    return String(format: v < 10 ? "%.2f" : "%.1f", v) + " " + unit
}
struct PhoneChoice: Decodable, Identifiable {
    let id, name, model, version, serial, tail, reason: String
    var allowed: Bool { reason.isEmpty }
    var identifier: String {
        if !serial.isEmpty { return "序列号 …" + serial }
        if !tail.isEmpty { return "设备 ID …" + tail }
        return "标识未知"
    }
    var compact: String {
        [model, name].filter { !$0.isEmpty }.joined(separator: "  ·  ")
    }
    var shortIDs: String {
        if !serial.isEmpty && !tail.isEmpty { return identifier + "  ·  ID …" + tail }
        return identifier
    }
    var description: String {
        var parts = [name, model]
        if !version.isEmpty { parts.append("iOS " + version) }
        parts.append(identifier)
        if !serial.isEmpty && !tail.isEmpty { parts.append("设备 ID …" + tail) }
        if !allowed { parts.append(reason) }
        return parts.filter { !$0.isEmpty }.joined(separator: "  ·  ")
    }
}

struct ResultLine: Decodable {
    let devices: [PhoneChoice]?
    let space: FreeSpace?
    let folders: Folders?
    let image: ImageUsage?

    let kind, text: String
    let write, read, delay: Double?
}

enum DiskCommand: String { case list, check, speed, mount }

@MainActor final class DiskModel: ObservableObject {
    static let shared = DiskModel()
    @Published private(set) var devices: [PhoneChoice] = []
    @Published private(set) var selected: PhoneChoice?
    private var hadSelection = false
    @Published var active = false
    @Published var ready = false
    @Published var ejecting = false
    @Published var message = ""
    @Published var state = "idle"
    @Published var speedResult: ResultLine?
    @Published var space: FreeSpace?
    @Published var folders: Folders?
    @Published var image: ImageUsage?
    @Published var scanning = false
    @Published var scanNote = ""
    @Published var lastScan: Date?
    var canStart: Bool { !active && selected != nil }
    func canLaunch(_ mode: DiskCommand, confirmedID: String? = nil) -> Bool {
        guard !active else { return false }
        if mode == .list { return true }
        guard let selected, selected.allowed else { return false }
        return mode == .check || selected.id == confirmedID
    }
    func select(_ phone: PhoneChoice) {
        guard !active, let target = devices.first(where: { $0.id == phone.id && $0.allowed }) else {
            return
        }
        selected = target
        hadSelection = true
        speedResult = nil
        state = "devices"
        message = ""
    }
    private func replaceDevices(_ list: [PhoneChoice]) {
        devices = list
        // Never infer a different destination from a previous selection.
        let previous = selected?.id
        selected = nil
        if list.count == 1, let item = list.first, item.allowed, !hadSelection || previous == item.id {
            selected = item
            hadSelection = true
        }
        if previous != selected?.id { speedResult = nil }
    }

    var canRefresh: Bool { ready && !scanning && !ejecting && (state == "ready" || state == "low") }
    func clearSizes() {
        space = nil
        folders = nil
        image = nil
        lastScan = nil
        scanning = false
        scanNote = ""
    }
    func refresh() {
        guard canRefresh, let input else { return }
        scanning = true
        scanNote = ""
        do { try input.fileHandleForWriting.write(contentsOf: Data("refresh\n".utf8)) } catch {
            scanning = false
            scanNote = "刷新失败，请检查连接"
        }
    }
    var canEject: Bool { active && (ready || state == "busy") && !ejecting }
    var busy: Bool { active && (!ready || ejecting) && state != "busy" }
    var success: Bool { ready || ["done", "speed", "checked"].contains(state) }
    var problem: Bool { ["warning", "busy", "error", "low", "changed"].contains(state) }
    let root = "/Volumes/iPhoneX-Backup"
    private var current: Process?
    private var input: Pipe?
    private var activity: NSObjectProtocol?
    var title: String {
        switch state {
        case "devices":
            if devices.isEmpty { return "未检测到 USB 设备" }
            if selected != nil { return "请核对备份目标" }
            return devices.contains(where: { $0.allowed }) ? "请选择备份目标" : "没有可选的 iPhone"
        case "changed": return "请重新选择设备"
        case "error": return "操作未完成"
        case "warning", "low": return "请先停止备份"
        case "busy": return "尚未弹出"
        case "progress": return ejecting ? "正在安全弹出" : "正在处理"
        case "ready": return "备份盘已挂载"
        case "done": return "已安全弹出"
        case "speed": return "测速完成"
        case "checked": return "已连接到手机文件服务"
        default: return "准备连接"
        }
    }
    var details: String {
        if state == "devices" || state == "idle" {
            if let phone = selected {
                let os = phone.version.isEmpty ? "" : "iOS " + phone.version + "。"
                if phone.serial.isEmpty { return os + "未读到序列号，请在访达中核对设备 ID 的最后六位。确认目标后点「检查连接」。" }
                return os + "请在「设置 → 通用 → 关于本机」中核对序列号后四位。确认目标后点「检查连接」。"
            }
            if devices.isEmpty { return "用 Lightning 或 USB-C 数据线连接并解锁 iPhone。在访达和手机上确认信任，再点「刷新设备」。" }
            if !devices.contains(where: { $0.allowed }) {
                return devices.count == 1
                    ? devices[0].description + "。请检查后刷新设备。" : "请在设备菜单查看原因，确认已解锁并信任这台 Mac，再刷新设备。"
            }
            return "请在上方菜单选择 iPhone。可在「设置 → 通用 → 关于本机」中核对序列号后四位。"
        }
        if state == "ready" {
            if let s = space {
                return "可用空间以较小的一项为准，当前约 \(amount(min(s.diskFree, s.phoneFree)))。请预留空间给系统。"
            }
            return "可以在微信或 QQ 中选择下方对应的备份位置。"
        }
        return message
    }
    func launch(_ mode: DiskCommand, confirmedID: String? = nil) {
        guard canLaunch(mode, confirmedID: confirmedID) else { return }
        var arguments = [mode.rawValue]
        if mode != .list {
            guard let selected, selected.allowed else { return }
            arguments.append(selected.id)
        }
        guard
            let binary = Bundle.main.executableURL?.deletingLastPathComponent().appendingPathComponent(
                "PhoneStorage"),
            FileManager.default.isExecutableFile(atPath: binary.path)
        else {
            state = "error"
            message = "缺少配套程序。请重新解压完整的 App 后打开。"
            return
        }
        let job = Process()
        let inputPipe = Pipe()
        let output = Pipe()
        job.executableURL = binary
        job.arguments = arguments
        job.standardInput = inputPipe
        job.standardOutput = output
        job.standardError = FileHandle.nullDevice
        current = job
        input = inputPipe
        state = "progress"
        active = true
        ready = false
        ejecting = false
        message = mode == .list ? "正在查找 USB 设备…" : "正在核对所选 iPhone…"
        clearSizes()
        if mode == .speed { speedResult = nil }
        do { try job.run() } catch {
            active = false
            current = nil
            input = nil
            state = "error"
            message = "启动失败，\(error.localizedDescription)"
            return
        }
        activity = ProcessInfo.processInfo.beginActivity(
            options: [.idleSystemSleepDisabled, .userInitiated], reason: "iPhone USB 备份盘正在传输数据")
        Task {
            do {
                for try await line in output.fileHandleForReading.bytes.lines {
                    guard let item = try? JSONDecoder().decode(ResultLine.self, from: Data(line.utf8)) else {
                        continue
                    }
                    self.receive(item)
                }
            } catch { self.message = "服务通信中断。请检查手机连接和访达中的挂载状态。" }
            if let a = activity {
                ProcessInfo.processInfo.endActivity(a)
                activity = nil
            }
            if !["devices", "changed", "done", "error", "speed", "checked"].contains(state) {
                state = "error"
                message = "连接程序意外结束。请停止备份，检查访达中的磁盘，并保留原始聊天记录。"
            }
            if mode == .list && state != "devices" { replaceDevices([]) }
            current = nil
            input = nil
            active = false
            ready = false
            ejecting = false
            clearSizes()
        }
    }
    func receive(_ r: ResultLine) {
        if let newSpace = r.space { space = newSpace }
        switch r.kind {
        case "devices": replaceDevices(r.devices ?? [])
        case "changed": replaceDevices([])
        case "space": return
        case "scanning":
            scanning = true
            scanNote = ""
            return
        case "folders":
            folders = r.folders
            return
        case "measured":
            image = r.image
            scanning = false
            scanNote = r.text
            lastScan = Date()
            return
        case "scanError":
            image = nil
            scanning = false
            scanNote = r.text
            return
        case "speed": speedResult = r
        case "ready": ready = true
        case "done", "error":
            ready = false
            clearSizes()
        case "warning":
            clearSizes()
            ejecting = false
        case "busy":
            scanning = false
            ejecting = false
        case "low": if ejecting { return }
        default: break
        }
        state = r.kind
        message = r.text
    }
    func eject() {
        guard canEject, let input = input else { return }
        ejecting = true
        state = "progress"
        message = "正在等待写入完成，请保持连接。"
        do { try input.fileHandleForWriting.write(contentsOf: Data("eject\n".utf8)) } catch {
            ejecting = false
            state = "busy"
            message = "未收到弹出请求，请在访达中推出备份盘。"
        }
    }
    func show(_ name: String) {
        guard ready && !problem && !ejecting else { return }
        _ = NSWorkspace.shared.open(URL(fileURLWithPath: root + "/" + name))
    }
}

@MainActor final class AppDelegate: NSObject, NSApplicationDelegate {
    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.setActivationPolicy(.regular)
        NSApp.activate(ignoringOtherApps: true)
        if let w = NSApplication.shared.windows.first {
            w.styleMask.remove(.resizable)
            w.titleVisibility = .hidden
            w.titlebarAppearsTransparent = true
            w.center()
        }
    }
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        !DiskModel.shared.active
    }
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        if !DiskModel.shared.active { return .terminateNow }
        let alert = NSAlert()
        alert.messageText = "备份盘仍在使用"
        alert.informativeText = "请等操作完成，停止微信和 QQ 的备份并点「安全弹出」，再退出。"
        alert.addButton(withTitle: "返回")
        alert.runModal()
        return .terminateCancel
    }
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        if !flag { sender.windows.first?.makeKeyAndOrderFront(nil) }
        return true
    }
}

struct FolderRow: View {
    let title, name, symbol: String
    let color: Color
    @ObservedObject var model: DiskModel
    @State private var copied = false
    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: symbol).symbolRenderingMode(.hierarchical)
                .foregroundStyle(color).font(.system(size: 21, weight: .medium)).frame(width: 30)
            VStack(alignment: .leading, spacing: 4) {
                Text(title).font(.system(size: 14, weight: .medium))
                Text(model.root + "/" + name).font(.system(size: 12, design: .monospaced))
                    .foregroundStyle(.secondary).textSelection(.enabled)
            }
            Spacer()
            let length = name == "WeChat" ? model.folders?.wechat : model.folders?.qq
            Text(amount(length)).monospacedDigit().font(.system(size: 13, weight: .medium))
                .foregroundStyle(length == nil ? .secondary : .primary)
                .help("目录内常规文件的大小合计，同一目录中的硬链接只计一次")
            Button {
                let cb = NSPasteboard.general
                cb.clearContents()
                cb.setString(model.root + "/" + name, forType: .string)
                copied = true
                DispatchQueue.main.asyncAfter(deadline: .now() + 1.6) { copied = false }
            } label: {
                Image(systemName: copied ? "checkmark" : "doc.on.doc").frame(width: 18)
            }
            .buttonStyle(.borderless).help("复制目录路径").accessibilityLabel("复制" + title + "备份路径")
            Button("打开") { model.show(name) }.disabled(!model.ready || model.problem || model.ejecting)
        }.padding(.vertical, 11).padding(.horizontal, 15)
    }
}

struct SpaceMeter: View {
    let title: String
    let total, free: UInt64?
    let tint: Color
    var value: Double {
        guard let total, let free, total > 0 else { return 0 }
        return max(0, min(1, 1 - Double(free) / Double(total)))
    }
    var body: some View {
        HStack(spacing: 12) {
            Text(title).font(.system(size: 13, weight: .medium))
                .frame(width: 70, alignment: .leading)
            GeometryReader { geo in
                Capsule().fill(.secondary.opacity(0.15))
                    .overlay(alignment: .leading) {
                        Capsule().fill(value >= 0.90 ? Color.orange : tint)
                            .frame(width: geo.size.width * value)
                    }
            }.frame(height: 7)
                .accessibilityLabel("已用")
                .accessibilityValue(total == nil ? "未连接" : String(format: "%.1f%%", value * 100))
            Text("可用 " + amount(free)).frame(width: 110, alignment: .trailing)
            Text("共 " + amount(total)).foregroundStyle(.secondary).frame(width: 95, alignment: .trailing)
        }.monospacedDigit().font(.system(size: 12))
    }
}

struct CapacityPanel: View {
    @ObservedObject var model: DiskModel
    @State private var explain = false
    var body: some View {
        VStack(alignment: .leading, spacing: 9) {
            HStack(spacing: 7) {
                Text("容量统计").font(.system(size: 14, weight: .semibold))
                Button {
                    explain.toggle()
                } label: {
                    Image(systemName: "info.circle")
                }
                .buttonStyle(.borderless).help("了解统计方式")
                .popover(isPresented: $explain) {
                    VStack(alignment: .leading, spacing: 10) {
                        Text("如何计算占用").font(.headline)
                        Text("进度条显示已用比例。iPhone 的总量和可用量来自手机数据分区，备份盘的容量上限在首次创建时确定。")
                        Text("映像占用按手机报告的已分配块数汇总，包含文件系统开销。缺少块数时，按映像文件大小估算。")
                        Text("微信和 QQ 分别显示目录内文件大小。删除文件后，映像未必立即缩小。备份进行中数据会变化，完成后可手动刷新。")
                    }.font(.system(size: 13)).lineSpacing(3).fixedSize(horizontal: false, vertical: true)
                        .padding(18).frame(width: 335)
                }
                Spacer()
                if model.scanning {
                    ProgressView().controlSize(.small)
                    Text(model.folders == nil ? "正在统计目录…" : "正在核对映像…")
                        .foregroundStyle(.secondary)
                } else if !model.scanNote.isEmpty {
                    Text(model.scanNote).foregroundStyle(.orange)
                } else if let time = model.lastScan {
                    Text("最近统计 " + time.formatted(date: .omitted, time: .standard))
                        .foregroundStyle(.secondary).monospacedDigit()
                } else {
                    Text(model.ready ? "等待读取" : "挂载后自动统计").foregroundStyle(.secondary)
                }
                Button {
                    model.refresh()
                } label: {
                    Label("刷新", systemImage: "arrow.clockwise")
                }
                .buttonStyle(.borderless).disabled(!model.canRefresh).help("重新统计容量及目录大小")
            }.font(.system(size: 12))
            VStack(spacing: 11) {
                SpaceMeter(
                    title: "iPhone", total: model.space?.phoneTotal, free: model.space?.phoneFree, tint: .blue
                )
                SpaceMeter(
                    title: "备份盘", total: model.space?.diskTotal, free: model.space?.diskFree, tint: .teal)
                Divider()
                HStack(spacing: 6) {
                    Image(systemName: "internaldrive").foregroundStyle(.secondary)
                    Text("备份映像在手机上的占用").font(.system(size: 13))
                    Spacer()
                    if model.image?.estimated == true {
                        Text("估算").font(.caption).foregroundStyle(.secondary)
                    }
                    Text(amount(model.image?.bytes)).monospacedDigit().font(
                        .system(size: 14, weight: .semibold)
                    )
                    .foregroundStyle(model.image == nil ? .secondary : .primary)
                }
            }.padding(.vertical, 13).padding(.horizontal, 15)
                .background(Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 14))
        }
    }
}

struct Home: View {
    @ObservedObject var model: DiskModel
    @State private var guide = false
    @State private var confirming = false
    @State private var pending = DiskCommand.mount
    @State private var pendingTarget: PhoneChoice?
    private func write(_ command: DiskCommand) {
        guard model.canStart else { return }
        pending = command
        pendingTarget = model.selected
        confirming = true
    }
    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack(spacing: 14) {
                Image(nsImage: NSApplication.shared.applicationIconImage)
                    .resizable().interpolation(.high).frame(width: 61, height: 61)
                VStack(alignment: .leading, spacing: 5) {
                    Text("iPhone USB 备份盘").font(.system(size: 24, weight: .semibold))
                    Text("把闲置 iPhone 挂载为 Mac 的备份盘").font(.system(size: 13)).foregroundStyle(.secondary)
                }
                Spacer()
                Button {
                    guide.toggle()
                } label: {
                    Label("使用说明", systemImage: "questionmark.circle")
                }
                .buttonStyle(.borderless)
                .popover(isPresented: $guide, arrowEdge: .bottom) {
                    VStack(alignment: .leading, spacing: 13) {
                        Text("如何备份").font(.title3.bold())
                        Text("1. 用数据线连接 iPhone，解锁并信任 Mac，点「刷新设备」。核对名称、型号和尾号，点「检查连接」做只读检查。确认目标后，可点「测速」验证写入。")
                        Text("2. 点「挂载备份盘」。确认后会用临时文件检查兼容性。首次将在手机媒体区创建 APFS 映像并重新挂载验证。映像未另加密，请设置锁屏密码。")
                        Text("3. 在聊天软件的备份目录选择窗口按 ⇧⌘G，粘贴对应路径并确认。仅选择备份位置，请勿迁移日常聊天数据库。")
                        Text("4. 先备份一个小会话。安全弹出再挂载，检查聊天软件能否识别和恢复。保留原始聊天记录及另一份副本。")
                        Text("5. 备份期间保持 USB 连接。等微信或 QQ 完成写入，再点「安全弹出」。看到已弹出的提示后才能拔线。")
                        Divider()
                        Text("实验版。机型识别通过后，还需验证当前 iOS 的文件服务。备份期间请勿合盖或强制退出。")
                            .foregroundStyle(.secondary)
                    }.font(.system(size: 13)).lineSpacing(3).fixedSize(horizontal: false, vertical: true)
                        .padding(21).frame(width: 385)
                }
            }
            HStack {
                Label("USB 直连", systemImage: "cable.connector")
                    .font(.system(size: 13, weight: .medium))
                Menu {
                    ForEach(model.devices) { phone in
                        Button {
                            model.select(phone)
                        } label: {
                            if model.selected?.id == phone.id {
                                Label(phone.description, systemImage: "checkmark")
                            } else {
                                Text(phone.description)
                            }
                        }.disabled(!phone.allowed)
                    }
                } label: {
                    Text(
                        model.selected?.compact
                            ?? (model.devices.isEmpty ? "未选择设备" : "选择目标设备（共 \(model.devices.count) 台）")
                    )
                    .lineLimit(1).truncationMode(.tail)
                }
                .frame(maxWidth: .infinity)
                .accessibilityLabel("目标设备")
                .help(model.selected?.description ?? "按型号和序列号尾号选择备份目标")
                .disabled(model.active || model.devices.isEmpty)
                Button("刷新设备", systemImage: "arrow.clockwise") { model.launch(.list) }
                    .disabled(model.active)
            }
            HStack {
                Text(model.selected?.shortIDs ?? "请先确认目标手机")
                    .font(.system(size: 13)).foregroundStyle(.secondary)
                Spacer()
                if model.active && (model.ready || model.state == "busy") {
                    Button("安全弹出", systemImage: "eject.fill") { model.eject() }
                        .controlSize(.large).buttonStyle(.borderedProminent).disabled(!model.canEject)
                } else {
                    Button("检查连接") { model.launch(.check) }.controlSize(.large).disabled(!model.canStart)
                        .help("只读检查 iPhone 的系统版本和文件服务，不写入备份")
                    Button("测速") { write(.speed) }.controlSize(.large).disabled(!model.canStart)
                    Button("挂载备份盘") { write(.mount) }.controlSize(.large)
                        .buttonStyle(.borderedProminent).disabled(!model.canStart)
                }
            }
            HStack(alignment: .top, spacing: 12) {
                if model.busy {
                    ProgressView().controlSize(.small).frame(width: 20, height: 21)
                } else {
                    Image(
                        systemName: model.problem
                            ? "exclamationmark.triangle.fill"
                            : model.success ? "checkmark.circle.fill" : "info.circle.fill"
                    )
                    .font(.system(size: 17)).foregroundStyle(
                        model.problem ? Color.orange : model.success ? .green : .accentColor
                    )
                    .frame(width: 20, height: 21)
                }
                VStack(alignment: .leading, spacing: 5) {
                    Text(model.title).font(.system(size: 14, weight: .semibold))
                    Text(model.details).font(.system(size: 13)).foregroundStyle(.secondary)
                        .lineSpacing(2).fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
                }
                Spacer(minLength: 0)
            }.padding(14).frame(maxWidth: .infinity, minHeight: 89, alignment: .leading)
                .background(
                    (model.problem ? Color.orange : model.ready ? Color.green : Color.accentColor).opacity(
                        0.075),
                    in: RoundedRectangle(cornerRadius: 14))
            CapacityPanel(model: model)
            VStack(alignment: .leading, spacing: 9) {
                HStack {
                    Text("备份位置与文件大小").font(.system(size: 14, weight: .semibold))
                    Spacer()
                    Text("在目录选择窗口按 ⇧⌘G 粘贴路径").font(.system(size: 12)).foregroundStyle(.secondary)
                }
                VStack(spacing: 0) {
                    FolderRow(
                        title: "微信", name: "WeChat", symbol: "bubble.left.and.bubble.right.fill", color: .green,
                        model: model)
                    Divider().padding(.leading, 58)
                    FolderRow(
                        title: "QQ", name: "QQ", symbol: "ellipses.bubble.fill", color: .blue, model: model)
                }.background(
                    Color(nsColor: .controlBackgroundColor), in: RoundedRectangle(cornerRadius: 14))
            }
            HStack(spacing: 8) {
                Image(systemName: "speedometer").foregroundStyle(.secondary)
                if let r = model.speedResult, let w = r.write, let read = r.read, let delay = r.delay {
                    Text("上次测速").fontWeight(.medium)
                    Spacer()
                    Text(
                        String(format: "写入 %.1f MB/s   ·   读取 %.1f MB/s   ·   4 KiB 写入 %.2f ms", w, read, delay)
                    )
                    .monospacedDigit().foregroundStyle(.secondary)
                } else {
                    Text("USB 测速").fontWeight(.medium)
                    Spacer()
                    Text("临时写入 32 MiB，读回校验后删除").foregroundStyle(.secondary)
                }
            }.font(.system(size: 12))
            HStack(spacing: 7) {
                Image(systemName: "externaldrive.badge.checkmark")
                Text("先试备份一个小会话。备份完成后请安全弹出，再拔数据线。")
            }.foregroundStyle(.secondary).font(.system(size: 12))
        }.padding(.horizontal, 25).padding(.top, 4).padding(.bottom, 22).frame(width: 590)
            .fixedSize(horizontal: false, vertical: true)
            .background(Color(nsColor: .windowBackgroundColor))
            .background(WindowGuard(active: model.active))
            .onAppear { if model.state == "idle" { model.launch(.list) } }
            .alert("确认写入这台 iPhone？", isPresented: $confirming) {
                Button("取消", role: .cancel) {}
                Button(pending == .speed ? "确认测速" : "确认挂载") {
                    model.launch(pending, confirmedID: pendingTarget?.id)
                }
            } message: {
                Text(
                    (pendingTarget?.description ?? "") + "\n\n将先用临时文件检查读写兼容性。"
                        + (pending == .speed ? "通过后会临时写入 32 MiB 测速数据。" : "通过后会创建或打开备份映像，并写入验证文件。"))
            }
    }
}
struct WindowGuard: NSViewRepresentable {
    let active: Bool
    func makeNSView(context: Context) -> NSView { NSView() }
    func updateNSView(_ nsView: NSView, context: Context) {
        DispatchQueue.main.async {
            nsView.window?.standardWindowButton(.closeButton)?.isEnabled = !active
        }
    }
}
