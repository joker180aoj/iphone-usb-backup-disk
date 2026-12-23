# iPhone X 备份盘

在 Apple 芯片 Mac 上，通过 Lightning 数据线把一台已配对的 iPhone X 挂载为 APFS 备份盘。微信和 QQ 可分别使用独立目录。应用只连接 USB 设备，不需要越狱、手机端 App、macFUSE 或额外的网卡。

**实验版本 1.2**。已用模拟设备和真实 macOS 挂载验证读写流程，仍需真机验证。请保留原始记录及另一份独立备份。

## 支持范围

| 项目 | 范围 |
| --- | --- |
| Mac | Apple 芯片，最低 macOS 14.0。在 macOS 26.6.1 构建并测试。未提供 Intel 版。 |
| iPhone | 仅允许 iPhone X 的 `iPhone10,3` 和 `iPhone10,6`。适配目标为 iOS 16.x，按机型及设备身份检查，未限定具体小版本。 |
| 连接 | 仅 USB。Mac 和手机须通过访达完成信任配对。只用 iOS 标准媒体文件服务，不读取手机上的聊天数据库。 |
| 聊天软件 | 目标软件需支持在 Mac 端指定备份目录并接受 APFS 映像卷。请分别验证小会话备份、重新挂载和恢复。 |

Apple [安全性发布记录](https://support.apple.com/zh-cn/100100)列出了 iPhone X 对 iOS 16.7.16 的支持。[iOS 16 更新说明](https://support.apple.com/zh-cn/101566)可用于查阅各版本。Apple 的机型支持范围不能证明本工具在每个小版本都能读写。

## 使用

1. 连接并解锁 iPhone，在访达和手机上确认信任。打开应用，插拔后点「刷新设备」。
2. 多台设备时必须手动选择。在「设置 → 通用 → 关于本机」核对序列号后四位。名称或尾号相同可再核对设备 ID 后六位，访达中可点设备信息切换到 UDID。测速或挂载前会再次展示目标。
3. 「检查连接」只读取目标机型、系统版本和文件服务容量。「测速」会写入临时数据并读回校验。「挂载备份盘」会创建或复用手机媒体区的 `/MacChatBackupX/ChatBackup.sparsebundle`。
4. 在备份目录选择器中按 ⇧⌘G，粘贴下列路径之一。请勿迁移日常聊天数据库。

| 软件 | 路径 |
| --- | --- |
| 微信 | `/Volumes/iPhoneX-Backup/WeChat` |
| QQ | `/Volumes/iPhoneX-Backup/QQ` |

备份完成后，先停写，再点「安全弹出」，确认已弹出后才能拔线。更多说明见 [GUIDE.md](GUIDE.md)，测试范围与局限见 [REVIEW.md](REVIEW.md)。

## 构建和测试

在 Apple 芯片 Mac 上使用 Xcode 开发者工具、Swift 6 和 Go 1.27。首次获取依赖需要联网。若从网页下载源码后脚本没有执行权限，可直接用 Bash 运行。

```sh
bash test.sh
bash build.sh
```

输出为当前目录的 `iPhone X 备份盘.app`。脚本会生成图标和依赖许可文本，执行本地临时签名及签名检查。未经过 Apple 公证。

下面的可选集成测试使用本地临时文件模拟 iPhone，需要 Mac 自带的磁盘映像、NFS 挂载工具及开发者工具提供的 Python 3。请先弹出同名卷。测试会短暂占用 `/Volumes/iPhoneX-Backup`，不会连接真机。

```sh
TEST_MAC_MOUNT=1 bash test.sh
```

## 代码结构

| 文件 | 用途 |
| --- | --- |
| `PhoneDiskApp.swift`、`PhoneDisk.swift` | SwiftUI 与 AppKit 窗口、目标确认和状态更新 |
| `device.go`、`afc.go` | [go-ios](https://github.com/danielpaulus/go-ios) 的 USB 配对会话、设备核对和 AFC 文件操作 |
| `storage.go`、`readcache.go` | 手机专用目录、只读数据缓存及缓存失效 |
| `bridge.go`、`image.go` | [go-nfs](https://github.com/willscott/go-nfs) 本机临时卷、APFS 稀疏映像和弹出 |
| `main.go`、`usage.go` | 检查、测速、挂载、容量与目录统计、进程间消息 |
| `*_test.go`、`PhoneDiskTests.swift` | 模拟设备、状态测试和 macOS 集成验证，均不编入发布程序 |

## 数据与限制

映像本身未额外加密。应用只通过 Mac 本机回环地址建立临时 NFS 挂载，不向局域网其他机器开放服务。连接 iPhone 的数据只走 USB。程序不上传备份内容，不会自动切换到其他手机，也不控制充电。设备掉线、强制退出或写满可能损坏整个映像。
