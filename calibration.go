package main

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

type depthSelection struct {
	Count int
	Ticks [4]int // 0.005 mm each, deepest first
}

type levelEntries struct {
	data             levelMap
	filled, invalid  int
	present, warning [25]bool
	spread           float64
}

func (a *appState) levelEntries() levelEntries {
	r := levelEntries{data: a.lastLevel.Get()}
	limit := r.data.lines()
	lo, hi := limit, 0
	for i, s := range a.levelCounts {
		text := strings.TrimSpace(s.Get())
		r.data.Counts[i] = 0
		if text == "" {
			continue
		}
		n, err := strconv.Atoi(text)
		if err != nil || n < 0 || n > limit {
			if r.invalid == 0 {
				r.invalid = i + 1
			}
			continue
		}
		r.present[i] = true
		r.data.Counts[i] = n
		r.filled++
		lo, hi = min(lo, n), max(hi, n)
	}
	r.spread = float64(max(0, r.data.ticks(hi)-r.data.ticks(lo))) * depthTick
	for i, n := range r.data.Counts {
		if !r.present[i] {
			continue
		}
		// Flag isolated jumps of at least 0.1 mm, not a uniform slope.
		neighbors, lower, higher := 0, 0, 0
		for _, j := range [...]int{i - 5, i - 1, i + 1, i + 5} {
			if j < 0 || j >= 25 || !r.present[j] || (j/5 != i/5 && j%5 != i%5) {
				continue
			}
			neighbors++
			diff := r.data.ticks(r.data.Counts[j]) - r.data.ticks(n)
			if diff <= -20 {
				lower++
			}
			if diff >= 20 {
				higher++
			}
		}
		r.warning[i] = n == 0 || n == limit || neighbors >= 2 && max(lower, higher) == neighbors
	}
	return r
}

// Store each pressure as its Z at bed center. The existing XYZ writer adds
// H(x,y)-H(center), yielding local first-ink Z minus the selected depth.
func (d depthSelection) heights(m levelMap, centerContactZ float64) ([4]float64, error) {
	var z [4]float64
	if d.Count < 1 || d.Count > 4 {
		return z, errors.New("请选择 1–4 档笔压")
	}
	if !inSettingsRange(centerContactZ, 0, plotHomeZ) {
		return z, errors.New("中心接触 Z 须在 0–90 mm 之间")
	}
	for i := range d.Count {
		t := d.Ticks[i]
		if t < 0 || t > m.ticks(m.lines()) || i > 0 && t >= d.Ticks[i-1] {
			return z, errors.New("下压深度须由大到小，且不可重复")
		}
		z[i] = centerContactZ - float64(t)*depthTick
		if math.Abs(z[i]) < 1e-10 {
			z[i] = 0
		}
		if !inSettingsRange(z[i], 0, plotHomeZ) {
			return z, fmt.Errorf("第 %d 档中心 Z %.3f mm 超出安全范围，请调整深度", i+1, z[i])
		}
	}
	return z, nil
}

// A paper change must be safe across the entire drawing area, including
// extrapolation. Original scans still use per-job path validation.
func (d depthSelection) adjustedHeights(m levelMap, centerContactZ float64) ([4]float64, error) {
	z, err := d.heights(m, centerContactZ)
	if err != nil {
		return z, err
	}
	b, _ := plotBounds(defaultPlotConfig())
	lo, hi := m.heightRange(b)
	center := m.height(point{plotHomeX, plotHomeY})
	if z[0]+lo-center < -1e-10 || z[d.Count-1]+hi-center > plotHomeZ+1e-10 {
		return z, errors.New("调平后落笔 Z 超出 0–90 mm，请调整中心接触 Z 或笔压")
	}
	return z, nil
}

const missingContact = "底图已保留，无法安全反推，请设置中心接触 Z"
const reselectPressure = "该笔型需重新选择笔压"

func (a *appState) calibrationBlocker() string {
	if a.calibrationLoadError == nil || a.scanning.Get() && a.calibrationMode.Get() == drawLadder {
		return ""
	}
	if msg := a.calibrationLoadError.Get(); msg != "" {
		return msg
	}
	if a.levelActive() && a.centerContactZ.Get() < 0 {
		return missingContact
	}
	if a.needsSelection.Get() {
		return reselectPressure
	}
	return ""
}

func (a *appState) calibrationBase(m levelMap) float64 {
	if m == a.level.Get() {
		return a.centerContactZ.Get()
	}
	return m.contact(point{plotHomeX, plotHomeY})
}

func (a *appState) calibrationProblem() string {
	r := a.entries.Get()
	if r.filled != 25 || !r.data.valid() {
		return "请填完 25 组有效线数"
	}
	if r.data.Counts == ([25]int{}) {
		return "所有样本均未出墨，请调整最低 Z 后重测"
	}
	d := a.depths.Get()
	if a.penKind.Get() == gel && d.Count != 1 {
		return "请选择 1 档中性笔笔压"
	}
	base := a.calibrationBase(r.data)
	if base < 0 && r.data == a.level.Get() {
		return missingContact
	}
	z, err := d.heights(r.data, base)
	if err != nil {
		return err.Error()
	}
	if z[d.Count-1]+r.data.peakCorrection() > plotHomeZ {
		return "调平后落笔高度超过 90 mm，请复核线数"
	}
	return ""
}

func (a *appState) calibrationApplied() bool {
	return !a.needsSelection.Get() && !a.initialPressure.Get() && a.entries.Get().data == a.level.Get() && a.depths.Get() == a.appliedDepths.Get()
}

func (a *appState) calibrationHint() string {
	if msg := a.calibrationProblem(); msg != "" {
		return msg
	}
	if a.calibrationApplied() {
		return "已应用。可验证笔压，或返回图像处理。"
	}
	if a.entries.Get().data == a.level.Get() {
		return "保留当前中心接触 Z，仅替换笔压档位。"
	}
	return "应用后以首次连续出墨为零点，替换现有档位并自动调平。"
}

func (a *appState) trialZ() float64 {
	if a.scanning.Get() && a.calibrationMode.Get() == drawLadder {
		m, msg := a.scanRange()
		if msg != "" {
			return a.calibrationZ.Get()
		}
		return m.BaseZ
	}
	if a.calibrationBlocker() != "" {
		return math.NaN()
	}
	m := a.level.Get()
	if m.W == 0 {
		return a.penDownZ.Get()
	}
	return a.penDownZ.Get() + m.correction(point{a.machineX.Get(), a.machineY.Get()})
}

// Validate the inactive pen only when the common surface or base changes.
// A pressure that no longer fits must be reselected, never clipped.
func (c *savedCalibration) checkOtherDepths() {
	if c.OtherDepths.Count != 0 {
		if _, err := c.OtherDepths.adjustedHeights(c.Level, *c.CenterContactZ); err != nil {
			c.OtherDepths = depthSelection{}
			c.OtherNeedsSelection = true
		}
	}
}

func (a *appState) persistCalibration(c savedCalibration) bool {
	if err := saveCalibration(c); err != nil {
		a.errorText.Set("保存校准数据失败：" + err.Error())
		return false
	}
	a.storedCalibration = c
	active, initial := c.activePen(a.penKind.Peek())
	a.needsSelection.Set(active.NeedsSelection)
	a.initialPressure.Set(initial)
	a.errorText.Set("")
	a.calibrationLoadError.Set("")
	a.estimatedContact.Set(c.Estimated)
	a.relativeOnly.Set(c.RelativeOnly)
	a.penHeightsConfirmed.Set(false)
	a.invalidateContact()
	return true
}

func (a *appState) setCalibratedHeights(base float64, d depthSelection, z [4]float64) {
	a.centerContactZ.Set(base)
	a.contactDraft.Set(base)
	a.penDownZ.Set(z[0])
	a.pressureCount.Set(float64(d.Count))
	for i := 1; i < d.Count; i++ {
		a.extraZ[i-1].Set(z[i])
	}
	a.appliedDepths.Set(d)
}

func (a *appState) contactDepths() depthSelection {
	d := a.appliedDepths.Get()
	if d.Count == 0 {
		return depthSelection{Count: 1}
	}
	return d
}

func (a *appState) applyContactBase(base float64) {
	m := a.level.Get()
	if a.calibrationLocked() || !m.valid() || a.calibrationLoadError.Get() != "" {
		return
	}
	d := a.contactDepths()
	z, err := d.adjustedHeights(m, base)
	if err != nil {
		a.errorText.Set(err.Error())
		return
	}
	c := a.storedCalibration.forPen(a.penKind.Peek())
	c.Level, c.CenterContactZ, c.Estimated, c.MigratedUp = m, &base, false, nil
	if !c.NeedsSelection && !a.initialPressure.Peek() {
		c.Depths = d
	}
	if base != a.centerContactZ.Peek() {
		c.checkOtherDepths()
	}
	// Keep the most recently applied pressure as owner while it remains valid.
	if owner := a.storedCalibration.DepthKind; owner != "" && owner != c.DepthKind && c.OtherDepths.Count != 0 {
		c = c.forPen(owner)
	} else if !c.NeedsSelection && c.Depths.Count == 0 {
		c.Depths = d
	}
	if !a.persistCalibration(c) {
		return
	}
	if a.needsSelection.Peek() {
		a.centerContactZ.Set(base)
		a.contactDraft.Set(base)
		a.status.Set(reselectPressure)
		return
	}
	if a.appliedDepths.Peek().Count == 0 && a.depths.Peek().Count == 0 {
		a.depths.Set(d)
	}
	a.setCalibratedHeights(base, d, z)
	// Confirming the same estimate need not change any watchLift input.
	a.penUpZ.Set(max(a.penUpZ.Peek(), liftAbove(z[d.Count-1]+m.peakCorrection())))
	a.status.Set(fmt.Sprintf("已应用中心接触 Z %.3f mm，请重新确认高度", base))
}

func (a *appState) applyCalibration() {
	if a.calibrationLocked() || a.calibrationProblem() != "" {
		return
	}
	m, d := a.entries.Get().data, a.depths.Get()
	base := a.calibrationBase(m)
	z, _ := d.heights(m, base)
	same := m == a.level.Get()
	c := a.storedCalibration.forPen(a.penKind.Peek())
	c.Level, c.Depths, c.CenterContactZ = m, d, &base
	c.Cleared, c.NeedsSelection, c.MigratedUp = false, false, nil
	c.Estimated, c.RelativeOnly = same && a.estimatedContact.Get(), same && a.relativeOnly.Get()
	if !same {
		c.checkOtherDepths()
	}
	if !a.persistCalibration(c) {
		return
	}
	a.setCalibratedHeights(base, d, z)
	for i := range d.Count {
		a.pressureGray[i].Set(pressureGrayAt(i, d.Count))
	}
	a.level.Set(m)
	a.status.Set(fmt.Sprintf("已应用调平和 %d 档笔压，请重新确认高度", d.Count))
}

func (a *appState) clearCalibration() {
	other := a.storedCalibration.forPen(a.penKind.Peek().other())
	if a.calibrationLocked() || !a.persistCalibration(savedCalibration{Cleared: true}) {
		return
	}
	a.centerContactZ.Set(-1)
	a.contactDraft.Set(-1)
	a.calibrationMode.Set(drawLadder)
	a.contacts.Set(contactSeries{})
	if a.levelActive() {
		p := a.otherPen.Peek()
		other.restore(&p)
		p.Pressure.Count = 1
		p.Pressure.ExtraZ = [3]float64{}
		a.otherPen.Set(p)
		a.pressureCount.Set(1)
		for _, z := range a.extraZ {
			z.Set(0)
		}
	}
	a.level.Set(levelMap{})
	a.lastLevel.Set(levelMap{})
	a.appliedDepths.Set(depthSelection{})
	a.depths.Set(depthSelection{})
	for _, s := range a.levelCounts {
		s.Set("")
	}
	a.printedContacts = contactSeries{}
	a.status.Set("已清除共用底图和两种笔的笔压，保留中心落笔 Z，请重新确认高度")
}
