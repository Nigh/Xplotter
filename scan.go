package main

import (
	"errors"
	"math"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	scanRadius = 5.0
	scanPitch  = 15.0
	scanHeight = 16.0 // 4 mm digits, 2 mm gap, 10 mm circle
)

type scanState struct {
	editorTab       *ui.Signal[int]
	scanning        *ui.Memo[bool]
	calibrationMode *ui.Signal[int]
	scanX, scanY    *ui.Signal[float64]
	scanDragging    bool
	scanGrab        point
	probeDrag       *probeDrag
}

const (
	drawLadder = iota
	readLadder
	verifyPressure
	adjustContact
	pressureLab
)

const adjustContactTitle = "换纸调高 · 点击选起点，拖动方框调整位置"

func (a *appState) adjustingContact() bool {
	return a.scanning != nil && a.scanning.Get() && a.calibrationMode.Get() == adjustContact
}

func (a *appState) testingSquare() bool {
	return a.adjustingContact() || a.inPressureLab()
}

func (a *appState) initScan(hasLevel bool) {
	a.editorTab = ui.NewSignal(0)
	a.scanning = ui.NewMemo(func() bool { return a.editorTab.Get() == 1 })
	mode := drawLadder
	if hasLevel {
		mode = readLadder
	}
	a.calibrationMode = ui.NewSignal(mode)
	a.scanX, a.scanY = ui.NewSignal(.5), ui.NewSignal(.5)
	ui.Watch(func() [2]int {
		if a.scanning.Get() {
			return [2]int{1, a.calibrationMode.Get()}
		}
		return [2]int{}
	}, func(now, prev [2]int) {
		if now[0] != 0 && prev[0] == 0 && a.lastLevel.Peek().W == 0 {
			a.calibrationZ.Set(a.penDownZ.Peek())
		}
		if now[0] != 0 && prev[0] == 0 {
			a.previousZoom, a.previousPanX, a.previousPanY = a.previewZoom.Peek(), a.previewPanX, a.previewPanY
			a.resetPreviewZoom()
		} else if now[0] == 0 && prev[0] != 0 {
			a.previewPanX, a.previewPanY = a.previousPanX, a.previousPanY
			a.previewZoom.Set(a.previousZoom)
		} else if now[1] != prev[1] && now[0] != 0 {
			a.resetPreviewZoom()
		}
		a.scanDragging = false
		a.probeDrag = nil
		// A scrap sheet is not proof that the artwork sheet is fixed, even
		// if the operator reset the measurement before leaving.
		if prev[0] != 0 && prev[1] == pressureLab && a.surfaceReady.Peek() {
			a.surfaceReady.Set(false)
			a.status.Set("请换回正式画纸，固定后确认纸笔就位。无需重新归零")
		}
		if a.contactZ != nil {
			a.invalidateContact()
			a.labContact.Set(-1)
			a.contactDraft.Set(a.centerContactZ.Peek())
		}
		a.levelDrag.box = levelMap{}
		if a.adjustingContact() {
			v := a.preview.Peek()
			if prev[0] != 0 {
				v = a.editGeometry
			}
			a.initProbeRow(v)
		}
		if now[0] != 0 && now[1] != adjustContact || prev[0] != 0 && prev[1] != adjustContact {
			a.penHeightsConfirmed.Set(false)
		}
		a.finalPreview.Set(false)
	})
}

func scanLimit(bounds rect) int {
	if bounds.maxY-bounds.minY < scanHeight {
		return 0
	}
	return int((bounds.maxX - bounds.minX + 5) / scanPitch)
}

// Fractions of the remaining space keep the whole frame on paper as N changes.
func scanFrame(bounds rect, n int, x, y float64) rect {
	w := float64(n)*scanPitch - 5
	left := bounds.minX + x*(bounds.maxX-bounds.minX-w)
	bottom := bounds.minY + y*(bounds.maxY-bounds.minY-scanHeight)
	return rect{left, bottom, left + w, bottom + scanHeight}
}

func scanControls(a *appState) {
	// The pen library keeps the artwork visible. Only an explicit scan replaces it.
	active := func() int {
		if a.inPressureLab() {
			return 2
		}
		return a.editorTab.Get()
	}
	menu := ui.NewSignal(active())
	ui.Watch(active, func(tab, _ int) { menu.Set(tab) })
	ui.Watch(menu.Get, func(tab, _ int) {
		if tab == active() {
			return
		}
		if tab == 1 && a.calibrationMode.Peek() == pressureLab {
			mode := drawLadder
			if a.lastLevel.Peek().W != 0 {
				mode = readLadder
			}
			a.calibrationMode.Set(mode)
		}
		a.editorTab.Set(tab)
	})
	tabs := ui.Tabs(menu, "图像处理", "画纸管理", "画笔管理")
	tabs.Choice(0).Disabled(func() bool { return a.busy.Get() || a.waitingForPen.Get() || a.inPressureLab() && a.sdActive.Get() })
	tabs.Choice(1).Disabled(a.calibrationLocked)
	tabs.Choice(2).Disabled(a.calibrationLocked)
}

func (a *appState) scanSnapshot() levelMap {
	if !a.scanning.Peek() || a.calibrationMode.Peek() != drawLadder {
		return levelMap{}
	}
	m, _ := a.scanRange()
	return m
}

func (a *appState) scanPreview(cfg plotConfig) (plotPreview, error) {
	switch a.calibrationMode.Get() {
	case readLadder, adjustContact:
		return plotPreview{Config: cfg}, nil
	case pressureLab:
		return a.labPreview(cfg)
	case verifyPressure:
		if msg := a.calibrationBlocker(); msg != "" {
			return plotPreview{}, errors.New(msg)
		}
		cfg.Pressure.Count = a.pressureLevels()
		return pressureScan(cfg, a.scanX.Get(), a.scanY.Get())
	default:
		m, msg := a.scanRange()
		if msg != "" {
			return plotPreview{}, errors.New(msg)
		}
		cfg.PenDownZ = m.BaseZ
		return levelPreview(cfg, m)
	}
}

// Single-stroke digits on a 2 × 4 mm grid, in machine coordinates.
var scanDigits = [...][]point{
	{{0, 0}, {0, 4}, {2, 4}, {2, 0}, {0, 0}},
	{{0, 3}, {1, 4}, {1, 0}},
	{{0, 4}, {2, 4}, {2, 2}, {0, 2}, {0, 0}, {2, 0}},
	{{0, 4}, {2, 4}, {1, 2}, {2, 2}, {2, 0}, {0, 0}},
	{{0, 4}, {0, 2}, {2, 2}, {2, 4}, {2, 0}},
	{{2, 4}, {0, 4}, {0, 2}, {2, 2}, {2, 0}, {0, 0}},
	{{2, 4}, {0, 4}, {0, 0}, {2, 0}, {2, 2}, {0, 2}},
	{{0, 4}, {2, 4}, {0, 0}},
	{{0, 2}, {0, 4}, {2, 4}, {2, 0}, {0, 0}, {0, 2}, {2, 2}},
	{{2, 2}, {0, 2}, {0, 4}, {2, 4}, {2, 0}, {0, 0}},
}

func pressureScan(cfg plotConfig, x, y float64) (plotPreview, error) {
	n := cfg.Pressure.Count
	if err := validateConfig(cfg); err != nil {
		return plotPreview{}, err
	}
	bounds, ok := plotBounds(cfg)
	if !ok || n < 1 || n > scanLimit(bounds) || !(x >= 0 && x <= 1 && y >= 0 && y <= 1) {
		return plotPreview{}, errors.New("验证图样超出绘制区，请调整位置")
	}
	if err := validateDrawingHeights(cfg); err != nil {
		return plotPreview{}, err
	}
	frame := scanFrame(bounds, n, x, y)
	v := plotPreview{Config: cfg}
	add := func(line []point, z float64, region int) {
		v.Paths = append(v.Paths, line)
		v.PathZ = append(v.PathZ, z)
		v.RegionIDs = append(v.RegionIDs, region)
		v.SegmentsBefore += len(line) - 1
		if region != 0 {
			v.HatchPaths = append(v.HatchPaths, line)
		} else {
			v.ContourPaths = append(v.ContourPaths, line)
		}
	}
	spacing := max(.5, cfg.PenWidth*1.5)
	rows := int((scanRadius - .5) / spacing)
	cy := frame.maxY - scanRadius
	for i := range n {
		cx := frame.minX + scanRadius + scanPitch*float64(i)
		z := cfg.pressureZ(i)
		circle := make([]point, 65)
		for j := range 64 {
			sin, cos := math.Sincos(float64(j) * math.Pi / 32)
			circle[j] = point{cx + scanRadius*cos, cy + scanRadius*sin}
		}
		circle[64] = circle[0]
		add(circle, z, 0)
		for row := rows; row >= -rows; row-- {
			dy := float64(row) * spacing
			dx := math.Sqrt(scanRadius*scanRadius - dy*dy)
			if row%2 != 0 {
				dx = -dx
			}
			// Rotate each chord and its row offset together to keep spacing uniform.
			u, v := (dx+dy)/math.Sqrt2, (dx-dy)/math.Sqrt2
			add([]point{{cx - u, cy - v}, {cx + v, cy + u}}, z, i+1)
		}
		// The strongest pressure in the sweep keeps numbers legible even
		// when the corresponding test circle does not reach the paper.
		label := strconv.Itoa(n - i)
		left := cx - float64(3*len(label)-1)/2
		for j, digit := range label {
			glyph := scanDigits[digit-'0']
			line := make([]point, len(glyph))
			for k, p := range glyph {
				line[k] = point{left + float64(3*j) + p.x, frame.minY + p.y}
			}
			add(line, cfg.PenDownZ, 0)
		}
	}
	v.SegmentsAfter = v.SegmentsBefore
	// Preserve calibration geometry even when automatic arc fitting is enabled.
	v.ArcPaths = make([][]fittedArc, len(v.Paths))
	return v, nil
}

const probeSideMM = 5

func probeRectangle(p point, bounds rect) ([5]point, error) {
	x, y := p.x+probeSideMM, p.y+probeSideMM
	if x > bounds.maxX {
		x = p.x - probeSideMM
	}
	if y > bounds.maxY {
		y = p.y - probeSideMM
	}
	box := [5]point{p, {x, p.y}, {x, y}, {p.x, y}, p}
	for _, q := range box {
		if !pointInRect(bounds, q) {
			return [5]point{}, errors.New("试画正方形超出绘制区，请重新选点")
		}
	}
	return box, nil
}

func (a *appState) probePoint() point {
	if a.rowCount() > 1 {
		return rowPoint(a.rowOrigin(), a.probeGap.Get(), max(0, a.probeSlot.Get()))
	}
	return a.rowOrigin()
}

func (a *appState) probeBox() ([5]point, error) {
	bounds, _ := plotBounds(defaultPlotConfig())
	return probeRectangle(a.probePoint(), bounds)
}

func (a *appState) drawScanFrame(p *ui.Painter, bed previewBedLayout) {
	if a.testingSquare() {
		a.drawProbeRow(p, bed)
		return
	}
	if a.calibrationMode.Peek() != verifyPressure {
		a.drawLevelFrame(p, bed)
		return
	}
	bounds, _ := plotBounds(defaultPlotConfig())
	frame := scanFrame(bounds, a.pressureLevels(), a.scanX.Peek(), a.scanY.Peek())
	corner := previewPoint(point{frame.minX, frame.maxY}, bed.x, bed.y, bed.scale, bed.size)
	box := ui.Rect{X: corner[0], Y: corner[1], W: float32(frame.maxX-frame.minX) * bed.scale, H: scanHeight * bed.scale}
	p.Border(box, s.Hex("#267cad"), 1.5, 0)
}

func (a *appState) handleScanPointer(ev ui.PointerEvent) {
	mode := a.calibrationMode.Peek()
	if mode == drawLadder {
		a.handleLevelPointer(ev)
		return
	}
	cfg := defaultPlotConfig()
	bed := a.previewBed(a.canvas.Bounds(), cfg.BedSize)
	if bed.scale <= 0 || a.calibrationLocked() {
		a.scanDragging = false
		a.probeDrag = nil
		return
	}
	bounds, _ := plotBounds(cfg)
	pos := point{float64((ev.Window.X - bed.x) / bed.scale), float64(bed.size - (ev.Window.Y-bed.y)/bed.scale)}
	if mode == adjustContact || mode == pressureLab {
		if mode == pressureLab && a.labContact.Peek() >= 0 {
			a.probeDrag = nil
			if ev.Kind == ui.PointerPress && ev.Button == 0 {
				a.pickSample(pos)
			}
			return
		}
		a.handleProbePointer(ev, pos, bounds, float64(bed.scale))
		return
	}
	frame := scanFrame(bounds, a.pressureLevels(), a.scanX.Peek(), a.scanY.Peek())
	switch ev.Kind {
	case ui.PointerPress:
		a.scanDragging = ev.Button == 0 && pointInRect(frame, pos)
		if a.scanDragging {
			a.scanGrab = point{pos.x - frame.minX, pos.y - frame.minY}
		}
	case ui.PointerMove:
		if a.scanDragging {
			freeX := bounds.maxX - bounds.minX - (frame.maxX - frame.minX)
			freeY := bounds.maxY - bounds.minY - scanHeight
			if freeX > 0 {
				a.scanX.Set(max(0, min(1, (pos.x-a.scanGrab.x-bounds.minX)/freeX)))
			}
			if freeY > 0 {
				a.scanY.Set(max(0, min(1, (pos.y-a.scanGrab.y-bounds.minY)/freeY)))
			}
		}
	case ui.PointerRelease, ui.PointerCancel:
		a.scanDragging = false
	}
}
