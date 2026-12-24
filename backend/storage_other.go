//go:build !linux

package main

import (
	"os"
	"strings"
	"syscall"
)

func inspectDiskStorage() (freeBytes, totalBytes int64) {
	for _, candidate := range []string{strings.TrimSpace(os.Getenv("CODING_SPOOL")), "."} {
		if candidate == "" {
			continue
		}
		var st syscall.Statfs_t
		if err := syscall.Statfs(candidate, &st); err == nil && st.Blocks > 0 && st.Bsize > 0 {
			free := uint64(st.Bavail) * uint64(st.Bsize)
			total := uint64(st.Blocks) * uint64(st.Bsize)
			return int64(free), int64(total)
		}
	}
	return 0, 0
}
