package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestStorageCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name    string
		profile profile
		want    int
	}{
		{"default", profile{}, chunkSize},
		{"partial-reads", profile{shortRead: 4051}, chunkSize},
		{"64K-writes", profile{writeLimit: 64 << 10}, 64 << 10},
		{"16K-reads", profile{readLimit: 16 << 10}, 16 << 10},
		{"different-limits", profile{readLimit: 64 << 10, writeLimit: 16 << 10}, 16 << 10},
		{"incompatible", profile{readLimit: 1024}, 0},
		{"corruption", profile{corrupt: true}, 0},
		{"resize-blocked", profile{reject: opResize}, 0},
		{"seek-blocked", profile{reject: opSeek}, 0},
		{"rename-blocked", profile{reject: opRename}, 0},
		{"list-blocked", profile{reject: opList}, 0},
		{"write-blocked", profile{reject: opWrite}, 0},
		{"cleanup-blocked", profile{reject: opRemove}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, mediaRoot)
			old := filepath.Join(root, imageName)
			if e := os.MkdirAll(old, 0700); e != nil {
				t.Fatal(e)
			}
			keep := filepath.Join(old, "keep")
			if e := os.WriteFile(keep, []byte("original"), 0600); e != nil {
				t.Fatal(e)
			}
			a := emulateProfile(t, base, tc.profile)
			unlock, e := a.hold()
			if e != nil {
				t.Fatal(e)
			}
			defer unlock()
			e = a.testStorage()
			if tc.want == 0 {
				if e == nil {
					t.Fatal("unsafe file service accepted")
				}
				if tc.profile.readLimit == 0 && a.limit() != chunkSize {
					t.Fatal("retried ambiguous failure")
				}
			} else {
				if e != nil || a.limit() != tc.want || a.ioError.Load() {
					t.Fatal("transfer size", a.limit(), e)
				}
				if tc.profile.writeLimit == 64<<10 {
					result, e := speed(a)
					if e != nil || result.Write <= 0 || result.Read <= 0 {
						t.Fatal(result, e)
					}
				}
			}
			if data, e := os.ReadFile(keep); e != nil || string(data) != "original" {
				t.Fatal("image modified", e)
			}
			if items, e := os.ReadDir(root); e != nil || (tc.profile.reject != opRemove && len(items) != 2) {
				t.Fatal("probe artifacts", items, e)
			}
		})
	}
}

func TestUnsupportedLockAndOversizeReply(t *testing.T) {
	for _, cfg := range []profile{{reject: opLock}, {oversize: true}} {
		t.Run(fmt.Sprint(cfg.reject), func(t *testing.T) {
			a := emulateProfile(t, t.TempDir(), cfg)
			if e := a.ensureRoot(); e != nil {
				t.Fatal(e)
			}
			unlock, e := a.hold()
			if cfg.reject == opLock {
				if e == nil {
					unlock()
					t.Fatal("lock bypassed")
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			defer unlock()
			if e = a.testStorage(); e == nil || !a.failed.Load() {
				t.Fatal("oversize reply accepted")
			}
		})
	}
}

func TestRealWriteDoesNotRetry(t *testing.T) {
	a := emulateProfile(t, t.TempDir(), profile{writeLimit: 64 << 10})
	if e := a.ensureRoot(); e != nil {
		t.Fatal(e)
	}
	fd, e := a.open(mediaRoot+"/band", 4)
	if e != nil {
		t.Fatal(e)
	}
	defer a.closeFile(fd)
	before := a.operationCount()
	n, e := a.write(fd, bytes.Repeat([]byte{1}, chunkSize))
	if n != 0 || !errors.Is(e, errTooLarge) || a.operationCount() != before+1 || !a.ioError.Load() {
		t.Fatal(n, e)
	}
}
