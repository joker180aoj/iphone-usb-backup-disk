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

type identity struct{ product, class, name, version, serial, udid string }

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
		product: value("ProductType"), class: value("DeviceClass"), udid: value("UniqueDeviceID"),
		name: value("DeviceName"), version: value("ProductVersion"),
		serial: value("SerialNumber"),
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
func deviceLabel(model, version string) string {
	if model == "" {
		model = "iPhone"
	}
	if !iosVersion.MatchString(version) {
		return model + "（未读到 iOS 版本）"
	}
	return model + " · iOS " + version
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
		result[i].id = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%q/%d/%s", roster, v.entry.DeviceID, v.entry.Properties.SerialNumber))))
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
	udid := normalizedID(d.entry.Properties.SerialNumber)
	c := choice{ID: d.id, Model: "Apple 设备", Tail: suffix(udid, 6)}
	if udid == "" || d.entry.DeviceID <= 0 {
		c.Reason = "无法核对设备标识"
		return c
	}
	info, err := inspect(d.entry)
	if err != nil || info.product == "" {
		c.Reason = "请解锁并信任 Mac"
		return c
	}
	c.Name = displayName(info.name)
	model, ok := phoneModel(info.product, info.class)
	c.Model = model
	c.Serial = suffix(info.serial, 4)
	if iosVersion.MatchString(info.version) {
		c.Version = info.version
	}
	switch {
	case !ok:
		c.Reason = "无法确认为 iPhone"
	case udid != normalizedID(info.udid):
		c.Reason = "无法核对设备标识"
	default:
		// Bind the confirmation to the inspected phone, including its full
		// serial (when available), even if two visible suffixes coincide.
		c.ID = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%q", []string{d.id, info.product, info.serial, c.Name, c.Version}))))
	}
	return c
}

func choices(devices []usbDevice, inspect inspector) []choice {
	out := make([]choice, len(devices))
	for i, d := range devices {
		out[i] = d.describe(inspect)
	}
	for i, d := range devices {
		for j, prev := range devices[:i] {
			a, b := &out[i], &out[j]
			if d.entry.DeviceID == prev.entry.DeviceID || (a.Tail != "" && normalizedID(d.entry.Properties.SerialNumber) == normalizedID(prev.entry.Properties.SerialNumber)) {
				a.Reason = "连接标识重复，请重新插拔"
				b.Reason = a.Reason
			} else if a.Tail != "" && a.Tail == b.Tail && (a.Serial == "" || b.Serial == "" || a.Serial == b.Serial) {
				a.Reason = "尾号相同，请只接目标手机"
				b.Reason = a.Reason
			}
		}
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

// Reinspect all phones, including formerly locked devices, before opening
// the chosen service. An old confirmation cannot bypass a new ambiguity.
func confirmedUSB(devices []usbDevice, id string, inspect inspector) (usbDevice, choice, error) {
	for i, info := range choices(devices, inspect) {
		if info.ID == id && info.Reason == "" {
			return devices[i], info, nil
		}
	}
	return usbDevice{}, choice{}, errChanged
}

func connectUSB(devices []usbDevice, id string) (*conduit, error) {
	d, info, err := confirmedUSB(devices, id, inspectUSB)
	if err != nil {
		return nil, err
	}
	ch, err := ios.ConnectToService(d.entry, "com.apple.afc")
	if err != nil {
		return nil, fmt.Errorf("已识别 %s，文件服务未连接。请解锁手机，确认信任后重新连接。", deviceLabel(info.Model, info.Version))
	}
	// Pin the live AFC channel to the chosen USB connection. No reconnect or fallback.
	after, err := listUSB()
	if err == nil {
		_, err = selectedUSB(after, d.id)
	}
	if err != nil {
		_ = ch.Close()
		return nil, err
	}
	return &conduit{c: ch.Conn(), model: info.Model, version: info.Version}, nil
}

// Only reads AFC device info, before creating any directory, lock or test file.
func probeConnection(a *conduit) (string, error) {
	label := deviceLabel(a.model, a.version)
	_, free, err := a.capacity()
	if err != nil {
		return "", fmt.Errorf("%s。未能读取手机容量，请解锁后重试。", label)
	}
	return fmt.Sprintf("%s · USB 直连。手机可用 %.1f GB，尚未测试写入。", label, float64(free)/1e9), nil
}
