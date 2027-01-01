package main

import (
	"errors"
	"fmt"
	"math"
	"slices"
)

func (a *appState) otherProfile() penSettings {
	p := a.otherPen.Get()
	active, _ := a.storedCalibration.activePen(a.penKind.Get().other())
	active.restore(&p)
	return p
}

func evenTones(count int) pressureTones {
	t := pressureTones{Count: count}
	for i := range count {
		t.Gray[i] = int(pressureGrayAt(i, count))
	}
	return t
}

// Trace once at the finest available resolution. Assignments can change
// without retracing; each pen keeps both ends of the shared tonal scale.
func (a *appState) tracePressure() (pressureTones, bool) {
	t := a.pressureTones()
	if !a.scanning.Get() && a.multiColor.Get() {
		m := a.drawingInks.Get()
		count := t.Count
		for i, color := range m.colors {
			p, ok := m.profiles[color.Hex]
			if !ok {
				p = a.legacyProfile(m.kind(i, a.penKind.Get()))
			}
			count = max(count, p.Depths.Count)
		}
		if count > t.Count {
			t = evenTones(count)
		}
	}
	return t, t.Count > 1 && a.adaptivePressure.Get()
}

func (a *appState) artworkPressure(c *plotConfig) {
	a.applyPressure(c)
	if c.inks == nil || !a.multiColor.Get() {
		return
	}
	if len(c.inks.profiles) < len(c.inks.colors) {
		m := *c.inks
		m.profiles = a.copyPenProfiles(c.inks)
		c.inks = &m
	}
	tones, _ := a.tracePressure()
	if tones.Count == c.Pressure.Count {
		return
	}
	// Extra levels are ordering keys, not offsets on the default pen.
	c.reference = true
	c.PenDownZ = 0
	c.Pressure = pressureProfile{pressureTones: tones}
	for i := 1; i < tones.Count; i++ {
		c.Pressure.ExtraZ[i-1] = float64(i) * depthTick
	}
}

func penLevel(level, from, to int) int {
	if from <= 1 || to <= 1 {
		return 0
	}
	return (level*(to-1) + (from-1)/2) / (from - 1)
}

func (c plotConfig) strokeWidth(index, level int, fallback, scale float32) float32 {
	w := c.Pressure.Widths[level]
	if m := c.inks; m != nil && len(m.colors) > 1 {
		if p, ok := m.profiles[m.colors[index].Hex]; ok {
			w = p.Widths[penLevel(level, c.Pressure.Count, p.Depths.Count)]
		}
	}
	if w > 0 {
		return float32(w) * scale
	}
	return fallback
}

func (a *appState) outputHeights(preview *plotPreview) {
	cfg := &preview.Config
	if a.inPressureLab() {
		return // The strip owns its safe lift, independent of the artwork.
	}
	cfg.PenUpZ = a.penUpZ.Get()
	if cfg.reference {
		cfg.PenUpZ = liftAbove(cfg.pressureZ(cfg.Pressure.Count-1), minLiftOffset)
		return
	}
	if a.needsPenProbe() {
		cfg.reference = true
	} else if a.scanning == nil || !a.scanning.Get() {
		cfg.PenDownZ = a.penDownZ.Get()
	}
}

// Resolve only after the frozen paths are in final drawing order. The
// original preview and other batches must retain their reference heights.
func (job *plotJob) resolvePressure(source plotConfig) error {
	c := &job.Config
	c.reference = false
	if c.Pressure.Count == 1 {
		job.PathZ = nil
		return nil
	}
	for i, height := range job.PathZ {
		level := 0
		for level < source.Pressure.Count && source.pressureZ(level) != height {
			level++
		}
		if level == source.Pressure.Count {
			return errors.New("笔迹没有对应的笔压档位")
		}
		job.PathZ[i] = c.pressureZ(penLevel(level, source.Pressure.Count, c.Pressure.Count))
	}
	return nil
}

func (a *appState) outputCalibrationProblem() string {
	if !a.needsPenProbe() {
		return a.calibrationBlocker()
	}
	if reason := a.calibrationLoadError.Get(); reason != "" {
		return reason
	}
	if a.inkLoadError != "" {
		return a.inkLoadError
	}
	for _, p := range a.previewPens.Get() {
		if p.profile.NeedsSelection || p.profile.Depths.Count == 0 && a.storedCalibration.forPen(p.kind).NeedsSelection {
			return p.color.Name + "：" + reselectPressure
		}
	}
	return ""
}

func (a *appState) receiptProblem() string {
	m := a.measured.Get()
	if m == nil {
		return "请在「换纸调高」选当前笔并确认首次完整方框"
	}
	if m.liftOffset != a.liftOffset.Get() || m.level != a.level.Get() || !slices.Equal(m.pens, a.previewPens.Get()) {
		return "底图或用笔已变化，请重新核对方框并试画"
	}
	if len(m.pens) > 1 {
		if _, err := probeRowBounds(m.origin, len(m.pens), m.gap); err != nil {
			return err.Error()
		}
	}
	return a.outputCalibrationProblem()
}

func (a *appState) receiptHint() string {
	if msg := a.receiptProblem(); msg != "" {
		return msg
	}
	m := a.measured.Get()
	return fmt.Sprintf("第 %d 框 · %s · 中心接触 Z %.3f mm · 仅画本笔", m.slot+1, m.pen().color.Name, m.base)
}

func (a *appState) depthsFor(kind penKind) depthSelection {
	d := a.appliedDepths.Get()
	if kind != a.penKind.Get() {
		d = a.storedCalibration.forPen(kind).Depths
	}
	if d.Count > 0 {
		return d
	}
	// A manually edited Z ladder has no contact datum. Preserve its intervals
	// and treat the lightest stroke as first contact.
	if kind == brush {
		p, down := a.pressureSettings(), a.penDownZ.Get()
		if a.penKind.Get() != brush {
			other := a.otherProfile()
			p, down = other.Pressure, other.PenDownZ
		}
		if p.Count > 1 {
			c := plotConfig{Pressure: p, PenDownZ: down}
			d.Count = p.Count
			for i := range d.Count {
				d.Ticks[i] = int(math.Round((c.pressureZ(d.Count-1) - c.pressureZ(i)) / depthTick))
			}
			return d
		}
	}
	return depthSelection{Count: 1}
}

func (a *appState) probeDepths() depthSelection {
	if !a.rowActive() || a.probeSlot.Get() < 0 {
		return a.contactDepths()
	}
	p := a.probePens.Get()[a.probeSlot.Get()]
	if p.profile.Depths.Count != 0 {
		return p.profile.Depths
	}
	return a.depthsFor(p.kind)
}

func (m *probeReceipt) heights() ([4]float64, float64, error) {
	if err := validateLiftOffset(m.liftOffset); err != nil {
		return [4]float64{}, 0, err
	}
	z, err := m.depths.adjustedHeights(m.level, m.base)
	if err != nil {
		return z, 0, err
	}
	up := liftAbove(m.base+m.level.peakCorrection(), m.liftOffset)
	if up+finalPenLiftMM > 256 {
		return z, 0, errors.New("抬笔 Z 上方不足 20 mm，请减小抬笔偏移")
	}
	return z, up, nil
}

func (a *appState) measuredJob(job plotJob, m *probeReceipt) (plotJob, error) {
	if m == nil || m.level != a.level.Peek() || m.pen().color != job.pen() {
		return plotJob{}, errors.New("请为当前画笔重新确认接触 Z")
	}
	d := m.depths
	p := m.pen().profile
	if inks := job.Config.inks; inks != nil && (inks.profiles[job.pen().Hex] != p || p.Depths.Count > 0 && d != p.Depths) {
		return plotJob{}, errors.New("笔压档位已变化，请重新试画")
	}
	z, up, err := m.heights()
	if err != nil {
		return plotJob{}, err
	}
	source := job.Config
	cfg := &job.Config
	cfg.PenDownZ = z[0]
	cfg.PenUpZ = up
	cfg.CurrentX, cfg.CurrentY, cfg.CurrentZ = a.machineX.Peek(), a.machineY.Peek(), a.machineZ.Peek()
	cfg.Pressure = pressureProfile{pressureTones: evenTones(d.Count), Widths: p.Widths}
	copy(cfg.Pressure.ExtraZ[:], z[1:d.Count])
	if d.Count > 1 {
		job.PathZ = slices.Clone(job.PathZ)
	}
	if err := job.resolvePressure(source); err != nil {
		return plotJob{}, err
	}
	if m.level != (levelMap{}) {
		job.Level = &m.level
	}
	effective := job
	effective.ArcPaths, err = arcPathsForJob(job)
	if err == nil {
		err = validateJob(effective)
	}
	return job, err
}
