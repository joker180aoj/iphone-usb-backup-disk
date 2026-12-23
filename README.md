# iPhone USB 备份盘

用一根数据线，把闲置 iPhone 的一部分存储空间挂载为 Mac 上的 APFS 卷。可在支持选择备份位置的微信和 QQ 版本中指定独立目录，也能从访达复制文件。无需在手机上安装 App、越狱或安装 macFUSE。

**[下载 v1.3 安装包（DMG，Apple 芯片）](https://github.com/joker180aoj/iphone-usb-backup-disk/releases/download/v1.3/iPhone-USB-Backup-Disk-1.3-arm64.dmg)** · [发布记录](https://github.com/joker180aoj/iphone-usb-backup-disk/releases) · [使用说明](GUIDE.md) · [测试与限制](REVIEW.md)

> **实验版**。已通过模拟手机存储和真实 macOS 挂载测试。尚未在真机上验证 iOS 配对、持续写入或微信、QQ 恢复。请保留原始记录和另一份独立副本。

## 安装与兼容性

打开 DMG，将「iPhone USB 备份盘」拖到「应用程序」。使用本地临时签名，未经过 Apple 公证，macOS 可能阻止首次打开。请核对来源及发布页的 SHA-256，也可自行构建。

| 项目 | 要求与验证范围 |
| --- | --- |
| Mac | Apple 芯片，macOS 14.0 或更高版本。在 macOS 26.6.1 构建和测试。 |
| iPhone | 保留 iPhone X 和 iOS 16.x 的适配，扩展到其他可配对的 iPhone。机型名称在本地识别，机型和系统版本均未经过逐台实测。 |
| 连接 | 仅 USB，使用支持数据传输的 Lightning 或 USB-C 线。需先在访达和手机上完成信任配对。 |
| 读写条件 | 能访问 iOS 媒体文件服务（AFC）、获取独占锁，并通过临时文件的定位写入、调整大小、改名、读回和清理检查。 |
| 聊天软件 | Mac 版需允许指定备份目录并接受 APFS 映像卷。先验证小会话的备份、重新挂载和恢复。 |

v1.3 沿用旧版的应用标识、映像目录和卷名。升级前请先安全弹出并退出旧版。无需重命名手机文件或修改已有备份路径。

## 使用

1. 连接并解锁 iPhone，在访达和手机上确认信任。插拔后点「刷新设备」。
2. 多台设备时手动选择。核对机型、名称、系统版本、序列号后四位和设备 ID 后六位。每次测速或挂载前都会显示目标确认框。
3. 「检查连接」只读获取系统信息和容量。「测速」用 32 MiB 随机数据检验写入及读回。「挂载备份盘」在兼容性检查通过后创建或复用手机媒体区的 `/MacChatBackupX/ChatBackup.sparsebundle`。
4. 在聊天软件的备份目录选择器按 ⇧⌘G，粘贴对应路径。请勿迁移日常聊天数据库。

| 软件 | 备份目录 |
| --- | --- |
| 微信 | `/Volumes/iPhoneX-Backup/WeChat` |
| QQ | `/Volumes/iPhoneX-Backup/QQ` |

挂载后可查看手机和备份盘的可用空间、映像占用以及两个目录的大小。备份结束后先停止写入，点「安全弹出」，确认已弹出后才能拔线。

## 构建和测试

在 Apple 芯片 Mac 上使用 Xcode 开发者工具、Swift 6 和 Go 1.27。首次获取依赖需要联网。若从网页下载源码后脚本没有执行权限，可直接用 Bash 运行。

```sh
bash test.sh
bash build.sh
```

输出为当前目录的 `iPhone USB 备份盘.app`。脚本会生成图标和依赖许可文本，执行本地临时签名及签名检查。未经过 Apple 公证。

下面的可选集成测试使用本地临时文件模拟 iPhone，需要 Mac 自带的磁盘映像、NFS 挂载工具及开发者工具提供的 Python 3。请先弹出同名卷。测试会短暂占用 `/Volumes/iPhoneX-Backup`，不会连接真机。

```sh
TEST_MAC_MOUNT=1 bash test.sh
```

## 代码结构

| 文件 | 用途 |
| --- | --- |
| `PhoneDiskApp.swift`、`PhoneDisk.swift` | SwiftUI 与 AppKit 窗口、目标确认和状态更新 |
| `device.go`、`models.go`、`afc.go`、`compatibility.go` | [go-ios](https://github.com/danielpaulus/go-ios) 的 USB 配对会话、设备核对、AFC 文件操作与挂载前检查 |
| `storage.go`、`readcache.go` | 手机专用目录、只读数据缓存及缓存失效 |
| `bridge.go`、`image.go` | [go-nfs](https://github.com/willscott/go-nfs) 本机临时卷、APFS 稀疏映像和弹出 |
| `main.go`、`usage.go` | 检查、测速、挂载、容量与目录统计、进程间消息 |
| `*_test.go`、`PhoneDiskTests.swift` | 模拟设备、状态测试和 macOS 集成验证，均不编入发布程序 |

## 数据与限制

映像本身未额外加密。应用只通过 Mac 本机回环地址建立临时 NFS 挂载，不向局域网其他机器开放服务。连接 iPhone 的数据只走 USB。程序不上传备份内容，不会自动切换到其他手机，也不控制充电。设备掉线、强制退出或写满可能损坏整个映像。
