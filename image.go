package main

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"howett.net/plist"
)

const mountPoint = "/Volumes/" + volName

func imageSize(total, free uint64) (uint64, error) {
	// Leave room for iOS, bundle allocation overhead and future phone activity.
	reserve := max(4*gib, total/10)
	if free < reserve+2*gib {
		return 0, fmt.Errorf("手机可用空间不足。初次创建需要至少 %.1f GB 可用空间，含系统预留。", float64(reserve+2*gib)/1e9)
	}
	return (free - reserve) / gib, nil
}

// Only a blank image is made on the Mac. Before first attach, copy its few
// initial bands to a fresh staging directory, then publish by a single rename.
func prepare(s *storage, nGB uint64) error {
	local, e := os.MkdirTemp("", "BlankBackup-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(local)
	src := filepath.Join(local, imageName)
	out, e := exec.Command("/usr/bin/hdiutil", "create", "-size", fmt.Sprintf("%dg", nGB), "-type", "SPARSEBUNDLE", "-fs", "APFS", "-volname", volName, "-nospotlight", src).CombinedOutput()
	if e != nil {
		return fmt.Errorf("创建空白磁盘映像失败 (%w)", shortError(e, out))
	}
	tmp := "creating-" + rand.Text()
	if e = s.a.simple(opMkdir, cstr(mediaRoot+"/"+tmp)); e != nil {
		return e
	}
	created := []string{tmp}
	defer func() {
		if e != nil && !s.a.failed.Load() {
			for i := len(created) - 1; i >= 0; i-- {
				_ = s.Remove(created[i])
			}
		}
	}()
	buf := make([]byte, chunkSize)
	e = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == src {
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		dest := path.Join(tmp, rel)
		if d.IsDir() {
			if err = s.MkdirAll(dest, 0700); err == nil {
				created = append(created, dest)
			}
			return err
		}
		if !d.Type().IsRegular() {
			return errors.New("空白映像含不支持的文件格式")
		}
		file, err := os.Open(p)
		if err != nil {
			return err
		}
		defer file.Close()
		dst, err := s.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		created = append(created, dest)
		_, writeErr := io.CopyBuffer(dst, struct{ io.Reader }{file}, buf)
		closeErr := dst.Close()
		if writeErr != nil {
			return writeErr
		}
		return closeErr
	})
	if e != nil {
		return e
	}
	if _, err := s.Stat(imageName); !errors.Is(err, os.ErrNotExist) {
		e = errors.New("目标映像已经存在或无法安全检查，未覆盖")
		return e
	}
	e = s.Rename(tmp, imageName)
	return e
}

type entry struct {
	Dev   string `plist:"dev-entry"`
	Mount string `plist:"mount-point"`
	Kind  string `plist:"volume-kind"`
	Hint  string `plist:"content-hint"`
}
type disk struct {
	rootDev string
	dev     string
	point   string
}

func attach(b *bridge, hidden bool) (*disk, error) {
	path := filepath.Join(b.node, imageName)
	args := []string{"attach", "-plist", "-readwrite", "-noautoopen", "-owners", "off"}
	if hidden {
		args = append(args, "-nobrowse")
	}
	args = append(args, path)
	cmd := exec.Command("/usr/bin/hdiutil", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, e := cmd.Output()
	if e != nil {
		return nil, fmt.Errorf("打开备份盘失败，已有映像不会被替换 (%w)", shortError(e, stderr.Bytes()))
	}
	var result struct {
		Items []entry `plist:"system-entities"`
	}
	if _, e = plist.Unmarshal(out, &result); e != nil {
		return nil, fmt.Errorf("磁盘挂载信息异常 (%w)", e)
	}
	disk := &disk{}
	for _, it := range result.Items {
		if it.Hint == "GUID_partition_scheme" && strings.HasPrefix(it.Dev, "/dev/disk") {
			disk.rootDev = it.Dev
		}
		if it.Kind == "apfs" && it.Mount != "" && strings.HasPrefix(it.Dev, "/dev/disk") {
			disk.dev = it.Dev
			disk.point = it.Mount
		}
	}
	if disk.point != mountPoint || disk.dev == "" {
		return disk, errors.New("未取得预期的 APFS 卷路径。请确认没有同名磁盘，也未给备份盘改名。")
	}
	ok, e := mounted(disk.dev, disk.point)
	if e != nil || !ok {
		return disk, errors.New("无法验证 APFS 盘的挂载位置，请从访达检查。")
	}
	return disk, nil
}
func (d *disk) live() (bool, error) {
	if d == nil || d.dev == "" {
		return false, nil
	}
	return mounted(d.dev, d.point)
}
func (d *disk) eject() error {
	if d == nil {
		return nil
	}
	ok, e := d.live()
	if e != nil {
		return e
	}
	target := d.dev
	if !ok {
		if d.dev != "" || d.rootDev == "" {
			return nil
		}
		target = d.rootDev
	}
	out, e := exec.Command("/usr/bin/hdiutil", "detach", target).CombinedOutput()
	if e != nil {
		if d.dev != "" {
			if ok, check := d.live(); check == nil && !ok {
				return nil
			}
		}
		return fmt.Errorf("磁盘被占用。请先结束备份并关闭使用此盘的文件，再点安全弹出 (%w)", shortError(e, out))
	}
	return nil
}
func makeFolders(d *disk) error {
	ok, e := d.live()
	if !ok || e != nil {
		return errors.New("备份盘已离线")
	}
	for _, p := range []string{"WeChat", "QQ"} {
		dir := filepath.Join(d.point, p)
		if e = os.Mkdir(dir, 0700); e != nil && !errors.Is(e, os.ErrExist) {
			return e
		}
		entry, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		if !entry.IsDir() || entry.Mode()&os.ModeSymlink != 0 {
			return errors.New("备份路径不是独立文件夹")
		}
	}
	return nil
}

// A fresh, random file is the only file created or removed during this check.
// For a new disk the caller also detaches and reattaches it before reading.
func makeProbe(d *disk) (string, []byte, error) {
	f, e := os.CreateTemp(d.point, ".phone-check-")
	if e != nil {
		return "", nil, e
	}
	data := make([]byte, 256<<10)
	_, _ = rand.Read(data)
	_, e = f.Write(data)
	if e == nil {
		e = syscall.Fsync(int(f.Fd()))
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		_ = os.Remove(f.Name())
		return "", nil, e
	}
	return f.Name(), data, nil
}
func readProbe(path string, want []byte) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	b, e := io.ReadAll(io.LimitReader(f, int64(len(want))+1))
	_ = f.Close()
	if e != nil {
		return e
	}
	if !bytes.Equal(b, want) {
		return errors.New("备份盘读回内容不一致，已停止")
	}
	return os.Remove(path)
}

type session struct {
	store  *storage
	bridge *bridge
	disk   *disk
}

func (v *session) close() error {
	if e := v.disk.eject(); e != nil {
		return e
	}
	v.disk = nil
	if e := v.bridge.close(); e != nil {
		return e
	}
	v.bridge = nil
	return nil
}
func (v *session) start(hidden bool) error {
	s := v.store
	if _, e := os.Lstat(mountPoint); !errors.Is(e, os.ErrNotExist) {
		return errors.New("已有 iPhoneX-Backup 卷或同名路径。请先安全弹出已挂载的盘。")
	}
	total, free, e := s.a.capacity()
	if e != nil {
		return e
	}
	info, e := s.Stat(imageName)
	fresh := errors.Is(e, os.ErrNotExist)
	if fresh {
		size, err := imageSize(total, free)
		if err != nil {
			return err
		}
		progress(fmt.Sprintf("正在手机上建立 %.0f GB 的可扩展备份盘，首次创建需要一些时间。", float64(size*gib)/1e9))
		if err = prepare(s, size); err != nil {
			return fmt.Errorf("初始化备份盘失败 (%w)", err)
		}
	} else if e != nil {
		return e
	} else if !info.IsDir() {
		return errors.New("手机内已有同名文件，未覆盖")
	}
	if _, e = s.Stat(imageName + "/Info.plist"); e != nil {
		return errors.New("已有映像缺少可读的 Info.plist，未新建或覆盖。")
	}
	progress("正在挂载并验证 APFS 备份盘…")
	v.bridge, e = startBridge(s)
	if e != nil {
		return e
	}
	v.disk, e = attach(v.bridge, hidden || fresh)
	if e != nil {
		return e
	}
	if e = makeFolders(v.disk); e != nil {
		return e
	}
	name, data, e := makeProbe(v.disk)
	if e != nil {
		return e
	}
	if fresh {
		progress("正在弹出并重新挂载，验证新建卷的文件能否读回…")
		// Tear down the entire local mount so a successful read cannot come
		// from the previous NFS mount's page cache.
		if e = v.close(); e != nil {
			return e
		}
		s.resetCache()
		s.attrs.Clear()
		v.bridge, e = startBridge(s)
		if e != nil {
			return e
		}
		v.disk, e = attach(v.bridge, hidden)
		if e != nil {
			return e
		}
	}
	if e = readProbe(name, data); e != nil {
		return fmt.Errorf("写入验证失败 (%w)", e)
	}
	if e = makeFolders(v.disk); e != nil {
		return e
	}
	if s.a.ioError.Load() {
		return errors.New("手机报告写入失败，请检查剩余空间和连接。")
	}
	return nil
}
