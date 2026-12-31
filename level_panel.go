package main

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type levelState struct {
	contactRevision                uint64
	probeX, probeY, probeStep      *ui.Signal[float64]
	probeRowInitialized            bool
	centerContactZ, contactDraft   *ui.Signal[float64]
	estimatedContact, relativeOnly *ui.Signal[bool]
	calibrationLoadError           *ui.Signal[string]
	contactZ, contactOffset        *ui.Signal[float64]
	contacts                       *ui.Signal[contactSeries]
	zResolution                    *ui.Signal[float64]
	calibrationZ                   *ui.Signal[float64]
	sampleIndex                    *ui.Signal[int]
	depths, appliedDepths          *ui.Signal[depthSelection]
	entries                        *ui.Memo[levelEntries]
	level, levelBox, lastLevel     *ui.Signal[levelMap]
	levelCounts                    [25]*ui.Signal[string]
	levelDrag                      struct {
		start ui.Point
		box   levelMap
		x, y  int // -1: lower edge, +1: upper edge, 0: move
	}
}

func (a *appState) initLevel(settings appSettings, saved savedCalibration, loadErr error) {
	m := saved.Level
	base := -1.0
	if saved.CenterContactZ != nil {
		base = *saved.CenterContactZ
	}
	a.centerContactZ = ui.NewSignal(base)
	a.contactDraft = ui.NewSignal(base)
	a.estimatedContact = ui.NewSignal(saved.Estimated)
	a.relativeOnly = ui.NewSignal(saved.RelativeOnly)
	message := ""
	if loadErr != nil {
		message = "读取校准数据失败：" + loadErr.Error()
	}
	a.calibrationLoadError = ui.NewSignal(message)
	a.contactZ = ui.NewSignal(-1.0)
	a.contacts = ui.NewSignal(contactSeries{})
	a.contactOffset = ui.NewSignal(settings.ScanOffset)
	a.zResolution = ui.NewSignal(settings.ZResolution)
	z := settings.PenDownZ
	if m.valid() {
		z = m.BaseZ
	} else {
		m = levelMap{}
	}
	a.calibrationZ = ui.NewSignal(z)
	a.sampleIndex = ui.NewSignal(12)
	a.depths = ui.NewSignal(saved.Depths)
	a.appliedDepths = ui.NewSignal(saved.Depths)
	a.level = ui.NewSignal(m)
	a.probeX, a.probeY = ui.NewSignal(plotHomeX), ui.NewSignal(plotHomeY)
	a.probeStep = ui.NewSignal(.025)
	a.previewPens = ui.NewMemoFunc(func() []passPen {
		return a.preview.Get().usedPens(a.penKind.Get())
	}, slices.Equal[[]passPen])
	// Watch the physical row, not the active point: exiting the probe page
	// hides the other slots but must keep the confirmed first pen.
	ui.Watch(func() [3]float64 {
		return [3]float64{a.probeX.Get(), a.probeY.Get(), a.probeGap.Get()}
	}, func(_, _ [3]float64) { a.measured.Set(nil) })
	ui.Watch(func() [3]float64 {
		return [3]float64{a.probeGap.Get(), float64(a.probeSlot.Get()), float64(a.rowCount())}
	}, func(_, _ [3]float64) {
		a.invalidateContact()
		if a.canvas.Valid() {
			a.canvas.Repaint()
		}
	})
	ui.Watch(a.level.Get, func(_, _ levelMap) {
		a.invalidateContact()
		a.measured.Set(nil)
		a.penHeightsConfirmed.Set(false)
	})
	ui.Watch(a.homed.Get, func(_, _ bool) { a.invalidateContact() })
	ui.Watch(a.connected.Get, func(_, _ bool) { a.invalidateContact() })
	ui.Watch(a.probePoint, func(_, _ point) {
		a.invalidateContact()
		a.labContact.Set(-1)
		if a.inPressureLab() {
			a.resetSamples()
			a.penHeightsConfirmed.Set(false)
		}
		if a.canvas.Valid() {
			a.canvas.Repaint()
		}
	})
	a.levelBox = ui.NewSignal(levelDraftBox(m, m.Wide))
	reset := func() { a.invalidateContact(); a.contacts.Set(contactSeries{}) }
	ui.Watch(a.levelBox.Get, func(_, _ levelMap) { reset() })
	ui.Watch(a.surfaceReady.Get, func(_, _ bool) { reset() })
	ui.Watch(a.contacts.Get, func(_, _ contactSeries) {
		if a.canvas.Valid() {
			a.canvas.Repaint()
		}
	})
	a.lastLevel = ui.NewSignal(m)
	for i := range a.levelCounts {
		text := ""
		if m.W > 0 {
			text = strconv.Itoa(m.Counts[i])
		}
		a.levelCounts[i] = ui.NewSignal(text)
	}
	a.entries = ui.NewMemo(a.levelEntries)
	ui.Watch(a.calibrationZ.Get, func(_, _ float64) { a.penHeightsConfirmed.Set(false) })
}

// Only resize the draft, never the applied map or a printed ladder.
func levelDraftBox(m levelMap, wide bool) levelMap {
	b, _ := plotBounds(defaultPlotConfig())
	if m.W == 0 {
		m = levelMap{X: (b.minX + b.maxX - 200) / 2, Y: (b.minY + b.maxY - 200) / 2, W: 200, H: 200}
	}
	h := max(m.H, levelMinHeight(wide))
	return levelMap{X: m.X, Y: min(m.Y, b.maxY-h), W: m.W, H: h, Wide: wide}
}

func (a *appState) levelFrame() levelMap {
	m := a.levelBox.Get()
	m.Lines, m.StepTicks, m.SpanTicks = 17, 5, 80
	if m.Wide {
		m.Lines, m.StepTicks = 5, 20
	}
	return m
}

// Entries belong to the output, even if the next frame has already moved.
func (a *appState) rememberLevel(m levelMap) {
	if m.W == 0 {
		return
	}
	a.printedContacts = a.contacts.Peek()
	a.lastLevel.Set(m)
	a.depths.Set(depthSelection{})
	a.sampleIndex.Set(12)
	a.calibrationMode.Set(readLadder)
	for _, count := range a.levelCounts {
		count.Set("")
	}
}

func (a *appState) calibrationLocked() bool {
	return a.busy.Get() || a.sdActive.Get() || a.waitingForPen.Get()
}

func levelControls(a *appState) {
	ui.Show(a.changingPen, func() {
		contactBaseControls(a)
	}, func() {
		calibrationControls(a)
	})
}

func calibrationControls(a *appState) {
	ui.Text("画纸调平与接触高度").Style(panelTitleStyle)
	locked := a.calibrationLocked
	pending := ui.NewSignal("")
	cancel := func() { pending.Set("") }
	ui.Watch(a.calibrationMode.Get, func(_, _ int) { cancel() })
	ui.Watch(a.penKind.Get, func(_, _ penKind) { cancel() })
	confirm := func(label string, disabled func() bool, action func()) {
		ui.Show(func() bool { return pending.Get() == label }, func() {
			ui.Row().Style(s.Gap(6)).Children(func() {
				ui.PrimaryButton(label).Disabled(disabled).OnClick(func() {
					if !disabled() {
						action()
						cancel()
					}
				})
				ui.Button("取消").OnClick(cancel)
			})
		})
	}
	ui.Row().Style(s.Gap(6)).Children(func() {
		ui.Button("绘制图样").Tooltip("测量绘制面等高线。日常换纸和标定笔压不需要重做。").Disabled(func() bool { return locked() || a.calibrationMode.Get() == drawLadder }).OnClick(func() { a.calibrationMode.Set(drawLadder) })
		ui.Button("录入与选档").Disabled(func() bool { return locked() || a.lastLevel.Get().W == 0 || a.calibrationMode.Get() == readLadder }).OnClick(func() { a.calibrationMode.Set(readLadder) })
		ui.Button("验证笔压").Disabled(func() bool {
			return locked() || a.centerContactZ.Get() < 0 || a.needsSelection.Get() || a.calibrationMode.Get() == verifyPressure
		}).Tooltip("在已测接触 Z 的正式画纸上验证各档落笔。无等高线时按平面绘制。").OnClick(func() { a.calibrationMode.Set(verifyPressure) })
	})
	ui.Row().Style(s.Gap(6)).Children(func() {
		ui.Button("换纸调高").Style(s.Grow(1)).Disabled(func() bool {
			return locked() || a.calibrationMode.Get() == adjustContact
		}).OnClick(a.reviewContact)
	})
	ui.Show(func() bool { return a.calibrationMode.Get() == adjustContact }, func() {
		contactBaseControls(a)
	})
	ui.Show(func() bool { return a.calibrationMode.Get() == drawLadder }, func() {
		ui.Text("1 · 设置 5 × 5 校准区域").Style(s.FontWeight(s.Semibold))
		ui.Text("拖动选框移动，拖动四角缩放。调整选框会重置试画记录。").Style(hintStyle)
		wide := ui.NewSignal(a.levelBox.Peek().Wide)
		ui.Checkbox(wide, "加大调平样线间距").Style(checkboxLabelStyle).Disabled(locked)
		ui.Watch(wide.Get, func(v, _ bool) {
			m := a.levelBox.Peek()
			b, _ := plotBounds(defaultPlotConfig())
			m.Wide = v
			m.H = max(m.H, levelMinHeight(v))
			m.Y = min(m.Y, b.maxY-m.H)
			a.levelBox.Set(m)
		})
		ui.DynamicOn(wide.Get, func(v bool) { levelFrameFields(a, v) })
		contactControls(a)
		ui.Text("扫描范围与绘制").Style(s.FontWeight(s.Semibold))
		labeledNumber("上下偏移 mm", a.contactOffset, 0, 1, .005, "在五点最低和最高 Z 两端各扩展此距离", locked)
		labeledNumber("Z 分辨率 mm", a.zResolution, .005, .1, .005, "按设备实际可重复的最小 Z 步距设置，不是 G-code 小数位数", locked)
		ui.Show(func() bool { return a.contacts.Get().Count == 0 }, func() {
			labeledNumber("手动最低 Z mm", a.calibrationZ, 0, 89.6, .005, "不试画时按手动最低 Z 向上扫描 0.4 mm", locked)
		})
		ui.Text(a.scanDescription).Style(hintStyle)
	})
	ui.Show(func() bool { return a.calibrationMode.Get() == readLadder }, func() {
		ui.Text("2 · 录入连续出墨线数").Style(s.FontWeight(s.Semibold))
		ui.Text(func() string {
			m := a.lastLevel.Get()
			frame := fmt.Sprintf("左下角 (%.2f, %.2f) · %.2f × %.2f mm", m.X, m.Y, m.W, m.H)
			if a.relativeOnly.Get() && m == a.level.Get() {
				return frame + "\n旧底图仅记录相对高差"
			}
			return frame + fmt.Sprintf("\n最低 Z %.3f mm", m.BaseZ)
		}).Style(hintStyle)
		calibrationGrid(a)
		cannotSave := func() bool { return locked() || a.surfaceProblem() != "" || a.entries.Get().data == a.level.Get() }
		ui.Text(func() string {
			if reason := a.surfaceProblem(); reason != "" {
				return reason
			}
			return "只更新画纸等高线。标定笔压请到「画笔管理」。"
		}).Style(hintStyle)
		const surfaceOnly = "确认只替换底图"
		ui.PrimaryButton("仅应用等高线").Disabled(cannotSave).OnClick(func() {
			if a.levelActive() || a.calibrationLoadError.Peek() != "" {
				pending.Set(surfaceOnly)
				return
			}
			a.applySurface()
		})
		confirm(surfaceOnly, cannotSave, a.applySurface)
		ui.Button("将所选深度带入默认笔").Disabled(func() bool {
			return locked() || a.depths.Get().Count == 0
		}).Tooltip("转到画笔管理核对并保存，不更改等高线").OnClick(func() {
			a.editPen(a.inks.Peek().pen(0), false)
			a.manual.set(penProfile{Depths: a.depths.Peek()})
			a.editorTab.Set(2)
		})
	})
	ui.Show(func() bool { return a.calibrationMode.Get() == verifyPressure }, func() {
		ui.Text("验证已应用的笔压").Style(s.FontWeight(s.Semibold))
		ui.Text(func() string {
			hint := "拖到纸面空白处，使用绘制功能。"
			if a.levelActive() {
				hint += "圆和排线均启用调平。"
			} else {
				hint += "未使用等高线，各档按固定 Z 绘制。"
			}
			if a.pressureLevels() > 1 {
				return "最右为第 1 档，从右到左逐档加重。" + hint
			}
			return hint
		}).Style(hintStyle)
		b, _ := plotBounds(defaultPlotConfig())
		labeledSlider("X", a.scanX, 0, 1, .001, func(v float64) string {
			return fmt.Sprintf("%.2f mm", scanFrame(b, a.pressureLevels(), v, 0).minX)
		}, "验证框左边缘", locked)
		labeledSlider("Y", a.scanY, 0, 1, .001, func(v float64) string { return fmt.Sprintf("%.2f mm", scanFrame(b, 1, 0, v).minY) }, "验证框下边缘", locked)
	})
	ui.Show(func() bool { return !a.testingSquare() }, func() { calibrationMaintenance(a, pending, confirm) })
}

func calibrationMaintenance(a *appState, pending *ui.Signal[string], confirm func(string, func() bool, func())) {
	locked := a.calibrationLocked
	ui.Show(func() bool { return a.appliedDepths.Get().Count > 0 }, func() {
		ui.Text(func() string {
			d := a.appliedDepths.Get()
			var depths []string
			for i := range d.Count {
				depths = append(depths, fmt.Sprintf("%.3f", float64(d.Ticks[i])*.005))
			}
			return "已应用深度 mm · " + strings.Join(depths, " / ")
		}).Style(hintStyle)
	})
	const clearLabel = "确认清除画纸校准"
	cannotClear := func() bool {
		return locked() || a.inkLoadError != "" || a.lastLevel.Get().W == 0 && a.centerContactZ.Get() < 0 && a.calibrationLoadError.Get() == ""
	}
	ui.Show(func() bool { return pending.Get() == clearLabel }, func() {
		ui.Text("将永久清除调平底图和接触高度。保留笔库中的挡位和线宽。").Role(ui.RoleAlert).Style(hintStyle, s.TextColor(s.Palette.Danger))
	}, func() {
		ui.Button("清除校准数据").Disabled(cannotClear).OnClick(func() { pending.Set(clearLabel) })
	})
	confirm(clearLabel, cannotClear, a.clearCalibration)
}

func contactBaseControls(a *appState) {
	locked := a.calibrationLocked
	ui.Show(func() bool { return !a.rowActive() }, func() {
		ui.Text(fmt.Sprintf("单点试画 · %d × %d mm 正方形", probeSideMM, probeSideMM)).Style(s.FontWeight(s.Semibold))
		estimatedContactWarning(a)
		ui.Text(func() string {
			if a.centerContactZ.Get() < 0 {
				return "尚未确认接触 Z，请先试画或手动输入"
			}
			return fmt.Sprintf("已应用中心接触 Z %.3f mm · 最重档 Z %.3f mm", a.centerContactZ.Get(), a.penDownZ.Get())
		}).Style(hintStyle)
	})
	probeRowControls(a)
	ui.Show(func() bool { return !a.changingPen.Get() }, func() {
		ui.Text(func() string {
			if a.rowCount() > 1 {
				return "点方框选笔，拖动方框移动整排。画内试画会留墨。"
			}
			return "点击选点、拖动方框或输入坐标，不移动设备。画内试画会留墨。"
		}).Style(hintStyle)
		ui.Show(func() bool { return a.image.Get() != nil }, func() {
			ui.Row().Style(s.Gap(6)).Children(func() {
				ui.Button("自动放到画外").Disabled(locked).OnClick(func() {
					if a.placeOutside() {
						a.resetPreviewZoom()
					}
				})
				ui.Show(func() bool { return !a.outsideArtwork(a.rowOrigin()) }, func() {
					ui.Button("缩放画面留底边").Disabled(locked).OnClick(a.reserveProbeStrip).Tooltip("将可见图层和边框一同等比缩小并居中，底部预留 7 mm。返回画布核对，不移动设备。")
				})
			})
		})
		b, _ := plotBounds(defaultPlotConfig())
		labeledNumber("试画起点 X mm", a.probeX, b.minX, b.maxX, .001, "橙点为起笔和收笔位置", locked)
		labeledNumber("试画起点 Y mm", a.probeY, b.minY, b.maxY, .001, "靠近边缘时正方形向内展开", locked)
	})
	ui.Text(func() string {
		if reason := a.rowProblem(a.rowOrigin()); reason != "" {
			return reason
		}
		if !a.levelActive() {
			return "未使用等高线，方框四边保持同一 Z"
		}
		box, err := a.probeBox()
		if err != nil {
			return err.Error()
		}
		m := a.level.Get()
		first, last := m.sample(0), m.sample(24)
		for _, p := range box {
			if !pointInRect(rect{first.x, last.y, last.x, first.y}, p) {
				return "试画框超出采样区，部分高度使用外推值"
			}
		}
		return "四边按原标定底图补偿高度"
	}).Style(hintStyle)
	ui.Show(func() bool { return !a.rowActive() }, func() { manualContactControls(a) })
}

func manualContactControls(a *appState) {
	locked := a.calibrationLocked
	ui.Text("手动设置中心接触高度").Style(s.FontWeight(s.Semibold))
	// NumberInput rounds its initial value. Keep the full estimate until edited.
	entry := ui.NewSignal(commandZ(a.contactDraft.Peek()))
	labeledNumber("中心接触 Z mm", entry, 0, plotHomeZ, .001, "输入设备中心刚好触纸的 Z，不是最重档高度或偏移量", locked)
	ui.Watch(entry.Get, func(z, _ float64) {
		if z != commandZ(a.contactDraft.Peek()) {
			a.contactDraft.Set(z)
		}
	})
	ui.Watch(a.contactDraft.Get, func(z, _ float64) { entry.Set(commandZ(z)) })
	problem := func() string {
		if msg := a.calibrationLoadError.Get(); msg != "" {
			return msg
		}
		if a.contactDraft.Get() < 0 {
			return "尚未确定，请输入中心接触 Z 或进行单点试画"
		}
		_, err := a.contactDepths().adjustedHeights(a.level.Get(), a.contactDraft.Get())
		if err != nil {
			return err.Error()
		}
		return ""
	}
	ui.Text(func() string {
		if msg := problem(); msg != "" {
			return msg
		}
		return fmt.Sprintf("应用后最重档 Z %.3f mm · 不移动设备", a.contactDraft.Get()-float64(a.contactDepths().Ticks[0])*depthTick)
	}).Style(hintStyle)
	ui.PrimaryButton("应用中心接触 Z").Disabled(func() bool { return locked() || problem() != "" }).OnClick(func() {
		a.applyContactBase(a.contactDraft.Peek())
	})
}

func levelFrameFields(a *appState, wide bool) {
	minHeight := levelMinHeight(wide)
	locked := a.calibrationLocked
	b, _ := plotBounds(defaultPlotConfig())
	field := func(label string, lo, hi float64, get func(levelMap) float64, set func(*levelMap, float64)) {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(label).Style(s.FontSize(13), s.Grow(1))
			entry := ui.NewSignal(get(a.levelBox.Peek()))
			input := ui.NumberInput(entry, lo, hi, .01).Label(label).Disabled(locked)
			input.OnChange(func() {
				m := a.levelBox.Peek()
				set(&m, entry.Peek())
				m.X = min(m.X, b.maxX-m.W)
				m.Y = min(m.Y, b.maxY-m.H)
				a.levelBox.Set(m)
			})
			input.OnFocusLeave(func() { entry.Set(get(a.levelBox.Peek())) })
			ui.Watch(func() float64 { return get(a.levelFrame()) }, func(v, _ float64) {
				if !input.FocusWithin() {
					entry.Set(v)
				}
			})
		})
	}
	field("宽度 mm", levelMinW, b.maxX-b.minX, func(m levelMap) float64 { return m.W }, func(m *levelMap, v float64) { m.W = v })
	field("高度 mm", minHeight, b.maxY-b.minY, func(m levelMap) float64 { return m.H }, func(m *levelMap, v float64) { m.H = v })
	field("左下角 X mm", b.minX, b.maxX-levelMinW, func(m levelMap) float64 { return m.X }, func(m *levelMap, v float64) { m.X = v })
	field("左下角 Y mm", b.minY, b.maxY-minHeight, func(m levelMap) float64 { return m.Y }, func(m *levelMap, v float64) { m.Y = v })
}

func (a *appState) drawLevelFrame(p *ui.Painter, bed previewBedLayout) {
	m := a.levelFrame()
	corner := previewPoint(point{m.X, m.Y + m.H}, bed.x, bed.y, bed.scale, bed.size)
	box := ui.Rect{X: corner[0], Y: corner[1], W: float32(m.W) * bed.scale, H: float32(m.H) * bed.scale}
	ink := s.Hex("#267cad")
	p.Border(box, ink, 1.5, 0)
	if m.W >= contactMinW {
		side := probeSideMM * bed.scale
		for i := range contactPoints {
			start := contactCorner(m, i)
			top := previewPoint(point{start.x, start.y + probeSideMM}, bed.x, bed.y, bed.scale, bed.size)
			color := s.Hex("#82919c")
			if i < a.contacts.Peek().Count {
				color = s.Hex("#20835f")
			} else if i == a.contacts.Peek().Count {
				color = s.Hex("#c56213")
			}
			p.Border(ui.Rect{X: top[0], Y: top[1], W: side, H: side}, color, 1.5, 0)
		}
	}
	for _, x := range [...]float32{box.X, box.X + box.W} {
		for _, y := range [...]float32{box.Y, box.Y + box.H} {
			h := ui.Rect{X: x - 5, Y: y - 5, W: 10, H: 10}
			p.Fill(h, s.Palette.Background, 2)
			p.Border(h, ink, 2, 2)
		}
	}
}

func (a *appState) handleLevelPointer(ev ui.PointerEvent) {
	d := &a.levelDrag
	cfg := defaultPlotConfig()
	bed := a.previewBed(a.canvas.Bounds(), cfg.BedSize)
	if bed.scale <= 0 || a.calibrationLocked() || ev.Kind == ui.PointerRelease || ev.Kind == ui.PointerCancel {
		d.box = levelMap{}
		return
	}
	switch ev.Kind {
	case ui.PointerPress:
		d.box = levelMap{}
		if ev.Button != 0 {
			return
		}
		m := a.levelBox.Peek()
		pos := point{float64((ev.Window.X - bed.x) / bed.scale), float64(bed.size - (ev.Window.Y-bed.y)/bed.scale)}
		edge := func(v, lo, size float64) int {
			tol := min(10/float64(bed.scale), size/3)
			if math.Abs(v-lo) <= tol {
				return -1
			}
			if math.Abs(v-lo-size) <= tol {
				return 1
			}
			return 0
		}
		d.x, d.y = edge(pos.x, m.X, m.W), edge(pos.y, m.Y, m.H)
		if d.x == 0 || d.y == 0 {
			if !pointInRect(rect{m.X, m.Y, m.X + m.W, m.Y + m.H}, pos) {
				return
			}
			d.x, d.y = 0, 0
		}
		d.start, d.box = ev.Window, m
	case ui.PointerMove:
		m := d.box
		if m.W == 0 {
			return
		}
		b, _ := plotBounds(cfg)
		axis := func(start, size, lo, hi, minimum float64, edge int, pixels float32) (float64, float64) {
			delta := math.Round(float64(pixels/bed.scale)*100) / 100
			switch edge {
			case -1:
				end := start + size
				size = max(minimum, min(end-lo, size-delta))
				return max(lo, end-size), size
			case 1:
				return start, max(minimum, min(hi-start, size+delta))
			default:
				return max(lo, min(hi-size, start+delta)), size
			}
		}
		m.X, m.W = axis(m.X, m.W, b.minX, b.maxX, levelMinW, d.x, ev.Window.X-d.start.X)
		m.Y, m.H = axis(m.Y, m.H, b.minY, b.maxY, levelMinHeight(m.Wide), d.y, d.start.Y-ev.Window.Y)
		a.levelBox.Set(m)
	}
}
