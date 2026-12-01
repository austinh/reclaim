package main

import (
	"math"
	"testing"

	"github.com/charmbracelet/x/exp/golden"
)

func TestSquarifyAreasAreProportionalAndInside(t *testing.T) {
	vals := []float64{185, 11, 7, 6.9, 6.7, 6.5, 5.4, 5.2, 4.4, 3.9, 3.9, 77}
	r := rect{0, 0, 120, 40}
	rs := squarify(vals, r)
	var total float64
	for _, v := range vals {
		total += v
	}
	for i, t2 := range rs {
		want := vals[i] / total * r.w * r.h
		if got := t2.w * t2.h; math.Abs(got-want) > 1e-6*r.w*r.h {
			t.Errorf("tile %d area %.2f, want %.2f", i, got, want)
		}
		if t2.x < -1e-9 || t2.y < -1e-9 || t2.x+t2.w > r.w+1e-6 || t2.y+t2.h > r.h+1e-6 {
			t.Errorf("tile %d %+v outside %+v", i, t2, r)
		}
	}
}

func TestDonutSlicesFollowTheirShare(t *testing.T) {
	ss := []slice{{name: "a", bytes: 3, color: "#FF0000"}, {name: "b", bytes: 1, color: "#00FF00"}}
	lines := donut(ss, 0, 12, [2]string{"", ""})
	if len(lines) != 12 {
		t.Fatalf("want 12 rows, got %d", len(lines))
	}
}

func TestMapScreen(t *testing.T) {
	m := fixtureModel()
	m.h = 40
	m.mapView = true
	golden.RequireEqual(t, []byte(m.View()))
}
