package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/danielpaulus/go-ios/ios/golog"
	"golang.org/x/sys/unix"
)

type event struct {
	Devices []choice     `json:"devices,omitempty"`
	Space   *freeSpace   `json:"space,omitempty"`
	Folders *folderUsage `json:"folders,omitempty"`
	Image   *footprint   `json:"image,omitempty"`
	Kind    string       `json:"kind"`
	Text    string       `json:"text"`
	Write   float64      `json:"write,omitempty"`
	Read    float64      `json:"read,omitempty"`
	Delay   float64      `json:"delay,omitempty"`
}

func send(v event)      { _ = json.NewEncoder(os.Stdout).Encode(v) }
func tell(k, s string)  { send(event{Kind: k, Text: s}) }
func progress(s string) { tell("progress", s) }

func speed(a *conduit) (result event, err error) {
	const nbytes = 32 << 20
	_, free, e := a.capacity()
	if e != nil {
		return result, e
	}
	if free < 512<<20 {
		return result, errors.New("手机可用空间不足 512 MB，已取消测速。")
	}
	p := mediaRoot + "/speed-" + rand.Text()
	if _, e = a.stat(p); !errors.Is(e, os.ErrNotExist) {
		return result, errors.New("无法安全创建临时测速文件")
	}
	data := make([]byte, nbytes)
	_, _ = rand.Read(data)
	fd, e := a.open(p, 4)
	if e != nil {
		return result, e
	}
	defer func() {
		if removeErr := a.simple(opRemove, cstr(p)); removeErr != nil && err == nil {
			err = errors.New("读回校验通过，但手机上的 32 MiB 测速文件未能清理，请检查连接")
		}
	}()
	progress("正在向手机连续写入 32 MiB 随机数据…")
	start := time.Now()
	_, e = a.write(fd, data)
	if ce := a.closeFile(fd); e == nil {
		e = ce
	}
	t := time.Since(start).Seconds()
	if e != nil {
		return result, e
	}
	progress("正在测试 4 KiB 分散写入延迟…")
	fd, e = a.open(p, 2)
	if e != nil {
		return result, e
	}
	start = time.Now()
	for i := 0; i < 32; i++ {
		off := ((i*1777 + 17) % (nbytes / 4096)) * 4096
		if e = a.seek(fd, uint64(off)); e != nil {
			break
		}
		piece := data[off : off+4096]
		piece[0] ^= 0xff
		if _, e = a.write(fd, piece); e != nil {
			break
		}
	}
	latency := time.Since(start).Seconds() * 1000 / 32
	if ce := a.closeFile(fd); e == nil {
		e = ce
	}
	if e != nil {
		return result, e
	}
	progress("正在从手机逐块读回并核对内容…")
	fd, e = a.open(p, 1)
	if e != nil {
		return result, e
	}
	start = time.Now()
	buf := make([]byte, chunkSize)
	for seen := 0; seen < len(data); {
		var n int
		n, e = a.read(fd, buf[:min(len(data)-seen, len(buf))])
		if e != nil {
			break
		}
		if !bytes.Equal(buf[:n], data[seen:seen+n]) {
			e = errors.New("读回内容不一致，请检查 USB 接口和数据线。")
			break
		}
		seen += n
	}
	rt := time.Since(start).Seconds()
	if ce := a.closeFile(fd); e == nil {
		e = ce
	}
	if e != nil {
		return result, e
	}
	result = event{Kind: "speed", Text: fmt.Sprintf("文件兼容性检查通过，32 MiB 读回一致。传输块上限 %d KiB。", a.limit()>>10), Write: float64(nbytes) / 1e6 / t, Read: float64(nbytes) / 1e6 / rt, Delay: latency}
	return result, nil
}
func mountLoop(a *conduit, commands <-chan string, signals <-chan os.Signal) error {
	v := &session{store: &storage{a: a}}
	startErr := v.start(false)
	stats := measurements{v: v}
	defer stats.stop()
	publish := func(kind string) error {
		space, e := v.space()
		if e != nil {
			return e
		}
		send(event{Kind: kind, Text: space.summary(), Space: &space})
		if space.PhoneFree < 2*gib {
			tell("low", "iPhone 的可用空间已不足 2 GiB。请停止新写入，完成弹出后释放空间。")
		}
		return nil
	}
	if startErr == nil {
		startErr = publish("ready")
		if startErr == nil {
			stats.begin(true)
		}
	}
	tick := time.NewTicker(6 * time.Second)
	defer tick.Stop()
	closing := startErr != nil
	orphan := false
	lost := false
	for {
		if closing {
			stats.stop()
			if err := v.close(); err != nil {
				tell("busy", err.Error())
				closing = false
			} else {
				if startErr != nil {
					return startErr
				}
				if a.ioError.Load() || a.failed.Load() || lost {
					return errors.New("连接或写入出现异常，已卸载。请保留原记录，重新连接并检查本次备份。")
				}
				tell("done", "已安全弹出，可以断开 iPhone。")
				return nil
			}
		}
		select {
		case item, ok := <-stats.reports:
			if !ok {
				stats.stop()
				continue
			}
			if item.Kind == "measured" || item.Kind == "scanError" {
				stats.stop()
			}
			send(item)
		case cmd, ok := <-commands:
			if ok && cmd == "refresh" {
				if !lost && startErr == nil {
					if e := publish("space"); e != nil {
						tell("scanError", "暂时无法刷新容量")
					} else {
						stats.begin(true)
					}
				} else {
					tell("scanError", "设备暂不可用")
				}
				continue
			}
			if !ok {
				orphan = true
				commands = nil
			}
			closing = true
		case <-signals:
			orphan = true
			closing = true
		case <-tick.C:
			if orphan {
				closing = true
				continue
			}
			if v.disk == nil {
				closing = true
				continue
			}
			if ok, e := v.disk.live(); e == nil && !ok {
				closing = true
				continue
			}
			if lost {
				continue
			}
			if a.failed.Load() || a.ioError.Load() {
				stats.stop()
				lost = true
				tell("warning", "手机连接中断或写入失败。请停止备份，再点安全弹出。请勿删除原记录。")
			} else if e := publish("space"); e != nil {
				stats.stop()
				lost = true
				tell("warning", "与备份盘的连接异常。请停止备份，安全弹出后再重新连接。")
			} else if startErr == nil {
				stats.begin(false)
			}
		}
	}
}
func validCommand(args []string) bool {
	if len(args) == 1 {
		return args[0] == "list"
	}
	if len(args) != 2 || (args[0] != "mount" && args[0] != "speed" && args[0] != "check") || len(args[1]) != 64 {
		return false
	}
	_, err := hex.DecodeString(args[1])
	return err == nil
}
func run(args []string) error {
	if !validCommand(args) {
		return errors.New("请从 iPhone USB 备份盘 App 选择目标设备后启动。")
	}
	mode := args[0]
	golog.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	_ = os.Unsetenv("USBMUXD_SOCKET_ADDRESS")
	lock, e := os.OpenFile(filepath.Join(os.TempDir(), fmt.Sprintf("PhoneBackup-%d.lock", os.Getuid())), os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if e != nil {
		return e
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return errors.New("已有备份盘任务正在运行，请等待当前操作完成或先弹出备份盘。")
	}
	progress("正在通过 USB 查找 iPhone…")
	type reply struct {
		a       *conduit
		options []choice
		e       error
	}
	ch := make(chan reply, 1)
	go func() {
		devices, err := listUSB()
		if err != nil {
			ch <- reply{e: err}
			return
		}
		if mode == "list" {
			ch <- reply{options: choices(devices, inspectUSB)}
			return
		}
		a, err := connectUSB(devices, args[1])
		ch <- reply{a: a, e: err}
	}()
	var a *conduit
	select {
	case r := <-ch:
		if r.e != nil {
			return r.e
		}
		if mode == "list" {
			send(event{Kind: "devices", Devices: r.options})
			return nil
		}
		a = r.a
	case <-time.After(30 * time.Second):
		return errors.New("连接超时。请先用 USB 线连接并解锁手机，在访达中确认设备可见。")
	}
	defer a.c.Close()
	if mode == "check" {
		msg, err := probeConnection(a)
		if err != nil {
			return err
		}
		tell("checked", msg)
		return nil
	}
	progress(deviceLabel(a.model, a.version) + "。正在检查可用空间与写入权限…")
	_, free, e := a.capacity()
	if e != nil {
		return errors.New("无法确认手机可用容量，请解锁后重试。")
	}
	if free < 512<<20 {
		return errors.New("手机可用空间不足 512 MiB，已停止。")
	}
	if e = a.ensureRoot(); e != nil {
		return fmt.Errorf("手机文件服务未允许创建或访问专用目录，未挂载 (%w)", e)
	}
	unlock, e := a.hold()
	if e != nil {
		return e
	}
	defer unlock()
	progress("正在用临时文件验证定位写入、调整大小、改名与读回…")
	if e = a.testStorage(); e != nil {
		return fmt.Errorf("%s 的文件兼容性检查失败，未打开备份映像。%w", deviceLabel(a.model, a.version), e)
	}
	progress(fmt.Sprintf("文件兼容性检查通过，单次传输上限 %d KiB。", a.limit()>>10))
	if mode == "speed" {
		r, e := speed(a)
		if e != nil {
			return fmt.Errorf("测速未完成 (%w)", e)
		}
		send(r)
		return nil
	}
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE)
	defer signal.Stop(signals)
	commands := make(chan string, 2)
	go func() {
		defer close(commands)
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			if sc.Text() == "eject" || sc.Text() == "refresh" {
				commands <- sc.Text()
			}
		}
	}()
	return mountLoop(a, commands, signals)
}
func main() {
	if e := run(os.Args[1:]); e != nil {
		if errors.Is(e, errChanged) {
			tell("changed", e.Error())
		} else {
			tell("error", e.Error())
		}
		os.Exit(1)
	}
}
