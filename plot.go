package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

var (
	ErrNoPaths       = errors.New("no drawable paths")
	ErrOutOfBounds   = errors.New("paths exceed safe drawing area")
	ErrUnapprovedCut = errors.New("clipped paths require confirmation")
)

type point struct{ x, y float64 }
type path []point

type fittedArc struct {
	start, end           int
	startPoint, endPoint point
	center               point
	radius               float64
	sweep                float64
}

const (
	defaultArcToleranceMM = 0.045
	minArcToleranceMM     = 0.005
	maxArcToleranceMM     = 0.5
)

type traceMode string

const (
	modeAnimeLineHatch  traceMode = "anime-line-hatch"
	modeAnimeXDoG       traceMode = "anime-xdog"
	modeAnimeSkeleton   traceMode = "anime-skeleton"
	modeRealisticSketch traceMode = "realistic-sketch"
)

type traceOptions struct {
	ContourPasses              int
	StrokeStyle, RegionAngle   string
	ProtectText, ShowClasses   bool
	Override                   rect
	OverrideClass              uint8
	Mode                       traceMode
	Preprocess                 preprocessOptions
	Hatch                      bool
	CrossHatch                 bool
	WidthMM, HeightMM          float64
	HatchSpacingMM, PenWidthMM float64
	HatchAngleDeg              float64
	HatchInsetMultiplier       float64
	EdgeThreshold              float64
	WhiteThreshold             float64
	MinStrokeMM                float64
}

const (
	maxDrawFeed   = 5000.0
	maxTravelFeed = 10000.0
)

type plotConfig struct {
	BedSize                     float64
	CurrentX, CurrentY          float64
	PaperX, PaperY              float64
	PaperWidth, PaperHeight     float64
	ImageX, ImageY              float64
	ImageWidth, ImageHeight     float64
	ImageScale                  float64
	Margin, PenWidth            float64
	ArcTolerance                float64
	MinStrokeMM                 float64
	PenDownZ, PenUpZ, CurrentZ  float64
	DrawFeed, TravelFeed, ZFeed float64
	CenterAtCurrentXY           bool
	OutlineFirst                bool
}

func defaultPlotConfig() plotConfig {
	return plotConfig{
		BedSize: 256, CurrentX: 128, CurrentY: 128, PaperWidth: 256, PaperHeight: 256,
		PaperX: 0, PaperY: 0, ImageX: 0, ImageY: 0, ImageWidth: 256, ImageHeight: 256,
		ImageScale: 1, Margin: 5, PenWidth: .35, ArcTolerance: defaultArcToleranceMM,
		MinStrokeMM: defaultMinStrokeMM,
		PenDownZ:    0, PenUpZ: 4, CurrentZ: 90, DrawFeed: 1200, TravelFeed: 3000, ZFeed: 1200,
	}
}

func imageRatios(width, height int) (float64, float64) {
	if width <= 0 || height <= 0 {
		return 0, 0
	}
	side := float64(max(width, height))
	return float64(width) / side, float64(height) / side
}

const outlineExtraZ = 10.0

func validPenHeights(penDownZ, penUpZ, bedSize float64) bool {
	return finite(penDownZ) && finite(penUpZ) && finite(bedSize) &&
		penDownZ >= 0 && penUpZ >= penDownZ+0.5 && penUpZ <= bedSize
}

func outlineClearance(currentZ, penUpZ, bedSize float64) (float64, error) {
	if !finite(currentZ) || !finite(penUpZ) || !finite(bedSize) ||
		currentZ < 0 || currentZ > bedSize || penUpZ < 0 || penUpZ+outlineExtraZ > bedSize {
		return 0, errors.New("outline clearance exceeds printer Z range")
	}
	return math.Max(currentZ, penUpZ+outlineExtraZ), nil
}

func outlineRectangle(paths [][]point) ([5]point, error) {
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, path := range paths {
		for _, p := range path {
			if !finite(p.x) || !finite(p.y) {
				return [5]point{}, errors.New("drawing paths contain invalid coordinates")
			}
			minX, minY = math.Min(minX, p.x), math.Min(minY, p.y)
			maxX, maxY = math.Max(maxX, p.x), math.Max(maxY, p.y)
		}
	}
	if math.IsInf(minX, 0) || maxX <= minX || maxY <= minY {
		return [5]point{}, errors.New("drawing paths do not define an outline area")
	}
	return [5]point{{minX, minY}, {maxX, minY}, {maxX, maxY}, {minX, maxY}, {minX, minY}}, nil
}

type imagePlacement struct {
	X, Y, Scale float64
}

func fitImageToPaper(width, height int, cfg plotConfig) imagePlacement {
	ratioW, ratioH := imageRatios(width, height)
	if ratioW == 0 || ratioH == 0 {
		return imagePlacement{}
	}
	availableW := math.Max(1, cfg.PaperWidth-2*cfg.Margin)
	availableH := math.Max(1, cfg.PaperHeight-2*cfg.Margin)
	scale := math.Min(availableW/ratioW, availableH/ratioH)
	return imagePlacement{
		X:     cfg.PaperX + (cfg.PaperWidth-ratioW*scale)/2,
		Y:     cfg.PaperY + (cfg.PaperHeight-ratioH*scale)/2,
		Scale: scale,
	}
}

type plotPreview struct {
	RegionIDs           []int
	Paths               [][]point // ordered printer positions used by drawing and travel preview
	ArcPaths            [][]fittedArc
	ContourPaths        [][]point
	ContourArcPaths     [][]fittedArc
	HatchPaths          [][]point
	HatchArcPaths       [][]fittedArc
	OutOfBoundsContours [][]point
	OutOfBoundsHatches  [][]point
	OutSegments         int
	SegmentsBefore      int
	SegmentsAfter       int
	Config              plotConfig
}

type plotJob struct {
	Paths      [][]point // nozzle positions in machine millimetres
	ArcPaths   [][]fittedArc
	Config     plotConfig
	DrawBorder bool
	ArcFitting bool
}

func preparePlot(ctx context.Context, localPaths [][]point, cfg plotConfig) (plotPreview, error) {
	return preparePlotGrouped(ctx, localPaths, len(localPaths), cfg)
}

func plotBounds(cfg plotConfig) (rect, bool) {
	bounds := rect{
		minX: math.Max(cfg.PaperX+cfg.Margin, cfg.Margin),
		minY: math.Max(cfg.PaperY+cfg.Margin, cfg.Margin),
		maxX: math.Min(cfg.PaperX+cfg.PaperWidth-cfg.Margin, cfg.BedSize-cfg.Margin),
		maxY: math.Min(cfg.PaperY+cfg.PaperHeight-cfg.Margin, cfg.BedSize-cfg.Margin),
	}
	return bounds, bounds.minX < bounds.maxX && bounds.minY < bounds.maxY
}

// Anchor the image frame, including its blank margins, not the ink bounds.
func (cfg plotConfig) placementOffset() point {
	if cfg.CenterAtCurrentXY {
		return point{cfg.CurrentX - cfg.BedSize/2, cfg.CurrentY - cfg.BedSize/2}
	}
	return point{}
}

func preparePlotGrouped(ctx context.Context, localPaths [][]point, contourCount int, cfg plotConfig) (plotPreview, error) {
	return prepareRegions(ctx, localPaths, contourCount, cfg, nil, false)
}

func prepareRegions(ctx context.Context, localPaths [][]point, contourCount int, cfg plotConfig, ids []int, byRegion bool) (plotPreview, error) {
	var result plotPreview
	if ctx == nil {
		return result, errors.New("nil plot context")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := validateConfig(cfg); err != nil {
		return result, err
	}
	if len(localPaths) == 0 {
		return result, ErrNoPaths
	}
	if contourCount < 0 || contourCount > len(localPaths) {
		return result, errors.New("invalid contour path count")
	}
	if len(ids) > 0 && len(ids) != len(localPaths)-contourCount {
		return result, errors.New("invalid hatch region count")
	}
	var clippedIDs []int
	bounds, boundsValid := plotBounds(cfg)
	if !boundsValid {
		return result, fmt.Errorf("work area and safe bed area do not overlap")
	}
	offset := cfg.placementOffset()
	contours := make([][]point, 0, contourCount)
	hatches := make([][]point, 0, len(localPaths)-contourCount)
	outContours, outHatches := make([][]point, 0), make([][]point, 0)
	// Keep enough samples that simplification alone doesn't flatten a curve
	// into chords wider than the arc fitter's error budget.
	simplifyTolerance := math.Min(cfg.PenWidth/4, cfg.ArcTolerance/2)
	for pathIndex, local := range localPaths {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if len(local) < 2 {
			continue
		}
		mapped := make([]point, len(local))
		for i, p := range local {
			if i&8191 == 0 {
				if err := ctx.Err(); err != nil {
					return result, err
				}
			}
			if !finite(p.x) || !finite(p.y) || p.x < -1e-6 || p.y < -1e-6 || p.x > cfg.ImageWidth+1e-6 || p.y > cfg.ImageHeight+1e-6 {
				return result, fmt.Errorf("path coordinate outside image or not finite")
			}
			mapped[i] = point{cfg.ImageX + p.x + offset.x, cfg.ImageY + p.y + offset.y}
		}
		mapped, err := simplify(ctx, mapped, simplifyTolerance)
		if err != nil {
			return result, err
		}
		in, out, err := clipPolyline(ctx, mapped, bounds)
		if err != nil {
			return result, err
		}
		if pathIndex < contourCount {
			contours = append(contours, in...)
			outContours = append(outContours, out...)
		} else {
			for _, stroke := range in {
				if cfg.MinStrokeMM > 0 && polylineLength(stroke) < cfg.MinStrokeMM {
					continue
				}
				hatches = append(hatches, stroke)
				if len(ids) > 0 {
					clippedIDs = append(clippedIDs, ids[pathIndex-contourCount])
				}
			}
			outHatches = append(outHatches, out...)
		}
	}
	if cfg.MinStrokeMM > 0 {
		contours = filterShortPaths(contours, cfg.MinStrokeMM)
	}
	inside := make([][]point, 0, len(contours)+len(hatches))
	inside = append(inside, contours...)
	inside = append(inside, hatches...)
	var err error
	var order []int
	start := point{cfg.CurrentX, cfg.CurrentY}
	if byRegion && len(clippedIDs) > 0 {
		inside, order, err = orderRegions(ctx, inside, len(contours), clippedIDs, start, cfg.OutlineFirst)
	} else if cfg.OutlineFirst && len(contours) > 0 && len(hatches) > 0 {
		inside, order, err = optimizeOrder(ctx, inside, pathIndices(inside), start, len(contours), nil)
	} else {
		inside, order, err = orderPaths(ctx, inside, start)
	}
	if err != nil {
		return result, err
	}
	var orderedIDs []int
	if len(clippedIDs) > 0 {
		orderedIDs = make([]int, len(inside))
		for i, j := range order {
			if j >= len(contours) {
				orderedIDs[i] = clippedIDs[j-len(contours)]
			}
		}
	}
	if len(inside) == 0 && len(outContours)+len(outHatches) == 0 {
		return result, ErrNoPaths
	}
	arcPaths, err := fitArcPaths(ctx, inside, cfg.ArcTolerance, bounds, boundsValid)
	if err != nil {
		return result, err
	}
	// Fit once in drawing direction: a reversed stroke can split differently.
	groupedArcs := arcPaths
	if len(order) > 0 {
		groupedArcs = make([][]fittedArc, len(order))
		for i, original := range order {
			groupedArcs[original] = arcPaths[i]
		}
	}
	contourArcPaths, hatchArcPaths := groupedArcs[:len(contours)], groupedArcs[len(contours):]
	segmentsBefore, err := segmentCount(ctx, inside)
	if err != nil {
		return result, err
	}
	segmentsAfter, err := segmentCountWithArcs(ctx, inside, arcPaths)
	if err != nil {
		return result, err
	}
	outSegments, err := segmentCount(ctx, outContours)
	if err != nil {
		return result, err
	}
	hatchSegments, err := segmentCount(ctx, outHatches)
	if err != nil {
		return result, err
	}
	outSegments += hatchSegments
	result = plotPreview{
		RegionIDs: orderedIDs,
		Paths:     inside, ArcPaths: arcPaths, ContourPaths: contours, ContourArcPaths: contourArcPaths,
		HatchPaths: hatches, HatchArcPaths: hatchArcPaths,
		OutOfBoundsContours: outContours, OutOfBoundsHatches: outHatches,
		OutSegments: outSegments, SegmentsBefore: segmentsBefore, SegmentsAfter: segmentsAfter, Config: cfg,
	}
	return result, nil
}

func newPlotJob(preview plotPreview, approveClipped bool) (plotJob, error) {
	if len(preview.Paths) == 0 {
		return plotJob{}, ErrNoPaths
	}
	if preview.OutSegments > 0 && !approveClipped {
		return plotJob{}, ErrUnapprovedCut
	}
	job := plotJob{Config: preview.Config, Paths: clonePaths(preview.Paths), ArcPaths: cloneArcPaths(preview.ArcPaths), ArcFitting: true}
	if err := validateJob(job); err != nil {
		return plotJob{}, err
	}
	return job, nil
}

func validateConfig(c plotConfig) error {
	values := []float64{c.BedSize, c.CurrentX, c.CurrentY, c.PaperX, c.PaperY, c.PaperWidth, c.PaperHeight, c.ImageX, c.ImageY, c.ImageWidth, c.ImageHeight, c.ImageScale, c.Margin, c.PenWidth, c.ArcTolerance, c.MinStrokeMM, c.PenDownZ, c.PenUpZ, c.CurrentZ, c.DrawFeed, c.TravelFeed, c.ZFeed}
	for _, v := range values {
		if !finite(v) {
			return fmt.Errorf("plot settings must be finite")
		}
	}
	if c.BedSize <= 0 || c.CurrentX < 0 || c.CurrentX > c.BedSize || c.CurrentY < 0 || c.CurrentY > c.BedSize || c.PaperWidth <= 0 || c.PaperHeight <= 0 || c.ImageWidth <= 0 || c.ImageHeight <= 0 || c.ImageScale <= 0 || c.Margin < 0 || c.PenWidth <= 0 || c.MinStrokeMM < 0 {
		return fmt.Errorf("work area, image, and pen dimensions must be positive")
	}
	if c.ArcTolerance < minArcToleranceMM || c.ArcTolerance > maxArcToleranceMM {
		return fmt.Errorf("arc tolerance must be within %.3f..%.1f mm", minArcToleranceMM, maxArcToleranceMM)
	}
	if c.PenDownZ < 0 || c.PenDownZ > c.BedSize || c.PenUpZ < 0 || c.PenUpZ > c.BedSize || c.CurrentZ < 0 || c.CurrentZ > c.BedSize {
		return fmt.Errorf("Z positions must stay within 0–%.0f mm", c.BedSize)
	}
	if c.DrawFeed <= 0 || c.DrawFeed > maxDrawFeed || c.TravelFeed <= 0 || c.TravelFeed > maxTravelFeed || c.ZFeed <= 0 || c.ZFeed > 1200 {
		return fmt.Errorf("feed rate exceeds safe limit")
	}
	return nil
}

func validateDrawingHeights(c plotConfig) error {
	if !validPenHeights(c.PenDownZ, c.PenUpZ, c.BedSize) {
		return errors.New("绘制时抬笔 Z 必须比落笔 Z 至少高 0.5 mm")
	}
	if c.PenUpZ+finalPenLiftMM > c.BedSize {
		return errors.New("抬笔 Z 上方不足 20 mm")
	}
	if plotHomeZ < c.PenDownZ {
		return errors.New("自动归位 Z90 低于落笔高度")
	}
	return nil
}

func validateJob(job plotJob) error {
	if err := validateConfig(job.Config); err != nil {
		return err
	}
	if err := validateDrawingHeights(job.Config); err != nil {
		return err
	}
	for _, poly := range job.Paths {
		if len(poly) < 2 {
			return ErrNoPaths
		}
		for _, p := range poly {
			if !finite(p.x) || !finite(p.y) || p.x < 0 || p.y < 0 || p.x > job.Config.BedSize || p.y > job.Config.BedSize {
				return ErrOutOfBounds
			}
		}
	}
	if len(job.Paths) == 0 {
		return ErrNoPaths
	}
	return nil
}

const (
	finalPenLiftMM = 20.0
	plotHomeX      = 128.0
	plotHomeY      = 128.0
	plotHomeZ      = 90.0
)

func drawingPaths(job plotJob) ([][]point, error) {
	if !job.DrawBorder {
		return job.Paths, nil
	}
	border, err := outlineRectangle(job.Paths)
	if err != nil {
		return nil, err
	}
	paths := make([][]point, 1, len(job.Paths)+1)
	paths[0] = border[:]
	return append(paths, job.Paths...), nil
}
func arcPathsForJob(job plotJob, paths [][]point) ([][]fittedArc, error) {
	if !job.ArcFitting {
		return nil, nil
	}
	bounds, boundsValid := plotBounds(job.Config)
	tolerance := job.Config.ArcTolerance
	if !job.DrawBorder && len(job.ArcPaths) == len(paths) {
		return job.ArcPaths, nil
	}
	if job.DrawBorder && len(job.ArcPaths) == len(job.Paths) && len(paths) == len(job.Paths)+1 {
		out := make([][]fittedArc, len(paths))
		var err error
		out[0], err = fitPathArcs(context.Background(), paths[0], tolerance, bounds, boundsValid)
		if err != nil {
			return nil, err
		}
		copy(out[1:], job.ArcPaths)
		return out, nil
	}
	return fitArcPaths(context.Background(), paths, tolerance, bounds, boundsValid)
}

func fitArcPaths(ctx context.Context, paths [][]point, tolerance float64, bounds rect, boundsValid bool) ([][]fittedArc, error) {
	out := make([][]fittedArc, len(paths))
	for i, poly := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		arcs, err := fitPathArcs(ctx, poly, tolerance, bounds, boundsValid)
		if err != nil {
			return nil, err
		}
		out[i] = arcs
	}
	return out, nil
}

func fitPathArcs(ctx context.Context, poly []point, tolerance float64, bounds rect, boundsValid bool) ([]fittedArc, error) {
	if len(poly) < 4 || tolerance <= 0 || !boundsValid {
		return nil, nil
	}
	maxRadius := 4 * math.Max(bounds.maxX-bounds.minX, bounds.maxY-bounds.minY)
	arcs := make([]fittedArc, 0)
	for start := 0; start+3 < len(poly); {
		if start&255 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		arc, ok, err := fitArcAt(ctx, poly, start, tolerance, maxRadius, bounds)
		if err != nil {
			return nil, err
		}
		if ok {
			arcs = append(arcs, arc)
			start = arc.end
		} else {
			start++
		}
	}
	return arcs, nil
}

func fitArcAt(ctx context.Context, poly []point, start int, tolerance, maxRadius float64, bounds rect) (fittedArc, bool, error) {
	// Start beyond the first few (often nearly collinear) samples. Grow
	// geometrically, then refine the last span without refitting every prefix.
	best := fittedArc{}
	low, high := start+2, len(poly)-1
	end := min(start+16, high)
	for low < high {
		arc, ok, err := fitArcSpan(ctx, poly, start, end, tolerance, maxRadius, bounds)
		if err != nil {
			return fittedArc{}, false, err
		}
		if ok {
			best, low = arc, end
			if high == len(poly)-1 {
				end = min(high, end+(end-start))
				continue
			}
		} else {
			high = end - 1
		}
		end = low + (high-low+1)/2
	}
	return best, best.end > start, nil
}

func fitArcSpan(ctx context.Context, poly []point, start, end int, tolerance, maxRadius float64, bounds rect) (fittedArc, bool, error) {
	a, b := poly[start], poly[end]
	if samePoint(a, b) {
		return fittedArc{}, false, nil
	}
	// Constrain the center to the chord bisector so G2/G3 reaches b at
	// exactly the starting radius. Fit the offset k by least squares over
	// all interior samples: |p|² - p·chord = 2k (p·normal), relative to a.
	dx, dy := b.x-a.x, b.y-a.y
	var numerator, denominator float64
	for i := start + 1; i < end; i++ {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return fittedArc{}, false, err
			}
		}
		p := poly[i]
		ux, uy := p.x-poly[i-1].x, p.y-poly[i-1].y
		vx, vy := poly[i+1].x-p.x, poly[i+1].y-p.y
		// Never round off a turn of 60 degrees or more, even at loose tolerances.
		dot := ux*vx + uy*vy
		if dot <= 0 || 4*dot*dot <= (ux*ux+uy*uy)*(vx*vx+vy*vy) {
			return fittedArc{}, false, nil
		}
		x, y := p.x-a.x, p.y-a.y
		normal := dx*y - dy*x
		numerator += normal * (x*(x-dx) + y*(y-dy))
		denominator += normal * normal
	}
	if denominator == 0 {
		return fittedArc{}, false, nil
	}
	k := numerator / (2 * denominator)
	center := point{a.x + dx/2 - k*dy, a.y + dy/2 + k*dx}
	radius := math.Hypot(a.x-center.x, a.y-center.y)
	if !finite(radius) || radius > maxRadius {
		return fittedArc{}, false, nil
	}

	sweep := 0.0
	previous := a
	for i := start + 1; i <= end; i++ {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return fittedArc{}, false, err
			}
		}
		p := poly[i]
		x, y := p.x-center.x, p.y-center.y
		// Bound both extremes of every chord, not just its vertices.
		if math.Abs(math.Hypot(x, y)-radius) > tolerance || radius-distanceToSegment(center, previous, p) > tolerance {
			return fittedArc{}, false, nil
		}
		u, v := previous.x-center.x, previous.y-center.y
		delta := math.Atan2(u*y-v*x, u*x+v*y)
		if math.Abs(delta) <= 1e-10 || delta*sweep < 0 || math.Abs(sweep+delta) > math.Pi+1e-9 {
			return fittedArc{}, false, nil
		}
		sweep += delta
		previous = p
	}
	arc := fittedArc{start: start, end: end, startPoint: a, endPoint: b, center: center, radius: radius, sweep: sweep}
	return arc, arcWithinBounds(arc, bounds), nil
}

func arcWithinBounds(arc fittedArc, bounds rect) bool {
	if !pointInRect(bounds, arc.startPoint) || !pointInRect(bounds, arc.endPoint) {
		return false
	}
	startAngle := math.Atan2(arc.startPoint.y-arc.center.y, arc.startPoint.x-arc.center.x)
	for _, angle := range [...]float64{0, math.Pi / 2, math.Pi, 3 * math.Pi / 2} {
		if angleOnArc(angle, startAngle, arc.sweep) {
			p := point{arc.center.x + arc.radius*math.Cos(angle), arc.center.y + arc.radius*math.Sin(angle)}
			if !pointInRect(bounds, p) {
				return false
			}
		}
	}
	return true
}

func pointInRect(bounds rect, p point) bool {
	return p.x >= bounds.minX-1e-9 && p.x <= bounds.maxX+1e-9 &&
		p.y >= bounds.minY-1e-9 && p.y <= bounds.maxY+1e-9
}

func angleOnArc(angle, startAngle, sweep float64) bool {
	delta := math.Mod(angle-startAngle, 2*math.Pi)
	if sweep > 0 {
		if delta < 0 {
			delta += 2 * math.Pi
		}
		return delta <= sweep+1e-9
	}
	delta = math.Mod(startAngle-angle, 2*math.Pi)
	if delta < 0 {
		delta += 2 * math.Pi
	}
	return delta <= -sweep+1e-9
}

func writeGCode(w io.Writer, job plotJob, standalone bool) error {
	if err := validateJob(job); err != nil {
		return err
	}
	paths, err := drawingPaths(job)
	if err != nil {
		return err
	}
	c := job.Config
	finalZ := c.PenUpZ + finalPenLiftMM
	lines := []string{"; Xplotter pen plot", "M104 S0", "M140 S0", "M106 S0", "M17", "G90"}
	initialSafeZ := math.Max(c.CurrentZ, c.PenUpZ)
	if standalone {
		initialSafeZ = math.Max(90, c.PenUpZ)
		if initialSafeZ > c.BedSize {
			return fmt.Errorf("standalone safe Z exceeds bed limit")
		}
		lines = append(lines, "M400 U1 ; Remove pen before homing", "G28", "G90", fmt.Sprintf("G0 Z%.3f F%.0f", initialSafeZ, c.ZFeed), "M400", "M400 U1 ; Secure drawing surface and reinstall pen at calibrated height")
	}
	for _, cmd := range lines {
		if _, err := fmt.Fprintln(w, cmd); err != nil {
			return err
		}
	}
	arcPaths, err := arcPathsForJob(job, paths)
	if err != nil {
		return err
	}
	for i, poly := range paths {
		travelZ := c.PenUpZ
		if i == 0 {
			travelZ = initialSafeZ
		}
		first := poly[0]
		if _, err := fmt.Fprintf(w, "G0 Z%.3f F%.0f\nG0 X%.3f Y%.3f F%.0f\nG1 Z%.3f F%.0f\n", travelZ, c.ZFeed, first.x, first.y, c.TravelFeed, c.PenDownZ, c.ZFeed); err != nil {
			return err
		}
		arcIndex := 0
		for pointIndex := 0; pointIndex+1 < len(poly); {
			if job.ArcFitting && arcIndex < len(arcPaths[i]) && arcPaths[i][arcIndex].start == pointIndex {
				arc := arcPaths[i][arcIndex]
				command := "G3"
				if arc.sweep < 0 {
					command = "G2"
				}
				end := poly[arc.end]
				if _, err := fmt.Fprintf(w, "%s X%.3f Y%.3f I%.3f J%.3f F%.0f\n",
					command, end.x, end.y, arc.center.x-poly[pointIndex].x, arc.center.y-poly[pointIndex].y, c.DrawFeed); err != nil {
					return err
				}
				pointIndex = arc.end
				arcIndex++
				continue
			}
			p := poly[pointIndex+1]
			if _, err := fmt.Fprintf(w, "G1 X%.3f Y%.3f F%.0f\n", p.x, p.y, c.DrawFeed); err != nil {
				return err
			}
			pointIndex++
		}
		if _, err := fmt.Fprintf(w, "G0 Z%.3f F%.0f\n", c.PenUpZ, c.ZFeed); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "G0 Z%.3f F%.0f\nG0 X%.3f Y%.3f F%.0f\nG0 Z%.3f F%.0f\nM400\n",
		finalZ, c.ZFeed, plotHomeX, plotHomeY, c.TravelFeed, plotHomeZ, c.ZFeed); err != nil {
		return err
	}
	return nil
}

const directPacketSeconds = 5

type gcodePacket struct {
	lines   []string
	seconds float64
}

func gcodePackets(gcode string, maxBytes int, start point, startZ, maxSeconds float64) ([]gcodePacket, error) {
	if maxBytes < 14 || maxSeconds <= 0 || math.IsNaN(maxSeconds) || math.IsInf(maxSeconds, 0) ||
		math.IsNaN(start.x) || math.IsInf(start.x, 0) || math.IsNaN(start.y) || math.IsInf(start.y, 0) ||
		math.IsNaN(startZ) || math.IsInf(startZ, 0) {
		return nil, errors.New("invalid G-code packet limits or start position")
	}
	packets := make([]gcodePacket, 0)
	packetLines := make([]string, 0)
	size, seconds := 0, 0.0
	flush := func() {
		if len(packetLines) > 0 {
			if packetLines[len(packetLines)-1] != "M400" {
				packetLines = append(packetLines, "M400")
			}
			packets = append(packets, gcodePacket{lines: packetLines, seconds: seconds})
			packetLines, size, seconds = nil, 0, 0
		}
	}
	add := func(line string, motionSeconds float64) error {
		wireSize := len(line) + 2
		reserve := 6
		if line == "M400" {
			reserve = 0
		}
		if wireSize+reserve > maxBytes {
			return errors.New("G-code line exceeds packet limit with motion barrier")
		}
		if len(packetLines) > 0 && (size+wireSize+reserve > maxBytes || seconds+motionSeconds > maxSeconds+1e-9) {
			flush()
		}
		packetLines = append(packetLines, line)
		size += wireSize
		seconds += motionSeconds
		if line == "M400" {
			flush()
		}
		return nil
	}

	position, z := start, startZ
	for _, raw := range strings.Split(strings.ReplaceAll(gcode, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		lines, durations, end, endZ, err := splitMotionLine(line, position, z, maxSeconds)
		if err != nil {
			return nil, err
		}
		position, z = end, endZ
		for i, part := range lines {
			if err := add(part, durations[i]); err != nil {
				return nil, err
			}
		}
	}
	flush()
	return packets, nil
}

func splitMotionLine(line string, start point, startZ, maxSeconds float64) ([]string, []float64, point, float64, error) {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return []string{line}, []float64{0}, start, startZ, nil
	}
	isArc := fields[0] == "G2" || fields[0] == "G3"
	if !isArc && fields[0] != "G0" && fields[0] != "G1" {
		return []string{line}, []float64{0}, start, startZ, nil
	}
	x, y, z, feed, iOffset, jOffset := start.x, start.y, startZ, 0.0, 0.0, 0.0
	hasX, hasY, hasZ, hasI, hasJ := false, false, false, false, false
	for _, field := range fields[1:] {
		if len(field) < 2 {
			continue
		}
		value, err := strconv.ParseFloat(field[1:], 64)
		if err != nil {
			return nil, nil, start, startZ, fmt.Errorf("invalid G-code coordinate %q: %w", field, err)
		}
		switch field[0] {
		case 'X':
			x, hasX = value, true
		case 'Y':
			y, hasY = value, true
		case 'Z':
			z, hasZ = value, true
		case 'I':
			iOffset, hasI = value, true
		case 'J':
			jOffset, hasJ = value, true
		case 'F':
			feed = value
		}
	}
	if isArc {
		return splitArcMotionLine(fields[0], line, start, startZ, x, y, z, feed, iOffset, jOffset, hasX, hasY, hasZ, hasI, hasJ, maxSeconds)
	}
	hasXY := hasX || hasY
	if !hasXY && !hasZ {
		return []string{line}, []float64{0}, start, startZ, nil
	}
	if !finite(x) || !finite(y) || !finite(z) || !finite(feed) || feed <= 0 {
		return nil, nil, start, startZ, errors.New("invalid G-code motion")
	}
	distance := math.Sqrt(math.Pow(x-start.x, 2) + math.Pow(y-start.y, 2) + math.Pow(z-startZ, 2))
	pieces := max(1, int(math.Ceil(distance/feed*60/maxSeconds)))
	lines, durations := make([]string, pieces), make([]float64, pieces)
	for i := range pieces {
		t := float64(i+1) / float64(pieces)
		nx, ny, nz := start.x+(x-start.x)*t, start.y+(y-start.y)*t, startZ+(z-startZ)*t
		if pieces == 1 {
			lines[i] = line
		} else if hasXY && hasZ {
			lines[i] = fmt.Sprintf("%s X%.3f Y%.3f Z%.3f F%.0f", fields[0], nx, ny, nz, feed)
		} else if hasXY {
			lines[i] = fmt.Sprintf("%s X%.3f Y%.3f F%.0f", fields[0], nx, ny, feed)
		} else {
			lines[i] = fmt.Sprintf("%s Z%.3f F%.0f", fields[0], nz, feed)
		}
		durations[i] = distance / float64(pieces) / feed * 60
	}
	return lines, durations, point{x, y}, z, nil
}

func splitArcMotionLine(command, line string, start point, startZ, x, y, z, feed, iOffset, jOffset float64, hasX, hasY, hasZ, hasI, hasJ bool, maxSeconds float64) ([]string, []float64, point, float64, error) {
	if !hasX || !hasY || !hasI || !hasJ || !finite(x) || !finite(y) || !finite(z) ||
		!finite(iOffset) || !finite(jOffset) || !finite(feed) || feed <= 0 ||
		!finite(maxSeconds) || maxSeconds <= 0 {
		return nil, nil, start, startZ, errors.New("invalid G-code arc motion")
	}
	center := point{start.x + iOffset, start.y + jOffset}
	radius := math.Hypot(start.x-center.x, start.y-center.y)
	endRadius := math.Hypot(x-center.x, y-center.y)
	if !finite(radius) || radius <= 1e-9 || math.Abs(radius-endRadius) > 0.01 {
		return nil, nil, start, startZ, errors.New("invalid G-code arc radius")
	}
	startAngle := math.Atan2(start.y-center.y, start.x-center.x)
	endAngle := math.Atan2(y-center.y, x-center.x)
	sweep := endAngle - startAngle
	if command == "G3" {
		if sweep <= 0 {
			sweep += 2 * math.Pi
		}
	} else if sweep >= 0 {
		sweep -= 2 * math.Pi
	}
	dz := 0.0
	if hasZ {
		dz = z - startZ
	}
	distance := math.Hypot(radius*math.Abs(sweep), dz)
	if !finite(distance) {
		return nil, nil, start, startZ, errors.New("invalid G-code arc length")
	}
	pieces := max(1, int(math.Ceil(distance/feed*60/maxSeconds)))
	lines, durations := make([]string, pieces), make([]float64, pieces)
	previous := start
	for i := range pieces {
		t := float64(i+1) / float64(pieces)
		angle := startAngle + sweep*t
		target := point{center.x + radius*math.Cos(angle), center.y + radius*math.Sin(angle)}
		targetZ := startZ + dz*t
		if i == pieces-1 {
			target = point{x, y}
			targetZ = z
		}
		target.x, target.y = math.Round(target.x*1000)/1000, math.Round(target.y*1000)/1000
		targetZ = math.Round(targetZ*1000) / 1000
		offsetI := math.Round((center.x-previous.x)*1000) / 1000
		offsetJ := math.Round((center.y-previous.y)*1000) / 1000
		if hasZ {
			lines[i] = fmt.Sprintf("%s X%.3f Y%.3f Z%.3f I%.3f J%.3f F%.0f", command, target.x, target.y, targetZ, offsetI, offsetJ, feed)
		} else {
			lines[i] = fmt.Sprintf("%s X%.3f Y%.3f I%.3f J%.3f F%.0f", command, target.x, target.y, offsetI, offsetJ, feed)
		}
		durations[i] = distance / float64(pieces) / feed * 60
		previous = target
	}
	if pieces == 1 {
		lines[0] = line
	}
	return lines, durations, point{x, y}, z, nil
}

func estimateSeconds(job plotJob) int {
	if len(job.Paths) == 0 || job.Config.DrawFeed <= 0 || job.Config.TravelFeed <= 0 || job.Config.ZFeed <= 0 {
		return 0
	}
	paths, err := drawingPaths(job)
	if err != nil {
		return 0
	}
	arcPaths, err := arcPathsForJob(job, paths)
	if err != nil {
		return 0
	}
	seconds := 0.0
	previous := point{job.Config.CurrentX, job.Config.CurrentY}
	for pathIndex, poly := range paths {
		if len(poly) < 2 {
			continue
		}
		seconds += math.Hypot(poly[0].x-previous.x, poly[0].y-previous.y) / job.Config.TravelFeed * 60
		safeZ := math.Max(job.Config.CurrentZ, job.Config.PenUpZ)
		seconds += 2 * (safeZ - job.Config.PenDownZ) / job.Config.ZFeed * 60
		var arcs []fittedArc
		if job.ArcFitting {
			arcs = arcPaths[pathIndex]
		}
		seconds += strokeLength(poly, arcs) / job.Config.DrawFeed * 60
		previous = poly[len(poly)-1]
	}
	seconds += finalPenLiftMM / job.Config.ZFeed * 60
	seconds += math.Hypot(plotHomeX-previous.x, plotHomeY-previous.y) / job.Config.TravelFeed * 60
	seconds += math.Abs(plotHomeZ-(job.Config.PenUpZ+finalPenLiftMM)) / job.Config.ZFeed * 60
	return int(math.Ceil(seconds))
}

func simplify(ctx context.Context, poly []point, tolerance float64) ([]point, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(poly) >= 4 && samePoint(poly[0], poly[len(poly)-1]) {
		farthest, distance := 1, 0.0
		for i := 1; i < len(poly)-1; i++ {
			if i&8191 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			if d := math.Hypot(poly[i].x-poly[0].x, poly[i].y-poly[0].y); d > distance {
				farthest, distance = i, d
			}
		}
		if distance > 0 {
			first, err := simplify(ctx, poly[:farthest+1], tolerance)
			if err != nil {
				return nil, err
			}
			second, err := simplify(ctx, poly[farthest:], tolerance)
			if err != nil {
				return nil, err
			}
			return append(first, second[1:]...), nil
		}
		return poly, nil
	}
	if len(poly) < 3 || tolerance <= 0 {
		return poly, nil
	}
	keep := make([]bool, len(poly))
	keep[0], keep[len(poly)-1] = true, true
	stack := [][2]int{{0, len(poly) - 1}}
	for len(stack) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		span := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		maxDist, index := tolerance, -1
		for i := span[0] + 1; i < span[1]; i++ {
			if i&8191 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			if d := distanceToSegment(poly[i], poly[span[0]], poly[span[1]]); d > maxDist {
				maxDist, index = d, i
			}
		}
		if index >= 0 {
			keep[index] = true
			stack = append(stack, [2]int{span[0], index}, [2]int{index, span[1]})
		}
	}
	out := make([]point, 0, len(poly))
	for i, p := range poly {
		if keep[i] {
			out = append(out, p)
		}
	}
	return out, nil
}

func distanceToSegment(p, a, b point) float64 {
	dx, dy := b.x-a.x, b.y-a.y
	if dx == 0 && dy == 0 {
		return math.Hypot(p.x-a.x, p.y-a.y)
	}
	t := ((p.x-a.x)*dx + (p.y-a.y)*dy) / (dx*dx + dy*dy)
	t = math.Max(0, math.Min(1, t))
	return math.Hypot(p.x-(a.x+t*dx), p.y-(a.y+t*dy))
}

type rect struct{ minX, minY, maxX, maxY float64 }

func clipSegment(a, b point, r rect) (point, point, float64, float64, bool) {
	dx, dy := b.x-a.x, b.y-a.y
	t0, t1 := 0.0, 1.0
	p := [4]float64{-dx, dx, -dy, dy}
	q := [4]float64{a.x - r.minX, r.maxX - a.x, a.y - r.minY, r.maxY - a.y}
	for i := range p {
		if p[i] == 0 {
			if q[i] < 0 {
				return point{}, point{}, 0, 0, false
			}
			continue
		}
		t := q[i] / p[i]
		if p[i] < 0 {
			if t > t1 {
				return point{}, point{}, 0, 0, false
			}
			if t > t0 {
				t0 = t
			}
		} else {
			if t < t0 {
				return point{}, point{}, 0, 0, false
			}
			if t < t1 {
				t1 = t
			}
		}
	}
	return point{a.x + t0*dx, a.y + t0*dy}, point{a.x + t1*dx, a.y + t1*dy}, t0, t1, t0 <= t1
}

func clipPolyline(ctx context.Context, poly []point, r rect) (inside, outside [][]point, err error) {
	var inCur, outCur []point
	flush := func(dst *[][]point, cur *[]point) {
		if len(*cur) > 1 {
			*dst = append(*dst, *cur)
		}
		*cur = nil
	}
	add := func(cur *[]point, dst *[][]point, a, b point) {
		if samePoint(a, b) {
			return
		}
		if len(*cur) == 0 {
			*cur = []point{a, b}
		} else if samePoint((*cur)[len(*cur)-1], a) {
			*cur = append(*cur, b)
		} else {
			flush(dst, cur)
			*cur = []point{a, b}
		}
	}
	for i := 1; i < len(poly); i++ {
		if i&8191 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
		}
		a, b := poly[i-1], poly[i]
		c0, c1, t0, t1, ok := clipSegment(a, b, r)
		if !ok {
			flush(&inside, &inCur)
			add(&outCur, &outside, a, b)
			continue
		}
		if t0 > 1e-9 {
			flush(&inside, &inCur)
			add(&outCur, &outside, a, c0)
			flush(&outside, &outCur)
		}
		add(&inCur, &inside, c0, c1)
		flush(&outside, &outCur)
		if t1 < 1-1e-9 {
			flush(&inside, &inCur)
			add(&outCur, &outside, c1, b)
			flush(&inside, &inCur)
		}
	}
	flush(&inside, &inCur)
	flush(&outside, &outCur)
	return inside, outside, nil
}

func strokeLength(poly []point, arcs []fittedArc) float64 {
	total, start := 0.0, 0
	for _, arc := range arcs {
		total += polylineLength(poly[start:arc.start+1]) + arc.radius*math.Abs(arc.sweep)
		start = arc.end
	}
	return total + polylineLength(poly[start:])
}

func polylineLength(poly []point) float64 {
	if len(poly) < 2 {
		return 0
	}
	total := 0.0
	for i := 1; i < len(poly); i++ {
		total += math.Hypot(poly[i].x-poly[i-1].x, poly[i].y-poly[i-1].y)
	}
	return total
}

func filterShortPaths(paths [][]point, minLenMM float64) [][]point {
	if minLenMM <= 0 || len(paths) == 0 {
		return paths
	}
	out := make([][]point, 0, len(paths))
	for _, p := range paths {
		if len(p) >= 2 && polylineLength(p) >= minLenMM {
			out = append(out, p)
		}
	}
	return out
}

// Both tangents must continue forward, including across any uninked gap.
func strokeContinues(prev, tail, target, next point) bool {
	aligned := func(ax, ay, bx, by float64) bool {
		dot := ax*bx + ay*by
		return dot > 0 && 2*dot*dot >= (ax*ax+ay*ay)*(bx*bx+by*by)
	}
	ax, ay := tail.x-prev.x, tail.y-prev.y
	bx, by := next.x-target.x, next.y-target.y
	if !aligned(ax, ay, bx, by) {
		return false
	}
	dx, dy := target.x-tail.x, target.y-tail.y
	return samePoint(tail, target) || aligned(ax, ay, dx, dy) && aligned(dx, dy, bx, by)
}

// assemblePolylines merges adjacent polyline endpoints within tolMM using a spatial grid.
func assemblePolylines(ctx context.Context, paths [][]point, tolMM float64) ([][]point, error) {
	if tolMM <= 0 || len(paths) < 2 {
		return paths, nil
	}
	type cellKey struct{ cx, cy int }
	type endpointRef struct {
		id  int
		end bool
	}
	cellSize := math.Max(0.05, tolMM)
	tolSq := tolMM * tolMM
	cellOf := func(p point) cellKey {
		return cellKey{int(math.Floor(p.x / cellSize)), int(math.Floor(p.y / cellSize))}
	}

	active := make(map[int][]point, len(paths))
	grid := make(map[cellKey][]endpointRef, len(paths)*2)
	addEndpoint := func(id int, end bool, p point) {
		k := cellOf(p)
		grid[k] = append(grid[k], endpointRef{id: id, end: end})
	}
	orderIDs := make([]int, 0, len(paths))
	for _, p := range paths {
		if len(p) < 2 {
			continue
		}
		id := len(orderIDs)
		active[id] = p
		orderIDs = append(orderIDs, id)
		if !samePoint(p[0], p[len(p)-1]) {
			addEndpoint(id, false, p[0])
			addEndpoint(id, true, p[len(p)-1])
		}
	}

	for _, id := range orderIDs {
		if id&255 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		for {
			poly, ok := active[id]
			if !ok || samePoint(poly[0], poly[len(poly)-1]) {
				break
			}
			tail := poly[len(poly)-1]
			c := cellOf(tail)
			bestID, bestEnd, bestD2 := -1, false, tolSq
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					for _, ref := range grid[cellKey{c.cx + dx, c.cy + dy}] {
						if ref.id == id {
							continue
						}
						other, exists := active[ref.id]
						if !exists {
							continue
						}
						if samePoint(other[0], other[len(other)-1]) {
							continue
						}
						target, next := other[0], other[1]
						if ref.end {
							target, next = other[len(other)-1], other[len(other)-2]
						}
						ddx, ddy := tail.x-target.x, tail.y-target.y
						if d2 := ddx*ddx + ddy*ddy; d2 <= bestD2 && strokeContinues(poly[len(poly)-2], tail, target, next) {
							bestID, bestEnd, bestD2 = ref.id, ref.end, d2
						}
					}
				}
			}
			if bestID < 0 {
				break
			}
			other := active[bestID]
			delete(active, bestID)
			if bestEnd {
				for i, j := 0, len(other)-1; i < j; i, j = i+1, j-1 {
					other[i], other[j] = other[j], other[i]
				}
			}
			merged := append(poly, other[1:]...)
			active[id] = merged
			addEndpoint(id, true, merged[len(merged)-1])
		}
	}

	out := make([][]point, 0, len(active))
	for _, id := range orderIDs {
		if poly, ok := active[id]; ok {
			out = append(out, poly)
		}
	}
	return out, nil
}

func orderPaths(ctx context.Context, paths [][]point, current point) ([][]point, []int, error) {
	return optimizeOrder(ctx, paths, pathIndices(paths), current, 0, nil)
}

func pathIndices(paths [][]point) []int {
	order := make([]int, 0, len(paths))
	for i, p := range paths {
		if len(p) >= 2 {
			order = append(order, i)
		}
	}
	return order
}

// Complement an index to reverse a stroke without touching the layer geometry
// until a complete itinerary wins. This also represents reversed path zero.
func strokeIndex(i int) int {
	if i < 0 {
		return ^i
	}
	return i
}

func strokeEnds(paths [][]point, i int) (point, point) {
	p := paths[strokeIndex(i)]
	if i < 0 {
		return p[len(p)-1], p[0]
	}
	return p[0], p[len(p)-1]
}

// Each region proxy has just one legal entry: reversing it would draw shadows first.
func orderEntries(ctx context.Context, paths [][]point, order []int, current point, reversible int) error {
	type cellKey struct{ cx, cy int }
	const cellSize, maxRing = 6.0, 10
	cellOf := func(p point) cellKey {
		return cellKey{int(math.Floor(p.x / cellSize)), int(math.Floor(p.y / cellSize))}
	}

	remaining := make(map[int]bool, len(order))
	grid := make(map[cellKey][]int)
	for k, idx := range order {
		if k&4095 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		i := strokeIndex(idx)
		remaining[i] = true
		if len(order) > 16 {
			a, b := strokeEnds(paths, i)
			ks := cellOf(a)
			grid[ks] = append(grid[ks], i)
			if i < reversible && a != b {
				ke := cellOf(b)
				grid[ke] = append(grid[ke], ^i)
			}
		}
	}

	for step := range order {
		if step&255 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		curCell := cellOf(current)
		best, bestD2 := 0, math.Inf(1)
		consider := func(i int) {
			pt, _ := strokeEnds(paths, i)
			dx, dy := pt.x-current.x, pt.y-current.y
			d2 := dx*dx + dy*dy
			if d2 < bestD2 || d2 == bestD2 && strokeIndex(i) < strokeIndex(best) {
				best, bestD2 = i, d2
			}
		}
		for r := 0; len(remaining) > 16 && r <= maxRing; r++ {
			for dx := -r; dx <= r; dx++ {
				for dy := -r; dy <= r; dy++ {
					if r > 0 && dx != -r && dx != r && dy != -r && dy != r {
						continue
					}
					for _, i := range grid[cellKey{curCell.cx + dx, curCell.cy + dy}] {
						if remaining[strokeIndex(i)] {
							consider(i)
						}
					}
				}
			}
			// Unvisited cells are at least r cell widths away.
			if bestD2 <= float64(r*r)*cellSize*cellSize {
				break
			}
		}
		if bestD2 > maxRing*maxRing*cellSize*cellSize {
			for i := range remaining {
				consider(i)
				if i < reversible {
					consider(^i)
				}
			}
		}
		delete(remaining, strokeIndex(best))
		order[step] = best
		_, current = strokeEnds(paths, best)
	}
	return nil
}

func samePoint(a, b point) bool { return math.Hypot(a.x-b.x, a.y-b.y) < 1e-7 }
func finite(v float64) bool     { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func segmentCount(ctx context.Context, paths [][]point) (int, error) {
	n := 0
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		n += len(p) - 1
	}
	return n, nil
}
func segmentCountWithArcs(ctx context.Context, paths [][]point, arcs [][]fittedArc) (int, error) {
	n, err := segmentCount(ctx, paths)
	if err != nil {
		return 0, err
	}
	for i, pathArcs := range arcs {
		if i&255 == 0 {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
		}
		for _, arc := range pathArcs {
			n -= arc.end - arc.start - 1
		}
	}
	return n, nil
}

func clonePaths(paths [][]point) [][]point {
	out := make([][]point, len(paths))
	for i := range paths {
		out[i] = append([]point(nil), paths[i]...)
	}
	return out
}
func cloneArcPaths(paths [][]fittedArc) [][]fittedArc {
	out := make([][]fittedArc, len(paths))
	for i := range paths {
		out[i] = append([]fittedArc(nil), paths[i]...)
	}
	return out
}
