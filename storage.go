package main

import (
	"bytes"
	"errors"
	"hash/fnv"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-git/go-billy/v5"
	"github.com/willscott/go-nfs/file"
)

type meta struct {
	full  string
	size  int64
	dir   bool
	stamp time.Time
}

func (m meta) Name() string       { return path.Base(m.full) }
func (m meta) Size() int64        { return m.size }
func (m meta) IsDir() bool        { return m.dir }
func (m meta) ModTime() time.Time { return m.stamp }
func (m meta) Mode() os.FileMode {
	if m.dir {
		return os.ModeDir | 0700
	}
	return 0600
}
func (m meta) Sys() any {
	h := fnv.New64a()
	_, _ = h.Write([]byte(m.full))
	links := uint32(1)
	if m.dir {
		links = 2
	}
	return file.FileInfo{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Fileid: h.Sum64() | 2, Nlink: links}
}

// Only expose the folder belonging to this tool. No soft/hard links, special
// files or traversal. Cache attributes while holding an exclusive session,
// cache only clean reads. All writes wait for the device response.
type storage struct {
	a       *conduit
	attrs   sync.Map
	blockMu sync.Mutex
	cache   blockCache
	index   sizeIndex
}

var _ billy.Filesystem = (*storage)(nil)
var _ billy.Change = (*storage)(nil)

func (s *storage) Root() string { return "/" }
func (s *storage) Join(parts ...string) string {
	for _, p := range parts {
		if p == ".." || strings.HasPrefix(p, "/") || strings.Contains(p, "\x00") {
			return "../denied"
		}
	}
	return path.Join(parts...)
}
func (s *storage) resolve(p string) (string, error) {
	if p == "" || p == "." {
		return mediaRoot, nil
	}
	if !fs.ValidPath(p) || strings.ContainsRune(p, 0) || strings.Contains(p, "\\") || p == "session.lock" {
		return "", os.ErrPermission
	}
	full := mediaRoot
	parts := strings.Split(p, "/")
	for i, name := range parts {
		full += "/" + name
		if i < len(parts)-1 {
			m, e := s.lookup(full)
			if e != nil {
				return "", e
			}
			if !m.dir {
				return "", syscall.ENOTDIR
			}
		}
	}
	return full, nil
}
func (s *storage) lookup(full string) (meta, error) {
	if s.a.failed.Load() {
		return meta{}, syscall.EIO
	}
	if m, ok := s.attrs.Load(full); ok {
		return m.(meta), nil
	}
	m, e := s.a.stat(full)
	if e != nil {
		return meta{}, e
	}
	current, _ := s.attrs.LoadOrStore(full, m)
	return current.(meta), nil
}

// Preserve a newer length if a timestamp change or another write completed
// while this request was waiting for the phone.
func (s *storage) updateMeta(full string, stamp time.Time, size int64, exact bool) {
	for {
		old, ok := s.attrs.Load(full)
		if !ok {
			return
		}
		m := old.(meta)
		m.stamp = stamp
		if exact || m.size < size {
			m.size = size
		}
		if s.attrs.CompareAndSwap(full, old, m) {
			return
		}
	}
}
func (s *storage) touch(full string) {
	s.updateMeta(full, time.Now(), 0, false)
}
func (s *storage) modified(full string, size int64, exact bool) {
	s.updateMeta(full, time.Now(), size, exact)
	s.invalidate(full)
}
func (s *storage) Stat(p string) (os.FileInfo, error) {
	fp, e := s.resolve(p)
	if e != nil {
		return nil, e
	}
	m, e := s.lookup(fp)
	if e != nil {
		return nil, e
	}
	return m, nil
}
func (s *storage) Lstat(p string) (os.FileInfo, error) { return s.Stat(p) }
func (s *storage) ReadDir(p string) ([]os.FileInfo, error) {
	fp, e := s.resolve(p)
	if e != nil {
		return nil, e
	}
	d, e := s.lookup(fp)
	if e != nil {
		return nil, e
	}
	if !d.dir {
		return nil, syscall.ENOTDIR
	}
	names, e := s.a.call(opList, cstr(fp), nil)
	if e != nil {
		return nil, e
	}
	var out []os.FileInfo
	for _, b := range bytes.Split(names, []byte{0}) {
		name := string(b)
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") || name == "session.lock" {
			continue
		}
		info, err := s.lookup(fp + "/" + name)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out, nil
}
func (s *storage) MkdirAll(p string, mode os.FileMode) error {
	if p == "." || p == "" {
		return nil
	}
	if !fs.ValidPath(p) {
		return os.ErrPermission
	}
	dir := ""
	for _, n := range strings.Split(p, "/") {
		dir = path.Join(dir, n)
		fp, e := s.resolve(dir)
		if e != nil {
			return e
		}
		m, e := s.lookup(fp)
		if e == nil {
			if !m.dir {
				return syscall.ENOTDIR
			}
			continue
		}
		if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		if e = s.a.simple(opMkdir, cstr(fp)); e != nil {
			return e
		}
		s.touch(path.Dir(fp))
	}
	return nil
}
func (s *storage) Rename(old, new string) error {
	src, e := s.resolve(old)
	if e != nil {
		return e
	}
	dst, e := s.resolve(new)
	if e != nil {
		return e
	}
	if src == mediaRoot || dst == mediaRoot {
		return os.ErrPermission
	}
	m, e := s.lookup(src)
	if e != nil {
		return e
	}
	if _, e = s.lookup(dst); e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if e = s.a.simple(opRename, append(cstr(src), cstr(dst)...)); e != nil {
		return e
	}
	if m.dir {
		s.resetCache()
		s.attrs.Clear()
	} else {
		s.invalidate(src, dst)
		s.attrs.Delete(src)
		s.attrs.Delete(dst)
	}
	s.touch(path.Dir(src))
	s.touch(path.Dir(dst))
	return nil
}
func (s *storage) Remove(p string) error {
	fp, e := s.resolve(p)
	if e != nil {
		return e
	}
	if fp == mediaRoot {
		return os.ErrPermission
	}
	if _, e = s.lookup(fp); e != nil {
		return e
	}
	if e = s.a.simple(opRemove, cstr(fp)); e != nil {
		return e
	}
	s.invalidate(fp)
	s.attrs.Delete(fp)
	s.touch(path.Dir(fp))
	return nil
}
func (s *storage) Chroot(string) (billy.Filesystem, error)     { return nil, billy.ErrNotSupported }
func (s *storage) Symlink(string, string) error                { return os.ErrPermission }
func (s *storage) Readlink(string) (string, error)             { return "", syscall.EINVAL }
func (s *storage) TempFile(string, string) (billy.File, error) { return nil, billy.ErrNotSupported }

// iOS owns the media files. Local mount permissions stay private to this user.
func (s *storage) Chmod(string, os.FileMode) error { return nil }
func (s *storage) Chown(string, int, int) error    { return nil }
func (s *storage) Lchown(string, int, int) error   { return nil }
func (s *storage) Chtimes(p string, at, mt time.Time) error {
	fp, e := s.resolve(p)
	if e != nil {
		return e
	}
	m, e := s.lookup(fp)
	if e != nil {
		return e
	}
	if !m.dir && mt.UnixNano() >= 0 {
		e = s.a.simple(opMtime, append(nums(uint64(mt.UnixNano())), cstr(fp)...))
		if e != nil && !errors.Is(e, syscall.ENOTSUP) {
			return e
		}
	}
	s.updateMeta(fp, mt, 0, false)
	return nil
}

func (s *storage) Create(p string) (billy.File, error) {
	return s.OpenFile(p, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0600)
}
func (s *storage) OpenFile(p string, flags int, _ os.FileMode) (billy.File, error) {
	fp, e := s.resolve(p)
	if e != nil {
		return nil, e
	}
	m, e := s.lookup(fp)
	exists := e == nil
	if e != nil && (!errors.Is(e, os.ErrNotExist) || flags&os.O_CREATE == 0) {
		return nil, e
	}
	if exists && m.dir {
		return nil, syscall.EISDIR
	}
	if exists && flags&os.O_CREATE != 0 && flags&os.O_EXCL != 0 {
		return nil, os.ErrExist
	}
	mode := uint64(1)
	if flags&(os.O_WRONLY|os.O_RDWR|os.O_CREATE) != 0 {
		mode = 2
	}
	if flags&os.O_TRUNC != 0 {
		mode = 4
	}
	fd, e := s.a.open(fp, mode)
	if e != nil {
		return nil, e
	}
	if !exists {
		s.invalidate(fp)
		m = meta{fp, 0, false, time.Now()}
		s.attrs.Store(fp, m)
		s.touch(path.Dir(fp))
	}
	if mode == 4 {
		s.modified(fp, 0, true)
	}
	return &phoneFile{s: s, name: p, full: fp, fd: fd}, nil
}

type phoneFile struct {
	s          *storage
	name, full string
	fd         uint64
	pos        int64
	closed     bool
}

func (f *phoneFile) Name() string  { return f.name }
func (f *phoneFile) Lock() error   { return billy.ErrNotSupported }
func (f *phoneFile) Unlock() error { return billy.ErrNotSupported }
func (f *phoneFile) Seek(off int64, how int) (int64, error) {
	if f.closed {
		return 0, os.ErrClosed
	}
	switch how {
	case io.SeekStart:
	case io.SeekCurrent:
		off += f.pos
	case io.SeekEnd:
		m, e := f.s.lookup(f.full)
		if e != nil {
			return 0, e
		}
		off += m.size
	default:
		return 0, os.ErrInvalid
	}
	if off < 0 {
		return 0, os.ErrInvalid
	}
	if off != f.pos {
		if e := f.s.a.seek(f.fd, uint64(off)); e != nil {
			return 0, e
		}
		f.pos = off
	}
	return off, nil
}
func (f *phoneFile) Read(p []byte) (int, error) {
	if f.closed {
		return 0, os.ErrClosed
	}
	n, e := f.s.a.read(f.fd, p)
	f.pos += int64(n)
	return n, e
}
func (f *phoneFile) ReadAt(p []byte, off int64) (int, error) {
	old := f.pos
	if _, e := f.Seek(off, io.SeekStart); e != nil {
		return 0, e
	}
	n, e := io.ReadFull(f, p)
	_, back := f.Seek(old, io.SeekStart)
	if e == io.ErrUnexpectedEOF {
		e = io.EOF
	}
	if e == nil {
		e = back
	}
	return n, e
}
func (f *phoneFile) Write(p []byte) (int, error) {
	if f.closed {
		return 0, os.ErrClosed
	}
	n, e := f.s.a.write(f.fd, p)
	f.pos += int64(n)
	if n > 0 {
		f.s.modified(f.full, f.pos, false)
	}
	return n, e
}
func (f *phoneFile) Truncate(n int64) error {
	if f.closed {
		return os.ErrClosed
	}
	if n < 0 {
		return os.ErrInvalid
	}
	e := f.s.a.simple(opResize, nums(f.fd, uint64(n)))
	if e == nil {
		f.s.modified(f.full, n, true)
	}
	return e
}
func (f *phoneFile) Close() error {
	if f.closed {
		return os.ErrClosed
	}
	f.closed = true
	return f.s.a.closeFile(f.fd)
}
