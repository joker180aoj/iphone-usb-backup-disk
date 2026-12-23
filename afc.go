package main

// Minimal AFC file operations for a single paired, trusted phone. No pairing,
// app containers, shell, or Developer Mode. Only the media conduit is used.
import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	mediaRoot = "/MacChatBackupX"
	imageName = "ChatBackup.sparsebundle"
	volName   = "iPhoneX-Backup"
	chunkSize = 256 * 1024
	gib       = uint64(1 << 30)
	afcMagic  = 0x4141504c36414643
	opStatus  = 1
	opData    = 2
	opList    = 3
	opRemove  = 8
	opMkdir   = 9
	opStat    = 10
	opInfo    = 11
	opOpen    = 13
	opHandle  = 14
	opRead    = 15
	opWrite   = 16
	opSeek    = 17
	opClose   = 20
	opResize  = 21
	opRename  = 24
	opLock    = 27
	opMtime   = 30
)

type conduit struct {
	model, version string
	transferLimit  int // Set during the exclusive file test, before either client starts.
	mu             sync.Mutex
	c              net.Conn
	id             uint64
	failed         atomic.Bool
	ioError        atomic.Bool
	bytesWritten   atomic.Uint64
	bytesRead      atomic.Uint64
}

var le = binary.LittleEndian
var errTooLarge = errors.New("手机文件服务限制单次传输大小")

func (a *conduit) limit() int {
	if a.transferLimit > 0 {
		return a.transferLimit
	}
	return chunkSize
}

func nums(values ...uint64) []byte {
	b := make([]byte, 0, 8*len(values))
	for _, v := range values {
		b = le.AppendUint64(b, v)
	}
	return b
}
func cstr(p string) []byte { return []byte(p + "\x00") }
func statusError(v uint64) error {
	switch v {
	case 0:
		return nil
	case 7:
		return os.ErrInvalid
	case 8:
		return os.ErrNotExist
	case 9:
		return syscall.EISDIR
	case 10:
		return os.ErrPermission
	case 11:
		return syscall.ENOTCONN
	case 12:
		return syscall.ETIMEDOUT
	case 13:
		return errTooLarge
	case 14:
		return io.EOF
	case 15:
		return syscall.ENOTSUP
	case 16:
		return os.ErrExist
	case 17:
		return syscall.EBUSY
	case 18:
		return syscall.ENOSPC
	case 19:
		return syscall.EWOULDBLOCK
	case 33:
		return syscall.ENOTEMPTY
	default:
		return fmt.Errorf("AFC 错误 %d", v)
	}
}
func (a *conduit) fatal(err error) error {
	a.failed.Store(true)
	_ = a.c.Close()
	return fmt.Errorf("与 iPhone 的连接已中断 (%w)", err)
}
func (a *conduit) call(op uint64, args, data []byte) ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failed.Load() {
		return nil, syscall.ENOTCONN
	}
	a.id++
	header := uint64(40 + len(args))
	buf := make([]byte, 0, int(header)+len(data))
	buf = append(buf, nums(afcMagic, header+uint64(len(data)), header, a.id, op)...)
	buf = append(buf, args...)
	buf = append(buf, data...)
	_ = a.c.SetDeadline(time.Now().Add(25 * time.Second))
	if n, err := a.c.Write(buf); err != nil {
		return nil, a.fatal(err)
	} else if n != len(buf) {
		return nil, a.fatal(io.ErrShortWrite)
	}
	var h [40]byte
	if _, err := io.ReadFull(a.c, h[:]); err != nil {
		return nil, a.fatal(err)
	}
	total, head, seq, kind := le.Uint64(h[8:]), le.Uint64(h[16:]), le.Uint64(h[24:]), le.Uint64(h[32:])
	if le.Uint64(h[:]) != afcMagic || total < 40 || total > 16<<20 || head < 40 || head > total || seq != a.id {
		return nil, a.fatal(errors.New("手机文件服务回复格式异常"))
	}
	res := make([]byte, total-40)
	if _, err := io.ReadFull(a.c, res); err != nil {
		return nil, a.fatal(err)
	}
	if kind == opStatus {
		if len(res) < 8 {
			return nil, a.fatal(io.ErrUnexpectedEOF)
		}
		if err := statusError(le.Uint64(res)); err != nil {
			if op == opResize || op == opClose || errors.Is(err, syscall.ENOSPC) {
				a.ioError.Store(true)
			}
			if errors.Is(err, syscall.ENOTCONN) || errors.Is(err, syscall.ETIMEDOUT) {
				return nil, a.fatal(err)
			}
			return nil, err
		}
		if op == opOpen || op == opInfo || op == opStat {
			return nil, a.fatal(io.ErrUnexpectedEOF)
		}
		if op == opWrite {
			a.bytesWritten.Add(uint64(len(data)))
		}
		return nil, nil
	}
	if (op == opOpen && kind == opHandle && len(res) == 8) || (kind == opData && (op == opRead || op == opInfo || op == opList || op == opStat)) {
		return res, nil
	}
	return nil, a.fatal(fmt.Errorf("手机文件服务操作 %d 回复异常 (%d)", op, kind))
}
func (a *conduit) simple(op uint64, b []byte) error { _, e := a.call(op, b, nil); return e }
func pairs(data []byte) map[string]string {
	v := bytes.Split(data, []byte{0})
	m := map[string]string{}
	for i := 0; i+1 < len(v); i += 2 {
		m[string(v[i])] = string(v[i+1])
	}
	return m
}
func (a *conduit) capacity() (uint64, uint64, error) {
	b, e := a.call(opInfo, nil, nil)
	if e != nil {
		return 0, 0, e
	}
	m := pairs(b)
	total, e1 := strconv.ParseUint(m["FSTotalBytes"], 10, 64)
	free, e2 := strconv.ParseUint(m["FSFreeBytes"], 10, 64)
	if e1 != nil || e2 != nil || total == 0 || free > total {
		return 0, 0, errors.New("无法确认手机可用空间")
	}
	return total, free, nil
}
func (a *conduit) stat(p string) (meta, error) {
	b, e := a.call(opStat, cstr(p), nil)
	if e != nil {
		return meta{}, e
	}
	m := pairs(b)
	dir := m["st_ifmt"] == "S_IFDIR"
	if !dir && m["st_ifmt"] != "S_IFREG" {
		return meta{}, os.ErrPermission
	}
	size, err := strconv.ParseInt(m["st_size"], 10, 64)
	if !dir && (err != nil || size < 0) {
		return meta{}, syscall.EIO
	}
	nanos, _ := strconv.ParseInt(m["st_mtime"], 10, 64)
	if nanos <= 0 {
		nanos = 1_700_000_000_000_000_000
	}
	return meta{p, size, dir, time.Unix(0, nanos)}, nil
}
func (a *conduit) ensureRoot() error {
	info, e := a.stat(mediaRoot)
	if errors.Is(e, os.ErrNotExist) {
		if e = a.simple(opMkdir, cstr(mediaRoot)); e != nil && !errors.Is(e, os.ErrExist) {
			return e
		}
		info, e = a.stat(mediaRoot)
	}
	if e != nil {
		return e
	}
	if !info.dir {
		return syscall.ENOTDIR
	}
	return nil
}
func (a *conduit) open(p string, mode uint64) (uint64, error) {
	b, e := a.call(opOpen, append(nums(mode), cstr(p)...), nil)
	if e != nil {
		return 0, e
	}
	return le.Uint64(b), nil
}
func (a *conduit) read(fd uint64, p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	requested := min(len(p), a.limit())
	b, e := a.call(opRead, nums(fd, uint64(requested)), nil)
	if e != nil {
		return 0, e
	}
	if len(b) > requested {
		return 0, a.fatal(errors.New("手机返回的数据超过请求长度"))
	}
	if len(b) == 0 {
		return 0, io.EOF
	}
	a.bytesRead.Add(uint64(len(b)))
	return copy(p, b), nil
}
func (a *conduit) write(fd uint64, p []byte) (int, error) {
	n := 0
	for n < len(p) {
		end := min(n+a.limit(), len(p))
		if _, e := a.call(opWrite, nums(fd), p[n:end]); e != nil {
			a.ioError.Store(true)
			return n, e
		}
		n = end
	}
	return n, nil
}
func (a *conduit) closeFile(fd uint64) error { return a.simple(opClose, nums(fd)) }
func (a *conduit) seek(fd, off uint64) error { return a.simple(opSeek, nums(fd, 0, off)) }

// A second host must not open this disk image at the same time.
func (a *conduit) hold() (func(), error) {
	p := mediaRoot + "/session.lock"
	if m, e := a.stat(p); e == nil && m.dir {
		return nil, syscall.EISDIR
	} else if e != nil && !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	fd, e := a.open(p, 2)
	if e != nil {
		return nil, e
	}
	if e = a.simple(opLock, nums(fd, 6)); e != nil {
		_ = a.closeFile(fd)
		if errors.Is(e, syscall.ENOTSUP) {
			return nil, errors.New("手机文件服务不支持独占锁。为保护备份，已停止。")
		}
		return nil, fmt.Errorf("手机未能锁定备份盘。请在其他 Mac 弹出此盘后重试 (%w)", e)
	}
	return func() { _ = a.simple(opLock, nums(fd, 12)); _ = a.closeFile(fd) }, nil
}
