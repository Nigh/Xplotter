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
	a.contactZ.Set(-1)
}

func (a *appState) contactReady() string {
	mode := a.calibrationMode.Get()
	if !a.scanning.Get() || mode != drawLadder && mode != adjustContact {
		return "请进入校准图样页面"
	}
	if mode == drawLadder && a.levelBox.Get().W < contactMinW {
		return fmt.Sprintf("请将校准框加宽至至少 %.0f mm，避免五点试画与刻度重叠", contactMinW)
	}
	if msg := a.motionBlockedReason(); msg != "" {
		return msg
	}
	if !a.homed.Get() || !a.surfaceReady.Get() || a.clearBed.Get() {
		return "请先归零并确认画纸和画笔已就位"
	}
	if mode == adjustContact {
		if !a.level.Get().valid() || a.calibrationLoadError.Get() != "" {
			return "请先应用有效底图"
		}
		if _, err := a.probeBox(); err != nil {
			return err.Error()
		}
		if !inSettingsRange(a.penUpZ.Get(), .5, 256) {
			return "请设置有效的抬笔 Z"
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
	if a.calibrationMode.Get() == adjustContact {
		return a.probePoint()
	}
	return contactCorner(a.levelFrame(), a.contacts.Get().Count)
}

func (a *appState) atContactStart() bool {
	return a.contactReady() == "" && a.contactStart() == (point{a.machineX.Get(), a.machineY.Get()})
}

func (a *appState) contactTarget() float64 {
	z := a.contactZ.Get()
	if z < 0 {
		z = a.machineZ.Get()
	}
	step := .1
	if a.calibrationMode.Get() == adjustContact {
		step = a.probeStep.Get()
	}
	return math.Round((z-step)*1000) / 1000
}

func (a *appState) contactProblem() string {
	if msg := a.contactReady(); msg != "" {
		return msg
	}
	_, _, err := a.contactStroke(a.contactStart())
	if err != nil {
		return err.Error()
	}
	return ""
}

func (a *appState) contactDrawFeed() float64 {
	if a.calibrationMode.Get() == adjustContact {
		return a.drawFeed.Get()
	}
	return contactFeed
}

func (a *appState) contactStroke(p point) (string, float64, error) {
	if p != (point{a.machineX.Get(), a.machineY.Get()}) {
		return "", 0, errors.New("先定位至橙框起点，再用 Z 点动靠近纸面。")
	}
	up := a.penUpZ.Get()
	if a.contactZ.Get() < 0 && a.machineZ.Get() >= up {
		return "", 0, errors.New("请用 Z 点动调整至刚好不触纸。若抬笔 Z 太低，请先调高。")
	}
	probe := a.calibrationMode.Get() == adjustContact
	if probe && !inSettingsRange(a.probeStep.Get(), depthTick, .1) {
		return "", 0, errors.New("试画下降步距须为 0.005–0.100 mm")
	}
	z := a.contactTarget()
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
		return probeGCode(a.level.Get(), box, z, up, a.contactDrawFeed())
	}
	if !validPenHeights(z, up, 256) {
		return "", 0, fmt.Errorf("试画 Z %.3f mm，请将抬笔 Z 提高至至少 %.3f mm", z, z+.5)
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
	if err != nil || box != want || !m.valid() {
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
		height := commandZ(q.z)
		if !validPenHeights(q.z, up, 256) || !validPenHeights(height, lift, 256) {
			return "", 0, errors.New("正方形调平后净空不足 0.5 mm，请调高抬笔 Z")
		}
		q.z = height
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

func contactMotionControls(a *appState, probe bool) {
	ui.Text("在「绘图仪」中连接、归零并确认纸笔就位。确认水平移动路径无障碍。").Style(hintStyle)
	ui.Button("抬笔并定位到试画起点").Disabled(func() bool {
		return a.calibrationLocked() || a.contactReady() != "" || !inSettingsRange(a.penUpZ.Get(), .5, 256)
	}).OnClick(func() { a.moveContact(false) })
	label := "下降 0.1 mm 并试画正方形"
	if probe {
		labeledNumber("试画下降步距 mm", a.probeStep, depthTick, .1, depthTick, "每次只下降一级，修改后从上次试画 Z 继续", a.calibrationLocked)
		label = "下降一级并试画正方形"
	}
	problem := ui.NewMemo(a.contactProblem)
	ui.Text("定位后用「绘图仪」的 Z− 点动至刚好不触纸。每次试画后自动抬笔。").Style(hintStyle)
	ui.Text(func() string {
		if msg := problem.Get(); msg != "" {
			return msg
		}
		return fmt.Sprintf("下一次试画 Z %.3f mm · 等停稳后再操作", a.contactTarget())
	}).Style(hintStyle)
	ui.Button(label).Disabled(func() bool { return a.calibrationLocked() || problem.Get() != "" }).OnClick(func() { a.moveContact(true) })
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
	if a.calibrationLocked() || !a.level.Peek().valid() {
		return
	}
	a.calibrationMode.Set(adjustContact)
	a.editorTab.Set(1)
}

func contactReviewControls(a *appState) {
	ui.Show(func() bool { return !a.scanning.Get() }, func() {
		ui.Show(func() bool { return a.level.Get().valid() }, func() {
			ui.Button("任意点复核接触 Z").Disabled(a.calibrationLocked).OnClick(a.reviewContact)
			ui.Text("可跳过复核。进入页面不会移动设备。").Style(hintStyle)
		}, func() {
			ui.Text("复核接触 Z 需先校准底图，也可手动设置落笔 Z。").Style(hintStyle)
		})
	})
}

func (a *appState) probeBase() float64 {
	m := a.level.Get()
	return a.contactZ.Get() - m.correction(a.probePoint())
}

func (a *appState) canConfirmProbe() bool {
	if a.calibrationLocked() || a.calibrationMode.Get() != adjustContact || a.contactZ.Get() < 0 || !a.atContactStart() {
		return false
	}
	_, err := a.contactDepths().adjustedHeights(a.level.Get(), a.probeBase())
	return err == nil
}

func (a *appState) confirmProbe() {
	if a.canConfirmProbe() {
		a.applyContactBase(a.probeBase())
	}
}

func probeControls(a *appState) {
	contactMotionControls(a, true)
	ui.Show(func() bool { return a.contactZ.Get() >= 0 }, func() {
		ui.Text(func() string {
			base, d := a.probeBase(), a.contactDepths()
			text := fmt.Sprintf("本次接触 Z %.3f mm\n推算中心接触 Z %.3f mm\n应用后最重档 Z %.3f mm", a.contactZ.Get(), base, base-float64(d.Ticks[0])*depthTick)
			if _, err := d.adjustedHeights(a.level.Get(), base); err != nil {
				return text + "\n" + err.Error()
			}
			return text + "\n确认四边连续出墨后再应用，不移动设备。"
		}).Style(hintStyle)
		ui.PrimaryButton("确认接触并应用").Disabled(func() bool { return !a.canConfirmProbe() }).OnClick(a.confirmProbe)
		ui.Button("取消试画").Disabled(a.calibrationLocked).OnClick(a.invalidateContact)
	})
}

func (a *appState) moveContact(draw bool) {
	if a.calibrationLocked() || a.contactReady() != "" {
		return
	}
	up := a.penUpZ.Peek()
	if !inSettingsRange(up, .5, 256) {
		return
	}
	p := a.contactStart()
	mode, m := a.calibrationMode.Peek(), a.level.Peek()
	current := a.machineZ.Peek()
	endZ := max(up, current)
	var code string
	var seconds float64
	z := -1.0
	if draw {
		stroke, distance, err := a.contactStroke(p)
		if err != nil {
			a.errorText.Set(err.Error())
			return
		}
		z = a.contactTarget()
		endZ = commandZ(up)
		code = stroke
		seconds = (current-z)/2 + distance*60/a.contactDrawFeed() + (endZ-z)/20
	} else {
		endZ = commandZ(endZ)
		code = fmt.Sprintf("G90\nG0 Z%.3f F1200\nG0 X%.3f Y%.3f F3000\nM400", endZ, p.x, p.y)
		seconds = (endZ-current)/20 + math.Hypot(p.x-a.machineX.Peek(), p.y-a.machineY.Peek())/50
	}
	a.xyClear.Set(false)
	a.penHeightsConfirmed.Set(false)
	a.invalidateContact()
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
				a.contactZ.Set(z)
				a.status.Set("检查四边是否连续出墨，完整后确认，否则再降一级")
			} else {
				a.status.Set("已定位，请用 Z 点动调整至刚好不触纸")
			}
		})
		return nil
	})
}
