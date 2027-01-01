package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type contactSeries struct {
	Count int
	Z     [5]float64
}

var contactPoints = [...]struct {
	name   string
	sample int
}{
	{"左上", 0}, {"右上", 4}, {"右下", 24}, {"左下", 20}, {"中心", 12},
}

const (
	contactFeed = 2500
	// Leave 2 mm between the square and each neighboring ladder's longest tick.
	contactOffsetX = levelHalfWidth + 2
	contactMinW    = 2*levelInsetX + 4*(2*contactOffsetX+probeSideMM)
)

func contactCorner(m levelMap, index int) point {
	sample := contactPoints[index].sample
	c := m.sample(sample)
	x := c.x + contactOffsetX
	if sample%5 == 4 {
		x = c.x - contactOffsetX - probeSideMM
	}
	return point{math.Round(x*1000) / 1000, math.Round((c.y-probeSideMM/2.0)*1000) / 1000}
}

func (a *appState) invalidateContact() {
	a.contactRevision++
	a.probeJogged.Set(false)
	a.contactZ.Set(-1)
}

func (a *appState) probeOffset() float64 {
	if a.changingPen.Get() {
		return a.changeLift.Get()
	}
	return a.liftOffset.Get()
}

// Positioning and coarse approach need an absolute safety floor. A relative
// offset is never an approach target for an unmeasured sheet or a new pen.
func (a *appState) probeLift() float64 {
	up := defaultPlotConfig().PenUpZ
	if a.changingPen.Get() {
		m := a.colorRun.plan
		return max(up, liftAbove(m.base+m.level.peakCorrection(), a.changeLift.Get()))
	}
	if a.adjustingContact() && !a.rowActive() && a.centerContactZ.Get() >= 0 {
		return a.penUpZ.Get()
	}
	return max(up, a.penUpZ.Get())
}

func (a *appState) trialLift(z float64) float64 {
	if a.adjustingContact() {
		m := a.level.Get()
		z = z - m.correction(a.probePoint()) + m.peakCorrection()
	}
	return liftAbove(z, a.probeOffset())
}

func (a *appState) contactReady() string {
	mode := a.calibrationMode.Get()
	if !a.scanning.Get() || mode != drawLadder && !a.testingSquare() {
		return "请进入校准图样页面"
	}
	if mode == drawLadder && a.levelBox.Get().W < contactMinW {
		return fmt.Sprintf("请将校准框加宽至至少 %.0f mm，避免五点试画与刻度重叠", contactMinW)
	}
	if msg := a.motionBlock(true); msg != "" {
		return msg
	}
	if !a.homed.Get() || !a.surfaceReady.Get() || a.clearBed.Get() {
		return "请先确认机器位置、画纸和画笔已就位"
	}
	if err := validateLiftOffset(a.probeOffset()); err != nil {
		return err.Error()
	}
	if a.testingSquare() {
		if mode == adjustContact {
			if a.levelActive() && !a.level.Get().valid() || a.calibrationLoadError.Get() != "" {
				return "请先修复无效的等高线底图"
			}
			if a.rowActive() && (a.probeSlot.Get() < 0 || a.probeSlot.Get() >= a.rowCount()) {
				return "请先选择已安装的画笔"
			}
			if reason := a.rowProblem(a.rowOrigin()); reason != "" {
				return reason
			}
		}
		if _, err := a.probeBox(); err != nil {
			return err.Error()
		}
		return ""
	}
	if a.contacts.Get().Count == len(contactPoints) {
		return "五点试画已完成"
	}
	if !a.levelFrame().valid() {
		return "请调整校准框"
	}
	return ""
}

// Call only after contactReady: the five-point series may have ended.
func (a *appState) contactStart() point {
	if a.testingSquare() {
		return a.probePoint()
	}
	return contactCorner(a.levelFrame(), a.contacts.Get().Count)
}

func (a *appState) atContactStart() bool {
	return a.contactReady() == "" && a.contactStart() == (point{a.machineX.Get(), a.machineY.Get()})
}

func (a *appState) contactTarget() float64 {
	z := a.contactZ.Get()
	probe := a.testingSquare()
	// An explicit Z jog starts a new descent without losing the last square.
	if z < 0 || probe && a.probeJogged.Get() {
		z = a.machineZ.Get()
	}
	step := .1
	if probe {
		step = a.probeStep.Get()
	}
	target := math.Round((z-step)*1000) / 1000
	if a.inPressureLab() && z >= 0 {
		return max(0, target)
	}
	return target
}

func (a *appState) contactProblem() string {
	if msg := a.contactReady(); msg != "" {
		return msg
	}
	z := a.contactTarget()
	_, _, err := a.contactStroke(a.contactStart(), z, a.trialLift(z))
	if err != nil {
		return err.Error()
	}
	return ""
}

func (a *appState) contactDrawFeed() float64 {
	if a.testingSquare() {
		return a.drawFeed.Get()
	}
	return contactFeed
}

func (a *appState) contactStroke(p point, z, up float64) (string, float64, error) {
	if p != (point{a.machineX.Get(), a.machineY.Get()}) {
		return "", 0, errors.New("请先点击「抬笔并定位到试画起点」。")
	}
	probe := a.testingSquare()
	if !probe && a.contactZ.Get() < 0 && !a.probeJogged.Get() && a.machineZ.Get() >= min(plotHomeZ, a.probeLift()) {
		return "", 0, errors.New("请用 Z 点动调整至刚好不触纸。")
	}
	if probe && !inSettingsRange(a.probeStep.Get(), depthTick, .1) {
		return "", 0, errors.New("试画下降步距须为 0.005–0.100 mm")
	}
	if z < 0 {
		return "", 0, errors.New("下一次试画将低于 Z 0，已停止下降")
	}
	if !finite(z) || z > plotHomeZ {
		return "", 0, errors.New("试画 Z 过高，请用 Z 点动调整至刚好不触纸")
	}
	if probe {
		box, err := a.probeBox()
		if err != nil {
			return "", 0, err
		}
		m := a.level.Get()
		if a.inPressureLab() {
			m = levelMap{}
		}
		return probeGCode(m, box, z, up, a.contactDrawFeed())
	}
	if !validPenHeights(z, up, 256) {
		return "", 0, errors.New("试画抬笔高度超出安全范围，请检查抬笔偏移")
	}
	code := fmt.Sprintf("G90\nG1 Z%.3f F120\nG1 X%.3f F%.0f\nG1 Y%.3f\nG1 X%.3f\nG1 Y%.3f\nG0 Z%.3f F1200\nM400",
		z, p.x+probeSideMM, a.contactDrawFeed(), p.y+probeSideMM, p.x, p.y, up)
	return code, 4 * probeSideMM, nil
}

// A probe is referenced to the selected corner, not the bed center. Modal
// feed and the unchanged axis are omitted to fit one printer packet.
func probeGCode(m levelMap, box [5]point, z, up, feed float64) (string, float64, error) {
	bounds, _ := plotBounds(defaultPlotConfig())
	want, err := probeRectangle(box[0], bounds)
	if err != nil || box != want || m != (levelMap{}) && !m.valid() {
		return "", 0, errors.New("试画正方形或调平底图无效")
	}
	if !inSettingsRange(feed, 60, maxDrawFeed) {
		return "", 0, errors.New("绘制速度超出安全范围")
	}
	job := plotJob{Level: &m, Paths: [][]point{box[:]}, Config: plotConfig{PenDownZ: z}}
	var code strings.Builder
	var prev levelMove
	var distance float64
	lift := commandZ(up)
	for q := range job.leveledPath(0, m.height(box[0])) {
		if !pointInRect(bounds, q.point) || !inSettingsRange(q.z, 0, plotHomeZ) {
			return "", 0, errors.New("试画路径超出绘制区或调平后 Z 超出 0–90 mm")
		}
		if !validPenHeights(q.z, up, 256) {
			return "", 0, errors.New("正方形调平后净空不足 0.1 mm 或抬笔超限，请检查抬笔偏移")
		}
		q.z = commandZ(q.z)
		if code.Len() == 0 {
			fmt.Fprintf(&code, "G90\nG1 Z%.3f F120\n", q.z)
		} else {
			axis, value := 'X', q.x
			if q.x == prev.x {
				axis, value = 'Y', q.y
			}
			fmt.Fprintf(&code, "G1 %c%.3f Z%.3f", axis, value, q.z)
			if distance == 0 {
				fmt.Fprintf(&code, " F%.0f", feed)
			}
			code.WriteByte('\n')
			distance += math.Hypot(math.Hypot(q.x-prev.x, q.y-prev.y), q.z-prev.z)
		}
		prev = q
	}
	fmt.Fprintf(&code, "G0 Z%.3f F1200\nM400", lift)
	if _, err := formatGCode(code.String()); err != nil {
		return "", 0, err
	}
	return code.String(), distance, nil
}

func contactControls(a *appState) {
	ui.Text(func() string {
		n := a.contacts.Get().Count
		if n == len(contactPoints) {
			return "五点试画 · 已完成 5/5"
		}
		return fmt.Sprintf("五点试画 · 第 %d/5 点 · %s", n+1, contactPoints[n].name)
	}).Style(s.FontWeight(s.Semibold))
	ui.Text(fmt.Sprintf("%d × %d mm 正方形 · %d mm/min", probeSideMM, probeSideMM, contactFeed)).Style(hintStyle)
	contactMotionControls(a, false)
	ui.Show(func() bool { return a.contactZ.Get() >= 0 }, func() {
		ui.Text(func() string {
			return fmt.Sprintf("本次 Z %.3f mm · 四边连续出墨后确认", a.contactZ.Get())
		}).Style(hintStyle)
		ui.PrimaryButton("确认正方形完整").Disabled(func() bool {
			return a.calibrationLocked() || a.contactReady() != ""
		}).OnClick(func() {
			if a.calibrationLocked() || a.contactReady() != "" || a.contactZ.Peek() < 0 {
				return
			}
			c := a.contacts.Peek()
			c.Z[c.Count] = a.contactZ.Peek()
			c.Count++
			a.contactZ.Set(-1)
			a.contacts.Set(c)
			if c.Count < len(contactPoints) {
				a.status.Set("已确认，请定位至下一点：" + contactPoints[c.Count].name)
			} else {
				a.status.Set("五点试画已完成，请检查扫描范围")
			}
		})
	})
	contactHistory(a)
}

func (a *appState) probeLocked() bool {
	return a.busy.Get() || a.sdActive.Get() || a.waitingForPen.Get() && !a.changingPen.Get()
}

func contactMotionControls(a *appState, probe bool) {
	if probe {
		ui.Text("1 · 确认净空后定位").Style(panelTitleStyle)
		liftOffsetControl(a)
	}
	ui.Text(func() string {
		if reason := a.contactReady(); reason != "" {
			return reason
		}
		p := a.contactStart()
		return fmt.Sprintf("起点 X %.3f · Y %.3f mm。确认移动路径无障碍。", p.x, p.y)
	}).Style(hintStyle)
	ui.Button("抬笔并定位到试画起点").Disabled(func() bool {
		return a.probeLocked() || a.contactReady() != "" || !inSettingsRange(a.probeLift(), minLiftOffset, 256)
	}).OnClick(func() { a.moveContact(false) })
	label := "下降 0.1 mm 并试画正方形"
	if probe {
		ui.Text("2 · 点动 Z 靠近纸面（可选）").Style(panelTitleStyle)
		zJogControls(a, func() bool { return !a.atContactStart() })
		ui.Text("3 · 逐级试画，完成后自动抬笔").Style(panelTitleStyle)
		labeledNumber("试画下降步距 mm", a.probeStep, depthTick, .1, depthTick, "每次只下降一级，修改后从上次试画 Z 继续", a.probeLocked)
		label = "下降一级并试画正方形"
	}
	problem := ui.NewMemo(a.contactProblem)
	if !probe {
		ui.Text("定位后用「绘图仪」的 Z− 点动至刚好不触纸。每次试画后自动抬笔。").Style(hintStyle)
	}
	ui.Text(func() string {
		if msg := problem.Get(); msg != "" {
			return msg
		}
		if a.inPressureLab() && a.contactTarget() == 0 {
			return "下一次试画 Z 0.000 mm · 已到下限，不再向下移动"
		}
		return fmt.Sprintf("下一次试画 Z %.3f mm · 等停稳后再操作", a.contactTarget())
	}).Style(hintStyle)
	ui.Button(label).Disabled(func() bool { return a.probeLocked() || problem.Get() != "" }).OnClick(func() { a.moveContact(true) })
}

func contactHistory(a *appState) {
	ui.Show(func() bool { return a.contacts.Get().Count > 0 }, func() {
		ui.Text(func() string {
			c := a.contacts.Get()
			text := "已确认 Z（mm）"
			for i, z := range c.Z[:c.Count] {
				if i%2 == 0 {
					text += "\n"
				}
				text += fmt.Sprintf("%s %.3f　", contactPoints[i].name, z)
			}
			return text
		}).Style(hintStyle)
	})
	ui.Button("重置五点试画").Disabled(func() bool {
		return a.calibrationLocked() || a.contacts.Get().Count == 0 && a.contactZ.Get() < 0
	}).OnClick(func() {
		a.contactZ.Set(-1)
		a.contacts.Set(contactSeries{})
		a.printedContacts = contactSeries{}
		a.penHeightsConfirmed.Set(false)
		a.status.Set("五点试画已重置，请从左上开始")
	})
}

func (a *appState) reviewContact() {
	if a.calibrationLocked() || !a.scanning.Peek() && (a.previewBusy.Peek() || a.prepareShapeOutput(a.reviewContact)) {
		return
	}
	fromScrap := a.inPressureLab() && a.labContact.Peek() >= 0
	a.inkTool.Set(inkTools[0])
	a.calibrationMode.Set(adjustContact)
	a.editorTab.Set(1)
	if fromScrap {
		a.revealDevice(&a.homeSection)
	} else if a.connected.Peek() && a.homed.Peek() && a.surfaceReady.Peek() {
		a.revealDevice(&a.jogSection)
	}
}

func contactReviewControls(a *appState) {
	ui.Show(func() bool { return !a.scanning.Get() && !a.waitingForPen.Get() }, func() {
		ui.Button("任意点复核接触 Z").Disabled(func() bool { return a.calibrationLocked() || a.previewBusy.Get() }).OnClick(a.reviewContact)
		ui.Text(func() string {
			if a.needsPenProbe() {
				return a.receiptHint()
			}
			return "同笔同纸厚可沿用。换笔、改变装夹或纸厚后请重新测量。"
		}).Style(hintStyle)
	})
}

func (a *appState) probeBase() float64 {
	m := a.level.Get()
	return a.contactZ.Get() - m.correction(a.probePoint())
}

func (a *appState) canConfirmProbe() bool {
	if a.probeLocked() || a.calibrationMode.Get() != adjustContact || a.contactZ.Get() < 0 || !a.atContactStart() {
		return false
	}
	m := a.probeMeasurement()
	_, _, err := m.heights()
	return err == nil
}

func (a *appState) probeMeasurement() probeReceipt {
	return probeReceipt{level: a.level.Get(), base: a.probeBase(), depths: a.probeDepths(), liftOffset: a.probeOffset()}
}

func (a *appState) confirmProbe() {
	if !a.canConfirmProbe() {
		return
	}
	base := a.probeBase()
	if a.rowActive() {
		m := a.probeMeasurement()
		m.pens, m.slot = a.probePens.Peek(), a.probeSlot.Peek()
		m.origin, m.gap = a.rowOrigin(), a.probeGap.Peek()
		a.measured.Set(&m)
		a.invalidateContact()
		a.status.Set(fmt.Sprintf("%s · 第 %d 框已确认。请核对后绘制当前笔。", m.pen().color.Name, m.slot+1))
		if a.changingPen.Peek() {
			a.revealDevice(&a.jogSection)
		} else {
			a.backToDrawing()
		}
		return
	}
	a.applyContactBase(base)
	if a.image.Peek() == nil || a.contactZ.Peek() >= 0 || a.centerContactZ.Peek() != base || a.needsSelection.Peek() {
		return
	}
	a.backToDrawing()
	// Let the lift and profile watchers settle before accepting the explicit
	// confirmation. A concurrent physical change must still invalidate it.
	kind, level, depths := a.penKind.Peek(), a.level.Peek(), a.appliedDepths.Peek()
	pen := a.singleInk.Peek()
	a.ctx.Post(func() {
		if a.singleInk.Peek() == pen && a.level.Peek() == level && a.appliedDepths.Peek() == depths && a.homed.Peek() && a.surfaceReady.Peek() && a.penKind.Peek() == kind &&
			a.centerContactZ.Peek() == base && !a.scanning.Peek() && a.pressureProblem() == "" {
			a.penHeightsConfirmed.Set(true)
			a.status.Set("接触 Z 与笔高已确认。同笔、同纸厚换纸无需重标")
		}
	})
}

func probeControls(a *appState) {
	contactMotionControls(a, true)
	ui.Show(func() bool { return a.inPressureLab() && a.contactZ.Get() >= 0 }, func() {
		ui.Text(func() string {
			return fmt.Sprintf("最近试画 Z %.3f mm · 四边连续出墨后确认", a.contactZ.Get())
		}).Style(hintStyle)
		ui.PrimaryButton("确认试画接触 Z").Disabled(func() bool { return !a.canConfirmLabContact() }).OnClick(a.confirmLabContact).Ref(&a.probeResult)
	})
	ui.Show(func() bool { return a.adjustingContact() && a.contactZ.Get() >= 0 }, func() {
		ui.Text(func() string {
			m := a.probeMeasurement()
			text := fmt.Sprintf("本次接触 Z %.3f mm\n推算中心接触 Z %.3f mm\n应用后最重档 Z %.3f mm", a.contactZ.Get(), m.base, m.base-float64(m.depths.Ticks[0])*depthTick)
			_, up, err := m.heights()
			if err != nil {
				return text + "\n" + err.Error()
			}
			return text + fmt.Sprintf("\n绘制抬笔 Z %.3f mm · 首次四边连续出墨时确认。", up)
		}).Style(hintStyle)
		ui.PrimaryButton(func() string {
			if a.rowActive() {
				return "四边完整，确认当前笔接触 Z"
			}
			if a.image.Get() != nil {
				return "确认接触与笔高，返回绘制"
			}
			return "确认接触并应用"
		}).Disabled(func() bool { return !a.canConfirmProbe() }).OnClick(a.confirmProbe).Ref(&a.probeResult)
		ui.Button("取消试画").Disabled(a.probeLocked).OnClick(a.invalidateContact)
	})
}

func labProbeControls(a *appState) {
	surfaceReadyControl(a)
	ui.Text("点击选点、拖动方框或输入坐标。只测局部接触，不覆盖正式画纸高度。").Style(hintStyle)
	b, _ := plotBounds(defaultPlotConfig())
	locked := func() bool { return a.labContact.Get() >= 0 || a.calibrationLocked() }
	labeledNumber("试画起点 X mm", a.labX, b.minX, b.maxX, .001, "样线自动放在方框旁边", locked)
	labeledNumber("试画起点 Y mm", a.labY, b.minY, b.maxY, .001, "样线自上而下排列", locked)
}

func (a *appState) resetLabProbe() {
	if a.calibrationLocked() {
		return
	}
	a.labContact.Set(-1)
	a.resetSamples()
	a.penHeightsConfirmed.Set(false)
	a.resetPreviewZoom()
	a.revealLab(&a.labSection)
	a.status.Set("请在纸面空白处重新选点，已保存的笔压不变")
}

func (a *appState) canConfirmLabContact() bool {
	return a.inPressureLab() && inSettingsRange(a.contactZ.Get(), 0, plotHomeZ) && a.atContactStart()
}

func (a *appState) confirmLabContact() {
	if !a.canConfirmLabContact() {
		return
	}
	a.labContact.Set(a.contactZ.Peek())
	a.invalidateContact()
	a.penHeightsConfirmed.Set(false)
	a.status.Set("已记录试画接触 Z，核对样线位置、最大下压量和抬笔高度后绘制")
	a.ctx.Post(a.focusProbe)
	a.revealLab(&a.labSection)
}

func (a *appState) moveContact(draw bool) {
	if a.probeLocked() || a.contactReady() != "" {
		return
	}
	p := a.contactStart()
	mode, m := a.calibrationMode.Peek(), a.level.Peek()
	current := a.machineZ.Peek()
	var endZ float64
	var code string
	var seconds float64
	z := -1.0
	if draw {
		z = a.contactTarget()
		endZ = a.trialLift(z)
		stroke, distance, err := a.contactStroke(p, z, endZ)
		if err != nil {
			a.errorText.Set(err.Error())
			return
		}
		code = stroke
		seconds = (current-z)/2 + distance*60/a.contactDrawFeed() + (endZ-z)/20
	} else {
		endZ = max(current, a.probeLift(), min(plotHomeZ, liftAbove(current, a.probeOffset())))
		if !inSettingsRange(endZ, minLiftOffset, 256) {
			return
		}
		endZ = commandZ(endZ)
		code = fmt.Sprintf("G90\nG0 Z%.3f F1200\nG0 X%.3f Y%.3f F3000\nM400", endZ, p.x, p.y)
		seconds = (endZ-current)/20 + math.Hypot(p.x-a.machineX.Peek(), p.y-a.machineY.Peek())/50
	}
	a.xyClear.Set(false)
	a.penHeightsConfirmed.Set(false)
	a.measured.Set(nil)
	a.labContact.Set(-1)
	if !a.inPressureLab() {
		a.invalidateContact()
	}
	revision := a.contactRevision
	a.runAsync("正在定位或试画…", func(ctx context.Context) error {
		if err := a.printer.startFreshMotion(ctx); err != nil {
			return err
		}
		defer a.printer.EndMotion()
		if err := a.printer.SendGCode(ctx, code); err != nil {
			a.invalidatePosition()
			return err
		}
		if err := waitForMotion(ctx, seconds, 60); err != nil {
			a.invalidatePosition()
			return err
		}
		a.ctx.Post(func() {
			if !a.connected.Peek() || !a.homed.Peek() || !a.surfaceReady.Peek() || a.clearBed.Peek() {
				return
			}
			a.machineX.Set(p.x)
			a.machineY.Set(p.y)
			a.machineZ.Set(endZ)
			if revision != a.contactRevision || !a.scanning.Peek() || a.calibrationMode.Peek() != mode || a.level.Peek() != m || a.contactStart() != p {
				return
			}
			if draw {
				a.probeJogged.Set(false)
				a.contactZ.Set(z)
				a.status.Set("检查四边是否连续出墨，完整后确认，否则再降一级")
				if a.testingSquare() {
					a.ctx.Post(func() {
						if a.probeResult.Valid() && a.contactZ.Peek() >= 0 {
							a.probeResult.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.End})
						}
					})
				}
			} else if a.testingSquare() {
				a.probeJogged.Set(true)
				a.status.Set("已定位，可直接试画或先点动 Z 靠近纸面")
			} else {
				a.status.Set("已定位，请用 Z 点动调整至刚好不触纸")
			}
		})
		return nil
	})
}
