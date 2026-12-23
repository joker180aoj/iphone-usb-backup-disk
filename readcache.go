package main

import (
	"errors"
	"io"
	"os"
	"syscall"

	"github.com/go-git/go-billy/v5"
	lru "github.com/hashicorp/golang-lru/v2"
)

// DiskImages repeatedly probes the same ranges on attach. Keep a bounded,
// read-only cache for the lifetime of one mount. Writes always go to the
// phone, synchronously. Generation counters invalidate every affected band.
type blockKey struct {
	name    string
	offset  int64
	version uint64
}
type blockCache struct {
	data    *lru.Cache[blockKey, []byte]
	version map[string]uint64
}

func (s *storage) resetCache() {
	s.index.changed()
	s.blockMu.Lock()
	defer s.blockMu.Unlock()
	s.cache = blockCache{}
}
func (s *storage) invalidate(names ...string) {
	s.index.changed(names...)
	s.blockMu.Lock()
	defer s.blockMu.Unlock()
	if s.cache.data == nil {
		return
	}
	for _, p := range names {
		s.cache.version[p]++
	}
}

type cachedRead struct {
	store  *storage
	full   string
	name   string
	pos    int64
	closed bool
}

func (s *storage) Open(p string) (billy.File, error) {
	fp, e := s.resolve(p)
	if e != nil {
		return nil, e
	}
	info, e := s.lookup(fp)
	if e != nil {
		return nil, e
	}
	if info.dir {
		return nil, syscall.EISDIR
	}
	return &cachedRead{store: s, full: fp, name: p}, nil
}
func (r *cachedRead) Name() string              { return r.name }
func (r *cachedRead) Close() error              { r.closed = true; return nil }
func (r *cachedRead) Write([]byte) (int, error) { return 0, os.ErrPermission }
func (r *cachedRead) Truncate(int64) error      { return os.ErrPermission }
func (r *cachedRead) Lock() error               { return billy.ErrNotSupported }
func (r *cachedRead) Unlock() error             { return billy.ErrNotSupported }
func (r *cachedRead) Seek(off int64, whence int) (int64, error) {
	if r.closed {
		return 0, os.ErrClosed
	}
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		off += r.pos
	case io.SeekEnd:
		m, e := r.store.lookup(r.full)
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
	r.pos = off
	return off, nil
}
func (r *cachedRead) Read(b []byte) (int, error) {
	n, e := r.ReadAt(b, r.pos)
	r.pos += int64(n)
	return n, e
}
func (r *cachedRead) ReadAt(b []byte, off int64) (int, error) {
	if r.closed {
		return 0, os.ErrClosed
	}
	if off < 0 {
		return 0, os.ErrInvalid
	}
	s := r.store
	s.blockMu.Lock()
	defer s.blockMu.Unlock()
	m, e := s.lookup(r.full)
	if e != nil {
		return 0, e
	}
	if s.cache.data == nil {
		s.cache.data, _ = lru.New[blockKey, []byte](256)
		s.cache.version = map[string]uint64{}
	}
	n := 0
	for n < len(b) {
		if off >= m.size {
			return n, io.EOF
		}
		base := off - off%chunkSize
		k := blockKey{r.full, base, s.cache.version[r.full]}
		data, ok := s.cache.data.Get(k)
		if !ok {
			data = make([]byte, min(m.size-base, int64(chunkSize)))
			fd, err := s.a.open(r.full, 1)
			if err != nil {
				return n, err
			}
			if base != 0 {
				err = s.a.seek(fd, uint64(base))
			}
			for i := 0; err == nil && i < len(data); {
				var got int
				got, err = s.a.read(fd, data[i:])
				i += got
			}
			if ce := s.a.closeFile(fd); err == nil {
				err = ce
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					err = io.ErrUnexpectedEOF
				}
				return n, err
			}
			s.cache.data.Add(k, data)
		}
		if off-base >= int64(len(data)) {
			return n, io.ErrUnexpectedEOF
		}
		count := copy(b[n:], data[off-base:])
		off += int64(count)
		n += count
	}
	return n, nil
}
