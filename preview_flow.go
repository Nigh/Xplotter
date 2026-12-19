package main

import (
	"context"
	"fmt"
	"image"
	"math"
	"path/filepath"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type previewFlow struct {
	showLengths   *ui.Signal[bool]
	lengths       *ui.Memo[*lengthGroups]
	importVersion uint64
	playing       *ui.Signal[bool]
	playEnd       *ui.Signal[int] // Exclusive output path index; zero shows the entire job.
}

func (a *appState) initPreviewFlow() {
	a.showLengths = ui.NewSignal(false)
	a.playing = ui.NewSignal(false)
	a.playEnd = ui.NewSignal(0)
	a.lengths = ui.NewMemo(func() *lengthGroups {
		if !a.showLengths.Get() || a.finalPreview.Get() || a.previewBusy.Get() || a.preprocessHeld.Get() {
			return nil
		}
		return groupLengths(a.preview.Get(), a.playEnd.Get(), a.showContours.Get(), a.showHatches.Get(), a.arcFitting.Get())
	})
}

func (a *appState) finishImport(version uint64, path string, img image.Image, err error) {
	if version != a.importVersion {
		return
	}
	if err != nil {
		a.editorError.Set(filepath.Base(path) + "：" + err.Error())
		a.editorStatus.Set("导入图片失败")
		return
	}
	a.finishImageDrag(false)
	if a.image.Peek() != nil {
		a.rotateSteps.Set(0)
	}
	a.resetPreviewZoom()
	a.clipApproved.Set(false)
	a.underlayBitmap.Set(nil)
	a.correction.Set(imageCorrection{})
	bounds := img.Bounds()
	dw, dh := rotatedDimensions(bounds.Dx(), bounds.Dy(), a.rotateSteps.Peek())
	placement := fitImageToPaper(dw, dh, a.plotConfig())
	a.imageX.Set(placement.X)
	a.imageY.Set(placement.Y)
	a.imageScale.Set(placement.Scale)
	a.image.Set(img)
	a.imageName.Set(filepath.Base(path))
	if svg := svgArtworkFromImage(img); svg != nil {
		a.imageInfo.Set(fmt.Sprintf("SVG 矢量图 · %d 条路径", len(svg.Paths)))
	}
	a.editorError.Set("")
}

// A trace publishes a fresh immutable path set. Feeds, path order and view
// navigation do not affect which portions are cut away.
func sameClipGeometry(a, b previewInput) bool {
	if len(a.result.Paths) == 0 || len(b.result.Paths) == 0 || &a.result.Paths[0] != &b.result.Paths[0] {
		return false
	}
	x, y := a.config, b.config
	ax, bx := x.placementOffset(), y.placementOffset()
	ab, _ := plotBounds(x)
	bb, _ := plotBounds(y)
	return ab == bb && x.ImageX+ax.x == y.ImageX+bx.x && x.ImageY+ax.y == y.ImageY+bx.y &&
		x.ImageScale == y.ImageScale && x.PenWidth == y.PenWidth && x.MinStrokeMM == y.MinStrokeMM && x.ArcTolerance == y.ArcTolerance
}

// Each output stroke ends with a lift. Count XY travel between strokes only:
// the approach to the work and the return home depend on the output mode.
func previewMotion(v plotPreview, drawBorder bool) (lifts int, travelMM float64) {
	var last point
	if drawBorder {
		if border, err := outlineRectangle(v.Paths); err == nil {
			last, lifts = border[4], 1
		}
	}
	for _, path := range v.Paths {
		if lifts > 0 {
			travelMM += math.Hypot(path[0].x-last.x, path[0].y-last.y)
		}
		last = path[len(path)-1]
		lifts++
	}
	return lifts, travelMM
}

func (a *appState) resetPlayback() {
	a.playing.Set(false)
	a.playEnd.Set(0)
}

// Advance one contiguous run, not all strokes with the same ID. A later
// visit to a region must play where the printer actually returns to it.
func (a *appState) advancePlayback() {
	ids := a.preview.Peek().RegionIDs
	i := a.playEnd.Peek()
	if i == len(ids) {
		i = 0
	}
	end := i + 1
	for end < len(ids) && ids[end] == ids[i] {
		end++
	}
	a.playEnd.Set(end)
	if end == len(ids) {
		a.playing.Set(false)
	}
}

func previewControls(a *appState) {
	ui.Watch(a.showLengths.Get, func(_, _ bool) { a.canvas.Repaint() })
	ui.Watch(a.playEnd.Get, func(_, _ int) { a.canvas.Repaint() })
	ui.Watch(func() int {
		if !a.playing.Get() {
			return 0
		}
		return a.playEnd.Get()
	}, func(end, _ int) {
		if end != 0 {
			ui.OnCleanup(a.ctx.After(450*time.Millisecond, a.advancePlayback))
		}
	})
	info := func() string {
		if a.previewBusy.Get() {
			return "正在计算最终路径… 当前预览不用于输出"
		}
		if msg := a.previewError.Get(); msg != "" {
			return msg
		}
		if a.image.Get() == nil {
			return "工作区 256 × 256 mm · 安全边距 5 mm"
		}
		v := a.preview.Get()
		if v.OutSegments > 0 {
			if len(v.Paths) == 0 {
				return "全部越界，请移动图像或适配纸张"
			}
			if a.clipApproved.Get() {
				return fmt.Sprintf("越界 %d 段 · 已同意跳过这些笔迹", v.OutSegments)
			}
			return fmt.Sprintf("越界 %d 段 · 请调整布局或确认允许裁切", v.OutSegments)
		}
		return fmt.Sprintf("图像 %.1f × %.1f mm", v.Config.ImageWidth, v.Config.ImageHeight)
	}
	ui.Row().Style(s.Height(22), s.NoShrink(true), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text(info).Style(s.FontSize(13), s.MinWidth(0), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"), s.TextColor(func() s.Color {
			if !a.previewBusy.Get() && (a.previewError.Get() != "" || a.preview.Get().OutSegments > 0) {
				return s.Palette.Danger
			}
			return s.Palette.Text
		})).Tooltip(info)
		ui.Show(func() bool { return !a.previewBusy.Get() && len(a.preview.Get().Paths) > 0 }, func() {
			ui.Text(func() string {
				v := a.preview.Get()
				var arcs [][]fittedArc
				if a.arcFitting.Get() {
					arcs = v.ContourArcPaths
				}
				segments, _ := segmentCountWithArcs(context.Background(), v.ContourPaths, arcs)
				return fmt.Sprintf("轮廓 %d 笔 / %d 段 · 排线 %d 笔", len(v.ContourPaths), segments, len(v.HatchPaths))
			}).Style(hintStyle, s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…")).Tooltip("每笔从落笔到抬笔。圆弧拟合可减少运动段数，不合并独立笔迹。")
			ui.Text(func() string {
				lifts, travel := previewMotion(a.preview.Get(), a.drawBorder.Get())
				return fmt.Sprintf("抬笔 %d 次 · 空驶 %.1f mm", lifts, travel)
			}).Style(hintStyle, s.MaxLines(1)).Tooltip("含勾选的绘制边框，不含起始定位和完成后归位")
		})
	})
	ui.Row().Style(s.Height(36), s.NoShrink(true), s.Align(s.Center), s.Gap(6)).Children(func() {
		legend := func() bool { return a.showLengths.Get() && !a.finalPreview.Get() }
		ui.Show(func() bool { return !legend() }, func() {
			ui.Text("Ctrl + 滚轮缩放 · Ctrl + 拖动平移").Style(hintStyle, s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…"))
		})
		ui.Show(legend, func() {
			for i, band := range lengthBands {
				ui.Row().Style(s.Align(s.Center), s.Gap(5), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Box().Style(s.Width(14), s.Height(6), s.Radius(3), s.NoShrink(true), s.Background(band.color))
					ui.Text(func() string {
						g := a.lengths.Get()
						if g == nil {
							return band.label
						}
						return fmt.Sprintf("%s · %d 笔", band.label, len(g[i].paths))
					}).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(band.color), s.MaxLines(1), s.Ellipsis("…")).Tooltip(band.label)
				})
			}
		})
		regions := func() bool { return !a.previewBusy.Get() && len(a.preview.Get().RegionIDs) > 0 }
		ui.Show(func() bool { return !regions() && !legend() }, func() {
			ui.Text("图层和预演不影响输出").Style(hintStyle)
		})
		ui.Show(regions, func() {
			ui.Button(func() string {
				if a.playing.Get() {
					return "暂停预演"
				}
				return "区域播放"
			}).OnClick(func() {
				a.playing.Set(!a.playing.Peek())
				if a.playing.Peek() {
					a.advancePlayback()
				}
			})
			ui.Button("下一块").Disabled(a.playing).OnClick(a.advancePlayback)
			ui.Button("看全部").Disabled(func() bool { return a.playEnd.Get() == 0 }).OnClick(a.resetPlayback)
			ui.Text(func() string {
				end := a.playEnd.Get()
				ids := a.preview.Get().RegionIDs
				if end == 0 || end > len(ids) {
					return "按输出顺序"
				}
				label := "轮廓"
				if ids[end-1] != 0 {
					label = fmt.Sprintf("区域 %d", ids[end-1])
				}
				return fmt.Sprintf("%s · %d/%d 笔", label, end, len(ids))
			}).Style(hintStyle, s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…"))
		})
	})
}

var lengthBands = [...]struct {
	label     string
	color     s.Color
	minPixels float32
}{
	{"<1 mm", s.Hex("#bb1166"), 3},
	{"1–<3 mm", s.Hex("#ad5000"), 2.5},
	{"3–<10 mm", s.Hex("#007970"), 1.8},
	{"≥10 mm", s.Hex("#536686"), 1},
}

type lengthGroups [len(lengthBands)]struct {
	paths [][]point
	arcs  [][]fittedArc
}

// Retain references to the visible clipped strokes, never change output order.
func groupLengths(v plotPreview, end int, contours, hatches, fit bool) *lengthGroups {
	g := new(lengthGroups)
	add := func(paths [][]point, arcs [][]fittedArc, ids []int) {
		for i, line := range paths {
			if ids != nil && (ids[i] == 0 && !contours || ids[i] != 0 && !hatches) {
				continue
			}
			var fitted []fittedArc
			if fit && i < len(arcs) {
				fitted = arcs[i]
			}
			mm := strokeLength(line, fitted)
			index := 0
			switch {
			case mm >= 10:
				index = 3
			case mm >= 3:
				index = 2
			case mm >= 1:
				index = 1
			}
			group := &g[index]
			group.paths = append(group.paths, line)
			if fit {
				group.arcs = append(group.arcs, fitted)
			}
		}
	}
	if end > 0 && end < len(v.Paths) {
		add(v.Paths[:end], v.ArcPaths, v.RegionIDs)
	} else {
		if contours {
			add(v.ContourPaths, v.ContourArcPaths, nil)
		}
		if hatches {
			add(v.HatchPaths, v.HatchArcPaths, nil)
		}
	}
	return g
}

// The layer slices are not in print order; use the ordered paths and their
// fitted arcs for a partial preview, leaving the published preview intact.
func appendPlayedPaths(v plotPreview, end int, contours, hatches, fit bool, x, y, scale float64, bed previewBedLayout) [][2]float32 {
	if !contours && !hatches {
		return nil
	}
	var arcs [][]fittedArc
	if fit {
		arcs = v.ArcPaths[:end]
	}
	capacity := previewPathPointCount(v.Paths[:end]) + previewArcExtraPointCount(arcs, v.Config, scale, bed)
	dst := make([][2]float32, 0, capacity)
	if contours && hatches {
		return appendPreviewPaths(dst, v.Paths[:end], arcs, v.Config, x, y, scale, bed)
	}
	for i, id := range v.RegionIDs[:end] {
		if (id == 0) != contours {
			continue
		}
		var strokeArcs [][]fittedArc
		if fit {
			strokeArcs = arcs[i : i+1]
		}
		dst = appendPreviewPaths(dst, v.Paths[i:i+1], strokeArcs, v.Config, x, y, scale, bed)
	}
	return dst
}
