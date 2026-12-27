package main

import (
	"errors"
	"fmt"
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type penKind string

const (
	gel   penKind = "gel"
	brush penKind = "brush"
)

func (kind penKind) label() string {
	if kind == brush {
		return "秀丽笔"
	}
	return "中性笔"
}

func (kind penKind) maxLevels() int {
	if kind == brush {
		return 4
	}
	return 1
}

func (kind penKind) other() penKind {
	if kind == brush {
		return gel
	}
	return brush
}

func kindForLevels(n int) penKind {
	if n > 1 {
		return brush
	}
	return gel
}

// Only the gray anchors change hatch geometry. Heights are resolved after
// clipping and ordering, so recalibrating a pen doesn't retrace the image.
type pressureTones struct {
	Count int    `json:"count"`
	Gray  [4]int `json:"gray"`
	Used  uint8  `json:"-"` // Resolved physical levels; zero means all manual anchors.
}

type pressureProfile struct {
	pressureTones
	ExtraZ [3]float64 `json:"extra_z"` // Level 1 is the existing contour PenDownZ.
}

func pressureGrayAt(i, count int) float64 {
	return float64(256 * i / count)
}

func (t pressureTones) validate() error {
	if t.Count < 1 || t.Count > len(t.Gray) {
		return errors.New("笔压档数须为 1 至 4")
	}
	for i, gray := range t.Gray {
		if gray < 0 || gray >= 255 || i > 0 && i < t.Count && gray <= t.Gray[i-1] {
			return errors.New("灰度须在 0 至 254 之间，并按档位严格递增")
		}
	}
	return nil
}

func (t pressureTones) used(i int) bool {
	return t.Used == 0 || t.Used&(1<<i) != 0
}

// Nearest active anchor; ties use the darker one.
func (t pressureTones) level(lum float64) uint8 {
	if t.Count <= 1 {
		return 0
	}
	if t.Used == 0 {
		lum = max(0, min(254, math.Round(lum/8)*8))
	}
	prev := -1
	for i := range t.Count {
		if !t.used(i) {
			continue
		}
		if prev >= 0 && 2*lum <= float64(t.Gray[prev]+t.Gray[i])+1e-9 {
			break
		}
		prev = i
	}
	return uint8(prev)
}

func (p pressureProfile) validate(first, bedSize float64) error {
	if err := p.pressureTones.validate(); err != nil {
		return err
	}
	previous := first
	for i, z := range p.ExtraZ {
		if !inSettingsRange(z, 0, bedSize) || i+1 < p.Count && math.Round(z*1000) <= math.Round(previous*1000) {
			return errors.New("落笔 Z 须按档位严格递增，越深的灰度使用越低的 Z")
		}
		previous = z
	}
	return nil
}

func (c plotConfig) pressureZ(level int) float64 {
	if level == 0 {
		return c.PenDownZ
	}
	return c.Pressure.ExtraZ[level-1]
}

func (c plotConfig) checkPressure() error {
	if err := c.Pressure.validate(c.PenDownZ, c.BedSize); err != nil {
		return err
	}
	if !validPenHeights(c.PenDownZ, c.PenUpZ, c.BedSize) || !validPenHeights(c.pressureZ(c.Pressure.Count-1), c.PenUpZ, c.BedSize) {
		return errors.New("抬笔 Z 必须比所有落笔 Z 至少高 0.5 mm")
	}
	return nil
}

type pressureState struct {
	penKind, pendingPen                          *ui.Signal[penKind]
	updatingPen, needsSelection, initialPressure *ui.Signal[bool]
	otherPen                                     *ui.Signal[penSettings]
	beforeSwitch                                 appSettings
	storedCalibration                            savedCalibration
	printedContacts                              contactSeries
	adaptivePressure                             *ui.Signal[bool]
	pressureCount                                *ui.Signal[float64]
	pressureGray                                 [4]*ui.Signal[float64]
	extraZ                                       [3]*ui.Signal[float64]
}

func (a *appState) initPressure(settings appSettings) {
	a.penKind = ui.NewSignal(settings.PenKind)
	a.pendingPen = ui.NewSignal(penKind(""))
	a.updatingPen = ui.NewSignal(false)
	a.otherPen = ui.NewSignal(settings.OtherPen)
	p := settings.Pressure
	a.adaptivePressure = ui.NewSignal(settings.Adaptive)
	a.pressureCount = ui.NewSignal(float64(p.Count))
	for i, gray := range p.Gray {
		a.pressureGray[i] = ui.NewSignal(float64(gray))
	}
	for i, z := range p.ExtraZ {
		a.extraZ[i] = ui.NewSignal(z)
	}
	type levels struct {
		kind  penKind
		count int
	}
	ui.Watch(func() levels {
		return levels{a.penKind.Get(), a.pressureLevels()}
	}, func(now, prev levels) {
		if a.updatingPen.Peek() || now.kind != prev.kind || a.levelActive() {
			return
		}
		// Preserve custom anchors when changing the number of levels.
		auto := true
		for i := 0; auto && i < prev.count; i++ {
			auto = a.pressureGray[i].Peek() == pressureGrayAt(i, prev.count)
		}
		if auto {
			for i := range now.count {
				a.pressureGray[i].Set(pressureGrayAt(i, now.count))
			}
		}
		z := a.penDownZ.Peek()
		for i := 1; i < now.count; i++ {
			next := a.extraZ[i-1]
			if i >= prev.count && next.Peek() <= z {
				next.Set(min(256, commandZ(z+.1)))
			}
			z = next.Peek()
		}
	})
}

func (a *appState) pressureLevels() int {
	return min(int(a.pressureCount.Get()), a.penKind.Get().maxLevels())
}

func (a *appState) pressureSettings() pressureProfile {
	var p pressureProfile
	p.Count = a.pressureLevels()
	for i, gray := range a.pressureGray {
		p.Gray[i] = int(gray.Get())
	}
	for i, z := range a.extraZ {
		p.ExtraZ[i] = z.Get()
	}
	return p
}

func (a *appState) pressureTones() pressureTones {
	if a.pressureCount == nil || a.scanning != nil && a.scanning.Get() && a.calibrationMode.Get() != verifyPressure || a.pressureLevels() == 1 {
		return pressureTones{Count: 1}
	}
	t := pressureTones{Count: a.pressureLevels()}
	for i, gray := range a.pressureGray {
		if i < t.Count {
			if a.adaptivePressure.Get() {
				t.Gray[i] = int(pressureGrayAt(i, t.Count))
			} else {
				t.Gray[i] = int(gray.Get())
			}
		}
	}
	return t
}

func (a *appState) applyPressure(c *plotConfig) {
	c.Pressure = pressureProfile{pressureTones: a.pressureTones()}
	if c.Pressure.Count > 1 {
		c.PenDownZ = a.penDownZ.Get()
		for i, z := range a.extraZ {
			if i+1 < c.Pressure.Count {
				c.Pressure.ExtraZ[i] = z.Get()
			}
		}
	}
}

func (a *appState) pressureProblem() string {
	if msg := a.calibrationBlocker(); msg != "" {
		return msg
	}
	c := defaultPlotConfig()
	c.PenDownZ, c.PenUpZ = a.penDownZ.Get(), a.penUpZ.Get()
	if a.scanning != nil && a.scanning.Get() && a.calibrationMode.Get() == drawLadder {
		m, msg := a.scanRange()
		if msg != "" {
			return msg
		}
		c.PenDownZ = m.BaseZ + m.span()
	}
	a.applyPressure(&c)
	if err := c.checkPressure(); err != nil {
		return err.Error()
	}
	return ""
}

func estimatedContactWarning(a *appState) {
	ui.Show(a.estimatedContact, func() {
		ui.Text("落笔 Z 由旧抬笔高度估算，未实测；请先核对纸笔高度").Role(ui.RoleAlert).Style(hintStyle, s.TextColor(s.Palette.Danger))
	})
}

func pressureControls(a *appState) {
	ui.Show(func() bool { return !a.scanning.Get() && !a.levelActive() }, func() {
		ui.Show(func() bool { return a.penKind.Get() == brush }, func() {
			labeledNumber("笔压档数", a.pressureCount, 1, 4, 1, "单档使用统一落笔高度，多档按灰度选择排线笔压", nil)
			labeledNumber("落笔 Z 高度 mm", a.penDownZ, 0, 256, .005, "第 1 档笔压最大，用于轮廓和最深排线", nil)
		}, func() {
			labeledNumber("绘制笔压（落笔 Z mm）", a.penDownZ, 0, 256, .005, "轮廓和排线使用同一落笔高度", nil)
		})
	})
	estimatedContactWarning(a)
	ui.Show(func() bool { return a.levelActive() && a.centerContactZ.Get() >= 0 && !a.needsSelection.Get() }, func() {
		ui.Text(func() string {
			if a.initialPressure.Get() {
				return fmt.Sprintf("共用底图 · 初始下压 0 mm · 中心落笔 Z %.3f mm", a.penDownZ.Get())
			}
			return fmt.Sprintf("已校准 %d 档 · 中心接触 Z %.3f mm · 最重档 Z %.3f mm\n笔压校准 · 换纸调高", a.appliedDepths.Get().Count, a.centerContactZ.Get(), a.penDownZ.Get())
		}).Style(hintStyle)
	})
	ui.Show(func() bool { return !a.scanning.Get() && a.pressureLevels() > 1 }, func() {
		ui.Text("轮廓用第 1 档。排线按最接近的灰度选档。Z 越低，笔压越大，颜色越深。").Style(hintStyle)
		ui.Switch(a.adaptivePressure, "自适应笔压灰度").Tooltip("按当前画布的排线灰度分布自动选档，不改变落笔高度")
		for i, gray := range a.pressureGray {
			ui.Show(func() bool { return i < a.pressureLevels() }, func() {
				if i > 0 {
					ui.Show(func() bool { return !a.levelActive() }, func() {
						labeledNumber(fmt.Sprintf("第 %d 档落笔 Z mm", i+1), a.extraZ[i-1], 0, 256, .005, "比上一档的 Z 高，笔压更轻", nil)
					})
				}
				ui.Show(func() bool { return !a.adaptivePressure.Get() }, func() {
					labeledNumber(fmt.Sprintf("第 %d 档灰度", i+1), gray, 0, 254, 1, "0 为黑色，纯白不落笔。灰度越高，预览线条越细。", nil)
				})
				ui.Show(a.adaptivePressure, func() {
					ui.Text(func() string {
						t := a.preview.Get().Config.Pressure
						if a.previewBusy.Get() || i >= t.Count {
							return fmt.Sprintf("第 %d 档灰度 · 等待预览", i+1)
						}
						if !t.used(i) {
							return fmt.Sprintf("第 %d 档灰度 · 未用", i+1)
						}
						return fmt.Sprintf("第 %d 档灰度 · %d（自动）", i+1, t.Gray[i])
					}).Style(hintStyle)
				})
			})
		}
	})
	ui.Show(func() bool { return a.pressureProblem() != "" }, func() {
		ui.Text(a.pressureProblem).Role(ui.RoleAlert).Style(hintStyle, s.TextColor(s.Palette.Danger))
	})
}
