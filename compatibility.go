package main

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
)

// Run under the session lock, before touching the disk image. Only a fresh
// disposable test file may be retried on an explicit AFC_E_TOO_MUCH_DATA.
// A timeout, disconnect, or ambiguous write is never replayed.
func (a *conduit) testStorage() error {
	for _, limit := range []int{chunkSize, 64 << 10, 16 << 10} {
		a.transferLimit = limit
		err := a.testTransfer()
		if err != errTooLarge {
			return err
		}
	}
	return errTooLarge
}

func (a *conduit) testTransfer() (err error) {
	dir := mediaRoot + "/check-" + rand.Text()
	if e := a.simple(opMkdir, cstr(dir)); e != nil {
		return fmt.Errorf("测试目录创建失败 (%w)", e)
	}
	file := dir + "/data"
	created := false
	defer func() {
		var cleanup error
		if created {
			cleanup = a.simple(opRemove, cstr(file))
		}
		if e := a.simple(opRemove, cstr(dir)); cleanup != nil || e != nil {
			err = errors.Join(err, errors.New("临时文件未能完全清理，请检查连接。"))
		}
	}()
	fd, e := a.open(file, 4)
	if e != nil {
		return fmt.Errorf("测试文件创建失败 (%w)", e)
	}
	created = true
	want := make([]byte, a.limit())
	_, _ = rand.Read(want)
	e = a.writeTrial(fd, want)
	if ce := a.closeFile(fd); ce != nil {
		return errors.Join(e, fmt.Errorf("关闭测试文件失败 (%w)", ce))
	}
	if e != nil {
		return e
	}

	dst := dir + "/verified"
	if e = a.simple(opRename, append(cstr(file), cstr(dst)...)); e != nil {
		return fmt.Errorf("改名失败 (%w)", e)
	}
	file = dst
	info, e := a.stat(file)
	if e != nil || info.dir || info.size != int64(len(want)) {
		return errors.New("无法核对调整后的文件大小。")
	}
	list, e := a.call(opList, cstr(dir), nil)
	if e != nil || !bytes.Contains(append([]byte{0}, list...), []byte("\x00verified\x00")) {
		return errors.New("无法核对测试目录。")
	}

	fd, e = a.open(file, 1)
	if e != nil {
		return fmt.Errorf("重新打开测试文件失败 (%w)", e)
	}
	defer func() {
		if ce := a.closeFile(fd); ce != nil {
			err = errors.Join(err, fmt.Errorf("关闭测试文件失败 (%w)", ce))
		}
	}()
	data := make([]byte, len(want))
	for offset := 0; offset < len(data); {
		n, e := a.read(fd, data[offset:])
		if e == errTooLarge {
			return e
		}
		if e != nil {
			return fmt.Errorf("读回失败 (%w)", e)
		}
		offset += n
	}
	if !bytes.Equal(data, want) {
		return errors.New("测试文件读回不一致，请检查数据线和手机存储。")
	}
	return nil
}

func (a *conduit) writeTrial(fd uint64, want []byte) error {
	// This first packet tests the proposed size. It cannot touch user data.
	if _, e := a.call(opWrite, nums(fd), want); e != nil {
		if e == errTooLarge {
			return e
		}
		if errors.Is(e, os.ErrPermission) {
			return errors.New("手机拒绝写入，请解锁后再试。")
		}
		return fmt.Errorf("测试写入失败 (%w)", e)
	}
	if _, e := a.write(fd, []byte{1}); e != nil {
		return fmt.Errorf("追加写入失败 (%w)", e)
	}
	if e := a.seek(fd, 4095); e != nil {
		return fmt.Errorf("定位失败 (%w)", e)
	}
	want[4095] ^= 0xff
	if _, e := a.write(fd, want[4095:8191]); e != nil {
		return fmt.Errorf("定位写入失败 (%w)", e)
	}
	if e := a.simple(opResize, nums(fd, uint64(len(want)))); e != nil {
		return fmt.Errorf("调整大小失败 (%w)", e)
	}
	return nil
}
