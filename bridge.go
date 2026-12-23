package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-git/go-billy/v5"
	nfs "github.com/willscott/go-nfs"
	helper "github.com/willscott/go-nfs/helpers"
	"golang.org/x/sys/unix"
)

// macOS can attach an APFS sparse bundle over NFS without a kernel extension.
// The export lives on loopback only. It accepts a single mount with an
// unpredictable per-launch name, and supports NFSv3 only (opaque handles).
type export struct {
	nfs.Handler
	store *storage
	name  string
	used  atomic.Bool
}

func (x *export) Mount(_ context.Context, c net.Conn, r nfs.MountRequest) (nfs.MountStatus, billy.Filesystem, []nfs.AuthFlavor) {
	if string(r.Dirpath) != x.name || !c.RemoteAddr().(*net.TCPAddr).IP.IsLoopback() || !x.used.CompareAndSwap(false, true) {
		return nfs.MountStatusErrAcces, x.store, nil
	}
	return nfs.MountStatusOk, x.store, []nfs.AuthFlavor{nfs.AuthFlavorUnix}
}
func (x *export) FSStat(_ context.Context, _ billy.Filesystem, v *nfs.FSStat) error {
	total, free, e := x.store.a.capacity()
	if e != nil {
		return e
	}
	v.TotalSize = total
	v.FreeSize = free
	v.AvailableSize = free
	v.TotalFiles = total / 4096
	v.FreeFiles = free / 4096
	v.AvailableFiles = v.FreeFiles
	return nil
}

type bridge struct {
	server  *nfs.Server
	node    string
	source  string
	stopped chan struct{}
}

func shortError(err error, details []byte) error {
	s := strings.TrimSpace(string(details))
	if s == "" {
		return err
	}
	if len([]rune(s)) > 230 {
		s = string([]rune(s)[:230]) + "…"
	}
	return errors.New(s)
}
func startBridge(s *storage) (*bridge, error) {
	dir, e := os.MkdirTemp("", "PhoneBackup-")
	if e != nil {
		return nil, e
	}
	dir, _ = filepath.Abs(dir)
	m := &bridge{node: filepath.Join(dir, "Store"), stopped: make(chan struct{})}
	if e = os.Mkdir(m.node, 0700); e != nil {
		_ = os.Remove(dir)
		return nil, e
	}
	tidy := func() { _ = os.Remove(m.node); _ = os.Remove(dir) }
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		tidy()
		return nil, e
	}
	port := l.Addr().(*net.TCPAddr).Port
	x := &export{Handler: helper.NewNullAuthHandler(s), store: s, name: "/" + rand.Text()}
	m.source = "127.0.0.1:" + x.name
	nfs.Log.SetLevel(nfs.FatalLevel)
	m.server = &nfs.Server{Handler: helper.NewCachingHandlerWithVerifierLimit(x, 65536, 16), EnabledNFSVersions: []uint32{3}}
	go func() { defer close(m.stopped); _ = m.server.Serve(l) }()
	opts := fmt.Sprintf("tcp,vers=3,port=%d,mountport=%d,locallocks,soft,timeo=100,retrans=4,retrycnt=0,noresvport,nobrowse,nodev,nosuid,noexec,readahead=0,rsize=262144,wsize=262144", port, port)
	out, e := exec.Command("/sbin/mount_nfs", "-o", opts, m.source, m.node).CombinedOutput()
	if e != nil {
		_ = m.server.Close()
		tidy()
		return nil, fmt.Errorf("本机临时卷挂载失败 (%w)", shortError(e, out))
	}
	return m, nil
}
func cfield(p []byte) string {
	if n := bytes.IndexByte(p, 0); n >= 0 {
		p = p[:n]
	}
	return string(p)
}
func mounted(source, node string) (bool, error) {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return false, err
	}
	mounts := make([]unix.Statfs_t, n+16)
	n, err = unix.Getfsstat(mounts, unix.MNT_NOWAIT)
	if err != nil {
		return false, err
	}
	for _, v := range mounts[:n] {
		if source != "" && cfield(v.Mntfromname[:]) != source {
			continue
		}
		if node != "" && cfield(v.Mntonname[:]) != node {
			continue
		}
		return true, nil
	}
	return false, nil
}
func (m *bridge) close() error {
	if m == nil {
		return nil
	}
	on, e := mounted(m.source, "")
	if e != nil {
		return e
	}
	if on {
		var out []byte
		for i := 0; i < 4; i++ {
			if i > 0 {
				time.Sleep(650 * time.Millisecond)
			}
			out, e = exec.Command("/sbin/umount", m.node).CombinedOutput()
			if e == nil {
				break
			}
			if live, err := mounted(m.source, ""); err == nil && !live {
				e = nil
				break
			}
		}
		if e != nil {
			return fmt.Errorf("临时卷仍在使用中 (%w)", shortError(e, out))
		}
	}
	_ = m.server.Close()
	select {
	case <-m.stopped:
	case <-time.After(2 * time.Second):
	}
	_ = os.Remove(m.node)
	_ = os.Remove(filepath.Dir(m.node))
	return nil
}
