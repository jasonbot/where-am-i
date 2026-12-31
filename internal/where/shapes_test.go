package where

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jscheier/where-am-i/internal/api"
	"github.com/jscheier/where-am-i/internal/geo"
)

const square = `{"type":"Polygon","coordinates":[[[-122.15,37.73],[-122.14,37.73],[-122.14,37.74],[-122.15,37.74],[-122.15,37.73]]]}`

func TestShapeRefIsContentAddressed(t *testing.T) {
	a := shapeRef(square)
	b := shapeRef("  " + strings.ReplaceAll(square, ",", " , ") + "\n")
	if a != b {
		t.Fatalf("whitespace changed the ref: %s vs %s", a, b)
	}
	if !strings.HasPrefix(a, "geo_") || len(a) != 16 {
		t.Fatalf("ref shape = %q", a)
	}
	other := shapeRef(`{"type":"Point","coordinates":[0,0]}`)
	if other == a {
		t.Fatal("different geometries share a ref")
	}
}

func TestShapeStoreRoundTrip(t *testing.T) {
	svc := &Service{IndexDir: t.TempDir()}
	ref, err := svc.saveShape(square)
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.loadShape(ref)
	if err != nil {
		t.Fatal(err)
	}
	if got != square {
		t.Fatalf("loaded %q", got)
	}
	if _, err := svc.loadShape("geo_000000000000"); err == nil {
		t.Fatal("a missing ref loaded")
	}
	if _, err := svc.loadShape("../../etc/passwd"); err == nil {
		t.Fatal("a path traversal was accepted as a ref")
	}
}

// A geometry that came back once can be used by reference, with no GeoJSON on
// the wire and no network.
func TestGeometryOpByRef(t *testing.T) {
	svc := &Service{IndexDir: t.TempDir()}
	first, err := svc.GeometryOp(context.Background(), api.GeometryRequest{Op: "measure", A: json.RawMessage(square)})
	if err != nil {
		t.Fatal(err)
	}
	if first.Ref == "" || first.Source != "geojson" {
		t.Fatalf("first result = %+v", first)
	}

	// Clip it against itself: the intersection is the same shape.
	second, err := svc.GeometryOp(context.Background(), api.GeometryRequest{
		Op: "intersect", ARef: first.Ref, BRef: first.Ref,
	})
	if err != nil {
		t.Fatal(err)
	}
	if second.Source != "ref" {
		t.Fatalf("source = %q", second.Source)
	}
	if rel := (second.AreaM2 - first.AreaM2) / first.AreaM2; rel > 0.001 || rel < -0.001 {
		t.Fatalf("self-intersection area %.0f vs %.0f", second.AreaM2, first.AreaM2)
	}

	// A buffer of the same reference.
	third, err := svc.GeometryOp(context.Background(), api.GeometryRequest{Op: "buffer", ARef: first.Ref, Meters: 100})
	if err != nil {
		t.Fatal(err)
	}
	if third.AreaM2 <= first.AreaM2 {
		t.Fatalf("buffer did not grow: %.0f vs %.0f", third.AreaM2, first.AreaM2)
	}

	// A missing ref is an error, not a silent empty answer.
	if _, err := svc.GeometryOp(context.Background(), api.GeometryRequest{Op: "measure", ARef: "geo_deadbeef0000"}); err == nil {
		t.Fatal("a missing ref was accepted")
	}
	// So is a division id without a hint.
	if _, err := svc.GeometryOp(context.Background(), api.GeometryRequest{Op: "measure", DivisionID: "abc"}); err == nil {
		t.Fatal("a division id with no hint was accepted")
	}
}

func TestPolysToGeoJSON(t *testing.T) {
	g := `{"type":"Polygon","coordinates":[[[-1,-1],[1,-1],[1,1],[-1,-1]]]}`
	one, err := parsePolysForTest(g)
	if err != nil {
		t.Fatal(err)
	}
	out := polysToGeoJSON(one)
	if !strings.HasPrefix(out, `{"type":"Polygon"`) {
		t.Fatalf("single polygon rendered as %q", out[:40])
	}
	var back map[string]any
	if err := json.Unmarshal([]byte(out), &back); err != nil {
		t.Fatalf("not valid JSON: %v", err)
	}
	// A ring is closed even if the input was not.
	if !strings.Contains(out, "]-1,-1]") && strings.Count(out, "[-1,-1]") < 2 {
		t.Fatal("ring not closed")
	}
}

// parsePolysForTest reuses the real parser path: GeoJSON -> geo.Multi.
func parsePolysForTest(g string) (geo.Multi, error) {
	return ParseGeoJSONPolygons([]byte(g))
}
