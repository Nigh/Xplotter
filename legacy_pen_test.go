package main

import "strconv"

// Load an inactive slot from a pre-library settings file for migration tests.
func (a *appState) switchPen(kind penKind) {
	if a.calibrationLocked() || kind != a.penKind.Peek().other() {
		return
	}
	a.beforeSwitch = a.settingsSnapshot()
	if err := a.beforeSwitch.penSettings.validate(a.beforeSwitch.PenKind); err != nil {
		a.errorText.Set("切换前请修正画笔参数：" + err.Error())
		return
	}
	p := a.beforeSwitch.OtherPen
	active, initial := a.storedCalibration.activePen(kind)
	active.restore(&p)
	m := active.Level

	a.updatingPen.Set(true)
	a.otherPen.Set(a.beforeSwitch.penSettings)
	a.penKind.Set(kind)
	a.penWidth.Set(p.PenWidth)
	a.zResolution.Set(p.ZResolution)
	a.labContact.Set(-1)
	a.resetSamples()
	a.labStep.Set(p.Strip.Step)
	a.labSpacing.Set(p.Strip.Spacing)
	a.labLines.Set(p.Strip.Lines)
	a.adaptivePressure.Set(p.Adaptive)
	a.penDownZ.Set(p.PenDownZ)
	a.pressureCount.Set(float64(p.Pressure.Count))
	for i, g := range p.Pressure.Gray {
		a.pressureGray[i].Set(float64(g))
		a.pressureWidth[i].Set(p.Pressure.Widths[i])
	}
	for i, v := range p.Pressure.ExtraZ {
		a.extraZ[i].Set(v)
	}
	a.needsSelection.Set(active.NeedsSelection)
	a.initialPressure.Set(initial)
	a.appliedDepths.Set(active.Depths)
	a.depths.Set(active.Depths)
	a.invalidateContact()
	a.contacts.Set(contactSeries{})
	a.printedContacts = contactSeries{}
	a.contactDraft.Set(a.centerContactZ.Peek())
	a.levelDrag.box = levelMap{}
	a.levelBox.Set(levelDraftBox(m, kind == brush))
	a.lastLevel.Set(m)
	a.sampleIndex.Set(12)
	for i, count := range a.levelCounts {
		text := ""
		if m.W != 0 {
			text = strconv.Itoa(m.Counts[i])
		}
		count.Set(text)
	}
	mode, startZ := drawLadder, p.PenDownZ
	if m.W != 0 {
		mode, startZ = readLadder, m.BaseZ
	}
	a.calibrationZ.Set(startZ)
	if a.adjustingContact() {
		a.initProbeRow(a.editGeometry)
	} else if !a.inPressureLab() {
		a.calibrationMode.Set(mode)
	}
	a.penHeightsConfirmed.Set(false)
	a.updatingPen.Set(false)
}
