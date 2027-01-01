package main

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A height confirmation belongs to the mounted pen, never to an image or
// the settings file. The editor can already contain the next sheet at FINISH.
type dailyFlow struct {
	sheetDone, openInks                                           *ui.Signal[bool]
	printedLayout                                                 sheetLayout
	deviceScroll, homeSection, jogSection, drawSection            ui.Element
	penSection, labSection, labMotion, sampleSection, probeResult ui.Element
	previousZoom, previousPanX, previousPanY                      float64
	changeLift                                                    *ui.Signal[float64]
	previewPens                                                   *ui.Memo[[]passPen]
	probePens                                                     *ui.Signal[[]passPen]
	probeSlot                                                     *ui.Signal[int]
	probeGap                                                      *ui.Signal[float64]
	measured                                                      *ui.Signal[*probeReceipt]
	changingPen                                                   *ui.Signal[bool]
}

func (a *appState) initDailyFlow() {
	a.sheetDone = ui.NewSignal(false)
	a.printedLayout.revision = -1
	a.openInks = ui.NewSignal(false)
	a.probePens = ui.NewSignalFunc[[]passPen](nil, slices.Equal[[]passPen])
	a.probeSlot = ui.NewSignal(0)
	a.probeGap = ui.NewSignal(4.)
	a.measured = ui.NewSignal[*probeReceipt](nil)
	a.changingPen = ui.NewSignal(false)
	a.changeLift = ui.NewSignal(0.)
}

// Numeric edits to the active layer do not change the layer stack revision.
type sheetLayout struct {
	revision int
	anchor   point
	active   artworkLayer
}

func (a *appState) currentLayout() sheetLayout {
	layout := sheetLayout{revision: a.layerRevision.Get(), anchor: a.placementXY.Get()}
	if !a.updatingLayers && a.image.Get() != nil {
		layout.active = a.activeLayer()
		layout.active.src = nil // The revision covers image replacement. Don't retain an old bitmap.
	}
	return layout
}

func (a *appState) nextSheetReady() bool {
	return a.sheetDone.Get() && a.homed.Get() && !a.scanning.Get() && !a.calibrationLocked() && a.currentLayout() == a.printedLayout
}

func (a *appState) finishSheet() {
	if a.inPressureLab() {
		a.labPrinted.Set(true)
		a.penHeightsConfirmed.Set(false)
		a.ctx.Post(a.focusProbe)
		a.revealSamples()
		return
	}
	if a.printedLayout.revision >= 0 && a.currentLayout() == a.printedLayout {
		a.sheetDone.Set(true)
	}
}

func (a *appState) revealDevice(section *ui.Element) {
	a.showDevice.Set(true)
	// The panel may have been collapsed; use the freshly mounted reference.
	a.ctx.Post(func() {
		if !a.showDevice.Peek() || !a.deviceScroll.Valid() {
			return
		}
		if section == nil {
			a.deviceScroll.ScrollTo(0, 0)
		} else if section.Valid() {
			section.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Start})
		}
	})
}

func (a *appState) showPens() {
	a.editorTab.Set(0)
	a.finalPreview.Set(false)
	a.preprocessPinned.Set(false)
	a.openInks.Set(true)
	a.ctx.Post(func() {
		if !a.scanning.Peek() && a.penSection.Valid() {
			a.penSection.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Start})
		}
	})
}

func (a *appState) openPressureLab() {
	if a.calibrationLocked() {
		return
	}
	a.resetSamples()
	a.calibrationMode.Set(pressureLab)
	a.editorTab.Set(1)
}

func (a *appState) revealProbe() {
	if a.inPressureLab() {
		a.revealLab(&a.labMotion)
	} else {
		a.revealDevice(&a.jogSection)
	}
}

func (a *appState) revealLab(section *ui.Element) {
	a.ctx.Post(func() {
		if a.inPressureLab() && section.Valid() {
			section.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Start})
		}
	})
}

func (a *appState) backToDrawing() {
	if a.calibrationLocked() {
		return
	}
	lab := a.inPressureLab()
	a.editorTab.Set(0)
	if !lab {
		a.revealDevice(&a.drawSection)
	}
}

type workStep struct {
	stage, hint, action string
}

func (a *appState) workStep() workStep {
	switch {
	case a.uncertain.Get() || a.needsStopConfirmation.Get():
		return workStep{"检查设备", "请在机身确认任务已停止、打印头已停稳且无告警。", "复核状态"}
	case a.sdActive.Get() && a.sdStartDelayed.Get():
		return workStep{"启动未确认", a.status.Get(), "复核状态"}
	case a.sdUploading.Get() || a.sdActive.Get() && !a.sdObserved.Get():
		return workStep{"启动绘制", a.status.Get(), "查看任务"}
	case a.directActive.Get() || a.sdActive.Get():
		return workStep{"绘制中", a.status.Get(), "查看任务"}
	case a.busy.Get():
		return workStep{"设备操作中", a.status.Get(), "查看状态"}
	case !a.connected.Get():
		return workStep{"01  开工", "连接后核对当前位置。无法核对时，请拆笔并清空热床后归零。", "去连接"}
	case a.awaitingHome.Get():
		return workStep{"确认回中", "目视核对 X128、Y128、Z90 已停稳，再确认就位。", "核对位置"}
	case !a.homed.Get():
		return workStep{"01  确认位置", "坐标准确可直接确认。否则取下画笔，清空热床后归零。", "核对位置"}
	case !a.surfaceReady.Get() || a.clearBed.Get():
		return workStep{"02  装笔", "安装第一支画笔并固定纸张，再确认纸笔就位。", "确认装笔"}
	case a.scanning.Get():
		if a.testingSquare() && a.contactZ.Get() >= 0 {
			return workStep{"检查方框", fmt.Sprintf("本次 Z %.3f mm。首次四边连续出墨时确认；缺边则再降一级。", a.contactZ.Get()), "查看试画结果"}
		}
		switch a.calibrationMode.Get() {
		case adjustContact:
			if a.probeSlot.Get() < 0 && a.rowActive() {
				return workStep{"选择当前笔", fmt.Sprintf("共 %d 支笔。点击方框或左侧笔名，先画已安装的那支。", a.rowCount()), "放大方框"}
			}
			return workStep{"接触 Z", "定位后逐级试画，画内会留墨。首次四边连续出墨时确认。", "查看 Z 点动"}
		case pressureLab:
			if a.labContact.Get() < 0 {
				return workStep{"笔压扫描", "在纸面空白处选点试画，不改正式画纸高度。", "查看 Z 点动"}
			}
			if a.labPrinted.Get() {
				if d := a.sampleDepths(); d.Count > 0 && !a.labDraftChanged() {
					return workStep{"笔压已保存", fmt.Sprintf("%s · %d 档。换回正式画纸后再测接触 Z，等高线不变。", a.penName.Get(), d.Count), "返回画布"}
				}
				return workStep{"样线完成", "对照纸面从上往下选线。填写实测线宽，再保存笔压。", "查看选档"}
			}
			return workStep{"笔压扫描", "核对步进与线距，画线后按纸上效果选档。", "去画样线"}
		case readLadder:
			return workStep{"等高线", "录入纸面样本。只更新底图可保留原有笔压。", "返回画布"}
		default:
			return workStep{"校准图样", "确认图样位置、落笔高度和抬笔净空，再发送。", "查看任务"}
		}
	case a.nextSheetReady():
		if a.penHeightsConfirmed.Get() || a.measured.Get() != nil {
			return workStep{"本张完成", "确认回中停稳后换纸。同笔、同纸厚沿用本次接触 Z。", "换纸后选图"}
		}
		return workStep{"本张完成", "确认回中停稳后换纸。换笔后请重新测接触 Z。", "换纸后选图"}
	case a.image.Get() == nil:
		return workStep{"03  选图", "导入或拖入图片，调整尺寸、轮廓与排线。多笔作品可按 HSL 范围分笔。", "选择图片"}
	case a.previewBusy.Get():
		return workStep{"03  调图", "正在计算笔迹，可继续调整参数。", "分配画笔"}
	case len(a.preview.Get().Paths) == 0:
		if msg := a.emptyLineMessage(); msg != "" && a.preview.Get().OutSegments == 0 {
			return workStep{"03  调图", msg, "分配画笔"}
		}
		return workStep{"03  调图", "没有可绘制的笔迹。请检查图层、尺寸和轮廓参数。", "画笔与轮廓"}
	case a.drawingUnavailableReason() == "":
		return workStep{"05  就绪", a.readyHint(), "查看并绘制"}
	case a.preview.Get().OutSegments > 0 && !a.clipApproved.Get():
		return workStep{"03  调图", "画面越界。请先调整位置或明确允许裁切。", "查看任务"}
	case a.penHeightsConfirmed.Get() && !a.needsPenProbe():
		return workStep{"检查参数", a.drawingUnavailableReason(), "查看任务"}
	default:
		return workStep{"04  对高", "选择试画位置，首次四边连续出墨时确认接触 Z。", "换纸调高"}
	}
}

func (a *appState) readyHint() string {
	if a.needsPenProbe() {
		p := a.measured.Get()
		return fmt.Sprintf("已装 %s · 第 %d 框 · 中心接触 Z %.3f mm。每笔完成后回中。", p.pen().color.Name, p.slot+1, p.base)
	}
	return fmt.Sprintf("%s · 落笔 Z %.3f / 抬笔 Z %.3f mm · 同笔同纸厚无需重标。", a.singleInk.Get().pen(0).Name, a.penDownZ.Get(), a.penUpZ.Get())
}

func (a *appState) followStep() {
	action := a.workStep().action
	if a.inPressureLab() {
		switch action {
		case "确认装笔", "核对位置":
			if action == "确认装笔" || a.awaitingHome.Peek() {
				a.revealLab(&a.labSection)
				return
			}
		case "查看状态", "查看任务", "去画样线":
			a.revealProbe()
			return
		case "查看试画结果":
			a.revealLab(&a.probeResult)
			return
		}
	}
	switch action {
	case "去连接", "复核状态":
		a.revealDevice(nil)
	case "查看状态":
		a.showDevice.Set(true)
	case "核对位置", "确认装笔":
		a.revealDevice(&a.homeSection)
	case "选择图片", "换纸后选图":
		a.openImage(a.nextSheetReady())
	case "换纸调高":
		a.reviewContact()
	case "查看 Z 点动":
		a.revealProbe()
	case "查看试画结果":
		a.revealDevice(&a.probeResult)
	case "放大方框":
		a.focusProbe()
	case "查看任务":
		if a.testingSquare() {
			a.revealDevice(&a.jogSection)
		} else {
			a.revealDevice(&a.drawSection)
		}
	case "分配画笔", "画笔与轮廓":
		a.showPens()
	case "返回画布":
		a.backToDrawing()
	case "查看选档":
		a.revealSamples()
	default:
		a.revealDevice(&a.drawSection)
	}
}

func workflowBar(a *appState) {
	step := ui.NewMemo(a.workStep)
	ui.Row().Style(panelStyle, s.NoShrink(true), s.Align(s.Center), s.Padding(6, 12), s.Gap(10)).Children(func() {
		ui.Text(func() string { return step.Get().stage }).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(sectionColor), s.NoShrink(true))
		ui.Box().Style(s.Width(1), s.Height(20), s.Background(s.Palette.Border))
		hint := func() string { return step.Get().hint }
		ui.Text(hint).Style(s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…"), s.FontSize(13), s.TextColor(mutedColor)).Tooltip(hint)
		ui.Show(a.scanning, func() {
			ui.Show(func() bool { return step.Get().action != "返回画布" }, func() {
				ui.Button("返回绘制").Disabled(a.calibrationLocked).OnClick(a.backToDrawing)
			})
		}, func() {
			ui.Button("画笔分配").OnClick(a.showPens)
			ui.Show(func() bool { return step.Get().action != "换纸调高" }, func() {
				ui.Button("换纸调高").Disabled(func() bool { return a.calibrationLocked() || a.previewBusy.Get() }).OnClick(a.reviewContact)
			})
		})
		ui.PrimaryButton(func() string { return step.Get().action }).OnClick(a.followStep)
	})
}
