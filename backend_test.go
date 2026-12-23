package main

// Deterministic transport emulator for development only. This file and local
// storage support are excluded from the application binary.
import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type profile struct {
	writeLimit, readLimit, shortRead int
	reject                           uint64
	corrupt, oversize                bool
}

type sim struct {
	profile
	root *os.Root
	fds  map[uint64]*os.File
	next uint64
}

func (m *sim) exec(op uint64, args, payload []byte) (uint64, []byte, error) {
	arg := func(i int) uint64 { return le.Uint64(args[8*i:]) }
	if op == m.reject {
		return 1, nil, syscall.ENOTSUP
	}
	if op == opWrite && m.writeLimit > 0 && len(payload) > m.writeLimit {
		return 1, nil, errTooLarge
	}
	if op == opRead && m.readLimit > 0 && arg(1) > uint64(m.readLimit) {
		return 1, nil, errTooLarge
	}
	name := func(b []byte) string { return strings.TrimSuffix(strings.TrimPrefix(string(b), "/"), "\x00") }
	if op != 11 && op != 15 && op != 16 && op != 17 && op != 20 && op != 21 && op != 27 {
		if len(args) == 0 || args[len(args)-1] != 0 {
			return 1, nil, os.ErrInvalid
		}
	}
	switch op {
	case 11:
		return 2, []byte("FSTotalBytes\x0068719476736\x00FSFreeBytes\x0042949672960\x00"), nil
	case 10:
		stat, e := m.root.Lstat(name(args))
		if e != nil {
			return 1, nil, e
		}
		ft := "S_IFREG"
		if stat.IsDir() {
			ft = "S_IFDIR"
		} else if stat.Mode()&os.ModeSymlink != 0 {
			ft = "S_IFLNK"
		}
		return 2, []byte(fmt.Sprintf("st_ifmt\x00%s\x00st_size\x00%d\x00st_mtime\x00%d\x00st_blocks\x00%d\x00", ft, stat.Size(), stat.ModTime().UnixNano(), stat.Sys().(*syscall.Stat_t).Blocks)), nil
	case 3:
		dir, e := m.root.Open(name(args))
		if e != nil {
			return 1, nil, e
		}
		defer dir.Close()
		list, e := dir.Readdirnames(-1)
		if e != nil {
			return 1, nil, e
		}
		return 2, []byte(".\x00..\x00" + strings.Join(list, "\x00") + "\x00"), nil
	case 8:
		return 1, nil, m.root.Remove(name(args))
	case 9:
		return 1, nil, m.root.Mkdir(name(args), 0700)
	case 24:
		paths := bytes.Split(args, []byte{0})
		return 1, nil, m.root.Rename(name(paths[0]), name(paths[1]))
	case 13:
		flags, ok := map[uint64]int{1: os.O_RDONLY, 2: os.O_CREATE | os.O_RDWR, 4: os.O_CREATE | os.O_RDWR | os.O_TRUNC}[arg(0)]
		if !ok {
			return 1, nil, os.ErrInvalid
		}
		f, e := m.root.OpenFile(name(args[8:]), flags, 0600)
		if e != nil {
			return 1, nil, e
		}
		m.next++
		m.fds[m.next] = f
		return 14, nums(m.next), nil
	case 15:
		nbytes := int(arg(1))
		if m.shortRead > 0 {
			nbytes = min(nbytes, m.shortRead)
		}
		if m.oversize {
			return 2, make([]byte, nbytes+1), nil
		}
		b := make([]byte, nbytes)
		n, e := m.fds[arg(0)].Read(b)
		if e == io.EOF {
			e = nil
		}
		if n > 0 && m.corrupt {
			b[0] ^= 1
		}
		return 2, b[:n], e
	case 16:
		_, e := m.fds[arg(0)].Write(payload)
		return 1, nil, e
	case 17:
		_, e := m.fds[arg(0)].Seek(int64(arg(2)), int(arg(1)))
		return 1, nil, e
	case 20:
		f := m.fds[arg(0)]
		delete(m.fds, arg(0))
		return 1, nil, f.Close()
	case 21:
		return 1, nil, m.fds[arg(0)].Truncate(int64(arg(1)))
	case 27:
		return 1, nil, syscall.Flock(int(m.fds[arg(0)].Fd()), int(arg(1)))
	case 30:
		t := time.Unix(0, int64(arg(0)))
		return 1, nil, m.root.Chtimes(name(args[8:]), t, t)
	}
	return 1, nil, syscall.ENOTSUP
}
func emulate(t *testing.T, dir string) *conduit {
	return emulateProfile(t, dir, profile{})
}
func emulateProfile(t *testing.T, dir string, config profile) *conduit {
	root, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	client, server := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer server.Close()
		defer root.Close()
		delay, _ := time.ParseDuration(os.Getenv("TEST_LINK_LATENCY"))
		device := sim{profile: config, root: root, fds: map[uint64]*os.File{}}
		defer func() {
			for _, f := range device.fds {
				f.Close()
			}
		}()
		for {
			h := make([]byte, 40)
			if _, e := io.ReadFull(server, h); e != nil {
				return
			}
			if string(h[:8]) != "CFA6LPAA" {
				t.Error("magic")
				return
			}
			p := make([]byte, le.Uint64(h[8:])-40)
			if _, e := io.ReadFull(server, p); e != nil {
				return
			}
			i := le.Uint64(h[16:]) - 40
			typ, b, e := device.exec(le.Uint64(h[32:]), p[:i], p[i:])
			if e != nil {
				code := uint64(4)
				switch {
				case errors.Is(e, errTooLarge):
					code = 13
				case errors.Is(e, os.ErrNotExist):
					code = 8
				case errors.Is(e, os.ErrExist):
					code = 16
				case errors.Is(e, os.ErrPermission):
					code = 10
				case errors.Is(e, syscall.EWOULDBLOCK):
					code = 19
				case errors.Is(e, syscall.ENOTSUP):
					code = 15
				default:
					t.Log("AFC emulator error", e)
				}
				typ = 1
				b = nums(code)
			} else if typ == 1 {
				b = nums(0)
			}
			full := uint64(len(b) + 40)
			head := full
			if typ == 2 {
				head = 40
			}
			reply := append(nums(0x4141504c36414643, full, head, le.Uint64(h[24:]), typ), b...)
			if delay > 0 {
				time.Sleep(delay)
			}
			if _, e = server.Write(reply); e != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { _ = client.Close(); <-done })
	return &conduit{c: client}
}
func TestSafety(t *testing.T) {
	if _, err := imageSize(64*gib, 3*gib); err == nil {
		t.Fatal("low space accepted")
	}
	dir := t.TempDir()
	a := emulate(t, dir)
	if e := a.ensureRoot(); e != nil {
		t.Fatal(e)
	}
	unlock, e := a.hold()
	if e != nil {
		t.Fatal(e)
	}
	defer unlock()
	a2 := emulate(t, dir)
	if unlock2, e := a2.hold(); e == nil {
		unlock2()
		t.Fatal("second writer allowed")
	}
	s := &storage{a: a}
	if e := os.Symlink("..", filepath.Join(dir, "MacChatBackupX", "link")); e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{"/", "../outside", "session.lock", "link/file", "a/../../etc", "a\x00b"} {
		if _, e := s.Create(p); e == nil {
			t.Errorf("path %q allowed", p)
		}
	}
	if e := s.Remove(""); e == nil {
		t.Fatal("root deleted")
	}
	e = s.MkdirAll("a/b", 0700)
	if e != nil {
		t.Fatal(e)
	}
	f, e := s.Create("a/b/测试")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.Write([]byte("abc")); e != nil {
		t.Fatal(e)
	}
	if _, e = f.Seek(1, 0); e != nil {
		t.Fatal(e)
	}
	if _, e = f.Write([]byte("Z")); e != nil {
		t.Fatal(e)
	}
	buf := make([]byte, 3)
	if _, e = f.ReadAt(buf, 0); e != nil || string(buf) != "aZc" {
		t.Fatal(string(buf), e)
	}
	if e = f.Close(); e != nil {
		t.Fatal(e)
	}
	r, e := speed(a)
	if e != nil || r.Write <= 0 || r.Read <= 0 || r.Delay <= 0 {
		t.Fatal(r, e)
	}
	list, e := s.ReadDir("")
	if e != nil || len(list) != 1 || list[0].Name() != "a" {
		t.Fatal("speed file cleanup", list, e)
	}
}
func TestDisconnect(t *testing.T) {
	a := emulate(t, t.TempDir())
	a.c.Close()
	if e := a.ensureRoot(); e == nil || !a.failed.Load() {
		t.Fatal("unexpected fallback")
	}
}
func TestVolume(t *testing.T) {
	if os.Getenv("TEST_MAC_MOUNT") != "1" {
		t.Skip("requires macOS temporary filesystem mount")
	}
	base := t.TempDir()
	data := make([]byte, 13<<20)
	rand.Read(data)
	for i := 0; i < 2; i++ {
		func() {
			a := emulateProfile(t, base, profile{writeLimit: 64 << 10, readLimit: 64 << 10})
			if e := a.ensureRoot(); e != nil {
				t.Fatal(e)
			}
			unlock, e := a.hold()
			if e != nil {
				t.Fatal(e)
			}
			defer unlock()
			if e = a.testStorage(); e != nil || a.limit() != 64<<10 {
				t.Fatal("limited transfer preflight", a.limit(), e)
			}
			v := &session{store: &storage{a: a}}
			defer func() {
				if e := v.close(); e != nil {
					t.Error(e)
				}
			}()
			if e = v.start(true); e != nil {
				t.Fatal("mount", e)
			}
			status, e := v.space()
			if e != nil {
				t.Fatal(e)
			}
			t.Log(status.summary(), "operations", a.operationCount(), "read", a.bytesRead.Load(), "written", a.bytesWritten.Load())
			if i == 0 {
				code := `import os,sys,sqlite3,fcntl
from pathlib import Path
p=Path(sys.argv[1])
data=p/'WeChat'/'edit.test'
data.write_bytes(b'x'*(4*1024*1024))
with data.open('r+b',buffering=0) as f:
    f.seek(345678)
    f.write(b'y'*4096)
    fcntl.fcntl(f,fcntl.F_FULLFSYNC,0)
db=sqlite3.connect(p/'QQ'/'sample.sqlite')
db.execute('PRAGMA journal_mode=WAL')
db.execute('PRAGMA fullfsync=ON')
db.execute('CREATE TABLE message (id int, text text)')
with db:
    db.executemany('INSERT INTO message VALUES(?,?)',[(i,'模拟记录') for i in range(400)])
db.close()`
				cmd := exec.Command("/usr/bin/python3", "-c", code, mountPoint)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatal(err, string(out))
				}
			} else {
				code := `import os,sys,sqlite3
from pathlib import Path
p=Path(sys.argv[1])
assert (p/'WeChat'/'edit.test').read_bytes()==b'x'*345678+b'y'*4096+b'x'*(4*1024*1024-345678-4096)
db=sqlite3.connect(p/'QQ'/'sample.sqlite')
assert db.execute("pragma integrity_check").fetchone()[0]=="ok"
assert db.execute("select count(*) from message").fetchone()[0]==400
db.close()`
				cmd := exec.Command("/usr/bin/python3", "-c", code, mountPoint)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatal(err, string(out))
				}
			}
			if i == 0 {
				f, e := os.CreateTemp(mountPoint+"/WeChat", "chat-")
				if e != nil {
					t.Fatal(e)
				}
				if _, e = f.Write(data); e != nil {
					t.Fatal(e)
				}
				if e = syscall.Fsync(int(f.Fd())); e != nil {
					t.Fatal(e)
				}
				if e = f.Close(); e != nil {
					t.Fatal(e)
				}
				if e = os.Rename(f.Name(), mountPoint+"/WeChat/示例.bak"); e != nil {
					t.Fatal(e)
				}
				if e = os.WriteFile(mountPoint+"/QQ/data", data[:100000], 0600); e != nil {
					t.Fatal(e)
				}
			} else {
				for _, p := range []string{"/WeChat/示例.bak", "/QQ/data"} {
					got, e := os.ReadFile(mountPoint + p)
					if e != nil {
						t.Fatal(e)
					}
					want := data
					if p == "/QQ/data" {
						want = data[:100000]
					}
					if !bytes.Equal(want, got) {
						t.Fatalf("failed fresh read %s (%d)", p, len(got))
					}
				}
			}
			if e = v.close(); e != nil {
				t.Fatal(e)
			}
			if _, e = os.Stat(mountPoint); !os.IsNotExist(e) {
				t.Fatal("APFS not removed")
			}
			t.Log("ops", a.operationCount(), "read", a.bytesRead.Load(), "phone writes", a.bytesWritten.Load())
		}()
	}
}

func (a *conduit) operationCount() uint64 { a.mu.Lock(); defer a.mu.Unlock(); return a.id }

func TestReadAfterUpdate(t *testing.T) {
	a := emulate(t, t.TempDir())
	if e := a.ensureRoot(); e != nil {
		t.Fatal(e)
	}
	s := &storage{a: a}
	f, e := s.Create("band")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	content := make([]byte, chunkSize*2+32)
	rand.Read(content)
	if _, e = f.Write(content); e != nil {
		t.Fatal(e)
	}
	read := func() {
		rf, e := s.Open("band")
		if e != nil {
			t.Fatal(e)
		}
		defer rf.Close()
		data, e := io.ReadAll(rf)
		if e != nil || !bytes.Equal(data, content) {
			t.Fatal("cached data mismatch", len(data), len(content), e)
		}
	}
	read()
	read()
	if _, e = f.Seek(chunkSize-2, 0); e != nil {
		t.Fatal(e)
	}
	if _, e = f.Write([]byte("abcde")); e != nil {
		t.Fatal(e)
	}
	copy(content[chunkSize-2:], "abcde")
	read()
	if e = f.Truncate(4096); e != nil {
		t.Fatal(e)
	}
	content = content[:4096]
	read()
}

// Match the imount local-provider trial: three separate mounts, 4 MiB
// create/rename, then a 4 KiB in-place update, then a cold readback.
func TestSmallEdit(t *testing.T) {
	if os.Getenv("TEST_MAC_MOUNT") != "1" {
		t.Skip("requires macOS temporary filesystem mount")
	}
	dir := t.TempDir()
	for stage := 0; stage < 3; stage++ {
		func() {
			a := emulate(t, dir)
			if e := a.ensureRoot(); e != nil {
				t.Fatal(e)
			}
			unlock, e := a.hold()
			if e != nil {
				t.Fatal(e)
			}
			defer unlock()
			session := &session{store: &storage{a: a}}
			defer func() {
				if err := session.close(); err != nil {
					t.Error(err)
				}
			}()
			if e = session.start(os.Getenv("TEST_VISIBLE") != "1"); e != nil {
				t.Fatal(e)
			}
			code := `from pathlib import Path
import sys,os
d=Path(sys.argv[1])/"WeChat"
p=d/"档案.bak"
if sys.argv[2]=="0":
    with (d/'write.tmp').open('xb') as f:f.write(b'x'*(4*1024*1024))
    (d/'write.tmp').rename(p)
elif sys.argv[2]=="1":
    with p.open("r+b") as f:
        f.seek(345678)
        f.write(b'y'*4096)
else:
    assert p.read_bytes()==b'x'*345678+b'y'*4096+b'x'*(4*1024*1024-345678-4096)
`
			if out, e := exec.Command("/usr/bin/python3", "-c", code, mountPoint, fmt.Sprint(stage)).CombinedOutput(); e != nil {
				t.Fatal(e, string(out))
			}
			if e = session.close(); e != nil {
				t.Fatal(e)
			}
			t.Log("stage", stage, "all bytes written to AFC including mount, check, APFS metadata and eject", a.bytesWritten.Load())
		}()
	}
}

func TestConcurrentMetadata(t *testing.T) {
	s := &storage{}
	p := mediaRoot + "/test"
	s.attrs.Store(p, meta{full: p})
	var group sync.WaitGroup
	for i := 1; i <= 64; i++ {
		group.Go(func() {
			s.modified(p, int64(i*4096), false)
			s.touch(p)
		})
	}
	group.Wait()
	value, _ := s.attrs.Load(p)
	if got := value.(meta).size; got != 64*4096 {
		t.Fatal("lost length", got)
	}
	s.modified(p, 128, true)
	value, _ = s.attrs.Load(p)
	if value.(meta).size != 128 {
		t.Fatal("truncate length lost")
	}
}
