package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	panelStyle         = s.Of(s.Padding(12), s.Gap(10), s.Background(s.Palette.Background), s.BorderColor(s.Palette.Border), s.BorderWidth(1), s.Radius(8))
	panelTitleStyle    = s.Of(s.FontSize(16), s.FontWeight(s.Semibold))
	checkboxLabelStyle = s.FontSize(13)
	hintStyle          = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
)

type traceResult struct {
	Paths        [][]point
	ContourCount int
	Error        string
	HasImage     bool
	Pending      bool
}

type traceInput struct {
	image           image.Image
	svg             *svgArtwork
	options         traceOptions
	vectorTolerance float64
}

type previewInput struct {
	result traceResult
	config plotConfig
}

type imageDragMode uint8

const (
	imageDragNone imageDragMode = iota
	imageDragMove
	imageDragScale
	previewDragPan
)

type imageDragState struct {
	mode                             imageDragMode
	start                            ui.Point
	x, y, scale                      float64
	previewX, previewY, previewScale float64
}

type modeOption struct {
	Label string
	Mode  traceMode
	Desc  string
}

var traceModeOptions = []modeOption{
	{
		Label: "动漫 · 线稿+阴影排线",
		Mode:  modeAnimeLineHatch,
		Desc:  "适合彩色插画。保留轮廓，用疏密不同的排线表现阴影。",
	},
	{
		Label: "动漫 · XDoG 单线线稿",
		Mode:  modeAnimeXDoG,
		Desc:  "适合动漫插画。突出明暗边缘，保留细线。",
	},
	{
		Label: "动漫 · 纯净线稿细化",
		Mode:  modeAnimeSkeleton,
		Desc:  "适合黑白漫画和扫描件。去除灰底，将粗线细化为中心线。",
	},
	{
		Label: "现实 · 素描交叉排线",
		Mode:  modeRealisticSketch,
		Desc:  "适合照片。提取结构轮廓，随暗部加深逐层叠加交叉排线。",
	},
}

func modeLabels() []string {
	out := make([]string, len(traceModeOptions))
	for i, m := range traceModeOptions {
		out[i] = m.Label
	}
	return out
}

func selectedMode(label string) traceMode {
	for _, m := range traceModeOptions {
		if m.Label == label {
			return m.Mode
		}
	}
	return modeAnimeLineHatch
}

func modeDescription(label string) string {
	for _, m := range traceModeOptions {
		if m.Label == label {
			return m.Desc
		}
	}
	return ""
}

type appState struct {
	ctx                                                                   *ui.Context
	life                                                                  context.Context
	closeLife                                                             context.CancelFunc
	image                                                                 *ui.Signal[image.Image]
	underlayBitmap                                                        *ui.Signal[*ui.Bitmap]
	imageName, imageInfo                                                  *ui.Signal[string]
	mode                                                                  *ui.Signal[string]
	hatch, crossHatch, clipApproved, drawBorder, outlineFirst, arcFitting *ui.Signal[bool]
	rotateSteps                                                           *ui.Signal[int]
	brightness, contrast, gamma                                           *ui.Signal[float64]
	denoise, sharpen                                                      *ui.Signal[float64]
	invert, showUnderlay, showContours, showHatches, showTravel           *ui.Signal[bool]
	finalPreview                                                          *ui.Signal[bool]
	imageX, imageY, imageScale                                            *ui.Signal[float64]
	vectorTolerance                                                       *ui.Signal[float64]
	arcTolerance, penWidth, minStroke                                     *ui.Signal[float64]
	hatchSpacing, hatchAngle, hatchInsetMultiplier, edgeThreshold         *ui.Signal[float64]
	whiteThreshold                                                        *ui.Signal[float64]
	penDownZ, penUpZ                                                      *ui.Signal[float64]
	drawFeed, travelFeed                                                  *ui.Signal[float64]
	penHeightsConfirmed                                                   *ui.Signal[bool]
	openPreprocess, openStyle, openMachine, openVector, openPen           *ui.Signal[bool]
	showDevice                                                            *ui.Signal[bool]
	dragOver                                                              *ui.Signal[bool]
	preview                                                               *ui.Signal[plotPreview]
	traceResult                                                           *ui.Signal[traceResult]
	traceBusy, geometryBusy, previewBusy                                  *ui.Signal[bool]
	previewError, status, errorText                                       *ui.Signal[string]
	busy                                                                  *ui.Signal[bool]
	connected                                                             *ui.Signal[bool]
	deviceState, deviceError                                              *ui.Signal[string]
	needsStopConfirmation                                                 *ui.Signal[bool]
	host, serial, accessCode                                              *ui.Signal[string]
	clearBed, surfaceReady, homed, zeroSet, xyClear                       *ui.Signal[bool]
	machineX, machineY, machineZ                                          *ui.Signal[float64]
	placementXY                                                           *ui.Signal[point]
	jogStep                                                               *ui.Signal[string]
	awaitingHome, sdActive, directActive, paused                          *ui.Signal[bool]
	outlineActive                                                         *ui.Signal[bool]
	progress                                                              *ui.Signal[string]
	printer                                                               *printerClient
	canvas                                                                ui.Element
	traceCancel, previewCancel                                            context.CancelFunc
	traceVersion, previewVersion                                          uint64
	draft                                                                 plotPreview // Canvas only. Never publish provisional paths to a job.
	taskCancel                                                            context.CancelFunc
	taskVersion                                                           uint64
	gate                                                                  *plotGate
	imageDrag                                                             imageDragState
	previewZoom                                                           *ui.Signal[float64]
	previewPanX, previewPanY                                              float64
	outlineStop                                                           atomic.Bool
}

type plotGate struct {
	paused atomic.Bool
	resume chan struct{}
}

func (g *plotGate) wait(ctx context.Context) error {
	for g.paused.Load() {
		select {
		case <-g.resume:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return ctx.Err()
}

func (g *plotGate) resumePlot() {
	if g.paused.Swap(false) {
		select {
		case g.resume <- struct{}{}:
		default:
		}
	}
}

func view() {
	a := newAppState(ui.Current())
	ui.OnCleanup(func() {
		a.closeLife()
		if a.traceCancel != nil {
			a.traceCancel()
		}
		if a.previewCancel != nil {
			a.previewCancel()
		}
		if a.taskCancel != nil {
			a.taskCancel()
		}
		if a.printer != nil {
			a.printer.Disconnect()
		}
	})
	a.printer = newPrinterClient(func(snapshot printerSnapshot) {
		a.ctx.Post(func() {
			a.connected.Set(snapshot.Connected)
			a.deviceState.Set(snapshot.State)
			a.needsStopConfirmation.Set(snapshot.Connected && snapshot.manualStop && !snapshot.confirmed)
			a.deviceError.Set(snapshot.LastError)
			if !snapshot.Connected {
				a.homed.Set(false)
				a.zeroSet.Set(false)
				a.awaitingHome.Set(false)
				a.surfaceReady.Set(false)
				a.clearBed.Set(false)
				a.xyClear.Set(false)
				a.machineX.Set(0)
				a.machineY.Set(0)
				a.machineZ.Set(0)
				a.printer.EndSDTask()
				if a.sdActive.Peek() {
					a.status.Set("设备已断开（SD 卡上的任务可能仍在继续）")
				}
				a.sdActive.Set(false)
			}
			if snapshot.State == "FINISH" || snapshot.State == "FAILED" {
				if a.sdActive.Peek() {
					if snapshot.State == "FINISH" && a.homed.Peek() {
						a.recordHomePosition()
						a.status.Set("绘制完成，已返回 X/Y 128、Z 90")
					} else {
						a.homed.Set(false)
						a.zeroSet.Set(false)
						if snapshot.State == "FAILED" {
							a.status.Set("SD 卡任务失败，机器位置未确认")
						} else {
							a.status.Set("SD 卡任务结束，机器位置未确认")
						}
					}
				}
				a.sdActive.Set(false)
				a.printer.EndSDTask()
			}
		})
	})

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(10), s.Background(s.Palette.Surface)).Children(func() {
		header(a)
		ui.Row().Style(s.Grow(1), s.Gap(10), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
			settingsPanel(a)
			previewPanel(a)
			ui.Show(a.showDevice, func() { devicePanel(a) })
		})
		footer(a)
	})

	ui.Watch(a.surfaceReady.Get, func(ready, _ bool) {
		if !ready {
			a.zeroSet.Set(false)
			a.penHeightsConfirmed.Set(false)
		}
	})
	ui.Watch(func() [2]float64 { return [2]float64{a.penDownZ.Get(), a.penUpZ.Get()} },
		func(values, previous [2]float64) {
			if values != previous {
				a.penHeightsConfirmed.Set(false)
			}
		})
	ui.WatchFunc(a.settingsSnapshot, func(settings, _ appSettings) {
		if err := saveAppSettings(settings); err != nil {
			a.errorText.Set("保存上次参数失败：" + err.Error())
		}
	}, func(a, b appSettings) bool { return a == b })

	watchPreviewRepaint(a)

	// Serialize large raster allocations even when a slider cancels a trace.
	worker := make(chan struct{}, 1)
	var quickCache, fullCache *scaleCache
	ui.WatchFunc(func() traceInput {
		src := a.image.Get()
		vector := svgArtworkFromImage(src)
		rot := a.rotateSteps.Get()
		width, height := 1.0, 1.0
		if src != nil {
			dw, dh := rotatedDimensions(src.Bounds().Dx(), src.Bounds().Dy(), rot)
			ratioW, ratioH := imageRatios(dw, dh)
			scale := a.imageScale.Get()
			width, height = ratioW*scale, ratioH*scale
		}
		return traceInput{
			image:           src,
			svg:             vector,
			vectorTolerance: a.vectorTolerance.Get(),
			options: traceOptions{
				Mode: selectedMode(a.mode.Get()),
				Preprocess: preprocessOptions{
					RotateSteps: rot,
					Brightness:  a.brightness.Get(),
					Contrast:    a.contrast.Get(),
					Gamma:       a.gamma.Get(),
					Denoise:     a.denoise.Get(),
					Sharpen:     a.sharpen.Get(),
					Invert:      a.invert.Get(),
				},
				Hatch:                a.hatch.Get(),
				CrossHatch:           a.crossHatch.Get(),
				WidthMM:              width,
				HeightMM:             height,
				HatchSpacingMM:       a.hatchSpacing.Get(),
				HatchAngleDeg:        a.hatchAngle.Get(),
				HatchInsetMultiplier: a.hatchInsetMultiplier.Get(),
				PenWidthMM:           a.penWidth.Get(),
				EdgeThreshold:        a.edgeThreshold.Get(),
				WhiteThreshold:       a.whiteThreshold.Get(),
				MinStrokeMM:          a.minStroke.Get(),
			},
		}
	}, func(input, previous traceInput) {
		if input.image != previous.image || quickCache == nil {
			quickCache, fullCache = new(scaleCache), new(scaleCache)
		}
		quick, full := quickCache, fullCache
		if a.traceCancel != nil {
			a.traceCancel()
		}
		a.traceVersion++
		version := a.traceVersion
		a.draft = plotPreview{}
		if input.image == nil {
			a.traceBusy.Set(false)
			a.underlayBitmap.Set(nil)
			a.traceResult.Set(traceResult{})
			return
		}
		calcCtx, cancel := context.WithCancel(a.life)
		a.traceCancel = cancel
		a.traceBusy.Set(true)
		a.previewBusy.Set(true)
		a.preview.Set(plotPreview{})
		a.previewError.Set("")
		a.status.Set("正在生成路径…")
		a.canvas.Repaint()
		a.traceResult.Set(traceResult{HasImage: true, Pending: true})
		side := 0
		if input.svg == nil {
			b := input.image.Bounds()
			side = traceSide(b, input.options)
			a.imageInfo.Set(fmt.Sprintf("原图 %d × %d px · 自动处理长边 %d px", b.Dx(), b.Dy(), side))
		}
		go func() {
			var paths [][]point
			var contourCount int
			var err error
			if input.svg != nil {
				paths, err = traceSVGPaths(calcCtx, *input.svg, input.options, input.vectorTolerance)
				contourCount = len(paths)
			} else {
				select {
				case worker <- struct{}{}:
					defer func() { <-worker }()
				case <-calcCtx.Done():
					return
				}
				if calcCtx.Err() != nil {
					return
				}
				opt := input.options
				small, e := quick.get(calcCtx, input.image, min(side, 640), opt)
				if e != nil {
					return
				}
				underlay, e := buildPreprocessPreview(calcCtx, small, opt.Preprocess)
				if e == nil {
					a.ctx.Post(func() {
						if version == a.traceVersion {
							a.underlayBitmap.Set(ui.NewBitmap(underlay))
							a.canvas.Repaint()
						}
					})
				}
				if side > 640 {
					var n int
					lines, e := traceWithContourCount(calcCtx, small, opt, &n)
					if e == nil {
						a.ctx.Post(func() {
							if version == a.traceVersion {
								a.draft = plotPreview{Config: plotConfig{ImageScale: max(opt.WidthMM, opt.HeightMM)}, ContourPaths: lines[:n], HatchPaths: lines[n:]}
								a.canvas.Repaint()
							}
						})
					}
					select {
					case <-calcCtx.Done():
						return
					case <-time.After(150 * time.Millisecond):
					}
				}
				paths, err = full.trace(calcCtx, input.image, opt, &contourCount)
			}
			result := traceResult{HasImage: true, Paths: paths, ContourCount: contourCount}
			if err != nil {
				result.Error = err.Error()
			}
			a.ctx.Post(func() {
				if version != a.traceVersion {
					return
				}
				if err != nil {
					a.draft = plotPreview{}
				}
				a.traceBusy.Set(false)
				a.traceResult.Set(result)
			})
		}()
	}, nil)

	ui.WatchFunc(func() previewInput {
		return previewInput{result: a.traceResult.Get(), config: a.plotConfig()}
	}, func(input, _ previewInput) {
		if a.previewCancel != nil {
			a.previewCancel()
		}
		a.previewVersion++
		version := a.previewVersion
		if !input.result.HasImage || input.result.Pending || input.result.Error != "" {
			a.geometryBusy.Set(false)
			a.preview.Set(plotPreview{})
			a.previewError.Set(input.result.Error)
			a.previewBusy.Set(a.traceBusy.Peek())
			if input.result.Error != "" {
				a.status.Set("路径生成失败")
			}
			a.canvas.Repaint()
			return
		}
		previewCtx, cancel := context.WithCancel(a.life)
		a.previewCancel = cancel
		a.geometryBusy.Set(true)
		a.previewBusy.Set(true)
		go func() {
			result, err := preparePlotGrouped(previewCtx, input.result.Paths, input.result.ContourCount, input.config)
			a.ctx.Post(func() {
				if version != a.previewVersion {
					return
				}
				a.draft = plotPreview{}
				a.geometryBusy.Set(false)
				a.previewBusy.Set(a.traceBusy.Peek())
				if err != nil {
					a.preview.Set(plotPreview{})
					if errors.Is(err, ErrNoPaths) {
						a.previewError.Set("没有可绘制的路径，请降低轮廓阈值或最小落笔长度")
					} else {
						a.previewError.Set(err.Error())
					}
					a.status.Set("路径生成失败")
				} else {
					if result.OutSegments == 0 {
						a.clipApproved.Set(false)
					}
					a.preview.Set(result)
					a.previewError.Set("")
					a.status.Set(previewReadyStatus(result, a.arcFitting.Peek(), a.drawBorder.Peek()))
				}
				a.canvas.Repaint()
			})
		}()
	}, nil)

	ui.WatchFunc(func() [2]bool {
		return [2]bool{a.arcFitting.Get(), a.drawBorder.Get()}
	}, func(_, _ [2]bool) {
		if a.previewBusy.Get() || a.previewError.Get() != "" {
			return
		}
		preview := a.preview.Peek()
		if len(preview.Paths) > 0 {
			a.status.Set(previewReadyStatus(preview, a.arcFitting.Peek(), a.drawBorder.Peek()))
		}
	}, nil)
}

func watchPreviewRepaint(a *appState) {
	ui.WatchFunc(func() [7]bool {
		return [7]bool{a.showUnderlay.Get(), a.showContours.Get(), a.showHatches.Get(), a.showTravel.Get(), a.finalPreview.Get(), a.drawBorder.Get(), a.arcFitting.Get()}
	}, func(_, _ [7]bool) {
		if a.canvas.Valid() {
			a.canvas.Repaint()
		}
	}, nil)
}

func newAppState(ctx *ui.Context) *appState {
	host, serial, accessCode := "", "", ""
	status, errorText := "导入或拖入图片到画布，开始生成绘图路径", ""
	if saved, err := loadLastConnection(); err != nil {
		errorText = "读取上次连接记录失败：" + err.Error()
	} else if saved.Host != "" {
		host, serial, accessCode = saved.Host, saved.Serial, saved.AccessCode
		status = "已加载上次连接的打印机参数"
		if accessCode == "" {
			status += "；请输入访问码"
		}
	}
	settings, settingsErr := loadAppSettings()
	if settingsErr != nil {
		if errorText != "" {
			errorText += "；"
		}
		errorText += "读取上次参数失败：" + settingsErr.Error()
		settings = defaultAppSettings()
	}
	life, cancel := context.WithCancel(context.Background())
	a := &appState{
		ctx: ctx, life: life, closeLife: cancel,
		image:                 ui.NewSignalFunc[image.Image](nil, func(a, b image.Image) bool { return a == b }),
		underlayBitmap:        ui.NewSignalFunc[*ui.Bitmap](nil, func(a, b *ui.Bitmap) bool { return a == b }),
		imageName:             ui.NewSignal("未导入图片"),
		imageInfo:             ui.NewSignal("支持 SVG / PNG / JPEG / GIF / WebP / BMP，可直接拖入画布"),
		mode:                  ui.NewSignal(settings.Mode),
		hatch:                 ui.NewSignal(settings.Hatch),
		crossHatch:            ui.NewSignal(settings.CrossHatch),
		clipApproved:          ui.NewSignal(false),
		needsStopConfirmation: ui.NewSignal(false),
		drawBorder:            ui.NewSignal(settings.DrawBorder),
		outlineFirst:          ui.NewSignal(settings.OutlineFirst),
		arcFitting:            ui.NewSignal(true),
		rotateSteps:           ui.NewSignal(settings.RotateSteps),
		brightness:            ui.NewSignal(settings.Brightness),
		contrast:              ui.NewSignal(settings.Contrast),
		gamma:                 ui.NewSignal(settings.Gamma),
		denoise:               ui.NewSignal(settings.Denoise),
		sharpen:               ui.NewSignal(settings.Sharpen),
		invert:                ui.NewSignal(settings.Invert),
		showUnderlay:          ui.NewSignal(true), showContours: ui.NewSignal(true), showHatches: ui.NewSignal(true),
		showTravel:      ui.NewSignal(false),
		finalPreview:    ui.NewSignal(false),
		vectorTolerance: ui.NewSignal(settings.VectorTolerance),
		imageX:          ui.NewSignal(0.0), imageY: ui.NewSignal(0.0), imageScale: ui.NewSignal(100.0),
		arcTolerance: ui.NewSignal(settings.ArcTolerance),
		penWidth:     ui.NewSignal(settings.PenWidth), minStroke: ui.NewSignal(settings.MinStroke),
		hatchSpacing: ui.NewSignal(settings.HatchSpacing), hatchAngle: ui.NewSignal(settings.HatchAngle),
		hatchInsetMultiplier: ui.NewSignal(settings.HatchInsetMultiplier), edgeThreshold: ui.NewSignal(settings.EdgeThreshold),
		whiteThreshold: ui.NewSignal(settings.WhiteThreshold),
		penDownZ:       ui.NewSignal(settings.PenDownZ), penUpZ: ui.NewSignal(settings.PenUpZ),
		drawFeed: ui.NewSignal(settings.DrawFeed), travelFeed: ui.NewSignal(settings.TravelFeed),
		penHeightsConfirmed: ui.NewSignal(false),
		openPreprocess:      ui.NewSignal(true), openStyle: ui.NewSignal(true), openMachine: ui.NewSignal(true), openVector: ui.NewSignal(true),
		openPen:     ui.NewSignal(true),
		showDevice:  ui.NewSignal(true),
		dragOver:    ui.NewSignal(false),
		previewZoom: ui.NewSignal(1.0),
		preview:     ui.NewSignalFunc(plotPreview{}, func(plotPreview, plotPreview) bool { return false }),
		traceResult: ui.NewSignalFunc(traceResult{}, func(traceResult, traceResult) bool { return false }),
		traceBusy:   ui.NewSignal(false), geometryBusy: ui.NewSignal(false), previewBusy: ui.NewSignal(false),
		previewError: ui.NewSignal(""), status: ui.NewSignal(status), errorText: ui.NewSignal(errorText),
		busy: ui.NewSignal(false), connected: ui.NewSignal(false), deviceState: ui.NewSignal("未连接"), deviceError: ui.NewSignal(""),
		host: ui.NewSignal(host), serial: ui.NewSignal(serial), accessCode: ui.NewSignal(accessCode),
		clearBed: ui.NewSignal(false), surfaceReady: ui.NewSignal(false), homed: ui.NewSignal(false), zeroSet: ui.NewSignal(false), xyClear: ui.NewSignal(false),
		machineX: ui.NewSignal(0.0), machineY: ui.NewSignal(0.0), machineZ: ui.NewSignal(0.0), jogStep: ui.NewSignal("0.1"),
		placementXY:  ui.NewSignal(point{plotHomeX, plotHomeY}),
		awaitingHome: ui.NewSignal(false), sdActive: ui.NewSignal(false), directActive: ui.NewSignal(false), paused: ui.NewSignal(false),
		outlineActive: ui.NewSignal(false), progress: ui.NewSignal(""),
	}
	return a
}

func (a *appState) rotatedImageSize() (int, int) {
	src := a.image.Peek()
	if src == nil {
		return 0, 0
	}
	return rotatedDimensions(src.Bounds().Dx(), src.Bounds().Dy(), a.rotateSteps.Peek())
}

func (a *appState) plotConfig() plotConfig {
	c := defaultPlotConfig()
	c.PenWidth, c.MinStrokeMM = a.penWidth.Get(), a.minStroke.Get()
	c.ArcTolerance = a.arcTolerance.Get()
	c.PenDownZ, c.PenUpZ = a.penDownZ.Get(), a.penUpZ.Get()
	c.DrawFeed, c.TravelFeed = a.drawFeed.Get(), a.travelFeed.Get()
	c.CenterAtCurrentXY = !a.zeroSet.Get()
	c.OutlineFirst = a.outlineFirst.Get()
	if a.homed.Get() {
		// Only explicit positioning changes the frame. currentJob reads
		// the actual motion start separately, including after an outline.
		anchor := a.placementXY.Get()
		c.CurrentX, c.CurrentY, c.CurrentZ = anchor.x, anchor.y, a.machineZ.Peek()
	}
	if src := a.image.Get(); src != nil {
		dw, dh := rotatedDimensions(src.Bounds().Dx(), src.Bounds().Dy(), a.rotateSteps.Get())
		ratioW, ratioH := imageRatios(dw, dh)
		c.ImageX, c.ImageY = a.imageX.Get(), a.imageY.Get()
		c.ImageScale = a.imageScale.Get()
		c.ImageWidth, c.ImageHeight = ratioW*c.ImageScale, ratioH*c.ImageScale
	}
	return c
}

func header(a *appState) {
	ui.Row().Style(panelStyle, s.Width(s.Fill), s.Align(s.Center), s.Padding(8, 12)).Children(func() {
		ui.Text("XPLOTTER").Style(s.FontSize(18), s.FontWeight(s.Bold), s.LetterSpacing(1.2))
		ui.Text("Bambu Lab A1").Style(hintStyle)
		ui.PrimaryButton("导入图片").Disabled(func() bool { return a.busy.Get() || a.sdActive.Get() }).OnClick(a.openImage)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(a.imageName).Style(s.FontSize(13), s.FontWeight(s.Medium), s.MaxLines(1), s.Ellipsis("…"))
			ui.Text(a.imageInfo).Style(hintStyle, s.MaxLines(1), s.Ellipsis("…"))
		})
		ui.Show(a.directActive, func() {
			ui.Button(func() string {
				if a.paused.Get() {
					return "继续直绘"
				}
				return "暂停直绘"
			}).OnClick(a.toggleDirectPause)
		})
		ui.Show(a.sdActive, func() {
			ui.Button("暂停 SD").Disabled(a.busy).OnClick(func() { a.sdCommand("pause") })
			ui.Button("继续 SD").Disabled(a.busy).OnClick(func() { a.sdCommand("resume") })
		})
		ui.Show(func() bool { return a.directActive.Get() || a.sdActive.Get() }, func() {
			ui.Button("停止").Style(s.TextColor(s.Palette.Danger)).OnClick(a.stopPlot)
		})
		ui.Checkbox(a.clipApproved, "允许裁切").Style(checkboxLabelStyle, s.TextColor(func() s.Color {
			if a.preview.Get().OutSegments > 0 {
				return s.Palette.Danger
			}
			return s.Palette.TextMuted
		})).Disabled(func() bool {
			return a.preview.Get().OutSegments == 0 || a.previewBusy.Get() || a.busy.Get() || a.sdActive.Get()
		}).Tooltip("仅绘制安全区内的路径，跳过红色越界段")
		ui.Checkbox(a.showDevice, "设备面板").Style(checkboxLabelStyle).
			Disabled(func() bool { return a.busy.Get() || a.sdActive.Get() }).
			Tooltip("收起设备面板可扩大绘图预览")
		ui.Button("导出 G-code").Tooltip("导出安全区内的路径；若有越界段，请先确认裁切").Disabled(func() bool {
			v := a.preview.Get()
			return a.previewBusy.Get() || len(v.Paths) == 0 || a.busy.Get() || v.OutSegments > 0 && !a.clipApproved.Get()
		}).OnClick(a.exportGCode)
	})
}

func labeledSlider(label string, sig *ui.Signal[float64], lo, hi, step float64, format func(float64) string, hint string, disabled func() bool) {
	ui.Column().Style(s.Gap(2)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(label).Style(s.FontSize(13), s.FontWeight(s.Medium))
			ui.Box().Style(s.Grow(1))
			ui.Text(func() string { return format(sig.Get()) }).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Accent))
		})
		ui.StepSlider(sig, lo, hi, step).Label(label).Disabled(disabled).Tooltip(hint)
	})
}

func labeledNumber(label string, sig *ui.Signal[float64], lo, hi, step float64, hint string, disabled func() bool) {
	ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Text(label).Style(s.FontSize(13), s.Grow(1))
		ui.NumberInput(sig, lo, hi, step).Label(label).Disabled(disabled).Tooltip(hint)
	})
}

func settingsPanel(a *appState) {
	locked := func() bool { return a.busy.Get() || a.sdActive.Get() }
	noImage := func() bool { return locked() || a.image.Get() == nil }
	isVector := func() bool { return svgArtworkFromImage(a.image.Get()) != nil }
	mm := func(v float64) string { return fmt.Sprintf("%.2f mm", v) }
	integer := func(v float64) string { return fmt.Sprintf("%.0f", v) }

	ui.Column().Style(panelStyle, s.Width(356), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Scroll)).Children(func() {
		ui.Text("图像布局").Style(panelTitleStyle)
		ui.Row().Style(s.Gap(6)).Children(func() {
			ui.Button("左转 90°").Tooltip("逆时针旋转 90°").Disabled(noImage).OnClick(func() { a.rotateBy(-1) })
			ui.Button("右转 90°").Tooltip("顺时针旋转 90°").Disabled(noImage).OnClick(func() { a.rotateBy(1) })
			ui.Button("居中适配").Tooltip("将图像等比缩放到安全区内并居中").Disabled(noImage).OnClick(a.refitImage)
		})
		labeledNumber("图像长边 mm", a.imageScale, .1, 256, .1, "等比调整纸面上的图像尺寸，不改变预览缩放", noImage)
		ui.Text("拖动图片定位，拖动右下角蓝点等比缩放。").Style(hintStyle)

		ui.Accordion(func() {
			ui.Show(func() bool { return !isVector() }, func() {
				ui.AccordionItem("转换风格与排线", a.openStyle, func() {
					ui.Select(a.mode, modeLabels()).Label("处理风格").Disabled(locked)
					ui.Text(func() string { return modeDescription(a.mode.Get()) }).Style(hintStyle)
					labeledSlider("轮廓阈值（灵敏度）", a.edgeThreshold, 10, 240, 5, integer,
						"调低可保留更多细节，调高可减少杂线", locked)
					ui.Show(func() bool {
						m := selectedMode(a.mode.Get())
						return m == modeAnimeXDoG || m == modeAnimeSkeleton
					}, func() {
						ui.Checkbox(a.hatch, "暗部叠加阴影排线").Style(checkboxLabelStyle).Disabled(locked)
					})
					ui.Show(func() bool {
						m := selectedMode(a.mode.Get())
						return m == modeAnimeLineHatch || m == modeRealisticSketch || a.hatch.Get()
					}, func() {
						labeledSlider("最密排线间距 mm", a.hatchSpacing, .2, 4, .05, mm,
							"间距越小，阴影越深。实际间距不小于笔尖线宽", locked)
						labeledSlider("主排线角度", a.hatchAngle, -90, 90, 5,
							func(v float64) string { return fmt.Sprintf("%.0f°", v) },
							"第一层排线的倾斜方向", locked)
						labeledSlider("纯白留白阈值", a.whiteThreshold, 140, 255, 1, integer,
							"亮度达到此值时不再排线。调低可扩大留白", locked)
						labeledSlider("排线端点收缩倍数", a.hatchInsetMultiplier, minHatchInsetMultiplier, maxHatchInsetMultiplier, .05,
							func(v float64) string { return fmt.Sprintf("%.2f×", v) },
							"每端内缩量 = 笔尖线宽 × 此倍数", locked)
						ui.Show(func() bool { return selectedMode(a.mode.Get()) != modeRealisticSketch }, func() {
							ui.Checkbox(a.crossHatch, "深暗部追加交叉排线").Style(checkboxLabelStyle).Disabled(locked).
								Tooltip("在最暗处增加一层垂直排线")
						})
					})
				})
				ui.AccordionItem("图像前处理", a.openPreprocess, func() {
					ui.Row().Style(s.Align(s.Center)).Children(func() {
						ui.Text("提取轮廓前调整明暗与噪点").Style(hintStyle, s.Grow(1))
						ui.Button("重置").Tooltip("重置图像前处理参数").Disabled(locked).OnClick(a.resetPreprocess)
					})
					labeledSlider("亮度", a.brightness, -100, 100, 2,
						func(v float64) string { return fmt.Sprintf("%+.0f", v) },
						"整体提亮或压暗；调高可去除扫描件灰底", locked)
					labeledSlider("对比度", a.contrast, .3, 3, .05,
						func(v float64) string { return fmt.Sprintf("%.2f×", v) },
						"拉大明暗反差，让淡铅笔线更分明", locked)
					labeledSlider("Gamma（中间调）", a.gamma, .3, 3, .05,
						func(v float64) string { return fmt.Sprintf("%.2f", v) },
						"小于 1 提亮暗部，大于 1 加深阴影", locked)
					labeledSlider("保边降噪", a.denoise, 0, 3, .25,
						func(v float64) string { return fmt.Sprintf("%.2f", v) },
						"平滑压缩噪点与网点纹理，保留清晰边界", locked)
					labeledSlider("细节锐化", a.sharpen, 0, 2, .1,
						func(v float64) string { return fmt.Sprintf("%.1f", v) },
						"增强模糊截图或柔焦照片中的细微边缘", locked)
					ui.Checkbox(a.invert, "黑白反色").Style(checkboxLabelStyle).Disabled(locked).Tooltip("用于深色背景或黑纸白笔")
				})
			})
			ui.Show(isVector, func() {
				ui.AccordionItem("矢量路径优化", a.openVector, func() {
					ui.Text("直接使用 SVG 路径，跳过图像前处理与轮廓提取。").Style(hintStyle)
					labeledSlider("路径简化误差 mm", a.vectorTolerance, 0, .5, .01, mm,
						"移除误差范围内的冗余节点，按矢量几何展平曲线", locked)
				})
			})
			ui.AccordionItem("画笔与笔迹", a.openPen, func() {
				labeledSlider("笔尖线宽 mm", a.penWidth, .1, 2, .05, mm,
					"决定预览线宽、路径简化精度与排线最小间距", locked)
				labeledSlider("最小落笔长度 mm", a.minStroke, 0, 5, .1,
					func(v float64) string { return fmt.Sprintf("%.1f mm", v) },
					"过滤过短的独立笔迹，避免出墨不稳或扎纸", locked)
			})
			ui.AccordionItem("笔尖高度与运动速度", a.openMachine, func() {
				labeledNumber("落笔 Z 高度 mm", a.penDownZ, 0, 256, .01, "笔尖恰好轻触纸面时的机器 Z 坐标", locked)
				labeledNumber("抬笔 Z 高度 mm", a.penUpZ, 0, 256, .01, "一般比落笔 Z 高 2 至 4 mm", locked)
				ui.Text("未校准落笔 Z 时，XY 点动可调整定位。走边框不会移动图像。结束时先抬笔 20 mm，再返回 X/Y 128、Z 90。").Style(hintStyle)
				labeledNumber("绘制速度 mm/min", a.drawFeed, 60, maxDrawFeed, 60, "落笔描线速度，上限 5000 mm/min", locked)
				labeledNumber("空移速度 mm/min", a.travelFeed, 60, maxTravelFeed, 60, "抬笔空移速度，上限 10000 mm/min", locked)
				ui.Text("绘制速度控制落笔路径；空移速度控制抬笔移动。速度过高可能导致笔尖跳动或线条偏移。").Style(hintStyle)
				ui.Text("独立 G-code 会在归零前暂停提示卸笔，归零后暂停提示装笔。").Style(hintStyle)
			})
		}).Style(s.NoShrink(true))
	})
}

func previewPanel(a *appState) {
	ui.Watch(func() point {
		if !a.homed.Get() || a.busy.Get() || a.sdActive.Get() {
			return point{-1, -1}
		}
		return point{a.machineX.Get(), a.machineY.Get()}
	}, func(_, _ point) {
		if a.canvas.Valid() {
			a.canvas.Repaint()
		}
	})
	ui.Column().Style(panelStyle, s.Grow(1), s.MinWidth(0)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text("绘图预览").Style(panelTitleStyle)
			ui.Box().Style(s.Grow(1))
			ui.Button("缩小").Disabled(func() bool { return a.previewZoom.Get() <= .5 }).OnClick(func() { a.zoomAtCenter(1 / 1.2) })
			ui.Text(func() string { return fmt.Sprintf("%.0f%%", 100*a.previewZoom.Get()) }).Style(s.FontSize(13), s.Width(42))
			ui.Button("放大").Disabled(func() bool { return a.previewZoom.Get() >= 8 }).OnClick(func() { a.zoomAtCenter(1.2) })
			ui.Button("适配").Tooltip("显示整个工作区，不改变图像尺寸或位置").OnClick(a.resetPreviewZoom)
		})
		ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Checkbox(a.showUnderlay, "底图对照").Style(checkboxLabelStyle).
				Disabled(func() bool {
					return a.finalPreview.Get() || a.image.Get() == nil || svgArtworkFromImage(a.image.Get()) != nil
				}).
				Tooltip("显示处理后的底图，不影响输出")
			ui.Checkbox(a.showContours, "轮廓").Style(checkboxLabelStyle)
			ui.Checkbox(a.showHatches, "排线").Style(checkboxLabelStyle)
			ui.Checkbox(a.showTravel, "空驶").Style(checkboxLabelStyle).Disabled(a.finalPreview).Tooltip("虚线表示抬笔移动")
			ui.Box().Style(s.Grow(1))
			ui.Checkbox(a.finalPreview, "最终效果预览").Style(checkboxLabelStyle).
				Tooltip("只显示勾选的笔迹，隐藏底图、选框、空驶与越界段")
		})
		a.canvas = ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Background(s.Hex("#e5eaef")), s.Radius(6)).
			Ref(&a.canvas).
			Draw(func(p *ui.Painter, r ui.Rect) { drawPlotPreview(a, p, r) }).
			OnPointer(a.handleCanvasPointer).
			OnScroll(a.handleCanvasScroll).
			OnFileDragOver(func(over bool) {
				a.dragOver.Set(over)
				a.canvas.Repaint()
			}).
			OnFileDrop(a.handleCanvasFileDrop)

		ui.Text(func() string {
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
			return fmt.Sprintf("图像 %.1f × %.1f mm · 轮廓 %d 条 · 排线 %d 条", v.Config.ImageWidth, v.Config.ImageHeight, len(v.ContourPaths), len(v.HatchPaths))
		}).Style(s.FontSize(13), s.TextColor(func() s.Color {
			if a.previewError.Get() != "" {
				return s.Palette.Danger
			}
			return s.Palette.Text
		}))
		ui.Text("Ctrl + 滚轮缩放 · Ctrl + 拖动平移 · 图层开关不影响输出").Style(hintStyle)
	})
}

type previewBedLayout struct {
	x, y, scale, size float32
}

func layoutPreviewBed(r ui.Rect, bedSize float64) previewBedLayout {
	margin, size := float32(22), float32(bedSize)
	scale := float32(math.Min(float64((r.W-2*margin)/size), float64((r.H-2*margin)/size)))
	if scale <= 0 {
		return previewBedLayout{}
	}
	width := size * scale
	return previewBedLayout{x: r.X + (r.W-width)/2, y: r.Y + (r.H-width)/2, scale: scale, size: size}
}

func zoomedPreviewBed(r ui.Rect, bedSize, zoom, panX, panY float64) previewBedLayout {
	bed := layoutPreviewBed(r, bedSize)
	if bed.scale <= 0 {
		return bed
	}
	if !finiteTrace(zoom) || zoom <= 0 {
		zoom = 1
	}
	bed.x += float32(panX)
	bed.y += float32(panY)
	bed.scale *= float32(zoom)
	return bed
}

func previewPanForAnchor(fit, current previewBedLayout, x, y, factor float64) (float64, float64) {
	if factor <= 0 || current.scale <= 0 {
		return 0, 0
	}
	nextX := x - (x-float64(current.x))*factor
	nextY := y - (y-float64(current.y))*factor
	return nextX - float64(fit.x), nextY - float64(fit.y)
}

func (a *appState) previewBed(r ui.Rect, bedSize float64) previewBedLayout {
	return zoomedPreviewBed(r, bedSize, a.previewZoom.Peek(), a.previewPanX, a.previewPanY)
}

func (a *appState) handleCanvasScroll(ev ui.ScrollEvent) bool {
	if ev.Mods&ui.Ctrl == 0 || ev.DY == 0 || !a.canvas.Valid() {
		return false
	}
	r := a.canvas.Bounds()
	a.zoomAt(r, r.X+ev.X, r.Y+ev.Y, math.Pow(1.2, -float64(ev.DY)/120))
	return true
}

func (a *appState) zoomAtCenter(factor float64) {
	r := a.canvas.Bounds()
	a.zoomAt(r, r.X+r.W/2, r.Y+r.H/2, factor)
}

func (a *appState) zoomAt(r ui.Rect, x, y float32, factor float64) {
	zoom := a.previewZoom.Peek()
	next := max(.5, min(8, zoom*factor))
	if next == zoom || a.imageDrag.mode != imageDragNone {
		return
	}
	a.previewPanX, a.previewPanY = previewPanForAnchor(
		layoutPreviewBed(r, 256), a.previewBed(r, 256), float64(x), float64(y), next/zoom)
	a.previewZoom.Set(next)
	a.canvas.Repaint()
}

func (a *appState) resetPreviewZoom() {
	a.previewZoom.Set(1)
	a.previewPanX, a.previewPanY = 0, 0
	if a.canvas.Valid() {
		a.canvas.Repaint()
	}
}

func transformPreviewPoint(v point, source plotConfig, x, y, scale float64) point {
	if source.ImageScale <= 0 || scale <= 0 {
		return v
	}
	factor := scale / source.ImageScale
	offset := source.placementOffset()
	return point{x + (v.x-source.ImageX-offset.x)*factor, y + (v.y-source.ImageY-offset.y)*factor}
}

func (a *appState) displayedImagePlacement() (float64, float64, float64) {
	if a.imageDrag.mode == imageDragMove || a.imageDrag.mode == imageDragScale {
		return a.imageDrag.previewX, a.imageDrag.previewY, a.imageDrag.previewScale
	}
	return a.imageX.Peek(), a.imageY.Peek(), a.imageScale.Peek()
}

func imagePreviewRect(src image.Image, rotateSteps int, x, y, imageScale float64, bed previewBedLayout) (ui.Rect, bool) {
	if src == nil || bed.scale <= 0 || imageScale <= 0 {
		return ui.Rect{}, false
	}
	dw, dh := rotatedDimensions(src.Bounds().Dx(), src.Bounds().Dy(), rotateSteps)
	ratioW, ratioH := imageRatios(dw, dh)
	width, height := ratioW*imageScale, ratioH*imageScale
	return ui.Rect{
		X: bed.x + float32(x)*bed.scale,
		Y: bed.y + (bed.size-float32(y+height))*bed.scale,
		W: float32(width) * bed.scale,
		H: float32(height) * bed.scale,
	}, true
}

func drawPlotPreview(a *appState, p *ui.Painter, r ui.Rect) {
	p.Clip(r, 8, func() { drawPlotPreviewContent(a, p, r) })
}

func drawPlotPreviewContent(a *appState, p *ui.Painter, r ui.Rect) {
	p.Fill(r, s.Hex("#e5eaef"), 6)
	cfg := a.plotConfig()
	bed := a.previewBed(r, cfg.BedSize)
	if bed.scale <= 0 {
		return
	}
	p.Fill(ui.Rect{X: bed.x, Y: bed.y, W: bed.size * bed.scale, H: bed.size * bed.scale}, s.Hex("#d7d7d1"), 3)
	p.Border(ui.Rect{X: bed.x, Y: bed.y, W: bed.size * bed.scale, H: bed.size * bed.scale}, s.Hex("#7d8581"), 1, 3)
	px := bed.x + float32(cfg.PaperX)*bed.scale
	py := bed.y + (bed.size-float32(cfg.PaperY+cfg.PaperHeight))*bed.scale
	pw, ph := float32(cfg.PaperWidth)*bed.scale, float32(cfg.PaperHeight)*bed.scale
	p.Fill(ui.Rect{X: px, Y: py, W: pw, H: ph}, s.Hex("#fffefa"), 1)
	p.Border(ui.Rect{X: px, Y: py, W: pw, H: ph}, s.Hex("#b9b5ab"), 1, 1)

	preview := a.preview.Peek()
	finalOnly := a.finalPreview != nil && a.finalPreview.Peek()
	if !finalOnly && a.draft.Config.ImageScale > 0 {
		preview = a.draft
	}
	arcFitting := a.arcFitting != nil && a.arcFitting.Peek()
	showContours := a.showContours == nil || a.showContours.Peek()
	showHatches := a.showHatches == nil || a.showHatches.Peek()
	showTravel := a.showTravel == nil || a.showTravel.Peek()
	showUnderlay := a.showUnderlay == nil || a.showUnderlay.Peek()
	imageX, imageY, imageScale := a.displayedImagePlacement()
	offset := cfg.placementOffset()
	imageX, imageY = imageX+offset.x, imageY+offset.y
	rot := 0
	if a.rotateSteps != nil {
		rot = a.rotateSteps.Peek()
	}
	p.Clip(ui.Rect{X: bed.x, Y: bed.y, W: bed.size * bed.scale, H: bed.size * bed.scale}, 0, func() {
		if !finalOnly {
			if bounds, ok := plotBounds(cfg); ok {
				safe := ui.Rect{
					X: bed.x + float32(bounds.minX)*bed.scale, Y: bed.y + (bed.size-float32(bounds.maxY))*bed.scale,
					W: float32(bounds.maxX-bounds.minX) * bed.scale, H: float32(bounds.maxY-bounds.minY) * bed.scale,
				}
				p.Border(safe, s.Hex("#6a9688"), 1, 0)
			}
			if box, ok := imagePreviewRect(a.image.Peek(), rot, imageX, imageY, imageScale, bed); ok {
				if showUnderlay && a.underlayBitmap != nil {
					if bmp := a.underlayBitmap.Peek(); bmp != nil {
						p.Image(bmp, box, ui.Contain)
					}
				}
				p.Border(box, s.Hex("#267cad"), 1.5, 2)
				p.Fill(ui.Rect{X: box.X + box.W - 5, Y: box.Y + box.H - 5, W: 10, H: 10}, s.Hex("#267cad"), 2)
			}
		}

		if !finalOnly && showTravel {
			travelCapacity := previewTravelPointCount(preview.Paths, preview.Config, imageX, imageY, imageScale, bed)
			travel := make([][2]float32, 0, travelCapacity)
			for i := 1; i < len(preview.Paths); i++ {
				prev, next := preview.Paths[i-1], preview.Paths[i]
				if len(prev) == 0 || len(next) == 0 {
					continue
				}
				travel = appendDashedLine(travel,
					previewCanvasPoint(prev[len(prev)-1], preview.Config, imageX, imageY, imageScale, bed),
					previewCanvasPoint(next[0], preview.Config, imageX, imageY, imageScale, bed))
			}
			if len(travel) > 0 {
				p.StrokePolyline(travel, 1, s.Hex("#7e8a8d"))
			}
		}

		if showContours && a.drawBorder != nil && a.drawBorder.Peek() {
			if border, err := outlineRectangle(preview.Paths); err == nil {
				var points [5][2]float32
				for i, v := range border {
					points[i] = previewCanvasPoint(v, preview.Config, imageX, imageY, imageScale, bed)
				}
				color := s.Hex("#267cad")
				if finalOnly {
					color = s.Hex("#173143")
				}
				p.StrokePolyline(points[:], max(1.0, float32(a.penWidth.Peek())*bed.scale), color)
			}
		}

		if showContours || showHatches {
			contourArcs, hatchArcs := [][]fittedArc(nil), [][]fittedArc(nil)
			if arcFitting {
				contourArcs, hatchArcs = preview.ContourArcPaths, preview.HatchArcPaths
			}
			capacity := 0
			if showContours {
				capacity += previewPathPointCount(preview.ContourPaths) +
					previewArcExtraPointCount(contourArcs, preview.Config, imageScale, bed)
			}
			if showHatches {
				capacity += previewPathPointCount(preview.HatchPaths) +
					previewArcExtraPointCount(hatchArcs, preview.Config, imageScale, bed)
			}
			paths := make([][2]float32, 0, capacity)
			if showContours {
				paths = appendPreviewPaths(paths, preview.ContourPaths, contourArcs, preview.Config, imageX, imageY, imageScale, bed)
			}
			if showHatches {
				paths = appendPreviewPaths(paths, preview.HatchPaths, hatchArcs, preview.Config, imageX, imageY, imageScale, bed)
			}
			if len(paths) > 0 {
				p.StrokePolyline(paths, max(1.0, float32(a.penWidth.Peek())*bed.scale), s.Hex("#173143"))
			}
		}

		if !finalOnly && (showContours || showHatches) {
			capacity := 0
			if showContours {
				capacity += previewPathPointCount(preview.OutOfBoundsContours)
			}
			if showHatches {
				capacity += previewPathPointCount(preview.OutOfBoundsHatches)
			}
			outOfBounds := make([][2]float32, 0, capacity)
			if showContours {
				outOfBounds = appendPreviewPaths(outOfBounds, preview.OutOfBoundsContours, nil, preview.Config, imageX, imageY, imageScale, bed)
			}
			if showHatches {
				outOfBounds = appendPreviewPaths(outOfBounds, preview.OutOfBoundsHatches, nil, preview.Config, imageX, imageY, imageScale, bed)
			}
			if len(outOfBounds) > 0 {
				p.StrokePolyline(outOfBounds, max(1.2, float32(a.penWidth.Peek())*bed.scale), s.Hex("#b33d32"))
			}
		}
	})

	if a.dragOver != nil && a.dragOver.Peek() {
		p.Fill(r, s.RGBA(38, 124, 173, 0.14), 8)
		p.Border(r, s.Hex("#267cad"), 2.5, 8)
		dropTip := p.ShapeText("松开鼠标导入图片", s.FontSize(16), 0)
		p.Text(dropTip, r.X+(r.W-dropTip.Width)/2, r.Y+r.H/2-10, s.Hex("#173143"))
	} else if len(preview.Paths) == 0 && (a.image.Peek() == nil || preview.OutSegments > 0) {
		msg := "点击「导入图片」或拖放图片到这里"
		if preview.OutSegments > 0 {
			msg = "路径全部越界，请缩小图像或居中适配"
		}
		layout := p.ShapeText(msg, s.FontSize(14), 0)
		p.Text(layout, r.X+(r.W-layout.Width)/2, r.Y+r.H/2, s.Hex("#465a67"))
	}
	// Machine coordinates stay fixed on the bed, independent of artwork placement.
	if !finalOnly && a.homed.Peek() && !a.busy.Peek() && !a.sdActive.Peek() {
		pos := point{a.machineX.Peek(), a.machineY.Peek()}
		center := previewPoint(pos, bed.x, bed.y, bed.scale, bed.size)
		x, y := center[0], center[1]
		if x < r.X || x > r.X+r.W || y < r.Y || y > r.Y+r.H {
			return
		}
		ink := s.Hex("#914300")
		for _, size := range []float32{5, 2} {
			color := ink
			if size == 5 {
				color = s.Hex("#ffffff")
			}
			p.Fill(ui.Rect{X: x - 12, Y: y - size/2, W: 24, H: size}, color, 1)
			p.Fill(ui.Rect{X: x - size/2, Y: y - 12, W: size, H: 24}, color, 1)
			p.Border(ui.Rect{X: x - 8, Y: y - 8, W: 16, H: 16}, color, size, 8)
		}
		label := p.ShapeText(fmt.Sprintf("打印头估算 · X %.2f  Y %.2f mm", pos.x, pos.y), s.FontSize(12), 0)
		lx := max(r.X+4, min(x+14, r.X+r.W-label.Width-16))
		ly := y - 36
		if ly < r.Y+4 {
			ly = y + 14
		}
		p.Fill(ui.Rect{X: lx, Y: ly, W: label.Width + 12, H: 22}, ink, 4)
		p.Text(label, lx+6, ly+3, s.Hex("#ffffff"))
	}
}

func previewPoint(v point, bedX, bedY, scale, bedSize float32) [2]float32 {
	return [2]float32{bedX + float32(v.x)*scale, bedY + (bedSize-float32(v.y))*scale}
}

func previewCanvasPoint(v point, source plotConfig, x, y, imageScale float64, bed previewBedLayout) [2]float32 {
	v = transformPreviewPoint(v, source, x, y, imageScale)
	return previewPoint(v, bed.x, bed.y, bed.scale, bed.size)
}

func previewPathPointCount(paths [][]point) int {
	count := 0
	for _, poly := range paths {
		if len(poly) >= 2 {
			count += len(poly) + 1
		}
	}
	return count
}

func appendPreviewPaths(dst [][2]float32, paths [][]point, arcPaths [][]fittedArc, source plotConfig, x, y, imageScale float64, bed previewBedLayout) [][2]float32 {
	nan := float32(math.NaN())
	pixelsPerMM := previewPixelsPerMM(source, imageScale, bed)
	for pathIndex, poly := range paths {
		if len(poly) < 2 {
			continue
		}
		var arcs []fittedArc
		if pathIndex < len(arcPaths) {
			arcs = arcPaths[pathIndex]
		}
		current, hasArc := 0, false
		for _, arc := range arcs {
			if arc.start < current || arc.end < arc.start || arc.end >= len(poly) {
				continue
			}
			start := current
			if hasArc {
				start++
			}
			for i := start; i <= arc.start; i++ {
				dst = append(dst, previewCanvasPoint(poly[i], source, x, y, imageScale, bed))
			}
			steps := previewArcSteps(arc, pixelsPerMM)
			startAngle := math.Atan2(arc.startPoint.y-arc.center.y, arc.startPoint.x-arc.center.x)
			for i := 1; i <= steps; i++ {
				v := arc.endPoint
				if i < steps {
					angle := startAngle + arc.sweep*float64(i)/float64(steps)
					v = point{arc.center.x + arc.radius*math.Cos(angle), arc.center.y + arc.radius*math.Sin(angle)}
				}
				dst = append(dst, previewCanvasPoint(v, source, x, y, imageScale, bed))
			}
			current, hasArc = arc.end, true
		}
		if hasArc {
			current++
		}
		for i := current; i < len(poly); i++ {
			dst = append(dst, previewCanvasPoint(poly[i], source, x, y, imageScale, bed))
		}
		dst = append(dst, [2]float32{nan, nan})
	}
	return dst
}

func previewPixelsPerMM(source plotConfig, imageScale float64, bed previewBedLayout) float64 {
	scale := float64(bed.scale)
	if source.ImageScale > 0 && imageScale > 0 {
		scale *= imageScale / source.ImageScale
	}
	return scale
}

func previewArcSteps(arc fittedArc, pixelsPerMM float64) int {
	sweep := math.Abs(arc.sweep)
	steps := max(1, int(math.Ceil(sweep/(math.Pi/36))))
	return max(steps, int(math.Ceil(sweep*arc.radius*pixelsPerMM/4)))
}

func previewArcExtraPointCount(arcPaths [][]fittedArc, source plotConfig, imageScale float64, bed previewBedLayout) int {
	pixelsPerMM := previewPixelsPerMM(source, imageScale, bed)
	extra := 0
	for _, arcs := range arcPaths {
		for _, arc := range arcs {
			if n := previewArcSteps(arc, pixelsPerMM) - (arc.end - arc.start); n > 0 {
				extra += n
			}
		}
	}
	return extra
}

func appendDashedLine(dst [][2]float32, from, to [2]float32) [][2]float32 {
	dx, dy := to[0]-from[0], to[1]-from[1]
	length := math.Hypot(float64(dx), float64(dy))
	if length == 0 {
		return dst
	}
	nan := float32(math.NaN())
	for start := float64(0); start < length; start += 8 {
		end := math.Min(start+4, length)
		fromRatio, toRatio := float32(start/length), float32(end/length)
		dst = append(dst,
			[2]float32{from[0] + dx*fromRatio, from[1] + dy*fromRatio},
			[2]float32{from[0] + dx*toRatio, from[1] + dy*toRatio},
			[2]float32{nan, nan},
		)
	}
	return dst
}

func previewTravelPointCount(paths [][]point, source plotConfig, x, y, imageScale float64, bed previewBedLayout) int {
	count := 0
	for i := 1; i < len(paths); i++ {
		prev, next := paths[i-1], paths[i]
		if len(prev) == 0 || len(next) == 0 {
			continue
		}
		from := previewCanvasPoint(prev[len(prev)-1], source, x, y, imageScale, bed)
		to := previewCanvasPoint(next[0], source, x, y, imageScale, bed)
		length := math.Hypot(float64(to[0]-from[0]), float64(to[1]-from[1]))
		if length > 0 {
			count += int(math.Ceil(length/8)) * 3
		}
	}
	return count
}

func (a *appState) handleCanvasPointer(ev ui.PointerEvent) {
	switch ev.Kind {
	case ui.PointerPress:
		if ev.Button == 2 || ev.Button == 0 && (ev.Mods&ui.Ctrl != 0 || a.finalPreview.Peek()) {
			a.imageDrag = imageDragState{mode: previewDragPan, start: ev.Window, x: a.previewPanX, y: a.previewPanY}
			return
		}
		if ev.Button != 0 || a.image.Peek() == nil || a.busy.Peek() && !a.outlineActive.Peek() || a.sdActive.Peek() {
			return
		}
		bed := a.previewBed(a.canvas.Bounds(), 256)
		offset := a.plotConfig().placementOffset()
		box, ok := imagePreviewRect(a.image.Peek(), a.rotateSteps.Peek(), a.imageX.Peek()+offset.x, a.imageY.Peek()+offset.y, a.imageScale.Peek(), bed)
		if !ok {
			return
		}
		handleX, handleY := box.X+box.W, box.Y+box.H
		x, y := ev.Window.X, ev.Window.Y
		mode := imageDragNone
		if math.Abs(float64(x-handleX)) <= 10 && math.Abs(float64(y-handleY)) <= 10 {
			mode = imageDragScale
		} else if x >= box.X && x <= box.X+box.W && y >= box.Y && y <= box.Y+box.H {
			mode = imageDragMove
		}
		if mode != imageDragNone {
			if a.outlineActive.Peek() {
				a.requestOutlineStop("画布位置已调整")
			}
			imageX, imageY, imageScale := a.imageX.Peek(), a.imageY.Peek(), a.imageScale.Peek()
			a.imageDrag = imageDragState{
				mode: mode, start: ev.Window, x: imageX, y: imageY, scale: imageScale,
				previewX: imageX, previewY: imageY, previewScale: imageScale,
			}
		}
	case ui.PointerMove:
		drag := a.imageDrag
		if drag.mode == imageDragNone {
			return
		}
		if drag.mode == previewDragPan {
			a.previewPanX = drag.x + float64(ev.Window.X-drag.start.X)
			a.previewPanY = drag.y + float64(ev.Window.Y-drag.start.Y)
			a.canvas.Repaint()
			return
		}
		bed := a.previewBed(a.canvas.Bounds(), 256)
		if bed.scale <= 0 {
			return
		}
		dw, dh := a.rotatedImageSize()
		ratioW, ratioH := imageRatios(dw, dh)
		offset := a.plotConfig().placementOffset()
		bed.x += float32(offset.x) * bed.scale
		bed.y -= float32(offset.y) * bed.scale
		a.imageDrag = updateImageDrag(drag, ev.Window, bed, ratioW, ratioH)
		a.canvas.Repaint()
	case ui.PointerRelease:
		a.finishImageDrag(true)
	case ui.PointerCancel:
		a.finishImageDrag(false)
	}
}

func updateImageDrag(drag imageDragState, pointer ui.Point, bed previewBedLayout, ratioW, ratioH float64) imageDragState {
	if bed.scale <= 0 || ratioW <= 0 || ratioH <= 0 {
		return drag
	}
	if drag.mode == imageDragMove {
		dx := float64(pointer.X-drag.start.X) / float64(bed.scale)
		dy := float64(pointer.Y-drag.start.Y) / float64(bed.scale)
		drag.previewX, drag.previewY = drag.x+dx, drag.y-dy
		return drag
	}
	if drag.mode != imageDragScale {
		return drag
	}
	topY := drag.y + ratioH*drag.scale
	topXScreen := float64(bed.x) + drag.x*float64(bed.scale)
	topYScreen := float64(bed.y) + (float64(bed.size)-topY)*float64(bed.scale)
	dx := (float64(pointer.X) - topXScreen) / float64(bed.scale)
	dy := (float64(pointer.Y) - topYScreen) / float64(bed.scale)
	nextScale := (dx*ratioW + dy*ratioH) / (ratioW*ratioW + ratioH*ratioH)
	drag.previewScale = max(.1, min(256.0, nextScale))
	drag.previewX = drag.x
	drag.previewY = topY - ratioH*drag.previewScale
	return drag
}

func (a *appState) finishImageDrag(commit bool) {
	drag := a.imageDrag
	if drag.mode == imageDragNone {
		return
	}
	a.imageDrag.mode = imageDragNone
	if drag.mode == previewDragPan {
		if !commit {
			a.previewPanX, a.previewPanY = drag.x, drag.y
		}
	} else if commit {
		a.imageX.Set(drag.previewX)
		a.imageY.Set(drag.previewY)
		a.imageScale.Set(drag.previewScale)
	}
	a.canvas.Repaint()
}

func devicePanel(a *appState) {
	ui.Column().Style(panelStyle, s.Width(320), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Scroll)).Children(func() {
		ui.Text("A1 局域网控制").Style(panelTitleStyle)
		ui.Text("请在可信局域网内连接，开启打印机的「仅局域网模式」和「开发者模式」。").Style(hintStyle)
		field := func(label, placeholder string, value *ui.Signal[string], password bool) {
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(label).Style(s.FontSize(13), s.Width(62))
				ui.TextInput(value).Password(password).Placeholder(placeholder).Label(label).Disabled(a.connected).Style(s.Grow(1), s.MinWidth(0))
			})
		}
		field("打印机 IP", "192.168.1.20", a.host, false)
		field("序列号", "设备序列号", a.serial, false)
		field("访问码", "LAN Access Code", a.accessCode, true)

		ui.Row().Style(s.Gap(8)).Children(func() {
			ui.Button(func() string {
				if a.connected.Get() {
					return "断开"
				}
				return "连接"
			}).Disabled(a.busy).OnClick(func() { a.connectDevice() })
			ui.Text(func() string {
				if a.connected.Get() {
					return "已连接 · " + a.deviceState.Get()
				}
				return "未连接"
			}).Style(s.FontSize(12), s.TextColor(func() s.Color {
				if a.connected.Get() {
					return s.Palette.Success
				}
				return s.Palette.TextMuted
			}))
		})
		ui.Show(a.needsStopConfirmation, func() {
			ui.Text("上次任务显示 FAILED，未报告原因。仅在手动中断、打印头已停稳且机身无告警时确认。").Style(hintStyle)
			ui.Button("确认已手动停止（不移动）").Disabled(func() bool { return a.busy.Get() || a.sdActive.Get() }).OnClick(func() {
				if a.printer.confirmManualStop() {
					a.needsStopConfirmation.Set(false)
					a.errorText.Set("")
					a.status.Set("已确认手动停止，操作前将重新检查打印机状态")
				}
			})
		})
		ui.Show(func() bool { return a.deviceError.Get() != "" }, func() {
			ui.Text(a.deviceError).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
		})
		ui.Box().Style(s.Height(1), s.Background(s.Palette.Border))
		ui.Text("归零与笔尖校准").Style(panelTitleStyle)
		ui.Checkbox(a.clearBed, "已取下画笔且热床无障碍物").Style(checkboxLabelStyle).Disabled(a.busy)
		ui.Button("归零并移至中心").Disabled(func() bool {
			return !a.connected.Get() || !a.clearBed.Get() || a.busy.Get() || a.sdActive.Get() || a.homed.Get()
		}).OnClick(func() { a.homePrinter() })
		ui.Text(func() string {
			if a.awaitingHome.Get() {
				return "归零指令已完成；打印头停稳后确认。"
			}
			return "若打印机已归零并停在 X/Y 128、Z 90，可直接确认；不会发送移动指令。"
		}).Style(hintStyle)
		ui.Button(func() string {
			if a.awaitingHome.Get() {
				return "确认已归零就位"
			}
			return "确认已归零（不移动）"
		}).Disabled(func() bool { return !a.connected.Get() || a.homed.Get() || a.busy.Get() || a.sdActive.Get() }).OnClick(func() {
			a.confirmHome()
		})
		ui.Checkbox(a.surfaceReady, "画纸已固定且画笔已安装").Style(checkboxLabelStyle).Disabled(func() bool { return a.busy.Get() || a.sdActive.Get() })
		ui.Text(func() string {
			return fmt.Sprintf("当前坐标 (估算) · X %.2f  Y %.2f  Z %.2f mm", a.machineX.Get(), a.machineY.Get(), a.machineZ.Get())
		}).Style(s.FontSize(12), s.FontWeight(s.Medium))
		ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text("Z 点动步长 mm").Style(s.FontSize(13))
			ui.Select(a.jogStep, []string{"10", "1", "0.1", "0.05"}).Label("Z 点动步长 mm").Style(s.Grow(1)).Disabled(func() bool { return a.busy.Get() || a.sdActive.Get() })
		})
		ui.Row().Style(s.Gap(6)).Children(func() {
			ui.Button("Z− 靠近纸面").Disabled(func() bool { return !a.homed.Get() || !a.surfaceReady.Get() || a.busy.Get() || a.sdActive.Get() }).OnClick(func() { a.jog("Z", -parseStep(a.jogStep.Peek())) })
			ui.Button("Z+ 远离纸面").Disabled(func() bool { return !a.homed.Get() || !a.surfaceReady.Get() || a.busy.Get() || a.sdActive.Get() }).OnClick(func() { a.jog("Z", parseStep(a.jogStep.Peek())) })
		})
		ui.Row().Style(s.Gap(6)).Children(func() {
			ui.Button("−X").Disabled(func() bool { return !a.homed.Get() || !a.xyClear.Get() || a.busy.Get() || a.sdActive.Get() }).OnClick(func() { a.jog("X", -10) })
			ui.Button("+X").Disabled(func() bool { return !a.homed.Get() || !a.xyClear.Get() || a.busy.Get() || a.sdActive.Get() }).OnClick(func() { a.jog("X", 10) })
			ui.Button("−Y").Disabled(func() bool { return !a.homed.Get() || !a.xyClear.Get() || a.busy.Get() || a.sdActive.Get() }).OnClick(func() { a.jog("Y", -10) })
			ui.Button("+Y").Disabled(func() bool { return !a.homed.Get() || !a.xyClear.Get() || a.busy.Get() || a.sdActive.Get() }).OnClick(func() { a.jog("Y", 10) })
		})
		ui.Checkbox(a.xyClear, "允许 XY 水平点动（确认周围净空）").Style(checkboxLabelStyle).Disabled(a.busy)
		ui.Button("将当前 Z 设为落笔高度").Disabled(func() bool { return !a.homed.Get() || !a.surfaceReady.Get() || a.busy.Get() || a.sdActive.Get() }).OnClick(func() {
			a.penDownZ.Set(a.machineZ.Peek())
			a.zeroSet.Set(true)
			a.status.Set(fmt.Sprintf("已设落笔 Z = %.3f mm", a.machineZ.Peek()))
		})
		ui.Button("将当前 Z 设为抬笔高度").Disabled(func() bool {
			return !a.homed.Get() || !a.surfaceReady.Get() || a.busy.Get() || a.sdActive.Get()
		}).OnClick(func() {
			a.penUpZ.Set(a.machineZ.Peek())
			a.status.Set(fmt.Sprintf("已设抬笔 Z = %.3f mm", a.machineZ.Peek()))
		})
		ui.Button("按当前 XY 居中").Disabled(func() bool { return !a.homed.Get() || a.busy.Get() || a.sdActive.Get() }).OnClick(func() {
			a.placementXY.Set(point{a.machineX.Peek(), a.machineY.Peek()})
			a.zeroSet.Set(false)
		})
		ui.Row().Style(s.Gap(6)).Children(func() {
			ui.Button("试抬笔").Disabled(func() bool {
				return !a.surfaceReady.Get() || !validPenHeights(a.penDownZ.Get(), a.penUpZ.Get(), 256) || a.busy.Get() || a.sdActive.Get()
			}).OnClick(func() { a.jog("Z", a.penUpZ.Peek()-a.machineZ.Peek()) })
			ui.Button("试落笔").Disabled(func() bool {
				return !a.surfaceReady.Get() || !validPenHeights(a.penDownZ.Get(), a.penUpZ.Get(), 256) || a.busy.Get() || a.sdActive.Get()
			}).OnClick(func() { a.jog("Z", a.penDownZ.Peek()-a.machineZ.Peek()) })
		})
		ui.Checkbox(a.penHeightsConfirmed, "落笔和抬笔高度已确认").Style(checkboxLabelStyle).
			Disabled(func() bool { return a.busy.Get() || a.sdActive.Get() }).
			Tooltip("重启后可确认已保存高度；修改数值或更换纸笔后需重新校准并确认")
		ui.Box().Style(s.Height(1), s.Background(s.Palette.Border))
		ui.Text("开始绘制").Style(panelTitleStyle)
		ui.Checkbox(a.arcFitting, "圆弧拟合（减少 G-code 线段）").Style(checkboxLabelStyle).
			Disabled(func() bool { return a.busy.Get() || a.sdActive.Get() || a.directActive.Get() }).
			Tooltip("切换使用预览时缓存的拟合结果；状态栏显示拟合前后线段数，不重新处理图像")
		labeledSlider("圆弧拟合误差 mm", a.arcTolerance, minArcToleranceMM, maxArcToleranceMM, 0.005,
			func(v float64) string { return fmt.Sprintf("%.3f mm", v) },
			"拟合允许的最大径向误差；值越小越精确，值越大压缩线段越多",
			func() bool { return !a.arcFitting.Get() || a.busy.Get() || a.sdActive.Get() || a.directActive.Get() })
		ui.Checkbox(a.drawBorder, "绘制边框（先画边框，再画内容）").Style(checkboxLabelStyle).
			Disabled(func() bool { return a.busy.Get() || a.sdActive.Get() })
		ui.Checkbox(a.outlineFirst, "先绘制轮廓").Style(checkboxLabelStyle).
			Disabled(func() bool { return a.busy.Get() || a.sdActive.Get() }).
			Tooltip("先完成图像轮廓，再按生成顺序绘制排线和短线；空驶距离可能增加")
		ui.Button(func() string {
			if a.outlineActive.Get() {
				return "停止边框巡检"
			}
			return "走边框对位"
		}).Tooltip("抬笔沿外框循环对位。点击停止或拖动图像后，走完当前边再停。").Disabled(func() bool {
			if a.outlineActive.Get() {
				return false
			}
			return a.drawingUnavailableReason() != ""
		}).OnClick(func() {
			if a.outlineActive.Peek() {
				a.requestOutlineStop("手动停止")
			} else {
				a.startOutline()
			}
		})
		ui.Text(a.drawingStatus).Style(s.FontSize(13), s.FontWeight(s.Medium))
		ui.PrimaryButton("上传 SD 卡并绘制").Disabled(func() bool {
			return a.drawingUnavailableReason() != ""
		}).OnClick(func() { a.uploadAndStart() })
		ui.Button("直接绘制").Tooltip("实验模式：每包预计运动不超过 5 秒，M400 回执不保证机器已停稳。").Disabled(func() bool {
			return a.drawingUnavailableReason() != ""
		}).OnClick(func() { a.startDirect() })
	})
}

func previewReadyStatus(preview plotPreview, arcFitting, drawBorder bool) string {
	before, after := preview.SegmentsBefore, preview.SegmentsAfter
	if drawBorder && len(preview.Paths) > 0 {
		before += 4
		after += 4
	}
	reduction := before - after
	if arcFitting {
		return fmt.Sprintf("预览就绪 · %d 条笔迹 · 当前 %d 段（拟合前 %d，减少 %d） · 越界 %d 段",
			len(preview.Paths), after, before, reduction, preview.OutSegments)
	}
	return fmt.Sprintf("预览就绪 · %d 条笔迹 · 当前 %d 段（拟合后 %d，可减少 %d） · 越界 %d 段",
		len(preview.Paths), before, after, reduction, preview.OutSegments)
}

func footer(a *appState) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Padding(10), s.Background(s.Hex("#173143")), s.Radius(8)).Children(func() {
		ui.Text(a.status).Style(s.FontSize(12), s.TextColor(s.Hex("#ffffff")), s.Grow(1))
		ui.Text(a.progress).Style(s.FontSize(12), s.TextColor(s.Hex("#d9e6e8")))
		ui.Text(a.errorText).Style(s.FontSize(12), s.TextColor(s.Hex("#ffb9ad")), s.MaxLines(1), s.Ellipsis("…")).Tooltip(a.errorText)
	})
}

func isSupportedImagePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".svg", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		return true
	default:
		return false
	}
}

func (a *appState) handleCanvasFileDrop(files []string) {
	a.dragOver.Set(false)
	a.canvas.Repaint()
	if len(files) == 0 {
		return
	}
	if a.busy.Peek() || a.sdActive.Peek() {
		a.status.Set("设备操作进行中，请稍后再导入图片")
		return
	}
	for _, path := range files {
		if isSupportedImagePath(path) {
			go a.loadImageFile(path)
			return
		}
	}
	a.errorText.Set("请拖入 SVG、PNG、JPEG、GIF、WebP 或 BMP 格式的图片")
}

func (a *appState) openImage() {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: mainWindow,
			Title:  "导入图片",
			Filters: []mygo.FileFilter{
				{Name: "图片", Extensions: []string{"svg", "png", "jpg", "jpeg", "gif", "webp", "bmp"}},
			},
		})
		if err != nil {
			a.ctx.Post(func() { a.errorText.Set(err.Error()); a.status.Set("导入图片失败") })
			return
		}
		if len(paths) == 0 {
			return
		}
		a.loadImageFile(paths[0])
	}()
}

func (a *appState) loadImageFile(path string) {
	f, err := os.Open(path)
	if err != nil {
		a.ctx.Post(func() {
			a.image.Set(nil)
			a.underlayBitmap.Set(nil)
			a.imageName.Set("未导入图片")
			a.imageInfo.Set("支持 SVG / PNG / JPEG / GIF / WebP / BMP，可直接拖入画布")
			a.errorText.Set(err.Error())
			a.status.Set("无法打开图片")
		})
		return
	}
	var img image.Image
	var decodeErr error
	if strings.EqualFold(filepath.Ext(path), ".svg") {
		var artwork svgArtwork
		artwork, decodeErr = decodeSVG(f)
		if decodeErr == nil {
			img = newSVGPreviewImage(artwork)
		}
	} else {
		img, decodeErr = decodeTraceImage(f)
	}
	closeErr := f.Close()
	if decodeErr == nil {
		decodeErr = closeErr
	}
	if decodeErr != nil {
		a.ctx.Post(func() {
			a.image.Set(nil)
			a.underlayBitmap.Set(nil)
			a.imageName.Set("未导入图片")
			a.imageInfo.Set("支持 SVG / PNG / JPEG / GIF / WebP / BMP，可直接拖入画布")
			a.errorText.Set(decodeErr.Error())
			a.status.Set("图片解析失败")
		})
		return
	}
	bounds := img.Bounds()
	a.ctx.Post(func() {
		if a.image.Peek() != nil {
			a.rotateSteps.Set(0)
		}
		a.resetPreviewZoom()
		a.clipApproved.Set(false)
		a.underlayBitmap.Set(nil)
		dw, dh := rotatedDimensions(bounds.Dx(), bounds.Dy(), a.rotateSteps.Peek())
		placement := fitImageToPaper(dw, dh, a.plotConfig())
		a.imageX.Set(placement.X)
		a.imageY.Set(placement.Y)
		a.imageScale.Set(placement.Scale)
		a.image.Set(img)
		a.imageName.Set(filepath.Base(path))
		if svgArtworkFromImage(img) != nil {
			a.imageInfo.Set(fmt.Sprintf("SVG 矢量图 · %d 条路径", len(svgArtworkFromImage(img).Paths)))
		}
		a.errorText.Set("")
	})
}

func (a *appState) rotateBy(delta int) {
	src := a.image.Peek()
	if src == nil {
		return
	}
	oldSteps := a.rotateSteps.Peek()
	newSteps := ((oldSteps+delta)%4 + 4) % 4
	oldW, oldH := rotatedDimensions(src.Bounds().Dx(), src.Bounds().Dy(), oldSteps)
	oldRW, oldRH := imageRatios(oldW, oldH)
	scale := a.imageScale.Peek()
	cx := a.imageX.Peek() + oldRW*scale/2
	cy := a.imageY.Peek() + oldRH*scale/2

	newW, newH := rotatedDimensions(src.Bounds().Dx(), src.Bounds().Dy(), newSteps)
	newRW, newRH := imageRatios(newW, newH)
	a.imageX.Set(cx - newRW*scale/2)
	a.imageY.Set(cy - newRH*scale/2)
	a.rotateSteps.Set(newSteps)
}

func (a *appState) refitImage() {
	src := a.image.Peek()
	if src == nil {
		return
	}
	dw, dh := a.rotatedImageSize()
	placement := fitImageToPaper(dw, dh, a.plotConfig())
	a.imageX.Set(placement.X)
	a.imageY.Set(placement.Y)
	a.imageScale.Set(placement.Scale)
}

func (a *appState) resetPreprocess() {
	def := defaultPreprocessOptions()
	a.brightness.Set(def.Brightness)
	a.contrast.Set(def.Contrast)
	a.gamma.Set(def.Gamma)
	a.denoise.Set(def.Denoise)
	a.sharpen.Set(def.Sharpen)
	a.invert.Set(def.Invert)
}

func (a *appState) connectDevice() {
	if a.connected.Peek() {
		a.runAsync("正在断开设备…", func(context.Context) error { a.printer.Disconnect(); return nil })
		return
	}
	host, serial, accessCode := strings.TrimSpace(a.host.Peek()), strings.TrimSpace(a.serial.Peek()), a.accessCode.Peek()
	if host == "" || serial == "" || accessCode == "" {
		a.errorText.Set("请填写打印机 IP、序列号和访问码")
		return
	}

	a.runAsync("正在连接 A1…", func(ctx context.Context) error {
		if err := a.printer.Connect(ctx, host, serial, accessCode); err != nil {
			return err
		}
		info := savedConnection{Host: host, Serial: serial, AccessCode: accessCode}
		if err := saveLastConnection(info); err != nil {
			return fmt.Errorf("已连接，但保存连接记录失败: %w", err)
		}
		a.ctx.Post(func() { a.status.Set("连接成功") })
		return nil
	})
}

func (a *appState) recordHomePosition() {
	a.machineX.Set(plotHomeX)
	a.machineY.Set(plotHomeY)
	a.machineZ.Set(plotHomeZ)
}

func (a *appState) confirmHome() {
	if !a.connected.Peek() || a.homed.Peek() || a.busy.Peek() || a.sdActive.Peek() {
		return
	}
	a.recordHomePosition()
	a.placementXY.Set(point{plotHomeX, plotHomeY})
	a.homed.Set(true)
	a.zeroSet.Set(false)
	a.awaitingHome.Set(false)
	a.status.Set("已确认打印机归零并位于中心，请确认纸张、画笔和落笔高度")
}

func (a *appState) homePrinter() {
	a.runAsync("正在归零并移至中心…", func(ctx context.Context) error {
		if err := a.printer.startFreshMotion(ctx); err != nil {
			return err
		}
		defer a.printer.EndMotion()
		if err := a.printer.SendGCode(ctx, "G28\nG90\nG0 Z90 F1200\nM400\nG0 X128 Y128 F3000\nM400"); err != nil {
			a.invalidatePosition()
			return err
		}
		a.ctx.Post(func() {
			a.awaitingHome.Set(true)
			a.status.Set("归零指令已发送，待打印头停稳后请点击「确认已归零就位」")
		})
		return nil
	})
}

func (a *appState) jog(axis string, delta float64) {
	if a.busy.Peek() || a.sdActive.Peek() || !a.connected.Peek() || !a.homed.Peek() {
		return
	}
	if axis == "Z" && !a.surfaceReady.Peek() || (axis == "X" || axis == "Y") && !a.xyClear.Peek() {
		return
	}
	x, y, z := a.machineX.Peek(), a.machineY.Peek(), a.machineZ.Peek()
	target, speed := z, 1200.0
	code := ""
	switch axis {
	case "Z":
		target += delta
		if math.Abs(delta) <= .1 {
			speed = 120
		} else {
			speed = 1200
		}
		if target < 0 || target > 256 || target < a.penDownZ.Peek() {
			a.errorText.Set("Z 目标超出安全范围")
			return
		}
		code = fmt.Sprintf("G90\nG1 Z%.3f F%.0f\nM400", target, speed)
	case "X":
		target = x + delta
		if target < 5 || target > 251 {
			a.errorText.Set("X 目标超出安全范围")
			return
		}
		code = fmt.Sprintf("G90\nG1 X%.3f Y%.3f F3000\nM400", target, y)
	case "Y":
		target = y + delta
		if target < 5 || target > 251 {
			a.errorText.Set("Y 目标超出安全范围")
			return
		}
		code = fmt.Sprintf("G90\nG1 X%.3f Y%.3f F3000\nM400", x, target)
	default:
		return
	}
	distance := math.Abs(delta)
	feed := speed
	if axis != "Z" {
		feed = 3000
	}
	a.runAsync("点动移动中…", func(ctx context.Context) error {
		if err := a.printer.startFreshMotion(ctx); err != nil {
			return err
		}
		defer a.printer.EndMotion()
		if err := a.printer.SendGCode(ctx, code); err != nil {
			a.invalidatePosition()
			return err
		}
		if err := waitForMotion(ctx, distance, feed); err != nil {
			a.invalidatePosition()
			return err
		}
		a.ctx.Post(func() {
			switch axis {
			case "X":
				a.machineX.Set(target)
			case "Y":
				a.machineY.Set(target)
			case "Z":
				a.machineZ.Set(target)
			}
			if axis != "Z" {
				a.placementXY.Set(point{a.machineX.Peek(), a.machineY.Peek()})
			}
			a.status.Set("点动完成")
		})
		return nil
	})
}

func (a *appState) drawingConfiguredReason() string {
	snapshot := a.printer.Snapshot()
	if !a.connected.Get() || !snapshot.Connected {
		return "请先连接打印机"
	}
	if !a.homed.Get() {
		return "请先归零并确认就位"
	}
	if !a.surfaceReady.Get() {
		return "请先固定画纸并装好画笔"
	}
	if !validPenHeights(a.penDownZ.Get(), a.penUpZ.Get(), 256) {
		return "抬笔 Z 必须高于落笔 Z（0~256 mm）"
	}
	if plotHomeZ < a.penDownZ.Get() {
		return "自动归位 Z90 低于落笔高度"
	}
	if a.penUpZ.Get()+finalPenLiftMM > 256 {
		return "抬笔 Z 上方不足 20 mm"
	}
	if !a.penHeightsConfirmed.Get() {
		return "请确认落笔和抬笔 Z 高度"
	}
	return ""
}

func (a *appState) drawingStatus() string {
	if a.outlineActive.Get() {
		return "循环走边框中；点击停止或拖动图像，走完当前边后停止。"
	}
	if a.busy.Get() {
		return a.status.Get()
	}
	if a.sdActive.Get() {
		return "SD 卡任务：" + a.deviceState.Get()
	}
	if reason := a.drawingUnavailableReason(); reason != "" {
		return "未就绪：" + reason
	}
	return "已就绪，推荐使用 SD 卡绘制。"
}

func (a *appState) drawingUnavailableReason() string {
	if reason := a.drawingConfiguredReason(); reason != "" {
		return reason
	}
	if a.previewBusy.Get() {
		return "正在计算路径"
	}
	if a.busy.Get() {
		return "请等待当前操作结束"
	}
	if a.sdActive.Get() {
		return "SD 任务运行中"
	}
	if a.preview.Get().OutSegments > 0 && !a.clipApproved.Get() {
		return "存在越界路径，请先勾选允许裁切"
	}
	return ""
}

func (a *appState) requestOutlineStop(reason string) {
	if !a.outlineActive.Peek() {
		return
	}
	a.outlineStop.Store(true)
	a.status.Set("正在结束当前边段 · " + reason)
}

func (a *appState) startOutline() {
	if a.outlineActive.Peek() {
		return
	}
	if reason := a.drawingUnavailableReason(); reason != "" {
		a.errorText.Set(reason)
		a.status.Set("无法开始边框巡检")
		return
	}
	job, err := a.currentJob()
	if err != nil {
		a.errorText.Set(err.Error())
		a.status.Set("无法开始边框巡检")
		return
	}
	rectangle, err := outlineRectangle(job.Paths)
	if err != nil {
		a.errorText.Set(err.Error())
		a.status.Set("无法开始边框巡检")
		return
	}
	clearance, err := outlineClearance(job.Config.CurrentZ, job.Config.PenUpZ, job.Config.BedSize)
	if err != nil {
		a.errorText.Set(err.Error())
		a.status.Set("无法开始边框巡检")
		return
	}

	a.outlineStop.Store(false)
	a.outlineActive.Set(true)
	a.runAsync("正在走边框巡检…", func(ctx context.Context) error {
		start := point{a.machineX.Peek(), a.machineY.Peek()}
		moved, err := runOutline(ctx, a.printer, rectangle, start, job.Config.CurrentZ,
			job.Config.BedSize, clearance, job.Config.TravelFeed,
			func() bool { return a.outlineStop.Load() },
			func(position point, z float64) {
				a.ctx.Post(func() {
					a.machineX.Set(position.x)
					a.machineY.Set(position.y)
					a.machineZ.Set(z)
				})
			})
		if err != nil && moved {
			a.invalidatePosition()
		}
		if err == nil {
			a.ctx.Post(func() { a.status.Set("边框巡检已停止") })
		}
		return err
	})
}

func (a *appState) currentJob() (plotJob, error) {
	preview := a.preview.Peek()
	cfg := preview.Config
	cfg.PenDownZ = a.penDownZ.Peek()
	cfg.PenUpZ = a.penUpZ.Peek()
	cfg.CurrentX, cfg.CurrentY, cfg.CurrentZ = a.machineX.Peek(), a.machineY.Peek(), a.machineZ.Peek()
	cfg.DrawFeed = a.drawFeed.Peek()
	cfg.TravelFeed = a.travelFeed.Peek()
	preview.Config = cfg
	job, err := newPlotJob(preview, a.clipApproved.Peek())
	if err == nil {
		if a.drawBorder != nil {
			job.DrawBorder = a.drawBorder.Peek()
		}
		if a.arcFitting != nil {
			job.ArcFitting = a.arcFitting.Peek()
		}
	}
	return job, err
}

func (a *appState) exportGCode() {
	job, err := a.currentJob()
	if err != nil {
		a.errorText.Set(err.Error())
		return
	}
	a.runAsync("正在导出 G-code…", func(ctx context.Context) error {
		var output bytes.Buffer
		if err := writeGCode(&output, job, true); err != nil {
			return err
		}
		name, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: mainWindow, Title: "导出独立 G-code", DefaultPath: "xplotter.gcode", Filters: []mygo.FileFilter{{Name: "G-code", Extensions: []string{"gcode"}}}})
		if err != nil {
			return err
		}
		if name == "" {
			return nil
		}
		if err := writeFileAtomic(name, output.Bytes()); err != nil {
			return err
		}
		a.ctx.Post(func() { a.status.Set("G-code 已导出：" + filepath.Base(name)) })
		return nil
	})
}

func (a *appState) startDirect() {
	if reason := a.drawingUnavailableReason(); reason != "" {
		a.errorText.Set(reason)
		return
	}
	job, err := a.currentJob()
	if err != nil {
		a.errorText.Set(err.Error())
		return
	}
	gate := &plotGate{resume: make(chan struct{}, 1)}
	a.gate = gate
	a.directActive.Set(true)
	a.paused.Set(false)
	a.progress.Set("准备绘制…")
	a.runAsync("正在直接绘制…", func(ctx context.Context) error {
		if err := a.printer.startFreshMotion(ctx); err != nil {
			return err
		}
		defer a.printer.EndMotion()
		var output bytes.Buffer
		if err := writeGCode(&output, job, false); err != nil {
			return err
		}
		packets, err := gcodePackets(output.String(), 800, point{job.Config.CurrentX, job.Config.CurrentY}, job.Config.CurrentZ, directPacketSeconds)
		if err != nil {
			return err
		}
		for i, packet := range packets {
			if err := gate.wait(ctx); err != nil {
				a.stopDirectDevice()
				a.invalidatePosition()
				return err
			}
			if err := a.printer.sendDirectPacket(ctx, packet); err != nil {
				a.stopDirectDevice()
				a.invalidatePosition()
				return err
			}
			a.ctx.Post(func() { a.progress.Set(fmt.Sprintf("进度 %d / %d 包", i+1, len(packets))) })
		}
		a.ctx.Post(func() {
			a.recordHomePosition()
			a.status.Set("绘制完成，已返回 X/Y 128、Z 90")
		})
		return nil
	})
}

func (a *appState) toggleDirectPause() {
	if a.gate == nil {
		return
	}
	if !a.gate.paused.Load() {
		a.gate.paused.Store(true)
		a.paused.Set(true)
		a.status.Set("当前包后暂停发送，画笔可能仍在纸面")
	} else {
		a.gate.resumePlot()
		a.paused.Set(false)
		a.status.Set("继续绘制")
	}
}

func (a *appState) uploadAndStart() {
	if reason := a.drawingUnavailableReason(); reason != "" {
		a.errorText.Set(reason)
		return
	}
	job, err := a.currentJob()
	if err != nil {
		a.errorText.Set(err.Error())
		return
	}
	host, access := strings.TrimSpace(a.host.Peek()), a.accessCode.Peek()
	a.runAsync("正在打包 3MF…", func(ctx context.Context) error {
		var gcode bytes.Buffer
		if err := writeGCode(&gcode, job, false); err != nil {
			return err
		}
		archive, checksum, err := buildProject3MF(gcode.Bytes(), estimateSeconds(job))
		if err != nil {
			return err
		}
		filename := fmt.Sprintf("xplotter-%d.gcode.3mf", time.Now().Unix())
		tlsConfig := unverifiedTLS()
		a.ctx.Post(func() { a.status.Set("正在上传到 SD 卡…") })
		if err := uploadProject(ctx, host, access, filename, archive, tlsConfig); err != nil {
			return err
		}
		ftpHost := host
		if strings.Contains(host, ":") {
			ftpHost = "[" + host + "]"
		}
		fields := map[string]any{
			"param": "Metadata/plate_1.gcode", "file": "/" + filename, "url": "ftp://" + ftpHost + "/" + filename, "md5": checksum,
			"project_id": "0", "profile_id": "0", "task_id": "0", "subtask_id": "0", "subtask_name": "Xplotter",
			"use_ams": false, "bed_leveling": false, "vibration_cali": false, "layer_inspect": false, "flow_cali": false, "timelapse": false,
		}
		a.ctx.Post(func() { a.status.Set("上传完成，正在确认打印机是否空闲…") })
		if err := a.printer.refreshIdle(ctx); err != nil {
			return fmt.Errorf("文件已上传，但无法确认打印机空闲，未启动绘制：%w", err)
		}
		a.ctx.Post(func() { a.status.Set("正在等待 SD 卡启动指令回执…") })
		started := time.Now()
		err = a.printer.SendPrintCommand(ctx, "project_file", fields)
		a.printer.BeginSDTask()
		snapshot := a.printer.Snapshot()
		finished := (snapshot.State == "FINISH" || snapshot.State == "FAILED") && snapshot.StateAt.After(started)
		completed := snapshot.State == "FINISH" && snapshot.StateAt.After(started)
		if finished {
			a.printer.EndSDTask()
		}
		a.ctx.Post(func() {
			a.sdActive.Set(!finished)
			if completed {
				a.recordHomePosition()
			} else if finished {
				a.homed.Set(false)
				a.zeroSet.Set(false)
			}
		})
		if err != nil {
			return fmt.Errorf("文件已上传，但启动失败: %w", err)
		}
		if finished {
			if completed {
				a.ctx.Post(func() { a.status.Set("绘制完成，已返回 X/Y 128、Z 90") })
			} else {
				a.ctx.Post(func() { a.status.Set("SD 卡任务失败，机器位置未确认") })
			}
		} else {
			a.ctx.Post(func() { a.status.Set("已启动 SD 卡绘制任务") })
		}
		return nil
	})
}

func (a *appState) invalidatePosition() {
	a.ctx.Post(func() { a.homed.Set(false); a.zeroSet.Set(false); a.awaitingHome.Set(false) })
}

func (a *appState) stopDirectDevice() {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_ = a.printer.SendPrintCommand(ctx, "stop", nil)
}

func (a *appState) sdCommand(command string) {
	if !a.sdActive.Peek() {
		return
	}
	a.runAsync("发送控制命令…", func(ctx context.Context) error {
		return a.printer.SendPrintCommand(ctx, command, nil)
	})
}

func (a *appState) stopPlot() {
	if a.directActive.Peek() && a.taskCancel != nil {
		a.taskCancel()
		a.status.Set("已发送停止指令")
		return
	}
	if a.sdActive.Peek() {
		a.homed.Set(false)
		a.zeroSet.Set(false)
		a.sdCommand("stop")
	}
}

func (a *appState) runAsync(label string, fn func(context.Context) error) {
	if a.busy.Peek() {
		return
	}
	a.taskVersion++
	version := a.taskVersion
	ctx, cancel := context.WithCancel(a.life)
	a.taskCancel = cancel
	a.busy.Set(true)
	a.errorText.Set("")
	a.status.Set(label)
	go func() {
		err := fn(ctx)
		a.ctx.Post(func() {
			if version != a.taskVersion {
				return
			}
			a.busy.Set(false)
			a.taskCancel = nil
			cancel()
			if a.outlineActive.Peek() {
				a.outlineActive.Set(false)
				a.outlineStop.Store(false)
			}
			if a.directActive.Peek() {
				a.directActive.Set(false)
				a.paused.Set(false)
				a.gate = nil
			}
			if err != nil && !errors.Is(err, context.Canceled) {
				a.errorText.Set(err.Error())
				a.status.Set("操作失败")
			}
			if err == nil && a.status.Peek() == label {
				a.status.Set(label + " 完成")
			}
		})
	}()
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".xplotter-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func parseStep(value string) float64 {
	v, err := strconv.ParseFloat(value, 64)
	if err != nil || v <= 0 {
		return .1
	}
	return v
}
