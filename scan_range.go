package main

import (
	"fmt"
	"math"
	"slices"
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
// so the pen clears first contact everywhere, even between strokes.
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

// Round toward safety at the printer's three-decimal command precision.
func liftAbove(z, offset float64) float64 {
	return math.Ceil((z+offset)*1000-1e-8) / 1000
}

func (a *appState) drawingLift() float64 {
	offset := a.liftOffset.Get()
	if a.scanning.Get() && a.calibrationMode.Get() == drawLadder {
		m, _ := a.scanRange()
		return liftAbove(m.BaseZ+m.span(), offset)
	}
	base := a.centerContactZ.Get()
	if base < 0 {
		// Legacy manual heights have no measured contact. Use their highest
		// active stroke, never the temporary scrap-paper contact.
		base = a.penDownZ.Get()
		for i := 1; i < a.pressureLevels(); i++ {
			base = max(base, a.extraZ[i-1].Get())
		}
	}
	m := a.level.Get()
	return liftAbove(base+m.peakCorrection(), offset)
}
