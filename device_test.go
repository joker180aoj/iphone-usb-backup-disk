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
	a := fakeUSB(7, strings.Repeat("a", 34)+"123456")
	b := fakeUSB(2, "00008020-aaaaaaaaaa654321")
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
		got, _, err := confirmedUSB(usbDevices(list), selected, inspect)
		if _, e := selectedUSB(usbDevices(list), devices[1].id); e != nil {
			t.Fatal(e)
		}
		if err != nil || got.entry.DeviceID != b.DeviceID {
			t.Fatal("wrong device after reorder", err)
		}
	}
	for _, list := range [][]ios.DeviceEntry{nil, {a}, {b}, {wireless, unknown}, {a, b, fakeUSB(70, "dddddddd")}, {a, fakeUSB(77, b.Properties.SerialNumber)}, {a, fakeUSB(b.DeviceID, "changed654321")}} {
		if _, _, err := confirmedUSB(usbDevices(list), selected, inspect); !errors.Is(err, errChanged) {
			t.Fatal("stale device accepted", err)
		}
		if _, err := selectedUSB(usbDevices(list), devices[1].id); !errors.Is(err, errChanged) {
			t.Fatal("late change ignored")
		}
	}
	same := fakeUSB(9, "00008020-ffffffffff123456")
	collision := choices(usbDevices([]ios.DeviceEntry{a, same}), inspect)
	for _, opt := range collision {
		if !strings.Contains(opt.Reason, "尾号相同") {
			t.Fatal("ambiguous device accepted")
		}
	}
}

func TestDeviceEligibility(t *testing.T) {
	const modern = "00008020-1234567890abcdef"
	const compact = "000080201234567890ABCDEF"
	d := usbDevices([]ios.DeviceEntry{fakeUSB(1, modern)})[0]
	for _, tc := range []struct {
		product, class, udid, expect string
		allowed                      bool
	}{
		{"iPhone10,3", "iPhone", compact, "iPhone X", true},
		{"iPhone10,6", "", modern, "iPhone X", true},
		{"iPhone11,2", "iPhone", modern, "iPhone XS", true},
		{"iPhone12,8", "iPhone", modern, "iPhone SE", true},
		{"iPhone14,4", "iPhone", modern, "iPhone 13 mini", true},
		{"iPhone16,1", "iPhone", modern, "iPhone 15 Pro", true},
		{"iPhone17,2", "iPhone", modern, "iPhone 16 Pro Max", true},
		{"iPhone18,4", "iPhone", modern, "iPhone Air", true},
		{"iPhone99,2", "iPhone", compact, "iPhone99,2", true},
		{"iPhone99,2", "", compact, "无法确认", false},
		{"iPhone10,3", "iPad", compact, "无法确认", false},
		{"iPad13,1", "iPad", compact, "无法确认", false},
		{"iPod9,1", "iPod", compact, "无法确认", false},
		{"iPhoneSimulator", "iPhone", modern, "无法确认", false},
		{"iPhone0,0", "iPhone", modern, "无法确认", false},
		{"iPhone15,4\n", "iPhone", modern, "无法确认", false},
		{"iPhone10,6", "iPhone", "00008020-fedcba9876abcdef", "无法核对", false},
		{"iPhone10,6", "iPhone", "", "无法核对", false},
		{"", "", "", "解锁", false},
	} {
		row := d.describe(func(ios.DeviceEntry) (identity, error) {
			if tc.product == "" {
				return identity{}, os.ErrPermission
			}
			return identity{product: tc.product, class: tc.class, udid: tc.udid, name: " 名\n字\u202E ", version: "16.6"}, nil
		})
		if tc.allowed {
			if row.Reason != "" || row.Name != "名字" || row.Tail != "ABCDEF" || !strings.Contains(row.Model, tc.expect) {
				t.Fatal(tc, row)
			}
		} else if !strings.Contains(row.Reason, tc.expect) {
			t.Fatal(tc, row)
		}
	}
	for _, invalid := range []string{"", "UDID", "1234567890abcdef", "0000802-01234567890abcdef", strings.Repeat("0", 40), strings.Repeat("x", 40)} {
		if normalizedID(invalid) != "" {
			t.Fatal("invalid ID accepted", invalid)
		}
	}
	for id, name := range phoneNames {
		if got, ok := phoneModel(id, "iPhone"); !ok || !strings.Contains(got, name) {
			t.Fatal(id, got)
		}
	}
}

func TestRecheckIdentity(t *testing.T) {
	a := fakeUSB(2, strings.Repeat("a", 34)+"123456")
	b := fakeUSB(3, "00008020-ffffffffff123456")
	devices := usbDevices([]ios.DeviceEntry{a, b})
	serialA, serialB := "TESTSERIAL1122", "TESTSERIAL2233"
	inspect := func(d ios.DeviceEntry) (identity, error) {
		serial := serialA
		if d.DeviceID == b.DeviceID {
			serial = serialB
		}
		return identity{product: "iPhone14,4", class: "iPhone", serial: serial, udid: d.Properties.SerialNumber}, nil
	}
	chosen := choices(devices, inspect)[0]
	if chosen.Reason != "" {
		t.Fatal(chosen)
	}
	for _, s := range []string{"OTHER1122", ""} {
		serialB = s
		if _, _, e := confirmedUSB(devices, chosen.ID, inspect); !errors.Is(e, errChanged) {
			t.Fatal("ambiguous at write time", s)
		}
	}
	serialB = "TESTSERIAL2233"
	serialA = "CHANGED1122"
	if _, _, e := confirmedUSB(devices, chosen.ID, inspect); !errors.Is(e, errChanged) {
		t.Fatal("full serial changed")
	}
	for _, duplicate := range []ios.DeviceEntry{fakeUSB(5, a.Properties.SerialNumber), fakeUSB(2, b.Properties.SerialNumber)} {
		for _, c := range choices(usbDevices([]ios.DeviceEntry{a, duplicate}), inspect) {
			if c.Reason == "" {
				t.Fatal("duplicate connection accepted")
			}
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
	for _, version := range []string{"16.0", "16.1.2", "16.6.1", "16.7", "16.7.16", "15.8.5", "17.7", "18.2.1", "26.1", "", ".."} {
		t.Run("USB-"+version, func(t *testing.T) {
			base := t.TempDir()
			a := emulate(t, base)
			a.model = "iPhone 15 Pro"
			a.version = version
			msg, e := probeConnection(a)
			if e != nil {
				t.Fatal(e)
			}
			if !strings.Contains(msg, "USB") || !strings.Contains(msg, deviceLabel(a.model, version)) || !strings.Contains(msg, "尚未测试写入") {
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
