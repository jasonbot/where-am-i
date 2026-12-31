package where

import "os"

func writeFile(path string, b []byte) error { return os.WriteFile(path, b, 0o644) }

func sortSearch(entries []indexEntry, q string) int {
	for i, e := range entries {
		if e.norm >= q {
			return i
		}
	}
	return len(entries)
}
