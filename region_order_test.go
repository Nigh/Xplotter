package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestRegionOrderingSurvivesClipAndExport(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.PenDownZ = 1
	cfg.MinStrokeMM = .5
	paths := [][]point{{{20, 20}, {30, 20}}, {{128, 128}, {130, 128}}, {{40, 40}, {50, 40}}, {{130, 129}, {132, 129}}, {{1, 10}, {5.1, 10}}, {{40, 41}, {50, 41}}}
	for _, first := range []bool{false, true} {
		cfg.OutlineFirst = first
		p, err := prepareRegions(context.Background(), paths, 1, cfg, []int{8, 9, 8, 10, 9}, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		want := []int{8, 8, 9, 9, 0}
		if first {
			want = []int{0, 9, 9, 8, 8}
		}
		if !slices.Equal(p.RegionIDs, want) {
			t.Fatalf("outline first %v: %v", first, p.RegionIDs)
		}
		job, err := newPlotJob(p, true)
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := writeGCode(&buf, job, true); err != nil {
			t.Fatal(err)
		}
		remaining := buf.String()
		for _, path := range p.Paths {
			end := path[len(path)-1]
			var found bool
			_, remaining, found = strings.Cut(remaining, fmt.Sprintf("G1 X%.3f Y%.3f", end.x, end.y))
			if !found {
				t.Fatalf("missing or out of order: %v", end)
			}
		}
	}
}

func TestClassificationPreviewLeavesOutputUnchanged(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 96, 96))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(12, 10, 40, 76), image.NewUniform(color.Gray{60}), image.Point{}, draw.Src)
	opt := traceTestOptions(modeAnimeLineHatch)
	original, err := trace(context.Background(), img, opt)
	if err != nil {
		t.Fatal(err)
	}
	opt.ShowClasses = true
	var details traceDetails
	got, err := new(scaleCache).traceArtwork(context.Background(), img, opt, nil, &details)
	if err != nil {
		t.Fatal(err)
	}
	if details.mask == nil || len(original) == 0 || !reflect.DeepEqual(original, got) {
		t.Fatal("classification preview changed drawing")
	}
}
