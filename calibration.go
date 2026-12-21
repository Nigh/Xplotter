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
func (d depthSelection) heights(m levelMap) ([4]float64, error) {
	var z [4]float64
	if d.Count < 1 || d.Count > 4 {
		return z, errors.New("请选择 1–4 档笔压")
	}
	contact := m.contact(point{plotHomeX, plotHomeY})
	for i := range d.Count {
		t := d.Ticks[i]
		if t < 0 || t > m.ticks(m.lines()) || i > 0 && t >= d.Ticks[i-1] {
			return z, errors.New("下压深度须由大到小，且不可重复")
		}
		z[i] = contact - float64(t)*depthTick
		if math.Abs(z[i]) < 1e-10 {
			z[i] = 0
		}
		if !inSettingsRange(z[i], 0, plotHomeZ) {
			return z, fmt.Errorf("第 %d 档中心 Z %.3f mm 超出安全范围，请调整深度", i+1, z[i])
		}
	}
	return z, nil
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
	z, err := d.heights(r.data)
	if err != nil {
		return err.Error()
	}
	if z[d.Count-1]+r.data.peakCorrection() > plotHomeZ {
		return "调平后落笔高度超过 90 mm，请复核线数"
	}
	return ""
}

func (a *appState) calibrationApplied() bool {
	return a.entries.Get().data == a.level.Get() && a.depths.Get() == a.appliedDepths.Get()
}

func (a *appState) calibrationHint() string {
	if msg := a.calibrationProblem(); msg != "" {
		return msg
	}
	if a.calibrationApplied() {
		return "已应用。可验证笔压，或返回图像处理。"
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
	m := a.level.Get()
	if m.W == 0 {
		return a.penDownZ.Get()
	}
	return m.contact(point{a.machineX.Get(), a.machineY.Get()}) - float64(a.appliedDepths.Get().Ticks[0])*.005
}

func (a *appState) applyCalibration() {
	if a.calibrationLocked() || a.calibrationProblem() != "" {
		return
	}
	m, d := a.entries.Get().data, a.depths.Get()
	z, _ := d.heights(m)
	a.penHeightsConfirmed.Set(false)
	a.penDownZ.Set(z[0])
	a.pressureCount.Set(float64(d.Count))
	for i := range d.Count {
		if i > 0 {
			a.extraZ[i-1].Set(z[i])
		}
		a.pressureGray[i].Set(pressureGrayAt(i, d.Count))
	}
	a.appliedDepths.Set(d)
	a.level.Set(m)
	a.status.Set(fmt.Sprintf("已应用调平和 %d 档笔压，请重新确认高度", d.Count))
}

func (a *appState) clearCalibration() {
	if a.calibrationLocked() {
		return
	}
	a.penHeightsConfirmed.Set(false)
	a.calibrationMode.Set(drawLadder)
	a.contacts.Set(contactSeries{})
	a.contactZ.Set(-1)
	if a.levelActive() {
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
	a.status.Set("已清除校准数据，保留中心落笔 Z，请重新确认高度")
}
