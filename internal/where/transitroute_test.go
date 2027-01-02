package where

import "testing"

func TestTransfersAllowed(t *testing.T) {
	zero, two, three, negative := 0, 2, 3, -1
	cases := []struct {
		in   *int
		want int
	}{
		{nil, 2},       // absent: the default
		{&zero, 0},     // explicit 0: a single vehicle
		{&two, 2},      //
		{&three, 3},    //
		{&negative, 0}, // clamped rather than refused
	}
	for _, c := range cases {
		if got := transfersAllowed(c.in); got != c.want {
			t.Errorf("transfersAllowed(%v) = %d, want %d", c.in, got, c.want)
		}
	}
}
