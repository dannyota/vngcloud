//go:build unix

package livetest_test

import (
	"io/fs"
	"os"
	"syscall"
)

func evidenceOwnedByCaller(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Getuid()
}
