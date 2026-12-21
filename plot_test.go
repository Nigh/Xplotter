package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
)

func TestPreparePlotMapsPaperAndClipsUnsafeSegments(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.PaperX, cfg.PaperY = 0, 0
	cfg.ImageX, cfg.ImageY = 0, 0
	preview, err := preparePlot(context.Background(), [][]point{{{0, 10}, {20, 10}}}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if preview.OutSegments == 0 || len(preview.OutOfBoundsContours) == 0 {
		t.Fatal("out-of-bounds line was not shown")
	}
	if !samePoint(preview.Paths[0][0], point{20, 10}) || !samePoint(preview.Paths[0][len(preview.Paths[0])-1], point{5, 10}) {
		t.Fatalf("clipped path = %+v, want endpoints (20,10) and (5,10)", preview.Paths[0])
	}
	if _, err := newPlotJob(preview, false); !errors.Is(err, ErrUnapprovedCut) {
		t.Fatalf("unapproved clipping error = %v", err)
	}
	job, err := newPlotJob(preview, true)
	if err != nil {
		t.Fatal(err)
	}
	if !samePoint(job.Paths[0][0], preview.Paths[0][0]) {
		t.Fatalf("job path = %+v, want preview path %+v", job.Paths[0], preview.Paths[0])
	}
	if err := validateJob(job); err != nil {
		t.Fatal(err)
	}
}

func TestImageFitAndUniformCanvasScaling(t *testing.T) {
	cfg := defaultPlotConfig()
	placement := fitImageToPaper(4000, 2000, cfg)
	ratioW, ratioH := imageRatios(4000, 2000)
	width, height := ratioW*placement.Scale, ratioH*placement.Scale
	if math.Abs(width/height-2) > 1e-9 || placement.X < cfg.PaperX+cfg.Margin || placement.Y < cfg.PaperY+cfg.Margin {
		t.Fatalf("fit placement = %+v (%g × %g mm)", placement, width, height)
	}

	cfg.PaperX, cfg.PaperY, cfg.PaperWidth, cfg.PaperHeight, cfg.Margin = 0, 0, 256, 256, 0
	cfg.ImageX, cfg.ImageY = 10, 20
	cfg.ImageWidth, cfg.ImageHeight = 50, 100
	cfg.ImageScale = 100
	preview, err := preparePlot(context.Background(), [][]point{{{0, 0}, {50, 100}}}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	endpoints := preview.Paths[0]
	for _, want := range []point{{10, 20}, {60, 120}} {
		if !samePoint(endpoints[0], want) && !samePoint(endpoints[len(endpoints)-1], want) {
			t.Fatalf("scaled path endpoints = %+v, missing %+v", endpoints, want)
		}
	}

}

func TestPreparePlotShowsFullyClippedPaths(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.PaperX, cfg.PaperY = 0, 0
	cfg.ImageX, cfg.ImageY = 0, 0
	preview, err := preparePlot(context.Background(), [][]point{{{0, 10}, {4, 10}}}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Paths) != 0 || preview.OutSegments != 1 {
		t.Fatalf("fully clipped preview = %+v", preview)
	}
	if _, err := newPlotJob(preview, true); !errors.Is(err, ErrNoPaths) {
		t.Fatalf("all-clipped job error = %v", err)
	}
}

func TestPreparePlotHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := preparePlot(ctx, [][]point{{{1, 2}, {3, 4}}}, defaultPlotConfig())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled preview error = %v", err)
	}
}

func TestPreparePlotPreservesPaperOrientation(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.PaperX, cfg.PaperY, cfg.PaperWidth, cfg.PaperHeight = 54, 23, 148, 210
	cfg.ImageX, cfg.ImageY, cfg.ImageWidth, cfg.ImageHeight = 54, 23, 148, 210
	cfg.PenWidth = .01
	preview, err := preparePlot(context.Background(), [][]point{{{3, 7}, {13, 27}}}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := []point{{67, 50}, {59, 34}}
	got := preview.Paths[0]
	if !samePoint(got[0], want[0]) || !samePoint(got[1], want[1]) {
		t.Fatalf("mapped and clipped path = %#v, want %#v", got, want)
	}
}

func TestGCodeSafeTravelHomingAndNoExtrusion(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.PenDownZ, cfg.CurrentZ, cfg.PenUpZ = 5.0, 5.0, 9
	preview, err := preparePlot(context.Background(), [][]point{{{10, 10}, {20, 20}}, {{25, 30}, {35, 40}}}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	job, err := newPlotJob(preview, false)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := writeGCode(&out, job, true); err != nil {
		t.Fatal(err)
	}
	gcode := out.String()
	if strings.Count(gcode, "M400 U1") != 2 {
		t.Fatalf("standalone pause count = %d", strings.Count(gcode, "M400 U1"))
	}
	if !strings.Contains(gcode, "G28\nG90\nG0 Z90.000 F1200\nM400\nM400 U1") {
		t.Fatal("standalone homing and second pause missing")
	}
	if !strings.Contains(gcode, "G1 Z5.000 F1200") {
		t.Fatal("pen-down height missing")
	}
	var direct bytes.Buffer
	if err := writeGCode(&direct, job, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(direct.String(), "G0 Z9.000 F1200") {
		t.Fatal("absolute pen-up Z missing")
	}
	for _, line := range strings.Split(gcode, "\n") {
		if strings.HasPrefix(line, "G") && strings.Contains(line, " E") {
			t.Fatalf("extrusion command found: %s", line)
		}
		if strings.HasPrefix(line, "M104 S") && line != "M104 S0" {
			t.Fatalf("hotend activation found: %s", line)
		}
		if strings.HasPrefix(line, "M140 S") && line != "M140 S0" {
			t.Fatalf("bed heating found: %s", line)
		}
	}
	packets, err := gcodePackets(gcode, 800, point{job.Config.CurrentX, job.Config.CurrentY}, job.Config.CurrentZ, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, packet := range packets {
		if len(packet.lines) == 0 || packet.lines[len(packet.lines)-1] != "M400" {
			t.Fatalf("packet lacks motion barrier: %v", packet.lines)
		}
		wire, err := formatGCode(strings.Join(packet.lines, "\n"))
		if err != nil {
			t.Fatal(err)
		}
		if n := len(wire); n > 800 {
			t.Fatalf("packet size %d exceeds 800 bytes", n)
		}
	}
}

func TestPreparePlotFitsCircularPathsAndEmitsArcs(t *testing.T) {
	cfg := defaultPlotConfig()
	poly := make([]point, 49)
	for i := range poly {
		angle := 2 * math.Pi * float64(i) / 48
		poly[i] = point{128 + 20*math.Cos(angle), 128 + 20*math.Sin(angle)}
	}
	preview, err := preparePlot(context.Background(), [][]point{poly}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.ArcPaths) != 1 {
		t.Fatalf("circular path produced %d arc paths", len(preview.ArcPaths))
	}
	if len(preview.ArcPaths[0]) < 2 {
		t.Fatalf("circular path produced %d fitted arcs", len(preview.ArcPaths[0]))
	}
	if preview.SegmentsBefore <= preview.SegmentsAfter {
		t.Fatalf("arc fitting reduced %d segments to %d", preview.SegmentsBefore, preview.SegmentsAfter)
	}
	job, err := newPlotJob(preview, false)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := writeGCode(&output, job, false); err != nil {
		t.Fatal(err)
	}
	arcMoves, linearMoves := 0, 0
	for _, line := range strings.Split(output.String(), "\n") {
		if strings.HasPrefix(line, "G2 ") || strings.HasPrefix(line, "G3 ") {
			arcMoves++
		}
		if strings.HasPrefix(line, "G1 X") {
			linearMoves++
		}
	}
	if arcMoves < 2 || arcMoves >= len(preview.Paths[0])-1 || linearMoves >= len(preview.Paths[0])-1 {
		t.Fatalf("circle emitted %d arc and %d linear moves for %d points", arcMoves, linearMoves, len(preview.Paths[0]))
	}

	job.ArcFitting = false
	var rawOutput bytes.Buffer
	if err := writeGCode(&rawOutput, job, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rawOutput.String(), "G2 ") || strings.Contains(rawOutput.String(), "G3 ") {
		t.Fatal("disabled arc fitting still emitted arc moves")
	}
	if len(job.ArcPaths[0]) < 2 {
		t.Fatal("toggling arc fitting discarded cached fitted paths")
	}
}

func TestPreparePlotRejectsArcThatBulgesFromStraightSVGEdge(t *testing.T) {
	svg := `<svg width="800" height="600" xmlns="http://www.w3.org/2000/svg"><path d="m174.7,340.21436l0,2.4l-29.3,0c0,-0.3 -0.1,-0.7 -0.1,-1l0,-1.4l29.4,0z"/></svg>`
	art, err := decodeSVG(strings.NewReader(svg))
	if err != nil {
		t.Fatal(err)
	}
	options := traceOptions{WidthMM: 100, HeightMM: 75}
	paths, err := traceSVGPaths(context.Background(), art, options, .08)
	if err != nil {
		t.Fatal(err)
	}
	cfg := defaultPlotConfig()
	cfg.ImageWidth, cfg.ImageHeight = 100, 75
	cfg.ArcTolerance, cfg.OutlineFirst = .02, true
	preview, err := preparePlot(context.Background(), paths, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, arc := range preview.ArcPaths[0] {
		if arc.start <= 1 && arc.end >= 2 {
			t.Fatalf("arc %+v replaces straight SVG edge", arc)
		}
	}
}

func TestNoisyArcKeepsEndpointsAndContinuousMotion(t *testing.T) {
	// Alternating radial noise makes the first three points a poor circle
	// estimate. The beginning is flat, but the entire stroke fits one arc.
	poly := make([]point, 97)
	for i := range poly {
		angle := math.Pi / 2 * float64(i) / float64(len(poly)-1)
		radius := 24.0
		if i > 0 && i < len(poly)-1 {
			radius += .012 * float64(2*(i%2)-1)
		}
		poly[i] = point{100 + radius*math.Cos(angle), 100 + radius*math.Sin(angle)}
	}
	poly[1] = point{(poly[0].x + poly[2].x) / 2, (poly[0].y + poly[2].y) / 2}
	cfg := defaultPlotConfig()
	bounds, valid := plotBounds(cfg)
	arcs, err := fitPathArcs(context.Background(), poly, cfg.ArcTolerance, bounds, valid)
	if err != nil || len(arcs) != 1 || arcs[0].start != 0 || arcs[0].end != len(poly)-1 {
		t.Fatalf("noisy quarter circle split into %+v, error = %v", arcs, err)
	}
	arc := arcs[0]
	if arc.sweep <= 0 || math.Abs(math.Hypot(arc.endPoint.x-arc.center.x, arc.endPoint.y-arc.center.y)-arc.radius) > 1e-9 {
		t.Fatalf("arc does not reach its endpoint at the commanded radius: %+v", arc)
	}
	for i, p := range poly {
		if drift := math.Abs(math.Hypot(p.x-arc.center.x, p.y-arc.center.y) - arc.radius); drift > cfg.ArcTolerance {
			t.Fatalf("point %d deviates by %g mm", i, drift)
		}
	}

	// Order a short hatch first, then draw the contour backwards.
	cfg.CurrentX, cfg.CurrentY = 100, 126
	preview, err := preparePlotGrouped(context.Background(), [][]point{poly, {{100, 126}, {100, 125}}}, 1, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.ContourArcPaths[0]) != 1 || len(preview.ArcPaths[1]) != 1 ||
		preview.ContourArcPaths[0][0] != preview.ArcPaths[1][0] || preview.ArcPaths[1][0].sweep >= 0 ||
		!samePoint(preview.ContourPaths[0][0], poly[len(poly)-1]) {
		t.Fatalf("reversed contour differs from plotted arc: %+v / %+v", preview.ContourArcPaths, preview.ArcPaths)
	}
	job, err := newPlotJob(preview, false)
	if err != nil {
		t.Fatal(err)
	}
	var gcode bytes.Buffer
	if err := writeGCode(&gcode, job, false); err != nil {
		t.Fatal(err)
	}
	if strings.Count(gcode.String(), "G2 X") != 1 || strings.Count(gcode.String(), "G1 X") != 1 {
		t.Fatalf("expected one hatch and one continuous contour:\n%s", gcode.String())
	}
	if _, err := gcodePackets(gcode.String(), 800, point{cfg.CurrentX, cfg.CurrentY}, cfg.CurrentZ, 2); err != nil {
		t.Fatal(err)
	}
}

func TestArcToleranceControlsSegmentReduction(t *testing.T) {
	poly := make([]point, 65)
	for i := range poly {
		angle := math.Pi / 2 * float64(i) / float64(len(poly)-1)
		radius := 20 + .02*math.Sin(8*angle)
		poly[i] = point{50 + radius*math.Cos(angle), 50 + radius*math.Sin(angle)}
	}
	bounds := rect{minX: 0, minY: 0, maxX: 100, maxY: 100}
	segmentsAt := func(tolerance float64) int {
		arcs, err := fitPathArcs(context.Background(), poly, tolerance, bounds, true)
		if err != nil {
			t.Fatal(err)
		}
		segments := len(poly) - 1
		for _, arc := range arcs {
			segments -= arc.end - arc.start - 1
		}
		return segments
	}
	if precise, loose := segmentsAt(.005), segmentsAt(.05); loose >= precise {
		t.Fatalf("looser tolerance kept %d segments, precise tolerance kept %d", loose, precise)
	}
}

func TestSubGridArcDoesNotBecomeFullCircle(t *testing.T) {
	var line []point
	for i := range 5 {
		a := float64(i) * math.Pi / 8
		line = append(line, point{10 + .0004*math.Cos(a), 10 + .0004*math.Sin(a)})
	}
	arcs, err := fitBoundedArcs(t.Context(), line, .045, rect{0, 0, 20, 20}, nil)
	if err != nil || len(arcs) != 0 {
		t.Fatalf("collapsed XY would command full circle: %v, %v", arcs, err)
	}
}

func TestArcFittingRejectsSharpCornersAndUnsafeBulges(t *testing.T) {
	bounds := rect{minX: 0, minY: 0, maxX: 256, maxY: 256}
	corner := []point{{10, 10}, {20, 10}, {20, 20}, {20, 30}}
	if arcs, err := fitPathArcs(context.Background(), corner, 0.1, bounds, true); err != nil || len(arcs) != 0 {
		t.Fatalf("sharp corner arcs = %v, error = %v", arcs, err)
	}
	// All four vertices lie on one circle, with chord errors under 0.1 mm.
	// The two sharp turns must still survive a permissive tolerance.
	notch := []point{{10.2, 10}, {10.16, 10.12}, {9.84, 10.12}, {9.8, 10}}
	if arcs, err := fitPathArcs(context.Background(), notch, 0.1, bounds, true); err != nil || len(arcs) != 0 {
		t.Fatalf("rounded a sharp notch: arcs = %v, error = %v", arcs, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := fitPathArcs(ctx, corner, 0.1, bounds, true); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled arc fit error = %v", err)
	}
	clockwise := make([]point, 32)
	for i := range clockwise {
		angle := -math.Pi/2 - 3*math.Pi/4*float64(i)/float64(len(clockwise)-1)
		clockwise[i] = point{128 + 10*math.Cos(angle), 110 + 10*math.Sin(angle)}
	}
	if arcs, err := fitPathArcs(context.Background(), clockwise, 0.01, bounds, true); err != nil || len(arcs) != 1 || arcs[0].sweep >= 0 {
		t.Fatalf("clockwise circle arcs = %v, error = %v", arcs, err)
	}

	unsafeBounds := rect{minX: 0, minY: 0, maxX: 9.9, maxY: 10}
	poly := make([]point, 4)
	for i, degrees := range []float64{-20, -10, 10, 20} {
		angle := degrees * math.Pi / 180
		poly[i] = point{10 * math.Cos(angle), 5 + 10*math.Sin(angle)}
	}
	// The arc is close enough to every chord but crosses x = 9.9 between vertices.
	if arcs, err := fitPathArcs(context.Background(), poly, 0.2, bounds, true); err != nil || len(arcs) != 1 {
		t.Fatalf("in-bounds control arc = %v, error = %v", arcs, err)
	}
	if arcs, err := fitPathArcs(context.Background(), poly, 0.2, unsafeBounds, true); err != nil || len(arcs) != 0 {
		t.Fatalf("unsafe boundary arcs = %v, error = %v", arcs, err)
	}
}

func TestPreparePlotCentersAtCurrentXYAndTracksImagePlacement(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.ImageX, cfg.ImageY = 50, 50
	cfg.ImageWidth, cfg.ImageHeight = 100, 100
	cfg.CurrentX, cfg.CurrentY = 160, 140
	cfg.CenterAtCurrentXY = true
	local := [][]point{{{10, 20}, {40, 60}}}
	centerOf := func(paths [][]point) point {
		bounds, err := outlineRectangle(paths)
		if err != nil {
			t.Fatal(err)
		}
		return point{(bounds[0].x + bounds[2].x) / 2, (bounds[0].y + bounds[2].y) / 2}
	}
	preview, err := preparePlot(context.Background(), local, cfg)
	if err != nil {
		t.Fatal(err)
	}
	center := centerOf(preview.Paths)
	want := point{
		cfg.CurrentX + cfg.ImageX + 25 - cfg.BedSize/2,
		cfg.CurrentY + cfg.ImageY + 40 - cfg.BedSize/2,
	}
	if !samePoint(center, want) {
		t.Fatalf("content center = %+v, want selection-relative center %+v", center, want)
	}

	// The same mark stays registered when another mark changes the ink bounds.
	withMargin, err := preparePlot(context.Background(), append(local, []point{{80, 80}, {95, 95}}), cfg)
	if err != nil || !samePoint(centerOf(withMargin.ContourPaths[:1]), want) {
		t.Fatalf("asymmetric margins shifted the original stroke: %v, %v", withMargin.ContourPaths, err)
	}
	cfg.ImageX += 20
	moved, err := preparePlot(context.Background(), local, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := centerOf(moved.Paths); !samePoint(got, point{want.x + 20, want.y}) {
		t.Fatalf("moving image frame did not move pen paths: center=%+v", got)
	}
}

func TestPreparePlotOutlineFirstPreservesContourBeforeHatch(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.CurrentX, cfg.CurrentY = 0, 0
	paths := [][]point{{{100, 100}, {110, 100}}, {{10, 10}, {20, 10}}}

	cfg.OutlineFirst = true
	ordered, err := preparePlotGrouped(context.Background(), paths, 1, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !samePoint(ordered.Paths[0][0], paths[0][0]) {
		t.Fatalf("outline-first path = %+v, want contour start %+v", ordered.Paths[0][0], paths[0][0])
	}
	if len(ordered.ContourPaths) != 1 || len(ordered.HatchPaths) != 1 {
		t.Fatalf("preview layers = %d contours, %d hatches; want one each", len(ordered.ContourPaths), len(ordered.HatchPaths))
	}

	cfg.OutlineFirst = false
	optimized, err := preparePlotGrouped(context.Background(), paths, 1, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !samePoint(optimized.Paths[0][0], paths[1][0]) {
		t.Fatalf("optimized path = %+v, want nearest hatch start %+v", optimized.Paths[0][0], paths[1][0])
	}
}

func TestPlotFeedRateLimits(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.DrawFeed, cfg.TravelFeed = maxDrawFeed, maxTravelFeed
	if err := validateConfig(cfg); err != nil {
		t.Fatalf("maximum feed rates rejected: %v", err)
	}

	cfg.DrawFeed++
	if err := validateConfig(cfg); err == nil {
		t.Fatal("drawing feed above 5000 mm/min accepted")
	}
	cfg.DrawFeed, cfg.TravelFeed = defaultPlotConfig().DrawFeed, maxTravelFeed+1
	if err := validateConfig(cfg); err == nil {
		t.Fatal("travel feed above 10000 mm/min accepted")
	}
}

func TestWriteGCodeDrawsOnlyContentAndReturnsToCenter(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.PenDownZ, cfg.PenUpZ, cfg.CurrentZ = 5, 9, 5
	job := plotJob{Config: cfg, Paths: [][]point{{{10, 10}, {20, 20}, {30, 30}}}}
	var output bytes.Buffer
	if err := writeGCode(&output, job, false); err != nil {
		t.Fatal(err)
	}
	gcode := output.String()
	borderMove := strings.Index(gcode, "G1 X30.000 Y10.000 F1200")
	contentMove := strings.Index(gcode, "G1 X20.000 Y20.000 F1200")
	if borderMove >= 0 || contentMove < 0 {
		t.Fatalf("unexpected outline or missing content: %s", gcode)
	}
	if !strings.HasSuffix(gcode, "G0 Z29.000 F1200\nG0 X128.000 Y128.000 F3000\nG0 Z90.000 F1200\nM400\n") {
		t.Fatalf("final lift and return-to-center moves missing: %s", gcode)
	}

	cfg.PenUpZ = 240
	var invalid bytes.Buffer
	if err := writeGCode(&invalid, plotJob{Config: cfg, Paths: job.Paths}, false); err == nil || invalid.Len() != 0 {
		t.Fatal("unsafe final lift was accepted or partially written")
	}

	cfg = defaultPlotConfig()
	cfg.PenDownZ, cfg.PenUpZ = 91, 95
	var unsafeReturn bytes.Buffer
	if err := writeGCode(&unsafeReturn, plotJob{Config: cfg, Paths: job.Paths}, false); err == nil || unsafeReturn.Len() != 0 {
		t.Fatal("return below pen-down height was accepted or partially written")
	}
}

func TestEstimateSecondsIncludesReturnToCenter(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.PenDownZ, cfg.PenUpZ, cfg.CurrentZ = 5, 9, 5
	cfg.TravelFeed, cfg.ZFeed = 60, 60
	job := plotJob{Config: cfg, Paths: [][]point{{{5, 5}, {6, 5}}}}
	if got := estimateSeconds(job); got <= 400 {
		t.Fatalf("estimate %d seconds omitted return-to-center movement", got)
	}
}

func TestMotionPacketsSplitLongMovesByDuration(t *testing.T) {
	packets, err := gcodePackets("G90\nG1 X228.000 Y128.000 F1200\n", 800, point{128, 128}, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(packets) != 3 {
		t.Fatalf("packet count = %d, want 3", len(packets))
	}
	position, segments := point{128, 128}, 0
	for _, packet := range packets {
		if len(packet.lines) == 0 || packet.lines[len(packet.lines)-1] != "M400" {
			t.Fatalf("packet lacks motion barrier: %v", packet.lines)
		}
		wire, err := formatGCode(strings.Join(packet.lines, "\n"))
		if err != nil {
			t.Fatal(err)
		}
		if len(wire) > 800 {
			t.Fatalf("packet size %d exceeds 800 bytes", len(wire))
		}
		duration := 0.0
		for _, line := range packet.lines {
			if !strings.HasPrefix(line, "G1 X") {
				continue
			}
			var x, y, feed float64
			if n, err := fmt.Sscanf(line, "G1 X%f Y%f F%f", &x, &y, &feed); err != nil || n != 3 {
				t.Fatalf("invalid split move %q: %v", line, err)
			}
			segmentTime := math.Hypot(x-position.x, y-position.y) / feed * 60
			if segmentTime > 2+1e-6 {
				t.Fatalf("move takes %.3f seconds: %s", segmentTime, line)
			}
			duration += segmentTime
			position = point{x, y}
			segments++
		}
		if duration > 2+1e-6 || math.Abs(duration-packet.seconds) > 1e-4 {
			t.Fatalf("packet motion duration = %.6f, calculated %.6f", packet.seconds, duration)
		}
	}
	if segments != 3 || !samePoint(position, point{228, 128}) {
		t.Fatalf("split path ended at %+v after %d moves", position, segments)
	}

	zPackets, err := gcodePackets("G0 Z245.000 F1200\n", 800, point{}, 5, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(zPackets) != 6 {
		t.Fatalf("long Z move produced %d packets, want 6", len(zPackets))
	}
	z := 5.0
	for _, packet := range zPackets {
		if len(packet.lines) != 2 || packet.lines[1] != "M400" {
			t.Fatalf("Z packet lacks motion barrier: %v", packet.lines)
		}
		var target, feed float64
		if n, err := fmt.Sscanf(packet.lines[0], "G0 Z%f F%f", &target, &feed); err != nil || n != 2 {
			t.Fatalf("invalid Z split %q: %v", packet.lines[0], err)
		}
		seconds := math.Abs(target-z) / feed * 60
		if seconds > 2+1e-6 || math.Abs(seconds-packet.seconds) > 1e-6 {
			t.Fatalf("Z packet duration = %.3f, want %.3f: %s", packet.seconds, seconds, packet.lines[0])
		}
		z = target
	}
	if z != 245 {
		t.Fatalf("split Z move ended at %.3f", z)
	}
}

func TestMotionPacketsSplitLongArcMovesByDuration(t *testing.T) {
	packets, err := gcodePackets("G3 X0.000 Y10.000 I-10.000 J0.000 F60\n", 800, point{10, 0}, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(packets) != 8 {
		t.Fatalf("long arc produced %d packets, want 8", len(packets))
	}
	position := point{10, 0}
	totalSeconds := 0.0
	for _, packet := range packets {
		if len(packet.lines) != 2 || packet.lines[1] != "M400" || packet.seconds > 2+1e-9 {
			t.Fatalf("invalid arc packet: %+v", packet)
		}
		var x, y, iOffset, jOffset, feed float64
		if n, err := fmt.Sscanf(packet.lines[0], "G3 X%f Y%f I%f J%f F%f", &x, &y, &iOffset, &jOffset, &feed); err != nil || n != 5 {
			t.Fatalf("invalid split arc %q: %v", packet.lines[0], err)
		}
		center := point{position.x + iOffset, position.y + jOffset}
		radius := math.Hypot(position.x-center.x, position.y-center.y)
		startAngle := math.Atan2(position.y-center.y, position.x-center.x)
		endAngle := math.Atan2(y-center.y, x-center.x)
		sweep := endAngle - startAngle
		if sweep <= 0 {
			sweep += 2 * math.Pi
		}
		seconds := radius * sweep / feed * 60
		if seconds > 2+1e-6 || math.Abs(packet.seconds-seconds) > 1e-4 {
			t.Fatalf("arc packet duration = %.6f, calculated %.6f", packet.seconds, seconds)
		}
		totalSeconds += seconds
		position = point{x, y}
	}
	if !samePoint(position, point{0, 10}) || math.Abs(totalSeconds-math.Pi*10/2) > 1e-3 {
		t.Fatalf("split arc ended at %+v after %.6f seconds", position, totalSeconds)
	}

	lines, durations, end, _, err := splitMotionLine("G2 X0.000 Y-10.000 I-10.000 J0.000 F60", point{10, 0}, 0, 2)
	if err != nil || len(lines) != 8 || !samePoint(end, point{0, -10}) {
		t.Fatalf("clockwise arc split = %v, endpoint %+v, error %v", lines, end, err)
	}
	for _, duration := range durations {
		if duration > 2+1e-9 {
			t.Fatalf("clockwise arc segment duration %.6f exceeds 2 seconds", duration)
		}
	}
}

func TestPlotPenUpHeightDoesNotInheritCurrentHeight(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.PenDownZ, cfg.PenUpZ, cfg.CurrentZ = 5, 9, 104
	job := plotJob{Config: cfg, Paths: [][]point{{{10, 10}, {20, 20}}}}
	var output bytes.Buffer
	if err := writeGCode(&output, job, false); err != nil {
		t.Fatal(err)
	}
	gcode := output.String()
	if !strings.Contains(gcode, "G0 Z104.000 F1200\nG0 X10.000 Y10.000 F3000") {
		t.Fatal("initial move did not preserve current safe height")
	}
	if !strings.Contains(gcode, "G1 X20.000 Y20.000 F1200\nG0 Z9.000 F1200") {
		t.Fatal("drawing lift did not use configured pen-up height")
	}
}

func TestSimplifyKeepsClosedLoopShape(t *testing.T) {
	loop := []point{{0, 0}, {10, 0}, {10, 10}, {0, 10}, {0, 0}}
	got, err := simplify(context.Background(), loop, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < 4 || !samePoint(got[0], got[len(got)-1]) {
		t.Fatalf("closed loop collapsed: %#v", got)
	}
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, p := range got {
		minX, minY = math.Min(minX, p.x), math.Min(minY, p.y)
		maxX, maxY = math.Max(maxX, p.x), math.Max(maxY, p.y)
	}
	if minX != 0 || minY != 0 || maxX != 10 || maxY != 10 {
		t.Fatalf("loop bounds = (%v,%v)-(%v,%v)", minX, minY, maxX, maxY)
	}
}

func TestPenClearanceOnlyRequiredForDrawing(t *testing.T) {
	for _, up := range []float64{89, 90, 90.49, 90.5, 91} {
		cfg := defaultPlotConfig()
		cfg.PenDownZ, cfg.PenUpZ = 90, up
		preview, err := preparePlot(context.Background(), [][]point{{{10, 10}, {20, 20}}}, cfg)
		if err != nil {
			t.Fatalf("preview Z=%.2f: %v", up, err)
		}
		_, err = newPlotJob(preview, false)
		if (err == nil) != (up >= 90.5) {
			t.Fatalf("job Z=%.2f: %v", up, err)
		}
		for _, standalone := range []bool{false, true} {
			var buf bytes.Buffer
			err = writeGCode(&buf, plotJob{Config: cfg, Paths: preview.Paths}, standalone)
			if (err == nil) != (up >= 90.5) || (buf.Len() > 0) != (up >= 90.5) {
				t.Fatalf("output Z=%.2f standalone=%t: %v, %d bytes", up, standalone, err, buf.Len())
			}
		}
	}
}

func TestPenHeightsAreIndependentAbsoluteZValues(t *testing.T) {
	if !validPenHeights(90, 94, 256) || !validPenHeights(0, 20, 256) {
		t.Fatal("valid absolute pen heights rejected")
	}
	for _, heights := range [][2]float64{{90, 90}, {90, 89}, {90, 257}, {-1, 1}} {
		if validPenHeights(heights[0], heights[1], 256) {
			t.Errorf("invalid pen-down/up Z accepted: %+v", heights)
		}
	}
}

func TestOutlineRectangleAndClearance(t *testing.T) {
	rect, err := outlineRectangle([][]point{{{10, 20}, {30, 40}}, {{15, 25}, {25, 35}}})
	if err != nil {
		t.Fatal(err)
	}
	want := [5]point{{10, 20}, {30, 20}, {30, 40}, {10, 40}, {10, 20}}
	if rect != want {
		t.Fatalf("outline rectangle = %+v, want %+v", rect, want)
	}
	if _, err := outlineRectangle(nil); err == nil {
		t.Fatal("empty drawing area accepted")
	}
	if z, err := outlineClearance(90, 94, 256); err != nil || z != 104 {
		t.Fatalf("outline clearance = %g, error=%v; want 104", z, err)
	}
	if z, err := outlineClearance(120, 94, 256); err != nil || z != 104 {
		t.Fatalf("higher current Z should descend to 104: %g, error=%v", z, err)
	}
	if _, err := outlineClearance(90, 247, 256); err == nil {
		t.Fatal("out-of-range outline clearance accepted")
	}
}

func TestPlotRejectsInvalidAndNonFiniteCoordinates(t *testing.T) {
	cfg := defaultPlotConfig()
	if _, err := preparePlot(context.Background(), [][]point{{{math.NaN(), 2}, {3, 4}}}, cfg); err == nil {
		t.Fatal("NaN path accepted")
	}
	preview, err := preparePlot(context.Background(), [][]point{{{10, 10}, {30, 30}}}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	job, err := newPlotJob(preview, false)
	if err != nil {
		t.Fatal(err)
	}
	job.Config.PenDownZ = 253
	var out bytes.Buffer
	if err := writeGCode(&out, job, false); err == nil || out.Len() != 0 {
		t.Fatalf("invalid job wrote %d bytes, error %v", out.Len(), err)
	}
}

func TestPreparePlotDropsShortClippedStubs(t *testing.T) {
	cfg := defaultPlotConfig()
	cfg.MinStrokeMM = 0.5
	// Crosses left safe boundary x=5: [4.0, 10] -> [5.3, 10] leaves only 0.3 mm inside (< 0.5 mm).
	// Second path leaves 2.0 mm inside (>= 0.5 mm).
	paths := [][]point{
		{{4.0, 10}, {5.3, 10}},
		{{4.0, 20}, {7.0, 20}},
	}
	preview, err := preparePlot(context.Background(), paths, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Paths) != 1 || polylineLength(preview.Paths[0]) < 0.5 {
		t.Fatalf("short clipped stub was not filtered: %+v", preview.Paths)
	}
}

func TestOrderPathsSpatialGridReducesTravel(t *testing.T) {
	var paths [][]point
	for i := 0; i < 400; i++ {
		x := float64((i*37)%200) + 10
		y := float64((i*53)%200) + 10
		paths = append(paths, []point{{x, y}, {x + 2, y}})
	}
	travel := func(ps [][]point) float64 {
		total := 0.0
		cur := point{10, 10}
		for _, p := range ps {
			total += math.Hypot(p[0].x-cur.x, p[0].y-cur.y)
			cur = p[len(p)-1]
		}
		return total
	}
	raw := travel(paths)
	order, err := orderPaths(context.Background(), paths, point{10, 10})
	if err != nil {
		t.Fatal(err)
	}
	ordered := make([][]point, len(order))
	for i, index := range order {
		a, b := strokeEnds(paths, index)
		ordered[i] = []point{a, b}
	}
	if len(ordered) != len(paths) {
		t.Fatalf("ordered %d paths, want %d", len(ordered), len(paths))
	}
	if travel(ordered) >= raw*0.3 {
		t.Fatalf("spatial orderPaths did not reduce travel enough: ordered=%g raw=%g", travel(ordered), raw)
	}
}
