package where

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/overture"
)

func TestZZLiveGeocodeAddresses(t *testing.T) {
	if os.Getenv("WHEREAMI_LIVE") == "" {
		t.Skip("live Overture test: needs network and a warm cache; set WHEREAMI_LIVE=1 to run")
	}

	home, _ := os.UserHomeDir()
	cache := filepath.Join(home, ".cache", "whereami")
	f := overture.NewFetcher(overture.FetchOptions{BlockSize: 1 << 20, Dir: filepath.Join(cache, "blocks")})
	svc := &Service{
		Cat:      &overture.Catalog{CacheDir: filepath.Join(cache, "catalog")},
		Fetch:    f,
		IndexDir: cache,
		BlockDir: filepath.Join(cache, "blocks"),
		TaxDir:   filepath.Join(cache, "blocks"),
		Debug:    func(format string, a ...any) { t.Logf("  · "+format, a...) },
	}
	focus := &api.Point{Lon: -122.144079, Lat: 37.738478}
	for _, radius := range []float64{0, 500, 2000, 5000, 25000} {
		res, err := svc.Geocode(context.Background(), api.GeocodeRequest{
			Query: "599 MacArthur Blvd", Focus: focus, Radius: radius,
		})
		t.Logf("radius %.0f -> hits=%d err=%v", radius, len(res.Hits), err)
		for _, h := range res.Hits {
			t.Logf("     %s %v score=%.3f", h.Label, h.Point, h.Score)
		}
	}

	// Which row groups does a 25 km rect select, and which one holds the point?
	items, err := svc.Cat.Items("addresses", "address")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if !it.BBox.Intersects(geo.Around(focus.Lon, focus.Lat, 25000)) {
			continue
		}
		at, size, err := svc.Fetch.Reader(it.URL)
		if err != nil {
			t.Fatal(err)
		}
		d, err := overture.OpenDataset(at, size, it)
		if err != nil {
			t.Fatal(err)
		}
		sel := d.Select(geo.Around(focus.Lon, focus.Lat, 25000), svc.maxRG())
		var holds []int
		for i, s := range d.RGs {
			if s.OK && s.Rect.Contains(focus.Lon, focus.Lat) {
				holds = append(holds, i)
			}
		}
		t.Logf("part %s: %d row groups, 25km rect selects %v, point's own row groups %v", it.ID, len(d.RGs), sel, holds)
		for _, h := range holds {
			in := false
			for _, s := range sel {
				if s == h {
					in = true
				}
			}
			t.Logf("   point's row group %d selected=%v (rect %v)", h, in, d.RGs[h].Rect)
		}
	}
}
