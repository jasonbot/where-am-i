//go:build !unix

package where

import "os"

// mapFile falls back to reading the file where mapping is not available.
func mapFile(path string) ([]byte, error) { return os.ReadFile(path) }
