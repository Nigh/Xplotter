package main

import (
	"fmt"
	"math"
	"slices"

	"github.com/egoist/mygo/ui"
)

const (
	maxLevelLines = 20
	depthTick     = .005
	levelInsetX   = 4.0
)

// Maps saved before variable ladders used 17 lines at 0.025 mm.
func (m levelMap) lines() int {
	if m.Lines == 0 {
		return 17
	}
	return m.Lines
}

// Round each absolute offset, rather than accumulating a rounded step. This
// keeps both endpoints exact when a wide scan needs more than 19 Z steps.
func (m *levelMap) ticks(n int) int {
	if m.Lines == 0 {
		return (n - 1) * 5
	}
	if n <= 0 {
		return -m.ticks(2)
	}
	gaps := m.Lines - 1
	return (((n-1)*(m.SpanTicks/m.StepTicks) + gaps/2) / gaps) * m.StepTicks
}

func (m *levelMap) span() float64 { return float64(m.ticks(m.lines())) * depthTick }

func (m *levelMap) inset() (float64, float64) {
	if m.Lines == 0 {
		return 3, 6.4
	}
	if m.Wide {
		return levelInsetX, 14
	}
	return levelInsetX, 7
}

func (a *appState) scanRange() (levelMap, string) {
	m := a.levelFrame()
	series := a.contacts.Get()
	lo, hi := a.calibrationZ.Get(), a.calibrationZ.Get()+.4
	if series.Count == 5 {
		lo = slices.Min(series.Z[:]) - a.contactOffset.Get()
		hi = slices.Max(series.Z[:]) + a.contactOffset.Get()
	}
	step := int(math.Round(a.zResolution.Get() / depthTick))
	unit := float64(step) * depthTick
	first := int(math.Floor(lo/unit + 1e-9))
	if series.Count != 5 {
		first = int(math.Ceil(lo/unit - 1e-9))
	}
	last := int(math.Ceil(hi/unit - 1e-9))
	if gap := 4 - (last - first); gap > 0 {
		first = max(0, first-gap/2)
		last = first + 4
	}
	if lo < -1e-9 || first < 0 || last*step > 18000 {
		return m, "扫描高度超出 0–90 mm，请减小偏移或重新试画"
	}
	m.BaseZ = float64(first*step) * depthTick
	m.Lines = min(maxLevelLines, last-first+1)
	m.StepTicks = step
	m.SpanTicks = (last - first) * step
	return m, ""
}

func (a *appState) scanDescription() string {
	if n := a.contacts.Get().Count; n > 0 && n < 5 {
		return "五点确认后自动计算扫描范围。"
	}
	m, msg := a.scanRange()
	if msg != "" {
		return msg
	}
	// Distributing whole resolution units across the gaps yields at most two step sizes.
	gaps := m.Lines - 1
	small := (m.SpanTicks / m.StepTicks / gaps) * m.StepTicks
	step := fmt.Sprintf("%.3f", float64(small)*depthTick)
	if small*gaps != m.SpanTicks {
		step += fmt.Sprintf("–%.3f", float64(small+m.StepTicks)*depthTick)
	}
	return fmt.Sprintf("每组 %d 条 · Z %.3f 至 %.3f mm · 步距 %s mm。由高到低绘制，从下往上数，每 5 条有一条加长线。", m.Lines, m.BaseZ+m.span(), m.BaseZ, step)
}

// A bilinear cell reaches its maximum at a corner. Include extrapolated edges
// so the lightest pressure retains 0.5 mm clearance anywhere on the paper.
func (m *levelMap) peakCorrection() float64 {
	if m.W == 0 {
		return 0
	}
	bounds, _ := plotBounds(defaultPlotConfig())
	_, peak := m.heightRange(bounds)
	return peak - m.height(point{plotHomeX, plotHomeY})
}

// Each interpolated or extrapolated cell reaches its extrema at its corners.
func (m *levelMap) heightRange(bounds rect) (float64, float64) {
	var xs, ys [7]float64
	xs[0], xs[6] = bounds.minX, bounds.maxX
	ys[0], ys[6] = bounds.maxY, bounds.minY
	for i := range 5 {
		xs[i+1] = m.sample(i).x
		ys[i+1] = m.sample(i * 5).y
	}
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, x := range xs {
		for _, y := range ys {
			z := m.height(point{x, y})
			lo, hi = min(lo, z), max(hi, z)
		}
	}
	return lo, hi
}

func liftAbove(z float64) float64 { return math.Ceil((z+.5)*1000-1e-8) / 1000 }

func (a *appState) watchLift() {
	type heights struct {
		Z     [4]float64
		Map   levelMap
		Count int
		Kind  penKind
	}
	activeHeights := func() heights {
		h := heights{Count: a.pressureLevels(), Map: a.level.Get(), Kind: a.penKind.Get()}
		h.Z[0] = a.penDownZ.Get()
		for i := 1; i < h.Count; i++ {
			h.Z[i] = a.extraZ[i-1].Get()
		}
		return h
	}
	ui.Watch(activeHeights, func(h, prev heights) {
		if prev.Count == 0 || a.updatingPen.Peek() {
			return
		}
		up := liftAbove(slices.Max(h.Z[:h.Count]) + h.Map.peakCorrection())
		if h.Kind != prev.Kind {
			up = max(up, a.penUpZ.Peek())
		}
		a.penUpZ.Set(up)
	})
	type scan struct {
		Active    bool
		Low, High float64
		Complete  bool
		Kind      penKind
	}
	ui.Watch(func() scan {
		if !a.scanning.Get() || a.calibrationMode.Get() != drawLadder {
			return scan{}
		}
		m, msg := a.scanRange()
		if msg != "" {
			return scan{}
		}
		return scan{true, m.BaseZ, m.BaseZ + m.span(), a.contacts.Get().Count == 5, a.penKind.Get()}
	}, func(v, prev scan) {
		if a.updatingPen.Peek() {
			return
		}
		if !v.Active {
			if prev.Active && (!a.scanning.Peek() || a.calibrationMode.Peek() != drawLadder) {
				h := activeHeights()
				a.penUpZ.Set(max(a.penUpZ.Peek(), liftAbove(slices.Max(h.Z[:h.Count])+h.Map.peakCorrection())))
			}
			return
		}
		up := liftAbove(v.High)
		if prev.Active && prev.Kind == v.Kind || v.Complete || up > a.penUpZ.Peek() {
			a.penUpZ.Set(up)
		}
		a.penHeightsConfirmed.Set(false)
	})
}
