package where

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Shape references: a geometry that has already crossed the wire once can be
// referred to by a short id instead of being sent again. The id is the hash of
// the geometry's text, so the same shape always has the same id (an agent can
// cache them, and two calls that produce the same polygon agree).
//
// The store is on disk so a reference survives between CLI invocations and
// server restarts; it is capped by file count and reaped oldest first.

const shapeDir = "shapes"

// maxShapes bounds the store: content-addressed geometry is small, but nothing
// here should grow without a limit.
const maxShapes = 2000

// shapeRef is the content-addressed id of a geometry.
func shapeRef(geoJSON string) string {
	sum := sha256.Sum256([]byte(compactJSON(geoJSON)))
	return "geo_" + hex.EncodeToString(sum[:6])
}

// compactJSON strips whitespace so the same shape hashes the same way.
func compactJSON(s string) string {
	var b strings.Builder
	inStr := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' && (i == 0 || s[i-1] != '\\'):
			inStr = !inStr
			b.WriteByte(c)
		case !inStr && (c == ' ' || c == '\n' || c == '\t' || c == '\r'):
			// dropped
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func (s *Service) shapePath(ref string) string {
	return filepath.Join(s.IndexDir, shapeDir, ref+".geojson")
}

// saveShape stores a geometry and returns its reference.
func (s *Service) saveShape(geoJSON string) (string, error) {
	ref := shapeRef(geoJSON)
	if s.IndexDir == "" {
		return ref, nil // nothing to persist against, but the id is still valid
	}
	p := s.shapePath(ref)
	if _, err := os.Stat(p); err == nil {
		return ref, nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(p, []byte(geoJSON), 0o644); err != nil {
		return "", err
	}
	s.reapShapes()
	return ref, nil
}

// loadShape returns the geometry text for a reference.
func (s *Service) loadShape(ref string) (string, error) {
	if s.IndexDir == "" {
		return "", fmt.Errorf("where: refs are not available (no cache directory)")
	}
	if !strings.HasPrefix(ref, "geo_") || len(ref) != 16 {
		return "", fmt.Errorf("where: %q is not a shape reference", ref)
	}
	b, err := os.ReadFile(s.shapePath(ref))
	if err != nil {
		return "", fmt.Errorf("where: no shape %q (references expire; send the geometry instead)", ref)
	}
	return string(b), nil
}

// reapShapes keeps the store under maxShapes, oldest first.
func (s *Service) reapShapes() {
	dir := filepath.Join(s.IndexDir, shapeDir)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) <= maxShapes {
		return
	}
	type f struct {
		name  string
		mtime int64
	}
	files := make([]f, 0, len(entries))
	for _, e := range entries {
		if info, err := e.Info(); err == nil {
			files = append(files, f{name: e.Name(), mtime: info.ModTime().UnixNano()})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mtime < files[j].mtime })
	for i := 0; i < len(files)-maxShapes; i++ {
		_ = os.Remove(filepath.Join(dir, files[i].name))
	}
}
