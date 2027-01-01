package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"math"
	"slices"
	"strconv"
	"strings"
)

var (
	ErrNoPaths       = errors.New("no drawable paths")
	ErrOutOfBounds   = errors.New("paths exceed safe drawing area")
	ErrUnapprovedCut = errors.New("clipped paths require confirmation")
	errPenAssignment = errors.New("画笔分配与路径不一致")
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
	modeAnimeFlow       traceMode = "anime-gradient-hatch"
	modeAnimeXDoG       traceMode = "anime-xdog"
	modeAnimeSkeleton   traceMode = "anime-skeleton"
	modeRealisticSketch traceMode = "realistic-sketch"
)

type traceOptions struct {
	OriginalResolution         bool
	Adaptive                   bool
	HSL                        *hslPalette // nil: monochrome; empty: contours only.
	Pressure                   pressureTones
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
	HatchMaxSpacingMM          float64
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
	inks                        *inkMapping
	reference                   bool // PathZ encodes shared tones, not a mounted pen's Z.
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
	Pressure                    pressureProfile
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
		Pressure:    pressureProfile{pressureTones: pressureTones{Count: 1}},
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

const (
	outlineExtraZ     = 10.0
	defaultLiftOffset = .5
	minLiftOffset     = .1
	maxLiftOffset     = 256 - finalPenLiftMM
)

func validPenHeights(penDownZ, penUpZ, bedSize float64) bool {
	if !inSettingsRange(penDownZ, 0, bedSize) || !inSettingsRange(penUpZ, 0, bedSize) || !finite(bedSize) {
		return false
	}
	gap := penUpZ - penDownZ
	if gap+1e-10 < minLiftOffset {
		return false
	}
	// Generated lifts already lie on the command grid. Only a fractional
	// lift near the limit can round against the drop and lose a micron.
	return gap >= minLiftOffset+.001 || math.Round(penUpZ*1000)/1000 == penUpZ ||
		commandZ(penUpZ)+1e-10 >= commandZ(penDownZ)+minLiftOffset
}

func outlineClearance(currentZ, penUpZ, bedSize float64) (float64, error) {
	if !finite(currentZ) || !finite(penUpZ) || !finite(bedSize) ||
		currentZ < 0 || currentZ > bedSize || penUpZ < 0 || penUpZ+outlineExtraZ > bedSize {
		return 0, errors.New("outline clearance exceeds printer Z range")
	}
	return penUpZ + outlineExtraZ, nil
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
	geometry            *plotGeometry
	orderDirty          bool
	RegionIDs           []int
	PenIndices          []int     // aligned with Paths; nil uses the default pen
	Paths               [][]point // ordered printer positions used by drawing and travel preview
	PathZ               []float64 // absolute pen-down Z in output order; nil uses PenDownZ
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

func (v plotPreview) penIndex(i int) int {
	if v.PenIndices == nil {
		return 0
	}
	return v.PenIndices[i]
}

type plotJob struct {
	Paths      [][]point // nozzle positions in machine millimetres
	PenIndices []int
	PathZ      []float64
	ArcPaths   [][]fittedArc
	Config     plotConfig
	ArcFitting bool
	Level      *levelMap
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
	return prepareRegions(ctx, localPaths, contourCount, cfg, nil, nil, false)
}

func prepareRegions(ctx context.Context, localPaths [][]point, contourCount int, cfg plotConfig, ids []int, levels []uint8, byRegion bool) (plotPreview, error) {
	part := plotComponent{
		trace: &traceResult{Paths: localPaths, ContourCount: contourCount, ids: ids, levels: levels},
		frame: artworkLayer{x: cfg.ImageX, y: cfg.ImageY, w: cfg.ImageWidth, h: cfg.ImageHeight},
	}
	return prepareComponents(ctx, []plotComponent{part}, cfg, byRegion, plotPreview{})
}

func newPlotJob(preview plotPreview, approveClipped bool) (plotJob, error) {
	if len(preview.Paths) == 0 {
		return plotJob{}, ErrNoPaths
	}
	if preview.OutSegments > 0 && !approveClipped {
		return plotJob{}, ErrUnapprovedCut
	}
	var err error
	preview, err = preview.ordered(context.Background())
	if err != nil {
		return plotJob{}, err
	}
	job := plotJob{
		Config: preview.Config, Paths: preview.Paths, PenIndices: preview.PenIndices,
		PathZ: preview.PathZ, ArcPaths: preview.ArcPaths, ArcFitting: true,
	}
	if err := validateJob(job); err != nil {
		return plotJob{}, err
	}
	if m := job.Config.inks; m != nil {
		for _, color := range m.colors {
			if p, ok := m.profiles[color.Hex]; ok {
				if err := p.validate(); err != nil {
					return plotJob{}, fmt.Errorf("%s：%w", color.Name, err)
				}
			}
		}
	}
	job.Paths = clonePaths(job.Paths)
	job.PenIndices = slices.Clone(job.PenIndices)
	job.PathZ = slices.Clone(job.PathZ)
	job.ArcPaths = cloneArcPaths(job.ArcPaths)
	if m := job.Config.inks; m != nil {
		// Keep the physical pens, not the editor's assignment rules.
		job.Config.inks = m.frozen()
	}
	return job, nil
}

func (job plotJob) colorBatchCount() (int, error) {
	if job.PenIndices == nil {
		return 1, nil
	}
	m := job.Config.inks
	if m == nil || len(job.PenIndices) != len(job.Paths) {
		return 0, errPenAssignment
	}
	count, last := 0, -1
	for _, pen := range job.PenIndices {
		if pen < 0 || pen >= len(m.colors) || pen < last {
			return 0, errPenAssignment
		}
		if pen != last {
			count++
			last = pen
		}
	}
	return count, nil
}

// Each batch shares only its range of the frozen job. No placement or
// ordering runs again after the operator changes pens.
func (job plotJob) colorBatches() ([]plotJob, error) {
	n := len(job.Paths)
	if n == 0 {
		return nil, ErrNoPaths
	}
	count, err := job.colorBatchCount()
	if err != nil {
		return nil, err
	}
	if err := validatePathZ(job.Config, job.PathZ, n); err != nil {
		return nil, err
	}
	if job.ArcPaths != nil && len(job.ArcPaths) != n {
		return nil, errors.New("圆弧与路径数量不一致")
	}
	out := make([]plotJob, count)
	start := 0
	for i := range out {
		end := n
		if i+1 < count {
			end = start + 1
			for job.PenIndices[end] == job.PenIndices[start] {
				end++
			}
		}
		b := job
		b.Paths = job.Paths[start:end:end]
		if job.PenIndices != nil {
			b.PenIndices = job.PenIndices[start:end:end]
		}
		if job.ArcPaths != nil {
			b.ArcPaths = job.ArcPaths[start:end:end]
		}
		if job.PathZ != nil {
			b.PathZ = job.PathZ[start:end:end]
		}
		if i != 0 {
			b.Config.CurrentX, b.Config.CurrentY, b.Config.CurrentZ = plotHomeX, plotHomeY, plotHomeZ
		}
		out[i], start = b, end
	}
	return out, nil
}

func validateConfig(c plotConfig) error {
	if c.inks != nil && len(c.inks.colors) == 0 {
		return errPenAssignment
	}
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
	return c.Pressure.validate(c.PenDownZ, c.BedSize)
}

func validateDrawingHeights(c plotConfig) error {
	if err := c.checkPressure(); err != nil {
		return err
	}
	if c.PenUpZ+finalPenLiftMM > c.BedSize {
		return errors.New("抬笔 Z 上方不足 20 mm")
	}
	if plotHomeZ < c.pressureZ(c.Pressure.Count-1) {
		return errors.New("自动归位 Z90 低于落笔高度")
	}
	return nil
}

func validatePathZ(c plotConfig, pathZ []float64, count int) error {
	if pathZ != nil && len(pathZ) != count {
		return errors.New("落笔高度与路径数量不一致")
	}
	for _, z := range pathZ {
		if !validPenHeights(z, c.PenUpZ, c.BedSize) || z > plotHomeZ {
			return errors.New("落笔 Z 须在 0 至 90 mm 之间，且低于抬笔 Z 至少 0.1 mm")
		}
	}
	return nil
}

func (job plotJob) downZ(index int) float64 {
	if job.PathZ != nil {
		return job.PathZ[index]
	}
	return job.Config.PenDownZ
}

func (job *plotJob) levelHome() float64 {
	if job.Level == nil {
		return 0
	}
	return job.Level.height(point{plotHomeX, plotHomeY})
}

type levelMove struct {
	point
	z, sweep, radius float64
	offset           point
}

// Preflight, output and timing share the same compensated endpoints.
func (job *plotJob) leveledPath(index int, home float64) iter.Seq[levelMove] {
	const maxArcMM = 30.0
	base := job.downZ(index)
	poly := job.Paths[index]
	var arcs []fittedArc
	if job.ArcFitting && index < len(job.ArcPaths) {
		arcs = job.ArcPaths[index]
	}
	return func(yield func(levelMove) bool) {
		height := func(p point) float64 { return base + (job.Level.height(p) - home) }
		if !yield(levelMove{point: poly[0], z: height(poly[0])}) {
			return
		}
		next := 0
		for i := 0; i+1 < len(poly); {
			start := poly[i]
			if next < len(arcs) && arcs[next].start == i {
				arc := arcs[next]
				next++
				steps := int(math.Ceil(arc.radius * math.Abs(arc.sweep) / maxArcMM))
				sweep := arc.sweep / float64(steps)
				angle := math.Atan2(start.y-arc.center.y, start.x-arc.center.x)
				for k := 1; k <= steps; k++ {
					p := poly[arc.end]
					if k < steps {
						s, c := math.Sincos(angle + float64(k)*sweep)
						p = point{arc.center.x + arc.radius*c, arc.center.y + arc.radius*s}
					}
					offset := point{arc.center.x - start.x, arc.center.y - start.y}
					if !yield(levelMove{p, height(p), sweep, arc.radius, offset}) {
						return
					}
					start = p
				}
				i = arc.end
				continue
			}
			i++
			end := poly[i]
			dx, dy := end.x-start.x, end.y-start.y
			steps := int(math.Ceil(math.Hypot(dx, dy) / 2))
			for k := 1; k < steps; k++ {
				t := float64(k) / float64(steps)
				p := point{start.x + t*dx, start.y + t*dy}
				if !yield(levelMove{point: p, z: height(p)}) {
					return
				}
			}
			if !yield(levelMove{point: end, z: height(end)}) {
				return
			}
		}
	}
}

func validateJob(job plotJob) error {
	if err := validateConfig(job.Config); err != nil {
		return err
	}
	if err := validateDrawingHeights(job.Config); err != nil {
		return err
	}
	if _, err := job.colorBatchCount(); err != nil {
		return err
	}
	if err := validatePathZ(job.Config, job.PathZ, len(job.Paths)); err != nil {
		return err
	}
	if job.Level != nil && !job.Level.valid() {
		return errors.New("绘图调平数据无效，请重新校准或清除")
	}
	home := job.levelHome()
	for i, poly := range job.Paths {
		if len(poly) < 2 {
			return ErrNoPaths
		}
		for _, p := range poly {
			if !finite(p.x) || !finite(p.y) || p.x < 0 || p.y < 0 || p.x > job.Config.BedSize || p.y > job.Config.BedSize {
				return ErrOutOfBounds
			}
		}
		if job.Level != nil {
			for p := range job.leveledPath(i, home) {
				z := p.z
				if !validPenHeights(z, job.Config.PenUpZ, job.Config.BedSize) || z > plotHomeZ {
					return fmt.Errorf("调平后 X%.3f Y%.3f 处落笔 Z%.3f 超出安全范围（0 至 90 mm，且低于抬笔 Z 至少 0.1 mm）", p.x, p.y, z)
				}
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

func arcPathsForJob(job plotJob) ([][]fittedArc, error) {
	if !job.ArcFitting {
		return nil, nil
	}
	if len(job.ArcPaths) == len(job.Paths) {
		return job.ArcPaths, nil
	}
	bounds, boundsValid := plotBounds(job.Config)
	return fitArcPaths(context.Background(), job.Paths, job.Config.ArcTolerance, bounds, boundsValid)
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
	if !boundsValid {
		return nil, nil
	}
	return fitBoundedArcs(ctx, poly, tolerance, bounds, nil)
}

func fitBoundedArcs(ctx context.Context, poly []point, tolerance float64, bounds rect, limited *bool) ([]fittedArc, error) {
	if len(poly) < 4 || tolerance <= 0 {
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
		arc, ok, err := fitArcAt(ctx, poly, start, tolerance, maxRadius, bounds, limited)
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

func fitArcAt(ctx context.Context, poly []point, start int, tolerance, maxRadius float64, bounds rect, limited *bool) (fittedArc, bool, error) {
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
		if !ok && arc.radius != 0 && limited != nil {
			// A previously rejected bulge might become legal after translation.
			*limited = true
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
	// At %.3f identical XY endpoints can command a full circle. Keep
	// sub-grid chords linear, even after translation of cached geometry.
	if math.Abs(a.x-b.x) <= .001 && math.Abs(a.y-b.y) <= .001 {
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
	// I and J must not both round to zero. Otherwise rounding XY and
	// IJ can change the radius mismatch by at most 4*sqrt(2)*.0005 mm,
	// below the packetizer's .01 mm limit.
	if !finite(radius) || radius > maxRadius || (math.Abs(a.x-center.x) <= .0005 && math.Abs(a.y-center.y) <= .0005) {
		return fittedArc{}, false, nil
	}

	inner, outer := max(0, radius-tolerance), radius+tolerance
	inner2, outer2 := inner*inner, outer*outer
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
		if x*x+y*y > outer2 || segmentDistanceSquared(center, previous, p) < inner2 {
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

func (r *rect) include(p point) {
	r.minX, r.minY = min(r.minX, p.x), min(r.minY, p.y)
	r.maxX, r.maxY = max(r.maxX, p.x), max(r.maxY, p.y)
}

func (r *rect) includeArc(arc fittedArc) {
	r.include(arc.startPoint)
	r.include(arc.endPoint)
	startAngle := math.Atan2(arc.startPoint.y-arc.center.y, arc.startPoint.x-arc.center.x)
	for _, angle := range [...]float64{0, math.Pi / 2, math.Pi, 3 * math.Pi / 2} {
		if angleOnArc(angle, startAngle, arc.sweep) {
			r.include(point{arc.center.x + arc.radius*math.Cos(angle), arc.center.y + arc.radius*math.Sin(angle)})
		}
	}
}

func arcWithinBounds(arc fittedArc, bounds rect) bool {
	r := rect{arc.startPoint.x, arc.startPoint.y, arc.startPoint.x, arc.startPoint.y}
	r.includeArc(arc)
	return pointInRect(bounds, point{r.minX, r.minY}) && pointInRect(bounds, point{r.maxX, r.maxY})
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

func writeGCode(w io.Writer, job plotJob) error {
	if job.Config.reference {
		return errors.New("请先确认当前画笔的接触 Z")
	}
	arcs, err := arcPathsForJob(job)
	if err != nil {
		return err
	}
	job.ArcPaths = arcs
	if err := validateJob(job); err != nil {
		return err
	}
	c := job.Config
	finalZ := c.PenUpZ + finalPenLiftMM
	lines := []string{"; Xplotter pen plot", "M104 S0", "M140 S0", "M106 S0", "M17", "G90"}
	initialSafeZ := math.Max(c.CurrentZ, c.PenUpZ)
	for _, cmd := range lines {
		if _, err := fmt.Fprintln(w, cmd); err != nil {
			return err
		}
	}
	home := job.levelHome()
	for i, poly := range job.Paths {
		travelZ := c.PenUpZ
		if i == 0 {
			travelZ = initialSafeZ
		}
		first := poly[0]
		if _, err := fmt.Fprintf(w, "G0 Z%.3f F%.0f\nG0 X%.3f Y%.3f F%.0f\n", travelZ, c.ZFeed, first.x, first.y, c.TravelFeed); err != nil {
			return err
		}
		if err := job.writeStroke(w, i, home); err != nil {
			return err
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

func (job *plotJob) writeStroke(w io.Writer, index int, home float64) error {
	c := &job.Config
	if job.Level != nil {
		first := true
		for p := range job.leveledPath(index, home) {
			z := p.z
			var err error
			if first {
				_, err = fmt.Fprintf(w, "G1 Z%.3f F%.0f\n", z, c.ZFeed)
				first = false
			} else if p.sweep != 0 {
				cmd := "G3"
				if p.sweep < 0 {
					cmd = "G2"
				}
				_, err = fmt.Fprintf(w, "%s X%.3f Y%.3f Z%.3f I%.3f J%.3f F%.0f\n", cmd, p.x, p.y, z, p.offset.x, p.offset.y, c.DrawFeed)
			} else {
				_, err = fmt.Fprintf(w, "G1 X%.3f Y%.3f Z%.3f F%.0f\n", p.x, p.y, z, c.DrawFeed)
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	if _, err := fmt.Fprintf(w, "G1 Z%.3f F%.0f\n", job.downZ(index), c.ZFeed); err != nil {
		return err
	}
	poly := job.Paths[index]
	var arcs []fittedArc
	if job.ArcPaths != nil {
		arcs = job.ArcPaths[index]
	}
	for i := 0; i+1 < len(poly); {
		if len(arcs) > 0 && arcs[0].start == i {
			arc := arcs[0]
			command := "G3"
			if arc.sweep < 0 {
				command = "G2"
			}
			end := poly[arc.end]
			if _, err := fmt.Fprintf(w, "%s X%.3f Y%.3f I%.3f J%.3f F%.0f\n",
				command, end.x, end.y, arc.center.x-poly[i].x, arc.center.y-poly[i].y, c.DrawFeed); err != nil {
				return err
			}
			i = arc.end
			arcs = arcs[1:]
			continue
		}
		p := poly[i+1]
		if _, err := fmt.Fprintf(w, "G1 X%.3f Y%.3f F%.0f\n", p.x, p.y, c.DrawFeed); err != nil {
			return err
		}
		i++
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
	if err := validatePathZ(job.Config, job.PathZ, len(job.Paths)); err != nil {
		return 0
	}
	if job.Level != nil && !job.Level.valid() {
		return 0
	}
	home := job.levelHome()
	arcPaths, err := arcPathsForJob(job)
	if err != nil {
		return 0
	}
	job.ArcPaths = arcPaths
	// Only the initial approach uses the higher of current and pen-up Z.
	seconds := math.Abs(job.Config.CurrentZ-job.Config.PenUpZ) / job.Config.ZFeed * 60
	previous := point{job.Config.CurrentX, job.Config.CurrentY}
	for pathIndex, poly := range job.Paths {
		if len(poly) < 2 {
			continue
		}
		seconds += math.Hypot(poly[0].x-previous.x, poly[0].y-previous.y) / job.Config.TravelFeed * 60
		if job.Level != nil {
			first := true
			var prev point
			var prevZ float64
			for p := range job.leveledPath(pathIndex, home) {
				z := p.z
				if first {
					seconds += (job.Config.PenUpZ - z) / job.Config.ZFeed * 60
					first = false
				} else {
					length := p.radius * math.Abs(p.sweep)
					if p.sweep == 0 {
						length = math.Hypot(p.x-prev.x, p.y-prev.y)
					}
					seconds += math.Hypot(length, z-prevZ) / job.Config.DrawFeed * 60
				}
				prev, prevZ = p.point, z
			}
			seconds += (job.Config.PenUpZ - prevZ) / job.Config.ZFeed * 60
		} else {
			seconds += 2 * (job.Config.PenUpZ - job.downZ(pathIndex)) / job.Config.ZFeed * 60
			var arcs []fittedArc
			if arcPaths != nil {
				arcs = arcPaths[pathIndex]
			}
			seconds += strokeLength(poly, arcs) / job.Config.DrawFeed * 60
		}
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
	if len(poly) < 3 || tolerance <= 0 {
		return poly, nil
	}
	keep := make([]bool, len(poly))
	keep[0], keep[len(poly)-1] = true, true
	stack := [][2]int{{0, len(poly) - 1}}
	if len(poly) >= 4 && samePoint(poly[0], poly[len(poly)-1]) {
		farthest, distance := 1, 0.0
		for i := 1; i < len(poly)-1; i++ {
			if i&8191 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			dx, dy := poly[i].x-poly[0].x, poly[i].y-poly[0].y
			if d := dx*dx + dy*dy; d > distance {
				farthest, distance = i, d
			}
		}
		if distance == 0 {
			return poly, nil
		}
		keep[farthest] = true
		stack[0][1] = farthest
		stack = append(stack, [2]int{farthest, len(poly) - 1})
	}
	for len(stack) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		span := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		maxDist, index := tolerance*tolerance, -1
		a, b := poly[span[0]], poly[span[1]]
		dx, dy := b.x-a.x, b.y-a.y
		length2 := dx*dx + dy*dy
		for i := span[0] + 1; i < span[1]; i++ {
			if i&8191 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			if d := projectedDistanceSquared(poly[i], a, dx, dy, length2); d > maxDist {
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

func segmentDistanceSquared(p, a, b point) float64 {
	dx, dy := b.x-a.x, b.y-a.y
	return projectedDistanceSquared(p, a, dx, dy, dx*dx+dy*dy)
}

func projectedDistanceSquared(p, a point, dx, dy, length2 float64) float64 {
	x, y := p.x-a.x, p.y-a.y
	if dot := x*dx + y*dy; dot > 0 {
		t := min(1, dot/length2)
		x, y = x-t*dx, y-t*dy
	}
	return x*x + y*y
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

func reachesLength(poly []point, minimum float64) bool {
	length := 0.0
	for i := 1; i < len(poly) && length < minimum; i++ {
		length += math.Hypot(poly[i].x-poly[i-1].x, poly[i].y-poly[i-1].y)
	}
	return length >= minimum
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
func assemblePolylines(ctx context.Context, paths [][]point, tolMM float64, canJoin func(point, point) bool) ([][]point, error) {
	if tolMM <= 0 || len(paths) == 0 || len(paths) < 2 && canJoin == nil {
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

	active := make([][]point, 0, len(paths))
	grid := make(map[cellKey][]endpointRef, len(paths)*2)
	addEndpoint := func(id int, end bool, p point) {
		k := cellOf(p)
		grid[k] = append(grid[k], endpointRef{id: id, end: end})
	}
	removeEndpoint := func(id int, end bool, p point) {
		k := cellOf(p)
		refs := grid[k]
		if i := slices.Index(refs, endpointRef{id, end}); i >= 0 {
			grid[k] = slices.Delete(refs, i, i+1)
		}
	}
	for _, p := range paths {
		if len(p) < 2 {
			continue
		}
		id := len(active)
		active = append(active, p)
		if !samePoint(p[0], p[len(p)-1]) {
			addEndpoint(id, false, p[0])
			addEndpoint(id, true, p[len(p)-1])
		}
	}

	// The first pixel of a diagonal stair is not its tangent. Look a few
	// samples into the stroke, without moving either endpoint.
	neighbor := func(line []point, end bool) point {
		n := 1
		if canJoin != nil {
			n = min(3, len(line)-1)
		}
		if end {
			return line[len(line)-1-n]
		}
		return line[n]
	}
	for id := range active {
		if id&255 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		front := false
		for {
			poly := active[id]
			if poly == nil || samePoint(poly[0], poly[len(poly)-1]) {
				break
			}
			tail := poly[len(poly)-1]
			if front {
				tail = poly[0]
			}
			prev := neighbor(poly, !front)
			c := cellOf(tail)
			bestID, bestEnd, bestD2 := -1, false, tolSq
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					for _, ref := range grid[cellKey{c.cx + dx, c.cy + dy}] {
						if ref.id == id && (canJoin == nil || ref.end != front || len(poly) < 5) {
							continue
						}
						other := active[ref.id]
						if samePoint(other[0], other[len(other)-1]) {
							continue
						}
						target := other[0]
						if ref.end {
							target = other[len(other)-1]
						}
						ddx, ddy := tail.x-target.x, tail.y-target.y
						if d2 := ddx*ddx + ddy*ddy; d2 <= bestD2 && strokeContinues(prev, tail, target, neighbor(other, ref.end)) && (canJoin == nil || canJoin(tail, target)) {
							bestID, bestEnd, bestD2 = ref.id, ref.end, d2
						}
					}
				}
			}
			if bestID < 0 {
				if !front && canJoin != nil {
					front = true
					continue
				}
				break
			}
			if bestID == id {
				removeEndpoint(id, false, poly[0])
				removeEndpoint(id, true, poly[len(poly)-1])
				active[id] = append(poly, poly[0])
				break
			}
			other := active[bestID]
			removeEndpoint(id, !front, tail)
			if front {
				removeEndpoint(id, true, poly[len(poly)-1])
				slices.Reverse(poly)
				addEndpoint(id, false, poly[0])
				front = false
			}
			removeEndpoint(bestID, false, other[0])
			removeEndpoint(bestID, true, other[len(other)-1])
			active[bestID] = nil
			if bestEnd {
				slices.Reverse(other)
			}
			if canJoin != nil && !samePoint(tail, other[0]) {
				// Keep both color samples for integration across the repaired gap.
				poly = append(poly, other[0])
			}
			merged := append(poly, other[1:]...)
			active[id] = merged
			addEndpoint(id, true, merged[len(merged)-1])
		}
	}

	return slices.DeleteFunc(active, func(poly []point) bool { return poly == nil }), nil
}

func orderPaths(ctx context.Context, paths [][]point, current point) ([]int, error) {
	return optimizeOrder(ctx, paths, pathIndices(paths), current, 0, nil, nil)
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

	// Grid entries reference slots in this run, not global path IDs.
	remaining := make([]int, len(order))
	grid := make(map[cellKey][]int)
	for k, idx := range order {
		if k&4095 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		i := strokeIndex(idx)
		remaining[k] = i
		if len(order) > 16 {
			a, b := strokeEnds(paths, i)
			ks := cellOf(a)
			grid[ks] = append(grid[ks], k)
			if i < reversible && a != b {
				ke := cellOf(b)
				grid[ke] = append(grid[ke], ^k)
			}
		}
	}

	for step := range order {
		if step&255 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		curCell := cellOf(current)
		best, slot, bestD2 := 0, 0, math.Inf(1)
		consider := func(k int) {
			i := remaining[strokeIndex(k)]
			if i < 0 {
				return
			}
			if k < 0 {
				i = ^i
			}
			pt, _ := strokeEnds(paths, i)
			dx, dy := pt.x-current.x, pt.y-current.y
			d2 := dx*dx + dy*dy
			if d2 < bestD2 || d2 == bestD2 && strokeIndex(i) < strokeIndex(best) {
				best, slot, bestD2 = i, strokeIndex(k), d2
			}
		}
		for r := 0; len(order)-step > 16 && r <= maxRing; r++ {
			for dx := -r; dx <= r; dx++ {
				for dy := -r; dy <= r; dy++ {
					if r > 0 && dx != -r && dx != r && dy != -r && dy != r {
						continue
					}
					for _, k := range grid[cellKey{curCell.cx + dx, curCell.cy + dy}] {
						consider(k)
					}
				}
			}
			// Unvisited cells are at least r cell widths away.
			if bestD2 <= float64(r*r)*cellSize*cellSize {
				break
			}
		}
		if bestD2 > maxRing*maxRing*cellSize*cellSize {
			for k, i := range remaining {
				if i < 0 {
					continue
				}
				consider(k)
				if i < reversible {
					consider(^k)
				}
			}
		}
		remaining[slot] = -1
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
	if paths == nil {
		return nil
	}
	out := make([][]fittedArc, len(paths))
	for i := range paths {
		out[i] = append([]fittedArc(nil), paths[i]...)
	}
	return out
}
