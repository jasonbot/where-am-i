//go:build unix

package where

import (
	"os"
	"syscall"
)

// mapFile maps a file read-only. The name index is 378 MB: reading it would
// cost that much private RSS, while a mapping lets the kernel page it in on
// demand and reclaim it under pressure.
func mapFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() == 0 {
		return nil, nil
	}
	b, err := syscall.Mmap(int(f.Fd()), 0, int(st.Size()), syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		// Fall back to a copy: better slow and correct than unusable on a
		// filesystem that cannot be mapped.
		return os.ReadFile(path)
	}
	// Reads jump around the file (binary search, posting lists, string blob), so
	// sequential readahead is actively harmful: it pulls hundreds of megabytes
	// of pages into RSS for a handful of records.
	_ = syscall.Madvise(b, syscall.MADV_RANDOM)
	return b, nil
}
