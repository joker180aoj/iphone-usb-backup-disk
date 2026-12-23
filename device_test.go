package main

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/danielpaulus/go-ios/ios"
)

func fakeUSB(id int, udid string) ios.DeviceEntry {
	return ios.DeviceEntry{DeviceID: id, Properties: ios.DeviceProperties{ConnectionType: "USB", SerialNumber: udid}}
}

func TestUSBSelection(t *testing.T) {
	a := fakeUSB(7, "0000000000aaa123456")
	b := fakeUSB(2, "0000000000bbb654321")
	wireless := fakeUSB(20, b.Properties.SerialNumber)
	wireless.Properties.ConnectionType = "Network"
	unknown := fakeUSB(21, "ccccccc")
	unknown.Properties.ConnectionType = ""
	inspect := func(d ios.DeviceEntry) (identity, error) {
		if d.Properties.ConnectionType != "USB" {
			t.Fatal("non-USB device contacted")
		}
		return identity{product: "iPhone10,6", name: "同名手机", version: "16.7.16", serial: "TESTSERIAL4321", udid: d.Properties.SerialNumber}, nil
	}
	devices := usbDevices([]ios.DeviceEntry{a, wireless, b, unknown})
	opts := choices(devices, inspect)
	if len(opts) != 2 || opts[0].ID == opts[1].ID || opts[0].Tail == opts[1].Tail || opts[1].Serial != "4321" || opts[0].Reason != "" || opts[1].Reason != "" {
		t.Fatal(opts)
	}
	raw, _ := json.Marshal(opts)
	for _, secret := range []string{a.Properties.SerialNumber, b.Properties.SerialNumber, "TESTSERIAL4321"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("unmasked identifier in UI message")
		}
	}
	selected := opts[1].ID
	for _, list := range [][]ios.DeviceEntry{{a, b}, {b, a, wireless}} {
		got, err := selectedUSB(usbDevices(list), selected)
		if err != nil || got.entry.DeviceID != b.DeviceID {
			t.Fatal("wrong device after reorder", err)
		}
	}
	for _, list := range [][]ios.DeviceEntry{nil, {a}, {b}, {wireless, unknown}, {a, b, fakeUSB(70, "dddddddd")}, {a, fakeUSB(77, b.Properties.SerialNumber)}, {a, fakeUSB(b.DeviceID, "changed654321")}} {
		if _, err := selectedUSB(usbDevices(list), selected); !errors.Is(err, errChanged) {
			t.Fatal("stale device accepted", err)
		}
	}
	same := fakeUSB(9, "0000000fff123456")
	collision := choices(usbDevices([]ios.DeviceEntry{a, same}), inspect)
	for _, opt := range collision {
		if !strings.Contains(opt.Reason, "尾号相同") {
			t.Fatal("ambiguous device accepted")
		}
	}
}

func TestDeviceEligibility(t *testing.T) {
	d := usbDevices([]ios.DeviceEntry{fakeUSB(1, "1234567890abcdef")})[0]
	for _, tc := range []struct {
		product, udid, reason string
		failure               error
	}{
		{"iPhone10,3", "1234567890ABCDEF", "", nil},
		{"iPhone10,6", "1234567890abcdef", "", nil},
		{"iPhone11,2", "1234567890abcdef", "仅支持", nil},
		{"iPhone10,6", "12345678xxabcdef", "无法核对", nil},
		{"iPhone10,6", "", "无法核对", nil},
		{"", "", "解锁", os.ErrPermission},
	} {
		row := d.describe(func(ios.DeviceEntry) (identity, error) {
			return identity{product: tc.product, udid: tc.udid, name: " 名\n字\u202E ", version: "16.6"}, tc.failure
		})
		if (tc.reason == "" && (row.Reason != "" || row.Name != "名字" || row.Tail != "ABCDEF")) || !strings.Contains(row.Reason, tc.reason) {
			t.Fatal(row)
		}
	}
}

func TestRequireUSBSelection(t *testing.T) {
	for _, args := range [][]string{nil, {"check", "Network"}, {"mount", "Network"}, {"speed", "Network"}, {"speed", "USB"}, {"other"}, {"mount"}, {"check"}, {"speed"}, {"mount", strings.Repeat("z", 64)}, {"list", "USB"}} {
		if validCommand(args) {
			t.Fatal("unexpected arguments accepted", args)
		}
	}
	if !validCommand([]string{"list"}) {
		t.Fatal("cannot list devices")
	}
	for _, cmd := range []string{"check", "speed", "mount"} {
		if !validCommand([]string{cmd, strings.Repeat("a", 64)}) {
			t.Fatal(cmd)
		}
	}
}
func TestReadOnlyConnectionCheck(t *testing.T) {
	for _, version := range []string{"16.0", "16.1.2", "16.6.1", "16.7", "16.7.16", ""} {
		t.Run("USB-"+version, func(t *testing.T) {
			base := t.TempDir()
			a := emulate(t, base)
			a.version = version
			msg, e := probeConnection(a)
			if e != nil {
				t.Fatal(e)
			}
			if !strings.Contains(msg, "USB") || !strings.Contains(msg, deviceLabel(version)) || !strings.Contains(msg, "尚未测试写入") {
				t.Fatal(msg)
			}
			files, err := os.ReadDir(base)
			if err != nil || len(files) > 0 || a.operationCount() != 1 || a.bytesWritten.Load() != 0 {
				t.Fatal("unexpected write or file access", files, err)
			}
		})
	}
}

func TestProbeDisconnect(t *testing.T) {
	a := emulate(t, t.TempDir())
	a.version = "16.7.16"
	a.c.Close()
	msg, e := probeConnection(a)
	if e == nil || msg != "" || !strings.Contains(e.Error(), a.version) {
		t.Fatal("reported unreadable storage as ready", msg, e)
	}
}
