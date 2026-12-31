package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestHSLBoundariesAndExclusion(t *testing.T) {
	for _, tc := range []struct {
		rgb     tracePixel
		h, s, l int
	}{
		{tracePixel{}, 0, 0, 0}, {tracePixel{255, 255, 255}, 0, 0, 100}, {tracePixel{128, 128, 128}, 0, 0, 50},
		{tracePixel{255, 0, 0}, 0, 100, 50}, {tracePixel{255, 255, 0}, 60, 100, 50}, {tracePixel{0, 255, 0}, 120, 100, 50},
		{tracePixel{0, 255, 255}, 180, 100, 50}, {tracePixel{0, 0, 255}, 240, 100, 50}, {tracePixel{255, 0, 255}, 300, 100, 50},
		{tracePixel{255, 0, 1}, 359, 100, 50}, {tracePixel{180, 60, 60}, 0, 50, 47}, {tracePixel{240, 180, 180}, 0, 66, 82},
	} {
		if h, s, l := tc.rgb.hsl(); h != tc.h || s != tc.s || l != tc.l {
			t.Errorf("%v: HSL %d,%d,%d, want %d,%d,%d", tc.rgb, h, s, l, tc.h, tc.s, tc.l)
		}
	}
	m := inkMapping{colors: initialColors}
	for _, b := range []hslRange{
		{350, 10, 50, 100, 50, 100}, {10, 350, 50, 100, 50, 100},
		{0, 360, 0, 50, 0, 100}, {0, 360, 50, 100, 0, 50},
	} {
		if err := m.setRule(-1, hatchRule{b, "#FF0000", 1}); err != nil {
			t.Fatal(err)
		}
	}
	for rgb, want := range map[tracePixel]int{
		{255, 0, 0}: 1, {255, 0, 1}: 1, {255, 42, 0}: 1, {255, 43, 0}: 2, {255, 0, 43}: 2,
		{0, 255, 0}: 2, {255, 255, 255}: 3, {}: 3, {180, 60, 60}: 4, {254, 0, 0}: 4,
	} {
		if got := m.palette.match(rgb); got != want {
			t.Fatalf("%v: rule %d, want %d", rgb, got, want)
		}
	}
	before := m
	for _, hex := range []string{"#FF0000", "#0000FF"} {
		for _, b := range []hslRange{{0, 360, 0, 100, 0, 100}, {355, 5, 90, 100, 50, 51}, {349, 351, 49, 51, 49, 51}, {350, 360, 50, 100, 50, 100}} {
			if err := m.setRule(-1, hatchRule{b, hex, 1}); err == nil || !strings.Contains(err.Error(), "重叠") {
				t.Fatalf("overlap accepted: %v %v", b, err)
			}
		}
	}
	if m.setRule(0, m.rules[1]) == nil || m.palette != before.palette || !slices.Equal(m.rules, before.rules) {
		t.Fatal("conflict changed applied rules")
	}
	m.removeRule(0)
	if m.palette.match(tracePixel{255, 0, 0}) != 0 || m.palette.match(tracePixel{0, 255, 0}) != 1 || before.palette.match(tracePixel{255, 0, 0}) != 1 {
		t.Fatal("deleting a range changed a snapshot or left stale IDs")
	}
	m.retarget("#FF0000", "")
	if m.palette.match(tracePixel{0, 255, 0}) != 0 || m.referenced("#FF0000") {
		t.Fatal("cleared pen still produces hatches")
	}
}

func TestHSLInvalidRules(t *testing.T) {
	m := inkMapping{colors: initialColors}
	for _, b := range []hslRange{{0, 0, 0, 100, 0, 100}, {360, 10, 0, 100, 0, 100}, {0, 361, 0, 100, 0, 100}, {0, 360, 10, 10, 0, 100}, {0, 360, 0, 101, 0, 100}, {0, 360, 0, 100, 10, 9}, {0, 360, 0, 100, -1, 100}} {
		if err := m.setRule(-1, hatchRule{b, "#000000", 1}); err == nil {
			t.Fatal("invalid range accepted", b)
		}
	}
	b := hslRange{0, 360, 0, 100, 0, 100}
	for _, rule := range []hatchRule{{b, "#000000", 0}, {b, "#000000", 2}, {b, "#112233", 1}} {
		if err := m.setRule(-1, rule); err == nil {
			t.Fatal("invalid pen selection accepted", rule)
		}
	}
}

func TestHSLMeasuredPressureAndWidths(t *testing.T) {
	d := newColorDevice(t)
	red := penProfile{Depths: depthSelection{Count: 3, Ticks: [4]int{40, 30, 10}}, Widths: [4]float64{.8, .5, .2}}
	m := &inkMapping{colors: initialColors, profiles: map[string]penProfile{
		"#000000": {Depths: depthSelection{Count: 1}}, "#FF0000": red, "#0000FF": {Depths: depthSelection{Count: 4, Ticks: [4]int{40, 30, 20, 10}}},
	}, contourHex: "#FF0000", contourLevel: 2}
	if err := m.setRule(-1, hatchRule{hslRange{350, 10, 50, 100, 0, 100}, "#FF0000", 5}); err != nil {
		t.Fatal(err)
	}
	if err := m.setRule(-1, hatchRule{hslRange{10, 350, 50, 100, 0, 100}, "#FF0000", 1}); err != nil {
		t.Fatal(err)
	}
	d.inks.Set(m)
	cfg := d.plotConfig()
	tr := &traceResult{ContourCount: 1, ids: []int{1, 1, 1, 1, 2}, levels: []uint8{0, 1, 2, 3, 0}, inks: &inkRegions{rules: []int{0, 1, 2}}}
	for i := range 6 {
		y := float64(i + 1)
		tr.Paths = append(tr.Paths, []point{{1, y}, {9, y}})
	}
	v, err := prepareComponents(t.Context(), []plotComponent{{trace: tr, frame: artworkLayer{x: 50, y: 50, w: 10, h: 10}}}, cfg, false, plotPreview{})
	if err != nil {
		t.Fatal(err)
	}
	for i, width := range []float32{5, 8, 8, 2, 2, 2} {
		z := v.componentPreview(0).PathZ[i]
		band := 0
		for band < cfg.Pressure.Count && cfg.pressureZ(band) != z {
			band++
		}
		if band == cfg.Pressure.Count || cfg.strokeWidth(1, band, 1, 10) != width {
			t.Fatalf("stroke %d: wrong preview width for Z %g", i, z)
		}
	}
	d.preview.Set(v)
	d.acceptFirst(t)
	d.uploadAndStart()
	d.drain(t)
	if d.starts != 1 || len(d.uploads) != 1 {
		t.Fatal("did not start measured red batch", d.errorText.Peek())
	}
	for i, z := range []string{"1.350", "1.300", "1.300", "1.450", "1.450", "1.450"} {
		y := v.componentPreview(0).Paths[i][0].y
		if !strings.Contains(d.uploads[0], fmt.Sprintf("Y%.3f F3000\nG1 Z%s ", y, z)) {
			t.Fatalf("stroke %d missing physical Z %s: %s", i, z, d.uploads[0])
		}
	}
	d.finishSD()
}
