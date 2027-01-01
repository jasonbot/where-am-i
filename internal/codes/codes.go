// Package codes resolves the short codes people use for well-known places to
// points: airport IATA and ICAO codes.
//
// Overture's place records carry a name, not a code, so a code lookup needs a
// code table. This one is small, public and cached beside the parquet blocks,
// which means prune evicts it like anything else and the next run refetches it.
// It answers with a point only; the place itself still comes from Overture.
package codes

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DefaultURL is OurAirports' full airport list (public domain).
const DefaultURL = "https://davidmegginson.github.io/ourairports-data/airports.csv"

// MaxBytes caps the download; the CSV is ~13 MB.
const MaxBytes = 64 << 20

// Airport is one entry of the table.
type Airport struct {
	Name string  `json:"name"`
	ICAO string  `json:"icao,omitempty"`
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
	// Type is the airport kind: large_airport, heliport, seaplane_base, ...
	Type string `json:"type,omitempty"`
}

// Table maps codes to airports. Keys are upper case IATA and ICAO codes.
type Table struct {
	Source   string             `json:"source"`
	Airports map[string]Airport `json:"airports"`
}

// Lookup returns the airport for an IATA or ICAO code, case-insensitively.
func (t *Table) Lookup(code string) (Airport, bool) {
	if t == nil {
		return Airport{}, false
	}
	a, ok := t.Airports[strings.ToUpper(strings.TrimSpace(code))]
	return a, ok
}

// Len is the number of codes in the table.
func (t *Table) Len() int { return len(t.Airports) }

// Parse reads the OurAirports CSV. Rows with an IATA code, and large or medium
// airports, are kept: the rest are airstrips nobody looks up by code.
func Parse(r io.Reader) (*Table, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	head, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("codes: %w", err)
	}
	col := map[string]int{}
	for i, h := range head {
		col[h] = i
	}
	for _, need := range []string{"ident", "type", "name", "latitude_deg", "longitude_deg"} {
		if _, ok := col[need]; !ok {
			return nil, fmt.Errorf("codes: the airport CSV has no %q column", need)
		}
	}
	t := &Table{Source: DefaultURL, Airports: map[string]Airport{}}
	for {
		row, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			continue // one malformed row is not a reason to fail the table
		}
		get := func(name string) string {
			if i, ok := col[name]; ok && i < len(row) {
				return strings.TrimSpace(row[i])
			}
			return ""
		}
		typ := get("type")
		iata, icao := get("iata_code"), get("ident")
		if iata == "" && typ != "large_airport" && typ != "medium_airport" {
			continue
		}
		var lat, lon float64
		if _, err := fmt.Sscanf(get("latitude_deg"), "%g", &lat); err != nil {
			continue
		}
		if _, err := fmt.Sscanf(get("longitude_deg"), "%g", &lon); err != nil {
			continue
		}
		a := Airport{Name: get("name"), ICAO: icao, Lat: lat, Lon: lon, Type: typ}
		if iata != "" {
			t.Airports[strings.ToUpper(iata)] = a
		}
		if icao != "" {
			t.Airports[strings.ToUpper(icao)] = a
		}
	}
	if len(t.Airports) == 0 {
		return nil, fmt.Errorf("codes: the airport table is empty")
	}
	return t, nil
}

// Cache is the on-disk copy of the code table, kept inside the parquet block
// cache so one prune pass bounds it too.
type Cache struct {
	Dir    string       // cache root; empty keeps it in memory only
	URL    string       // empty means DefaultURL
	Client *http.Client // nil means a 60s-timeout default
}

// File is where the table is cached.
func (c Cache) File() string {
	if c.Dir == "" {
		return ""
	}
	return filepath.Join(c.Dir, "codes", "airports.json")
}

// Load returns the cached table, fetching and storing it first when there is no
// usable copy on disk.
func (c Cache) Load(ctx context.Context) (*Table, error) {
	if p := c.File(); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			var t Table
			if err := json.Unmarshal(b, &t); err == nil && len(t.Airports) > 0 {
				return &t, nil
			}
		}
	}
	return c.Refresh(ctx)
}

// Refresh downloads the table, stores it on disk and returns it.
func (c Cache) Refresh(ctx context.Context) (*Table, error) {
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: 120 * time.Second}
	}
	url := c.URL
	if url == "" {
		url = DefaultURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("codes: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("codes: fetch %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("codes: fetch %s: HTTP %d", url, resp.StatusCode)
	}
	t, err := Parse(io.LimitReader(resp.Body, MaxBytes))
	if err != nil {
		return nil, err
	}
	if p := c.File(); p != "" {
		b, err := json.Marshal(t)
		if err != nil {
			return nil, fmt.Errorf("codes: encode: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, fmt.Errorf("codes: cache: %w", err)
		}
		tmp := p + ".tmp"
		if err := os.WriteFile(tmp, b, 0o644); err != nil {
			return nil, fmt.Errorf("codes: cache: %w", err)
		}
		if err := os.Rename(tmp, p); err != nil {
			return nil, fmt.Errorf("codes: cache: %w", err)
		}
	}
	return t, nil
}
