package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestFileSizes(t *testing.T) {
	base := t.TempDir()
	if e := os.MkdirAll(filepath.Join(base, "WeChat/测试"), 0700); e != nil {
		t.Fatal(e)
	}
	f := filepath.Join(base, "WeChat/测试/图片")
	if e := os.WriteFile(f, []byte("hello"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Link(f, filepath.Join(base, "WeChat/link")); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink("/", filepath.Join(base, "WeChat/ignore")); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink("WeChat", filepath.Join(base, "QQ")); e != nil {
		t.Fatal(e)
	}
	got := measureFolders(context.Background(), base)
	if got.WeChat == nil || *got.WeChat != 5 || got.QQ != nil {
		t.Fatal("bad byte count or followed symlink", got)
	}
	if e := os.Remove(filepath.Join(base, "QQ")); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(filepath.Join(base, "QQ"), 0700); e != nil {
		t.Fatal(e)
	}
	got = measureFolders(context.Background(), base)
	if got.QQ == nil || *got.QQ != 0 {
		t.Fatal("empty folder not shown as zero")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got = measureFolders(ctx, base); got.QQ != nil || got.WeChat != nil {
		t.Fatal("cancellation should suppress partial counts")
	}
}
func TestAllocationCache(t *testing.T) {
	base := t.TempDir()
	a := emulate(t, base)
	if e := a.ensureRoot(); e != nil {
		t.Fatal(e)
	}
	s := &storage{a: a}
	ctx := context.Background()
	if e := s.MkdirAll(imageName+"/bands", 0700); e != nil {
		t.Fatal(e)
	}
	p := imageName + "/bands/0"
	f, e := s.Create(p)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.Write([]byte("test")); e != nil {
		t.Fatal(e)
	}
	if e = f.Truncate(8 << 20); e != nil {
		t.Fatal(e)
	}
	check := func() {
		t.Helper()
		usage, e := s.imageUsage(ctx)
		if e != nil {
			t.Fatal(e)
		}
		fi, e := os.Stat(filepath.Join(base, mediaRoot, p))
		if e != nil {
			t.Fatal(e)
		}
		want := uint64(fi.Sys().(*syscall.Stat_t).Blocks) * 512
		if usage.Estimated || usage.Bytes != want || usage.Bytes == 0 {
			t.Fatal("allocated bytes", usage, want)
		}
	}
	check()
	start := a.operationCount()
	check()
	// Enumerate root, check the bands directory itself, then enumerate bands.
	if a.operationCount()-start != 3 {
		t.Fatal("unmodified band metadata fetched again")
	}
	if _, e = f.Seek(4096, 0); e != nil {
		t.Fatal(e)
	}
	if _, e = f.Write(make([]byte, 1024*1024)); e != nil {
		t.Fatal(e)
	}
	check()
	if e = f.Truncate(500); e != nil {
		t.Fatal(e)
	}
	check()
	if e = f.Close(); e != nil {
		t.Fatal(e)
	}
	if e = s.Rename(p, imageName+"/bands/1"); e != nil {
		t.Fatal(e)
	}
	p = imageName + "/bands/1"
	check()
	if e = s.Remove(p); e != nil {
		t.Fatal(e)
	}
	if _, e = s.imageUsage(ctx); e == nil {
		t.Fatal("empty image was reported as valid")
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = s.imageUsage(c); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	v, e := parseFact([]byte("st_ifmt\x00S_IFREG\x00st_size\x004295314702\x00"))
	if e != nil || v.hasBlocks || v.logical != 4295314702 {
		t.Fatal("fallback", v, e)
	}
}
func TestStatisticsOnVolume(t *testing.T) {
	if os.Getenv("TEST_MAC_MOUNT") != "1" {
		t.Skip("requires macOS temporary filesystem mount")
	}
	base := t.TempDir()
	a := emulate(t, base)
	if e := a.ensureRoot(); e != nil {
		t.Fatal(e)
	}
	unlock, e := a.hold()
	if e != nil {
		t.Fatal(e)
	}
	defer unlock()
	v := &session{store: &storage{a: a}}
	defer func() {
		if e := v.close(); e != nil {
			t.Error(e)
		}
	}()
	if e = v.start(true); e != nil {
		t.Fatal(e)
	}
	space, e := v.space()
	if e != nil {
		t.Fatal(e)
	}
	if space.PhoneTotal != 64*gib || space.PhoneFree != 40*gib || space.DiskFree > space.DiskTotal || space.DiskFree == 0 {
		t.Fatalf("capacity %+v", space)
	}
	f := filepath.Join(mountPoint, "WeChat", "会话.bin")
	q := filepath.Join(mountPoint, "QQ", "记录.bin")
	if e = os.WriteFile(f, make([]byte, 7<<20), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(q, make([]byte, 70123), 0600); e != nil {
		t.Fatal(e)
	}
	m := measurements{v: v}
	defer m.stop()
	take := func() (folderUsage, footprint) {
		t.Helper()
		m.begin(true)
		defer m.stop()
		r := <-m.reports
		if r.Kind != "folders" || r.Folders == nil {
			t.Fatalf("folder event %+v", r)
		}
		b := <-m.reports
		if b.Kind != "measured" || b.Image == nil || b.Image.Estimated || b.Image.Bytes == 0 {
			t.Fatalf("image event %+v", b)
		}
		return *r.Folders, *b.Image
	}
	first, used := take()
	if first.QQ == nil || *first.QQ != 70123 || first.WeChat == nil || *first.WeChat != 7<<20 {
		t.Fatalf("initial folder measurement failed %+v", first)
	}
	t.Logf("Phone %d free %d, APFS %d free %d, WeChat %d, QQ %d, bundle %d", space.PhoneTotal, space.PhoneFree, space.DiskTotal, space.DiskFree, *first.WeChat, *first.QQ, used.Bytes)
	if e = os.Remove(q); e != nil {
		t.Fatal(e)
	}
	if e = os.Truncate(f, 131072); e != nil {
		t.Fatal(e)
	}
	second, _ := take()
	if second.QQ == nil || *second.QQ != 0 || second.WeChat == nil || *second.WeChat != 131072 {
		t.Fatalf("second folder measurement failed %+v", second)
	}
	m.begin(true)
	m.stop()
	if m.cancel != nil || m.reports != nil {
		t.Fatal("collector stuck")
	}
	if e = v.close(); e != nil {
		t.Fatal(e)
	}
	if _, e = v.space(); e == nil {
		t.Fatal("stale free space after unmount")
	}
	if _, e = os.Lstat(mountPoint); !os.IsNotExist(e) {
		t.Fatal("mount left behind", e)
	}
}

// Exercise the exact JSON protocol used by the SwiftUI application.
func TestUsageRefreshAndEject(t *testing.T) {
	if os.Getenv("TEST_MAC_MOUNT") != "1" {
		t.Skip("requires macOS temporary filesystem mount")
	}
	a := emulate(t, t.TempDir())
	if e := a.ensureRoot(); e != nil {
		t.Fatal(e)
	}
	unlock, e := a.hold()
	if e != nil {
		t.Fatal(e)
	}
	defer unlock()
	r, w, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	stdout := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = stdout; r.Close() }()
	commands := make(chan string, 2)
	exit := make(chan error, 1)
	go func() {
		err := mountLoop(a, commands, nil)
		w.Close()
		exit <- err
	}()
	var first, second, ready, done bool
	var detail folderUsage
	in := json.NewDecoder(r)
	for {
		var v event
		if err := in.Decode(&v); err != nil {
			break
		}
		switch v.Kind {
		case "ready":
			ready = v.Space != nil && v.Space.PhoneTotal == 64*gib && v.Space.DiskFree > 0
		case "folders":
			if v.Folders != nil {
				detail = *v.Folders
			}
		case "measured":
			if !first {
				first = detail.WeChat != nil && *detail.WeChat == 0 && detail.QQ != nil && *detail.QQ == 0 && v.Image != nil && v.Image.Bytes > 0
				if !first {
					commands <- "eject"
					continue
				}
				if e = os.WriteFile(filepath.Join(mountPoint, "QQ", "模拟数据"), make([]byte, 765432), 0600); e != nil {
					t.Error(e)
					commands <- "eject"
					continue
				}
				commands <- "refresh"
			} else {
				second = detail.QQ != nil && *detail.QQ == 765432
				commands <- "eject"
			}
		case "warning", "scanError", "busy":
			t.Error(v.Kind, v.Text)
			commands <- "eject"
		case "done":
			done = true
		}
	}
	if e := <-exit; e != nil {
		t.Fatal(e)
	}
	if !ready || !first || !second || !done {
		t.Fatal(ready, first, second, done)
	}
}
