package main

import (
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

const maxLabLines = 20

type pressureStrip struct {
	Step    float64 `json:"step"`
	Spacing float64 `json:"spacing"`
	Lines   float64 `json:"lines"`
}

func (p pressureStrip) stepTicks() int { return int(math.Round(p.Step / depthTick)) }

func (p pressureStrip) validate() error {
	if !inSettingsRange(p.Step, depthTick, .1) || math.Abs(p.Step-float64(p.stepTicks())*depthTick) > 1e-9 {
		return errors.New("下压步长须为 0.005 mm 的整数倍，最大 0.100 mm")
	}
	if !inSettingsRange(p.Lines, 2, maxLabLines) || p.Lines != math.Trunc(p.Lines) || !inSettingsRange(p.Spacing, .5, 10) {
		return errors.New("请设置 2–20 条样线，线距 0.5–10 mm")
	}
	return nil
}

type pressureLabState struct {
	samples                       levelForm
	labStep, labSpacing, labLines *ui.Signal[float64]
	labX, labY, labContact        *ui.Signal[float64]
	labPrinted                    *ui.Signal[bool]
	labSaved                      *ui.Signal[bool]
}

func (a *appState) inPressureLab() bool {
	return a.scanning != nil && a.scanning.Get() && a.calibrationMode.Get() == pressureLab
}

func (a *appState) initPressureLab(p pressureStrip) {
	a.labX, a.labY = ui.NewSignal(plotHomeX), ui.NewSignal(plotHomeY)
	a.labContact = ui.NewSignal(-1.0)
	a.labPrinted = ui.NewSignal(false)
	ui.Watch(a.labContact.Get, func(z, _ float64) {
		if z < 0 {
			a.labPrinted.Set(false)
		}
	})
	a.labStep, a.labSpacing, a.labLines = ui.NewSignal(p.Step), ui.NewSignal(p.Spacing), ui.NewSignal(p.Lines)
	a.labSaved = ui.NewSignal(false)
	a.samples = newLevelForm()
	ui.Watch(a.labSettings, func(_, _ pressureStrip) {
		a.resetSamples()
		if a.inPressureLab() {
			a.penHeightsConfirmed.Set(false)
		}
	})
}

func (a *appState) labSettings() pressureStrip {
	return pressureStrip{Step: a.labStep.Get(), Spacing: a.labSpacing.Get(), Lines: a.labLines.Get()}
}

// Place the whole strip alongside the actual probe square, which can flip
// inward at either bed edge. Keep paper order top to bottom even at corners.
func (a *appState) labLayout(cfg *plotConfig, strip pressureStrip, contact float64) (point, error) {
	if err := strip.validate(); err != nil {
		return point{}, err
	}
	cfg.inks = nil
	cfg.Pressure = pressureProfile{pressureTones: pressureTones{Count: 1}}
	cfg.PenDownZ = 0
	if contact != -1 {
		if !inSettingsRange(contact, 0, plotHomeZ) {
			return point{}, errors.New("试画接触 Z 须在 0–90 mm 之间")
		}
		depth := float64((int(strip.Lines)-1)*strip.stepTicks()) * depthTick
		if depth > contact+1e-10 {
			return point{}, errors.New("最重样线低于 Z 0，请减小步长或线数")
		}
		cfg.PenDownZ = max(0, contact-depth)
		cfg.PenUpZ = liftAbove(contact, a.liftOffset.Get())
	}
	if err := validateConfig(*cfg); err != nil {
		return point{}, err
	}
	if contact != -1 {
		if err := validateDrawingHeights(*cfg); err != nil {
			return point{}, err
		}
	}
	bounds, ok := plotBounds(*cfg)
	height := (strip.Lines - 1) * strip.Spacing
	if !ok || height > bounds.maxY-bounds.minY {
		return point{}, errors.New("样线高度超出绘制区，请减小线距或线数")
	}
	box, err := probeRectangle(a.probePoint(), bounds)
	if err != nil {
		return point{}, err
	}
	const gap = 2
	width := labLineLength(min(int(strip.Lines), 5))
	x := max(box[0].x, box[2].x) + gap
	if x+width > bounds.maxX {
		x = min(box[0].x, box[2].x) - gap - width
		if x < bounds.minX {
			return point{}, errors.New("方框两侧空间不足，请重新选点")
		}
	}
	y := min(bounds.maxY, max(bounds.minY+height, (box[0].y+box[2].y+height)/2))
	return point{x, y}, nil
}

func labLineLength(line int) float64 {
	if line%5 == 0 {
		return 20
	}
	return 16
}

func (a *appState) labProblem() string {
	contact := a.labContact.Get()
	if contact == -1 {
		return "请先试画正方形，确认接触 Z"
	}
	cfg := a.plotConfig()
	if _, err := a.labLayout(&cfg, a.labSettings(), contact); err != nil {
		return err.Error()
	}
	return ""
}

func (a *appState) labPreview(cfg plotConfig) (plotPreview, error) {
	strip, contact := a.labSettings(), a.labContact.Get()
	start, err := a.labLayout(&cfg, strip, contact)
	if err != nil {
		return plotPreview{}, err
	}
	n := int(strip.Lines)
	v := plotPreview{Config: cfg, Paths: make([][]point, n), PathZ: make([]float64, n), SegmentsBefore: n, SegmentsAfter: n}
	lines := make([][2]point, n)
	for i := range n {
		y := start.y - float64(i)*strip.Spacing
		lines[i] = [2]point{{start.x, y}, {start.x + labLineLength(i+1), y}}
		v.Paths[i] = lines[i][:]
		// Before probing, preserve inspectable XY but fail job preflight even
		// if a caller bypasses the disabled send button.
		v.PathZ[i] = -1
		if contact != -1 {
			v.PathZ[i] = max(0, contact-float64(i*strip.stepTicks())*depthTick)
		}
	}
	v.ContourPaths = v.Paths
	if contact != -1 {
		if err := validatePathZ(cfg, v.PathZ, n); err != nil {
			return plotPreview{}, err
		}
	}
	return v, nil
}

func (a *appState) toggleLabLine(line int) {
	strip := a.labSettings()
	if a.calibrationLocked() || a.labContact.Peek() < 0 || strip.validate() != nil || line < 1 || line > int(strip.Lines) {
		return
	}
	// Keep raw widths paired with line numbers, including a partially filled row.
	f := a.samples
	count := f.count.Peek()
	at, blank := 0, count
	for i := range count {
		text := strings.TrimSpace(f.values[i].Peek())
		if text == "" {
			blank = min(blank, i)
			continue
		}
		n, err := strconv.Atoi(text)
		if err != nil {
			return
		}
		if n == line {
			f.remove(i)
			return
		}
		if n < line {
			at++
		}
	}
	if blank == len(f.values) {
		return
	}
	width := ""
	if blank < count {
		width = f.widths[blank].Peek()
	} else {
		count++
	}
	for blank > at {
		f.copyRow(blank, blank-1)
		blank--
	}
	for blank < at {
		f.copyRow(blank, blank+1)
		blank++
	}
	f.values[at].Set(strconv.Itoa(line))
	f.widths[at].Set(width)
	f.count.Set(count)
}

func (a *appState) resetSamples() {
	a.samples.set(penProfile{})
	a.labSaved.Set(false)
}

func (a *appState) sampleDepths() depthSelection {
	d, err := a.samples.depths(a.labSettings())
	if err != nil {
		return depthSelection{}
	}
	return d
}

func (a *appState) labDraftChanged() bool {
	p, err := a.samples.profile(a.labSettings())
	return a.samples.count.Get() > 0 && (err != nil || !a.labSaved.Get() || p != a.inks.Get().profiles[a.inkTarget.Get()])
}

func (d depthSelection) previewBase(down float64) float64 {
	return min(plotHomeZ, down+float64(d.Ticks[0])*depthTick)
}

func (a *appState) labSelectionProblem() string {
	if msg := a.calibrationLoadError.Get(); msg != "" {
		return msg
	}
	if msg := a.labProblem(); msg != "" {
		return msg
	}
	p, err := a.samples.profile(a.labSettings())
	if err != nil {
		return err.Error()
	}
	if _, err := p.Depths.heights(a.labContact.Get()); err != nil {
		return err.Error()
	}
	return a.penProblem()
}

func (a *appState) applyLabPressure() {
	if a.calibrationLocked() || a.labSelectionProblem() != "" {
		return
	}
	p, _ := a.samples.profile(a.labSettings())
	if a.storePen(a.saveAction(), p) {
		a.labSaved.Set(true)
		a.status.Set("已保存画笔和笔压，未更改正式纸面接触 Z")
	}
}
