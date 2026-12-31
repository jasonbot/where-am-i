package where

import "math"

func doubleBits(f float64) uint64      { return math.Float64bits(f) }
func float64FromBits(v uint64) float64 { return math.Float64frombits(v) }
