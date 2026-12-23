import SwiftUI

@main struct PhoneDiskApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) var delegate
    @StateObject var model = DiskModel.shared
    var body: some Scene {
        Window("iPhone USB 备份盘", id: "main") { Home(model: model) }
            .windowResizability(.contentSize)
            .commands {
                CommandGroup(replacing: .newItem) {}
                CommandGroup(replacing: .windowSize) {}
            }
    }
}
