package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Media storage (AFC) and the APFS volume have independent capacities.
type freeSpace struct {
	PhoneTotal uint64 `json:"phoneTotal"`
	PhoneFree  uint64 `json:"phoneFree"`
	DiskTotal  uint64 `json:"diskTotal"`
	DiskFree   uint64 `json:"diskFree"`
}

func (s freeSpace) summary() string {
	return fmt.Sprintf("备份盘可用 %.1f GB   ·   iPhone 剩余 %.1f GB", float64(s.DiskFree)/1e9, float64(s.PhoneFree)/1e9)
}
func (v *session) space() (freeSpace, error) {
	if v.disk == nil {
		return freeSpace{}, errors.New("尚未挂载")
	}
	ok, e := v.disk.live()
	if e != nil || !ok {
		return freeSpace{}, errors.New("备份盘已离线")
	}
	total, free, e := v.store.a.capacity()
	if e != nil {
		return freeSpace{}, e
	}
	var st syscall.Statfs_t
	if e = syscall.Statfs(v.disk.point, &st); e != nil {
		return freeSpace{}, e
	}
	if st.Bsize == 0 || st.Blocks == 0 || st.Bavail > st.Blocks {
		return freeSpace{}, errors.New("暂时无法读取备份盘容量")
	}
	if ok, e = v.disk.live(); e != nil || !ok {
		return freeSpace{}, errors.New("备份盘已离线")
	}
	return freeSpace{total, free, uint64(st.Blocks) * uint64(st.Bsize), uint64(st.Bavail) * uint64(st.Bsize)}, nil
}

// Folder sizes are logical byte counts. Only metadata is requested. Do not
// follow links, cross filesystems or count multiple links to a file twice.
func folderBytes(ctx context.Context, root *os.Root, dir string) (uint64, error) {
	fi, e := root.Lstat(dir)
	if e != nil {
		return 0, e
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return 0, syscall.ENOTDIR
	}
	parent, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, syscall.EIO
	}
	rootInfo, e := root.Stat(".")
	if e != nil {
		return 0, e
	}
	if device := rootInfo.Sys().(*syscall.Stat_t).Dev; device != parent.Dev {
		return 0, syscall.EXDEV
	}
	seen := make(map[uint64]struct{})
	var total uint64
	e = fs.WalkDir(root.FS(), dir, func(p string, d fs.DirEntry, err error) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		item, e := d.Info()
		if e != nil {
			return e
		}
		st, ok := item.Sys().(*syscall.Stat_t)
		if !ok {
			return syscall.EIO
		}
		if st.Dev != parent.Dev {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if item.Mode().IsRegular() {
			if st.Nlink > 1 {
				if _, found := seen[st.Ino]; found {
					return nil
				}
				seen[st.Ino] = struct{}{}
			}
			if item.Size() < 0 || total > math.MaxUint64-uint64(item.Size()) {
				return syscall.EOVERFLOW
			}
			total += uint64(item.Size())
		}
		return nil
	})
	if e != nil {
		return 0, e
	}
	return total, nil
}

type folderUsage struct {
	WeChat *uint64 `json:"wechat"`
	QQ     *uint64 `json:"qq"`
}

func measureFolders(ctx context.Context, point string) folderUsage {
	var result folderUsage
	root, e := os.OpenRoot(point)
	if e != nil {
		return result
	}
	defer root.Close()
	if n, e := folderBytes(ctx, root, "WeChat"); e == nil {
		result.WeChat = &n
	}
	if n, e := folderBytes(ctx, root, "QQ"); e == nil {
		result.QQ = &n
	}
	return result
}

type footprint struct {
	Bytes     uint64 `json:"bytes"`
	Estimated bool   `json:"estimated"`
}
type fact struct {
	dir                bool
	logical, allocated uint64
	hasBlocks          bool
}

func parseFact(b []byte) (fact, error) {
	values := pairs(b)
	switch values["st_ifmt"] {
	case "S_IFDIR":
		return fact{dir: true}, nil
	case "S_IFREG":
	default:
		return fact{}, os.ErrPermission
	}
	size, err := strconv.ParseUint(values["st_size"], 10, 64)
	if err != nil {
		return fact{}, syscall.EIO
	}
	// Apple st_blocks counts 512-byte units, regardless of volume block size.
	blocks, err := strconv.ParseUint(values["st_blocks"], 10, 64)
	if err != nil || blocks > math.MaxUint64/512 {
		return fact{logical: size}, nil
	}
	return fact{logical: size, allocated: blocks * 512, hasBlocks: true}, nil
}

// All writes to the bundle pass through storage while the AFC lock is
// held. Cache only immutable metadata between scans, invalidating each
// changed path. Never hold this mutex during a phone round trip.
type sizeIndex struct {
	mu         sync.Mutex
	generation uint64
	entries    map[string]fact
}

func (x *sizeIndex) changed(paths ...string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.generation++
	if len(paths) == 0 {
		x.entries = nil
		return
	}
	for _, p := range paths {
		delete(x.entries, p)
	}
}
func (x *sizeIndex) version() uint64 { x.mu.Lock(); defer x.mu.Unlock(); return x.generation }
func (s *storage) fetchFact(p string) (fact, error) {
	x := &s.index
	x.mu.Lock()
	f, hit := x.entries[p]
	rev := x.generation
	x.mu.Unlock()
	if hit {
		return f, nil
	}
	b, e := s.a.call(opStat, cstr(p), nil)
	if e != nil {
		return fact{}, e
	}
	f, e = parseFact(b)
	if e != nil {
		return fact{}, e
	}
	if !f.dir {
		x.mu.Lock()
		if rev == x.generation {
			if x.entries == nil {
				x.entries = make(map[string]fact)
			}
			x.entries[p] = f
		}
		x.mu.Unlock()
	}
	return f, nil
}
func (s *storage) imageUsage(ctx context.Context) (footprint, error) {
	var logical, allocated uint64
	allBlocks := true
	root := mediaRoot + "/" + imageName
	var scan func(string, int) error
	scan = func(parent string, depth int) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if depth > 8 {
			return syscall.ELOOP
		}
		entries, e := s.a.call(opList, cstr(parent), nil)
		if e != nil {
			return e
		}
		for _, raw := range bytes.Split(entries, []byte{0}) {
			if e = ctx.Err(); e != nil {
				return e
			}
			name := string(raw)
			if name == "" || name == "." || name == ".." {
				continue
			}
			if !fs.ValidPath(name) || strings.ContainsAny(name, "/\\") {
				return os.ErrInvalid
			}
			target := path.Join(parent, name)
			m, err := s.fetchFact(target)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if m.dir {
				if err = scan(target, depth+1); err != nil {
					return err
				}
				continue
			}
			if logical > math.MaxUint64-m.logical || allocated > math.MaxUint64-m.allocated {
				return syscall.EOVERFLOW
			}
			logical += m.logical
			allocated += m.allocated
			allBlocks = allBlocks && m.hasBlocks
		}
		return nil
	}
	if e := scan(root, 0); e != nil {
		return footprint{}, e
	}
	if logical == 0 {
		return footprint{}, syscall.EIO
	}
	if !allBlocks || allocated == 0 {
		return footprint{Bytes: logical, Estimated: true}, nil
	}
	return footprint{Bytes: allocated}, nil
}

// The fast free-space counters remain available independently of the
// longer folder walk. A pending scan is cancelled before any unmount.
type measurements struct {
	v           *session
	reports     chan event
	done        chan struct{}
	cancel      context.CancelFunc
	lastRun     time.Time
	lastVersion uint64
}

func (m *measurements) stop() {
	if m.cancel != nil {
		m.cancel()
		<-m.done
	}
	m.cancel = nil
	m.done = nil
	m.reports = nil
}
func (m *measurements) begin(force bool) {
	if m.cancel != nil || m.v.disk == nil {
		return
	}
	s := m.v.store
	rev := s.index.version()
	if !force {
		elapsed := time.Since(m.lastRun)
		if elapsed < 30*time.Second || (m.lastVersion == rev && elapsed < 5*time.Minute) {
			return
		}
	}
	m.lastRun = time.Now()
	m.lastVersion = rev
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	out := make(chan event, 3)
	done := make(chan struct{})
	m.reports = out
	m.done = done
	d := m.v.disk
	send(event{Kind: "scanning"})
	go func() {
		defer close(done)
		defer close(out)
		if ok, e := d.live(); e != nil || !ok {
			out <- event{Kind: "scanError", Text: "备份盘已离线"}
			return
		}
		f := measureFolders(ctx, d.point)
		if ctx.Err() != nil {
			return
		}
		out <- event{Kind: "folders", Folders: &f}
		used, e := s.imageUsage(ctx)
		if ctx.Err() != nil {
			return
		}
		if e != nil {
			out <- event{Kind: "scanError", Text: "映像占用暂不可用，请稍后刷新"}
			return
		}
		if ok, e := d.live(); e != nil || !ok {
			out <- event{Kind: "scanError", Text: "备份盘已离线"}
			return
		}
		msg := ""
		if f.WeChat == nil || f.QQ == nil {
			msg = "部分目录未能统计，请稍后刷新"
		}
		out <- event{Kind: "measured", Text: msg, Image: &used}
	}()
}
