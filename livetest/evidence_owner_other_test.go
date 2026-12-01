//go:build !unix

package livetest_test

import "io/fs"

func evidenceOwnedByCaller(fs.FileInfo) bool { return false }
