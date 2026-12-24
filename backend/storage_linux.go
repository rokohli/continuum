//go:build linux

package main

import (
	"os"
	"strings"
	"syscall"
)

func inspectDiskStorage() (freeBytes, totalBytes int64) {
	for _, candidate := range []string{strings.TrimSpace(os.Getenv("CODING_SPOOL")), ".", "/backups"} {
		if candidate == "" {
			continue
		}
		var st syscall.Statfs_t
		if err := syscall.Statfs(candidate, &st); err == nil && st.Blocks > 0 {
			unit := int64(st.Frsize)
			if unit <= 0 {
				unit = int64(st.Bsize)
			}
			if unit <= 0 {
				continue
			}
			free := uint64(st.Bavail) * uint64(unit)
			total := uint64(st.Blocks) * uint64(unit)
			return int64(free), int64(total)
		}
	}
	return 0, 0
}
