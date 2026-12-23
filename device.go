package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/danielpaulus/go-ios/ios"
)

func isX(product string) bool { return product == "iPhone10,3" || product == "iPhone10,6" }

// Only masked identifiers leave the helper. The visible name is never used
// to select the target of an operation.
type choice struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Model   string `json:"model"`
	Version string `json:"version"`
	Serial  string `json:"serial"`
	Tail    string `json:"tail"`
	Reason  string `json:"reason"`
}

type identity struct{ product, name, version, serial, udid string }

func inspectUSB(d ios.DeviceEntry) (identity, error) {
	lock, err := ios.ConnectLockdownWithSession(d)
	if err != nil {
		return identity{}, err
	}
	defer lock.Close()
	_ = lock.Conn().SetDeadline(time.Now().Add(8 * time.Second))
	value := func(key string) string {
		v, err := lock.GetValue(key)
		if err != nil {
			return ""
		}
		s, _ := v.(string)
		return s
	}
	return identity{
		product: value("ProductType"), name: value("DeviceName"), version: value("ProductVersion"),
		serial: value("SerialNumber"), udid: value("UniqueDeviceID"),
	}, nil
}

func suffix(s string, n int) string {
	if len(s) <= n || strings.IndexFunc(s, func(r rune) bool { return r > 127 || (!unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-') }) != -1 {
		return ""
	}
	return strings.ToUpper(s[len(s)-n:])
}
func displayName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	name := []rune(strings.TrimSpace(s))
	if len(name) > 24 {
		return string(name[:23]) + "…"
	}
	return string(name)
}
func validVersion(s string) bool {
	return s != "" && len(s) <= 20 && strings.Trim(s, "0123456789.") == ""
}
func deviceLabel(version string) string {
	if !validVersion(version) {
		return "iPhone X（未读到 iOS 版本）"
	}
	return "iPhone X · iOS " + version
}

// A selection is bound to the full set of USB connections. Reordering the
// list is harmless. Adding, removing, or reconnecting a phone invalidates it.
type usbDevice struct {
	entry ios.DeviceEntry
	id    string
}

func usbDevices(all []ios.DeviceEntry) []usbDevice {
	var roster []string
	var result []usbDevice
	for _, d := range all {
		if d.Properties.ConnectionType != "USB" {
			continue
		}
		roster = append(roster, fmt.Sprintf("%d/%s", d.DeviceID, d.Properties.SerialNumber))
		result = append(result, usbDevice{entry: d})
	}
	slices.Sort(roster)
	for i, v := range result {
		result[i].id = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%q/%d", roster, v.entry.DeviceID))))
	}
	return result
}
func listUSB() ([]usbDevice, error) {
	devices, err := ios.ListDevices()
	if err != nil {
		return nil, errors.New("无法访问 Mac 的 Apple 设备服务，请在访达中确认 iPhone 可见。")
	}
	return usbDevices(devices.DeviceList), nil
}

type inspector func(ios.DeviceEntry) (identity, error)

func (d usbDevice) describe(inspect inspector) choice {
	udid := d.entry.Properties.SerialNumber
	c := choice{ID: d.id, Model: "Apple 设备", Tail: suffix(udid, 6)}
	info, err := inspect(d.entry)
	if err != nil || info.product == "" {
		c.Reason = "请解锁并信任 Mac"
		return c
	}
	c.Name = displayName(info.name)
	c.Model = displayName(info.product)
	c.Serial = suffix(info.serial, 4)
	if validVersion(info.version) {
		c.Version = info.version
	}
	switch {
	case !isX(info.product):
		c.Reason = "仅支持 iPhone X"
	case c.Tail == "" || !strings.EqualFold(udid, info.udid):
		c.Reason = "无法核对设备标识"
	default:
		c.Model = "iPhone X (" + info.product + ")"
	}
	return c
}
func choices(devices []usbDevice, inspect inspector) []choice {
	out := make([]choice, 0, len(devices))
	seen := make(map[string]int)
	for _, d := range devices {
		item := d.describe(inspect)
		if item.Reason == "" {
			// Two indistinguishable suffix pairs require a physical choice.
			k := item.Serial + "/" + item.Tail
			if i, exists := seen[k]; exists {
				item.Reason = "尾号相同，请只接目标手机"
				out[i].Reason = item.Reason
			} else {
				seen[k] = len(out)
			}
		}
		out = append(out, item)
	}
	return out
}

var errChanged = errors.New("USB 设备已变化。请刷新设备并重新选择，未写入手机。")

func selectedUSB(devices []usbDevice, id string) (usbDevice, error) {
	for _, d := range devices {
		if d.id == id {
			return d, nil
		}
	}
	return usbDevice{}, errChanged
}
func connectUSB(devices []usbDevice, id string) (*conduit, error) {
	d, err := selectedUSB(devices, id)
	if err != nil {
		return nil, err
	}
	info := d.describe(inspectUSB)
	if info.Reason != "" {
		return nil, fmt.Errorf("目标设备不可用。%s，请刷新设备后重试。", info.Reason)
	}
	ch, err := ios.ConnectToService(d.entry, "com.apple.afc")
	if err != nil {
		return nil, fmt.Errorf("已识别 %s，文件服务未连接。请解锁手机，确认信任后重新连接。", deviceLabel(info.Version))
	}
	// Pin the live AFC channel to the chosen USB connection. No reconnect or fallback.
	after, err := listUSB()
	if err == nil {
		_, err = selectedUSB(after, id)
	}
	if err != nil {
		_ = ch.Close()
		return nil, err
	}
	return &conduit{c: ch.Conn(), version: info.Version}, nil
}

// Only reads AFC device info, before creating any directory, lock or test file.
func probeConnection(a *conduit) (string, error) {
	label := deviceLabel(a.version)
	_, free, err := a.capacity()
	if err != nil {
		return "", fmt.Errorf("%s。未能读取手机容量，请解锁后重试。", label)
	}
	return fmt.Sprintf("%s · USB 直连。手机可用 %.1f GB，尚未测试写入。", label, float64(free)/1e9), nil
}
