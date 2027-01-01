package codes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

const fixture = `"id","ident","type","name","latitude_deg","longitude_deg","icao_code","iata_code"
1,"KONT","large_airport","Ontario International Airport",34.056,-117.600998,"KONT","ONT"
2,"KOAK","large_airport","Oakland San Francisco Bay Airport",37.720085,-122.221184,"KOAK","OAK"
3,"00A","heliport","Total RF Heliport",40.07,-74.93,"", ""
4,"5CA3","small_airport","A Tiny Strip",34.1,-117.7,"", ""
`

func TestParse(t *testing.T) {
	tab, err := Parse(strings.NewReader(fixture))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tab.Lookup("ONT"); !ok {
		t.Fatal("ONT missing")
	}
	if _, ok := tab.Lookup("koak"); !ok {
		t.Fatal("ICAO lookup should be case-insensitive")
	}
	if a, _ := tab.Lookup("ONT"); a.Name != "Ontario International Airport" || a.Lat != 34.056 {
		t.Fatalf("ONT = %+v", a)
	}
	if _, ok := tab.Lookup("5CA3"); ok {
		t.Fatal("a small airstrip with no code should be dropped")
	}
	if tab.Len() != 4 { // ONT, KONT, OAK, KOAK
		t.Fatalf("len = %d, want 4", tab.Len())
	}
}

func TestParseRejectsWrongCSV(t *testing.T) {
	if _, err := Parse(strings.NewReader("a,b\n1,2\n")); err == nil {
		t.Fatal("want an error when the code columns are missing")
	}
}

func TestCacheStoresThenReuses(t *testing.T) {
	var served bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served = true
		_, _ = w.Write([]byte(fixture))
	}))
	c := Cache{Dir: t.TempDir(), URL: srv.URL}

	tab, err := c.Load(context.Background())
	if err != nil || !served {
		t.Fatalf("Load = %v, served = %v", err, served)
	}
	if _, ok := tab.Lookup("OAK"); !ok {
		t.Fatal("OAK missing after load")
	}
	if _, err := os.Stat(c.File()); err != nil {
		t.Fatalf("not written to disk: %v", err)
	}
	srv.Close()
	served = false
	if _, err := c.Load(context.Background()); err != nil || served {
		t.Fatalf("second Load should read the disk copy: %v served=%v", err, served)
	}
}
