package main

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

// Pen offsets are positive downward, always relative to the current paper.
type penProfile struct {
	Depths         depthSelection `json:"depths"`
	Widths         [4]float64     `json:"widths"`
	NeedsSelection bool           `json:"needs_selection,omitempty"`
}

func (p penProfile) validate() error {
	if _, err := p.Depths.heights(plotHomeZ); err != nil {
		return err
	}
	for _, w := range p.Widths {
		if !inSettingsRange(w, 0, maxPressureWidth) {
			return errors.New("线宽须大于 0 且不超过 5 mm，或留空")
		}
	}
	return nil
}

// Forms run light to heavy. Profiles keep the contour (heaviest) at index 0.
// Keep raw text separate from the applied profile. Incomplete rows and empty
// measurements must survive edits without being replaced by zero or estimates.
type levelForm struct {
	count          *ui.Signal[int]
	values, widths [4]*ui.Signal[string]
}

func newLevelForm() levelForm {
	f := levelForm{count: ui.NewSignal(0)}
	for i := range f.values {
		f.values[i], f.widths[i] = ui.NewSignal(""), ui.NewSignal("")
	}
	return f
}

func (f levelForm) copyRow(dst, src int) {
	f.values[dst].Set(f.values[src].Peek())
	f.widths[dst].Set(f.widths[src].Peek())
}

func (f levelForm) remove(i int) {
	n := f.count.Peek() - 1
	for ; i < n; i++ {
		f.copyRow(i, i+1)
	}
	f.count.Set(n)
}

func (f levelForm) set(p penProfile) {
	f.count.Set(p.Depths.Count)
	for i := range f.values {
		value, width := "", ""
		if i < p.Depths.Count {
			j := p.Depths.Count - 1 - i
			value = fmt.Sprintf("%.3f", float64(p.Depths.Ticks[j])*depthTick)
			if p.Widths[j] > 0 {
				width = strconv.FormatFloat(p.Widths[j], 'f', -1, 64)
			}
		}
		f.values[i].Set(value)
		f.widths[i].Set(width)
	}
}

func (f levelForm) depths(strip pressureStrip) (depthSelection, error) {
	d := depthSelection{Count: f.count.Get()}
	if d.Count == 0 {
		return d, errors.New("点击样线或添加挡位，按从轻到重填写线号")
	}
	for i := range d.Count {
		text := strings.TrimSpace(f.values[i].Get())
		if strip.Lines > 0 {
			n, err := strconv.Atoi(text)
			if err != nil || n < 1 || n > int(strip.Lines) {
				return d, fmt.Errorf("第 %d 挡请填写 1–%.0f 之间的整数线号", i+1, strip.Lines)
			}
			d.Ticks[d.Count-1-i] = (n - 1) * strip.stepTicks()
		} else {
			z, err := strconv.ParseFloat(text, 64)
			t := math.Round(z / depthTick)
			if err != nil || !inSettingsRange(z, 0, plotHomeZ) || math.Abs(z-t*depthTick) > 1e-9 {
				return d, fmt.Errorf("第 %d 挡下压量须为 0–90 mm，按 0.005 mm 递增", i+1)
			}
			d.Ticks[d.Count-1-i] = int(t)
		}
	}
	_, err := d.heights(plotHomeZ)
	return d, err
}

func (f levelForm) profile(strip pressureStrip) (penProfile, error) {
	d, err := f.depths(strip)
	if err != nil {
		return penProfile{}, err
	}
	p := penProfile{Depths: d}
	prev := -1
	for i := range d.Count {
		level := d.Count - i
		text := strings.TrimSpace(f.widths[level-1].Get())
		if text == "" {
			continue
		}
		w, err := strconv.ParseFloat(text, 64)
		if err != nil || !finite(w) || w <= 0 || w > maxPressureWidth {
			return p, fmt.Errorf("第 %d 挡线宽须大于 0 且不超过 5 mm，或留空", level)
		}
		p.Widths[i] = w
		if prev < 0 && i != 0 {
			return p, errors.New("填写线宽时，首尾两挡都要填")
		}
		// Interpolate by physical offset, not ordinal: selected lines may be uneven.
		for j := prev + 1; j < i; j++ {
			ratio := float64(d.Ticks[prev]-d.Ticks[j]) / float64(d.Ticks[prev]-d.Ticks[i])
			p.Widths[j] = p.Widths[prev] + (w-p.Widths[prev])*ratio
		}
		prev = i
	}
	if prev >= 0 && prev != d.Count-1 {
		return p, errors.New("填写线宽时，首尾两挡都要填")
	}
	return p, nil
}

type penEditor struct {
	penName, penHex, penMessage *ui.Signal[string]
	creatingPen                 *ui.Signal[bool]
	manual                      levelForm
}

func (a *appState) legacyProfile(kind penKind) penProfile {
	// Saving another pen must not turn a damaged legacy slot into a usable pen.
	if a.storedCalibration.forPen(kind).NeedsSelection {
		return penProfile{Depths: depthSelection{Count: 1}, NeedsSelection: true}
	}
	d := a.depthsFor(kind)
	widths := a.pressureSettings().Widths
	if kind != a.penKind.Peek() {
		widths = a.otherProfile().Pressure.Widths
	}
	return penProfile{Depths: d, Widths: widths}
}

func (a *appState) initPenEditor(savedTones pressureTones) {
	a.penEditor = penEditor{penName: ui.NewSignal(""), penHex: ui.NewSignal(""), penMessage: ui.NewSignal(""), creatingPen: ui.NewSignal(false), manual: newLevelForm()}
	m := a.inks.Peek()
	first := a.singleInk.Peek().pen(0)
	_, hasDefault := m.profiles[first.Hex]
	useActive := !hasDefault && m.kind(m.index(first.Hex), a.penKind.Peek()) == a.penKind.Peek()
	ui.Watch(a.inkTarget.Get, func(_, prev string) {
		if prev == "" {
			// Resolve legacy slots before the default profile changes the pressure settings.
			a.migratePens()
			a.editPen(first, false)
		}
		a.inkLevel.Set(1)
	})
	ui.Watch(func() int { return a.inks.Get().levelCount(a.inkTarget.Get()) }, func(count, _ int) {
		if a.inkLevel.Peek() > count {
			a.inkLevel.Set(1)
		}
	})
	ui.Watch(a.singleInk.Get, func(next, prev *inkMapping) {
		if prev == nil && useActive {
			return
		}
		if prev != nil && prev.pen(0).Hex != next.pen(0).Hex {
			a.invalidateContact()
			a.contacts.Set(contactSeries{})
		}
		p := next.profiles[next.pen(0).Hex]
		a.activateProfile(p)
		// The paper record may still describe an earlier default pen.
		if prev == nil && hasDefault && savedTones.Count == p.Depths.Count {
			for i := range savedTones.Count {
				a.pressureGray[i].Set(float64(savedTones.Gray[i]))
			}
		}
	})
}

// colors.json owns the pen. The legacy settings slot only mirrors the current
// default so the height and gray controls use the same values as the plotter.
func (a *appState) activateProfile(p penProfile) {
	d := p.Depths
	base := a.centerContactZ.Peek()
	m := a.level.Peek()
	z, err := d.adjustedHeights(m, base)
	if base < 0 || err != nil {
		z, _ = d.heights(d.previewBase(a.penDownZ.Peek()))
	}
	a.beforeSwitch = a.settingsSnapshot()
	a.updatingPen.Set(true)
	if d.Count > 1 && a.penKind.Peek() != brush {
		a.otherPen.Set(a.beforeSwitch.penSettings)
		a.penKind.Set(brush)
	}
	c := &a.storedCalibration
	c.DepthKind, c.Depths, c.OtherDepths = a.penKind.Peek(), d, depthSelection{}
	c.Cleared, c.NeedsSelection, c.OtherNeedsSelection = false, p.NeedsSelection, false
	a.needsSelection.Set(p.NeedsSelection)
	a.initialPressure.Set(false)
	for i := range p.Widths {
		a.pressureWidth[i].Set(p.Widths[i])
		if i < d.Count && a.pressureLevels() != d.Count {
			a.pressureGray[i].Set(pressureGrayAt(i, d.Count))
		}
	}
	a.setCalibratedHeights(base, d, z)
	if p.NeedsSelection {
		d = depthSelection{}
		c.Depths = d
		a.appliedDepths.Set(d)
	}
	a.depths.Set(d)
	a.penHeightsConfirmed.Set(false)
	a.measured.Set(nil)
	a.updatingPen.Set(false)
}

func (a *appState) editPen(c penColor, create bool) {
	a.creatingPen.Set(create)
	a.penMessage.Set("")
	a.penName.Set(c.Name)
	a.penHex.Set(c.Hex)
	p := a.inks.Peek().profiles[c.Hex]
	if !create {
		a.inkTarget.Set(c.Hex)
	}
	if p.Depths.Count == 0 {
		p.Depths.Count = 1
	}
	a.manual.set(p)
}

func (a *appState) penProblem() string {
	c := []penColor{{a.penName.Get(), a.penHex.Get()}}
	if err := normalizeColors(c); err != nil {
		return err.Error()
	}
	if a.inks.Get().index(c[0].Hex) >= 0 && (a.creatingPen.Get() || c[0].Hex != a.inkTarget.Get()) {
		return "色码已使用，请为这支笔设置新颜色"
	}
	return ""
}

func (a *appState) storePen(action string, p penProfile) bool {
	if a.calibrationLocked() {
		return false
	}
	if err := a.savePen(action, penColor{a.penName.Peek(), a.penHex.Peek()}, p); err != nil {
		a.inkError.Set(err.Error())
		return false
	}
	m := a.inks.Peek()
	a.measured.Set(nil)
	a.editPen(m.pen(m.index(a.inkTarget.Peek())), false)
	a.penMessage.Set("已保存 · " + a.penName.Peek())
	return true
}
