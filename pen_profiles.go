package main

import (
	"fmt"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *appState) calibrationDraft() bool {
	if a.contactZ.Peek() >= 0 || a.contactDraft.Peek() != a.centerContactZ.Peek() || a.depths.Peek() != a.appliedDepths.Peek() {
		return true
	}
	if c := a.contacts.Peek(); c.Count != 0 && c != a.printedContacts {
		return true
	}
	// A blank or malformed entry is still a draft, even for a zero sample.
	r := a.entries.Peek()
	expected := 0
	if a.levelActive() {
		expected = len(r.data.Counts)
	}
	return r.invalid != 0 || r.data != a.level.Peek() || r.filled != expected
}

func (a *appState) switchPen(kind penKind) {
	if a.calibrationLocked() || kind != a.penKind.Peek().other() {
		return
	}
	if a.calibrationDraft() {
		a.pendingPen.Set(kind)
		return
	}
	a.applyPen(kind)
}

func (a *appState) applyPen(kind penKind) {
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
	z := p.PenDownZ
	for _, extra := range p.Pressure.ExtraZ[:p.Pressure.Count-1] {
		z = max(z, extra)
	}
	p.PenUpZ = max(p.PenUpZ, liftAbove(z+m.peakCorrection()))

	a.updatingPen.Set(true)
	a.otherPen.Set(a.beforeSwitch.penSettings)
	a.pendingPen.Set("")
	a.penKind.Set(kind)
	a.penWidth.Set(p.PenWidth)
	a.zResolution.Set(p.ZResolution)
	a.adaptivePressure.Set(p.Adaptive)
	a.penDownZ.Set(p.PenDownZ)
	a.pressureCount.Set(float64(p.Pressure.Count))
	for i, g := range p.Pressure.Gray {
		a.pressureGray[i].Set(float64(g))
	}
	for i, v := range p.Pressure.ExtraZ {
		a.extraZ[i].Set(v)
	}
	a.penUpZ.Set(p.PenUpZ)
	a.needsSelection.Set(active.NeedsSelection)
	a.initialPressure.Set(initial)
	a.appliedDepths.Set(active.Depths)
	a.depths.Set(active.Depths)
	a.invalidateContact()
	a.contacts.Set(contactSeries{})
	a.printedContacts = contactSeries{}
	a.contactDraft.Set(a.centerContactZ.Peek())
	a.levelDrag.box = levelMap{}
	a.levelBox.Set(levelDraftBox(m, kind))
	a.lastLevel.Set(m)
	a.sampleIndex.Set(12)
	for i, count := range a.levelCounts {
		text := ""
		if m.W != 0 {
			text = strconv.Itoa(m.Counts[i])
		}
		count.Set(text)
	}
	if m.W != 0 {
		a.calibrationZ.Set(m.BaseZ)
		a.calibrationMode.Set(readLadder)
	} else {
		a.calibrationZ.Set(p.PenDownZ)
		a.calibrationMode.Set(drawLadder)
	}
	a.penHeightsConfirmed.Set(false)
	a.updatingPen.Set(false)
	a.status.Set("已切换至" + kind.label() + "，请重新确认高度")
}

func penKindControls(a *appState) {
	choice := ui.NewSignal(a.penKind.Peek().label())
	ui.Watch(a.penKind.Get, func(kind, _ penKind) { choice.Set(kind.label()) })
	ui.Watch(choice.Get, func(label, _ string) {
		if kind := a.penKind.Peek(); kind.label() != label {
			a.switchPen(kind.other())
			choice.Set(a.penKind.Peek().label())
		}
	})
	ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Text("笔型").Style(s.FontSize(13), s.Grow(1))
		ui.Select(choice, []string{gel.label(), brush.label()}).Label("笔型").Disabled(a.calibrationLocked)
	})
	ui.Show(func() bool { return a.pendingPen.Get() != "" }, func() {
		ui.Text("切换笔型将丢弃未应用的校准记录").Role(ui.RoleAlert).Style(hintStyle, s.TextColor(s.Palette.Danger))
		ui.Row().Style(s.Gap(6)).Children(func() {
			ui.PrimaryButton("确认切换").Disabled(a.calibrationLocked).OnClick(func() { a.applyPen(a.pendingPen.Peek()) })
			ui.Button("取消").OnClick(func() { a.pendingPen.Set("") })
		})
	})
	ui.Text(func() string {
		if a.needsSelection.Get() {
			return reselectPressure
		}
		if a.initialPressure.Get() {
			return "共用底图 · 初始下压 0 mm，可直接选档"
		}
		if a.penKind.Get() == gel {
			return "中性笔 · 轮廓和排线共用一档笔压"
		}
		return fmt.Sprintf("秀丽笔 · 当前 %d 档，可选 1–4 档", a.pressureLevels())
	}).Style(hintStyle)
}
