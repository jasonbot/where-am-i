package where

import (
	"fmt"
	"strings"
)

// A small geohash, used to carry a hint inside a handle. The hint only has to
// land in the same map tile as the feature, so seven characters (~153 m) is
// plenty: the tile that holds it is ~2.4 km across.

const geohashAlphabet = "0123456789bcdefghjkmnpqrstuvwxyz"

// defaultHintPrecision is seven characters, about 153 m by 153 m.
const defaultHintPrecision = 7

// encodeGeohash turns a lon/lat into a geohash of the given length.
func encodeGeohash(lon, lat float64, precision int) string {
	if precision <= 0 {
		precision = defaultHintPrecision
	}
	if precision > 12 {
		precision = 12
	}
	minLon, maxLon := -180.0, 180.0
	minLat, maxLat := -90.0, 90.0
	var out strings.Builder
	bit, ch, even := 0, byte(0), true
	for out.Len() < precision {
		if even {
			mid := (minLon + maxLon) / 2
			if lon >= mid {
				ch |= 1 << (4 - bit)
				minLon = mid
			} else {
				maxLon = mid
			}
		} else {
			mid := (minLat + maxLat) / 2
			if lat >= mid {
				ch |= 1 << (4 - bit)
				minLat = mid
			} else {
				maxLat = mid
			}
		}
		even = !even
		if bit < 4 {
			bit++
		} else {
			out.WriteByte(geohashAlphabet[ch])
			bit, ch = 0, 0
		}
	}
	return out.String()
}

// decodeGeohash returns the centre of a geohash cell.
func decodeGeohash(hash string) (lon, lat float64, ok bool) {
	minLon, maxLon := -180.0, 180.0
	minLat, maxLat := -90.0, 90.0
	even := true
	for i := 0; i < len(hash); i++ {
		idx := strings.IndexByte(geohashAlphabet, hash[i])
		if idx < 0 {
			return 0, 0, false
		}
		for bit := 4; bit >= 0; bit-- {
			set := idx>>uint(bit)&1 == 1
			if even {
				mid := (minLon + maxLon) / 2
				if set {
					minLon = mid
				} else {
					maxLon = mid
				}
			} else {
				mid := (minLat + maxLat) / 2
				if set {
					minLat = mid
				} else {
					maxLat = mid
				}
			}
			even = !even
		}
	}
	return (minLon + maxLon) / 2, (minLat + maxLat) / 2, true
}

// Handle is the string form of an Overture feature reference. Two short
// prefixes say whether the hint is there, and the body is the kind and the id:
//
//	ov:<kind>:<id>                        an id, no hint
//	ove:<kind>:<id>;<geohash>             an id that can locate itself
//
// `ove:` is the extended form: the handle knows where the feature is, so it can
// be passed on its own with no arguments. The kind (place, division, address)
// stays in the body because it decides which archive is opened — without it,
// resolving a division id would fetch a 5 MB places tile before finding the
// 140 KB divisions one. The hint is a geohash rather than a coordinate, since it
// only has to put the resolver in the right tile.
func Handle(kind, id string, lon, lat float64) string {
	if id == "" {
		return ""
	}
	body := kind + ":" + id
	if kind != "" && (lon != 0 || lat != 0) {
		return "ove:" + body + ";" + encodeGeohash(lon, lat, defaultHintPrecision)
	}
	return "ov:" + body
}

// ParsedHandle is the unpacked form.
type ParsedHandle struct {
	Kind    string
	ID      string
	Lon     float64
	Lat     float64
	HasHint bool
}

// ParseHandle unpacks overture:<kind>:<id>[;<geohash>]. Both the plain and the
// hinted form are accepted; the kind may be omitted when the caller passes one
// separately, but a handle without a kind and without a default is an error.
func ParseHandle(s string) (ParsedHandle, error) {
	s = strings.TrimSpace(s)
	var body string
	switch {
	case strings.HasPrefix(s, "ove:"):
		body = strings.TrimPrefix(s, "ove:")
	case strings.HasPrefix(s, "ov:"):
		body = strings.TrimPrefix(s, "ov:")
	case strings.HasPrefix(s, "overture-extended:"): // the long forms stay valid
		body = strings.TrimPrefix(s, "overture-extended:")
	case strings.HasPrefix(s, "overture:"):
		body = strings.TrimPrefix(s, "overture:")
	default:
		return ParsedHandle{}, fmt.Errorf("where: %q is not a handle (want ove:<kind>:<id>;<geohash> or ov:<kind>:<id>)", s)
	}
	var hint string
	if i := strings.LastIndexByte(body, ';'); i >= 0 {
		hint = body[i+1:]
		body = body[:i]
	}
	parts := strings.SplitN(body, ":", 2)
	if len(parts) != 2 || parts[1] == "" {
		return ParsedHandle{}, fmt.Errorf("where: %q needs a kind and an id, like ove:place:<id>", s)
	}
	ph := ParsedHandle{Kind: parts[0], ID: parts[1]}
	switch ph.Kind {
	case "place", "division", "address":
	default:
		return ParsedHandle{}, fmt.Errorf("where: unknown handle kind %q (place, division or address)", ph.Kind)
	}
	if hint != "" {
		lon, lat, ok := decodeGeohash(hint)
		if !ok {
			return ParsedHandle{}, fmt.Errorf("where: %q has a bad geohash hint", s)
		}
		ph.Lon, ph.Lat, ph.HasHint = lon, lat, true
	}
	return ph, nil
}
