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
	"slices"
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
	editorCheckStyle   = s.Of(checkboxLabelStyle, s.Disabled(s.Opacity(.72)))
	hintStyle          = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
)

type traceResult struct {
	parts        []plotComponent
	underlay     *ui.Bitmap
	tones        pressureTones
	levels       []uint8
	frame        artworkLayer
	classes      *ui.Bitmap
	ids          []int
	Paths        [][]point
	ContourCount int
	Error        string
	HasImage     bool
	Pending      bool
}

type traceInput struct {
	correction      imageCorrection
	scene           *canvasScene
	preprocessHeld  bool
	image           image.Image
	svg             *svgArtwork
	options         traceOptions
	vectorTolerance float64
}

type previewInput struct {
	shapes   *canvasScene
	scan     *plotPreview
	scanErr  error
	byRegion bool
	result   traceResult
	config   plotConfig
}

type imageDragMode uint8

const (
	imageDragNone imageDragMode = iota
	imageDragMove
	imageDragScale
	previewDragPan
	correctionDrag
)

type imageDragState struct {
	width, height, previewWidth, previewHeight float64
	mode                                       imageDragMode
	start                                      ui.Point
	end                                        ui.Point
	box                                        ui.Rect
	x, y, scale                                float64
	previewX, previewY, previewScale           float64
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
		Label: "动漫 · 梯度切向排线",
		Mode:  modeAnimeFlow,
		Desc:  "保留线稿，沿局部明暗边缘选择四种排线方向。平坦区域使用主排线角度。",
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
	sceneState
	pressureState
	scanState
	levelState
	contourPasses *ui.Signal[float64]
	deviceFlow
	previewFlow
	strokeStyle, regionAngle, correctionTool                    *ui.Signal[string]
	protectText, byRegion, showClasses                          *ui.Signal[bool]
	correction                                                  *ui.Signal[imageCorrection]
	ctx                                                         *ui.Context
	life                                                        context.Context
	closeLife                                                   context.CancelFunc
	image                                                       *ui.Signal[image.Image]
	underlayBitmap                                              *ui.Signal[*ui.Bitmap]
	preprocessHeld                                              *ui.Signal[bool]
	protectBW                                                   *ui.Signal[bool]
	imageName, imageInfo                                        *ui.Signal[string]
	mode                                                        *ui.Signal[string]
	hatch, crossHatch, clipApproved, outlineFirst, arcFitting   *ui.Signal[bool]
	rotateSteps                                                 *ui.Signal[int]
	brightness, contrast, gamma                                 *ui.Signal[float64]
	denoise, sharpen                                            *ui.Signal[float64]
	invert, showUnderlay, showContours, showHatches, showTravel *ui.Signal[bool]
	finalPreview                                                *ui.Signal[bool]
	imageX, imageY, imageScale                                  *ui.Signal[float64]
	vectorTolerance                                             *ui.Signal[float64]
	arcTolerance, penWidth, minStroke                           *ui.Signal[float64]
	hatchSpacing, hatchMaxSpacing, hatchAngle                   *ui.Signal[float64]
	hatchInsetMultiplier, edgeThreshold, whiteThreshold         *ui.Signal[float64]
	penDownZ, penUpZ                                            *ui.Signal[float64]
	drawFeed, travelFeed                                        *ui.Signal[float64]
	penHeightsConfirmed                                         *ui.Signal[bool]
	openPreprocess, openStyle, openMachine, openVector, openPen *ui.Signal[bool]
	openOutput                                                  *ui.Signal[bool]
	showDevice                                                  *ui.Signal[bool]
	dragOver                                                    *ui.Signal[bool]
	preview                                                     *ui.Signal[plotPreview]
	traceResult                                                 *ui.Signal[traceResult]
	traceBusy, geometryBusy, previewBusy                        *ui.Signal[bool]
	previewError, status, errorText                             *ui.Signal[string]
	editorStatus, editorError, exportStatus, exportError        *ui.Signal[string]
	exporting                                                   *ui.Signal[bool]
	busy                                                        *ui.Signal[bool]
	connected                                                   *ui.Signal[bool]
	deviceState, deviceError                                    *ui.Signal[string]
	needsStopConfirmation                                       *ui.Signal[bool]
	host, serial, accessCode                                    *ui.Signal[string]
	clearBed, surfaceReady, homed, xyClear                      *ui.Signal[bool]
	machineX, machineY, machineZ                                *ui.Signal[float64]
	placementXY                                                 *ui.Signal[point]
	jogStep                                                     *ui.Signal[string]
	awaitingHome, sdActive, directActive, paused                *ui.Signal[bool]
	outlineActive                                               *ui.Signal[bool]
	progress                                                    *ui.Signal[string]
	printer                                                     *printerClient
	canvas                                                      ui.Element
	traceCancel, previewCancel                                  context.CancelFunc
	traceVersion, previewVersion                                uint64
	outputParts                                                 []plotComponent
	editingParts                                                []plotComponent
	traces, finalTraces                                         componentCache
	taskCancel                                                  context.CancelFunc
	taskVersion                                                 uint64
	gate                                                        *plotGate
	imageDrag                                                   imageDragState
	previewZoom                                                 *ui.Signal[float64]
	previewPanX, previewPanY                                    float64
	outlineStop                                                 atomic.Bool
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
		a.ctx.Post(func() { a.applyPrinterSnapshot(snapshot) })
	})

	editorWorkspace(a)

	ui.WatchFunc(a.settingsSnapshot, func(settings, _ appSettings) {
		if a.calibrationLoadError.Peek() != "" || settings.Pressure.validate(settings.PenDownZ, 256) != nil {
			return
		}
		if err := saveAppSettings(settings); err != nil {
			a.editorError.Set("保存上次参数失败：" + err.Error())
		}
	}, func(a, b appSettings) bool { return a == b })

	watchPreviewRepaint(a)
	watchPreviewCalculation(a)
}

func editorWorkspace(a *appState) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(10), s.Background(s.Palette.Surface)).Children(func() {
		header(a)
		ui.Row().Style(s.Grow(1), s.Gap(10), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
			settingsPanel(a)
			previewPanel(a)
			ui.Show(a.showDevice, func() { devicePanel(a) })
		})
		footer(a)
	})
}

func watchPreviewCalculation(a *appState) {
	ui.Watch(a.editorTab.Get, func(tab, _ int) {
		a.finishImageDrag(false)
		a.dragOver.Set(false)
		if tab != 0 {
			a.importVersion++
			a.finalPreview.Set(false)
			a.preprocessHeld.Set(false)
		}
	})
	// Serialize large raster allocations even when a slider cancels a trace.
	worker := make(chan struct{}, 1)
	var quickCache, fullCache *scaleCache
	var adjustments chan preprocessOptions
	var latest preprocessOptions
	var baseScene *canvasScene
	var pending componentCache
	ui.Watch(func() point { return point{a.imageX.Get(), a.imageY.Get()} }, func(_, _ point) {
		if a.traceSource.scene == nil && !a.updatingLayers {
			a.clearColorFrames()
		}
	})
	ui.Watch(func() traceInput {
		// Signals may notify synchronously outside a pointer event. Observe
		// a multi-field layer change only after its revision is published.
		if a.updatingLayers {
			a.layerRevision.Get()
			return a.traceSource
		}
		if a.scanning.Get() || a.allHidden() {
			baseScene = nil
			return traceInput{}
		}
		src := a.image.Get()
		vector := svgArtworkFromImage(src)
		pre := a.currentPreprocess()
		rot := pre.RotateSteps
		fix := a.correction.Get()
		if len(a.layers) < 2 && (fix.src != src || fix.rotation != rot) {
			fix = imageCorrection{}
		}
		width, height := 1.0, 1.0
		if src != nil {
			dw, dh := rotatedDimensions(src.Bounds().Dx(), src.Bounds().Dy(), rot)
			ratioW, ratioH := imageRatios(dw, dh)
			scale := a.imageScale.Get()
			width, height = ratioW*scale, ratioH*scale
		}
		scene := a.snapshotScene()
		if scene != nil {
			layers := scene.layers
			if slices.ContainsFunc(layers, func(l artworkLayer) bool { return !isRectangle(l.src) }) {
				layers = slices.DeleteFunc(layers, func(l artworkLayer) bool { return isRectangle(l.src) })
			}
			if baseScene == nil || !slices.Equal(baseScene.layers, layers) {
				baseScene = sceneFor(layers)
			}
			scene = baseScene
		} else {
			baseScene = nil
		}
		if scene != nil {
			f := scene.frame
			width, height = f.w, f.h
		}
		input := traceInput{
			correction:      fix,
			scene:           scene,
			preprocessHeld:  a.canPreviewColor() && a.preprocessHeld.Get(),
			image:           src,
			svg:             vector,
			vectorTolerance: a.vectorTolerance.Get(),
			options: traceOptions{
				Adaptive:    a.adaptivePressure.Get() && a.pressureCount.Get() > 1,
				Pressure:    a.pressureTones(),
				Mode:        selectedMode(a.mode.Get()),
				StrokeStyle: a.strokeStyle.Get(), RegionAngle: a.regionAngle.Get(),
				ContourPasses: int(a.contourPasses.Get()),
				ProtectText:   a.protectText.Get(), ShowClasses: true,
				Override: fix.box, OverrideClass: fix.class,
				Preprocess:           pre,
				Hatch:                a.hatch.Get(),
				CrossHatch:           a.crossHatch.Get(),
				WidthMM:              width,
				HeightMM:             height,
				HatchSpacingMM:       a.hatchSpacing.Get(),
				HatchMaxSpacingMM:    a.hatchMaxSpacing.Get(),
				HatchAngleDeg:        a.hatchAngle.Get(),
				HatchInsetMultiplier: a.hatchInsetMultiplier.Get(),
				PenWidthMM:           a.penWidth.Get(),
				EdgeThreshold:        a.edgeThreshold.Get(),
				WhiteThreshold:       a.whiteThreshold.Get(),
				MinStrokeMM:          a.minStroke.Get(),
			},
		}
		if scene != nil {
			input.image = scene.layers[0].src
			input.svg = nil
			input.options.Preprocess = preprocessOptions{}
		}
		return input
	}, func(input, previous traceInput) {
		a.traceSource = input
		latest = input.options.Preprocess
		if !sameColorLayout(input, previous) {
			a.clearColorFrames()
		} else if parts := a.traceResult.Peek().parts; len(parts) > 0 {
			a.lastColorParts = parts
		}
		if input.preprocessHeld != previous.preprocessHeld {
			a.canvas.Repaint()
			previous.preprocessHeld = input.preprocessHeld
			if input == previous && (input.scene == nil || input.preprocessHeld || !a.traceBusy.Peek()) {
				// A press alone changes no geometry. On release, finish the
				// latest queued adjustment before tracing that same raster.
				if !a.traceResult.Peek().Pending {
					a.lastColorParts = nil
				}
				if adjustments != nil {
					close(adjustments)
					adjustments = nil
					a.editorStatus.Set("正在生成路径…")
				}
				return
			}
		}
		if adjustments != nil {
			prev, next := previous.options.Preprocess, input.options.Preprocess
			previous.options.Preprocess = next
			if input.preprocessHeld && previous == input && prev.RotateSteps == next.RotateSteps && prev.Invert == next.Invert {
				// Finish the frame in flight even during continuous motion;
				// only the newest slider value waits behind it.
				select {
				case <-adjustments:
				default:
				}
				adjustments <- next
				return
			}
			adjustments = nil
		}
		if input.image != previous.image || quickCache == nil {
			quickCache, fullCache = new(scaleCache), new(scaleCache)
		}
		quick, full := quickCache, fullCache
		var parts componentCache
		if input.image != nil && !input.preprocessHeld {
			parts = input.components()
			if len(pending) == len(parts) && slices.EqualFunc(parts, pending, componentTrace.matches) {
				for i := range pending {
					pending[i].scene = parts[i].scene
				}
				return
			}
			if parts.reuse(a.traces) {
				if a.traceCancel != nil {
					a.traceCancel()
				}
				pending.cancelWork()
				pending = nil
				a.traces = parts
				a.traceBusy.Set(false)
				a.clearColorFrames()
				a.traceResult.Set(parts.publish(input.scene))
				return
			}
		}
		parts.schedule(a.life, pending)
		pending = slices.Clone(parts)
		if a.traceCancel != nil {
			a.traceCancel()
		}
		a.traceVersion++
		version := a.traceVersion
		if input.image == nil {
			a.traces, a.finalTraces = nil, nil
			if a.allHidden() {
				a.editorStatus.Set("所有图层已隐藏")
			} else if !a.scanning.Peek() {
				a.editorStatus.Set("导入或拖入图片到画布，开始生成绘图路径")
			}
			a.traceBusy.Set(false)
			a.traceResult.Set(traceResult{})
			return
		}
		calcCtx, cancel := context.WithCancel(a.life)
		a.traceCancel = cancel
		a.traceBusy.Set(true)
		a.previewBusy.Set(true)
		a.preview.Set(plotPreview{})
		a.previewError.Set("")
		if input.preprocessHeld && input.scene == nil {
			adjustments = make(chan preprocessOptions, 1)
			a.editorStatus.Set("正在预览图像前处理…")
		} else {
			a.editorStatus.Set("正在生成路径…")
		}
		updates := adjustments
		a.canvas.Repaint()
		a.traceResult.Set(traceResult{HasImage: true, Pending: true})
		side := 0
		if input.scene != nil {
			a.imageInfo.Set(fmt.Sprintf("画布对象 %d / %d", a.selected.Peek()+1, len(a.layers)))
		} else if input.svg == nil {
			b := input.image.Bounds()
			side = traceSide(b, input.options)
			a.imageInfo.Set(fmt.Sprintf("原图 %d × %d px · 自动处理长边 %d px", b.Dx(), b.Dy(), side))
		}
		go func() {
			select {
			case worker <- struct{}{}:
				defer func() { <-worker }()
			case <-calcCtx.Done():
				return
			}
			var err error
			if updates != nil {
				opt := input.options
				small, e := quick.scaledRaster(calcCtx, input.image, 640, false, false)
				err = e
				for err == nil {
					frame := opt.Preprocess
					underlay, e := buildPreprocessPreview(calcCtx, small, frame)
					if e != nil {
						err = e
						break
					}
					bitmap := ui.NewBitmap(underlay)
					a.ctx.Post(func() {
						if version == a.traceVersion && calcCtx.Err() == nil && (frame == latest || a.preprocessHeld.Peek()) {
							a.underlayBitmap.Set(bitmap)
							a.canvas.Repaint()
						}
					})
					select {
					case <-calcCtx.Done():
						return
					case next, ok := <-updates:
						if ok {
							opt.Preprocess = next
							continue
						}
					}
					input.options = opt
					parts = input.components()
					break
				}
			} else if input.preprocessHeld {
				raster, _, e := input.scene.compose(calcCtx, input.options, input.vectorTolerance, 640)
				err = e
				if e == nil && raster != nil {
					bmp := ui.NewBitmap(raster)
					a.ctx.Post(func() {
						if version == a.traceVersion && calcCtx.Err() == nil {
							a.underlayFrame = input.scene.frame
							a.underlayBitmap.Set(bmp)
							a.canvas.Repaint()
						}
					})
					return
				}
			}
			if err == nil && len(parts) > 0 {
				err = parts.resolve(calcCtx, full)
			}
			a.ctx.Post(func() {
				if version != a.traceVersion || calcCtx.Err() != nil {
					return
				}
				a.traceBusy.Set(false)
				pending.cancelWork()
				a.clearColorFrames()
				if err != nil {
					pending = nil
					a.traceResult.Set(traceResult{HasImage: true, Error: err.Error()})
					return
				}
				for i := range pending {
					parts[i].scene = pending[i].scene
				}
				pending = nil
				a.traces = parts
				a.traceResult.Set(parts.publish(a.traceSource.scene))
			})
		}()
	})

	var shapeCache componentCache
	var published previewInput
	ui.WatchFunc(func() previewInput {
		if a.updatingLayers {
			a.layerRevision.Get()
			return published
		}
		cfg := a.plotConfig()
		cfg.PenDownZ, cfg.PenUpZ = a.penDownZ.Get(), a.penUpZ.Get()
		if a.scanning.Get() {
			v, err := a.scanPreview(cfg)
			return previewInput{scan: &v, scanErr: err}
		}
		if a.allHidden() {
			return previewInput{}
		}
		result := a.traceResult.Get()
		if result.tones.Count == cfg.Pressure.Count && result.tones.Count > 1 {
			cfg.Pressure.pressureTones = result.tones
		}
		if f := result.frame; f.w > 0 {
			cfg.ImageX, cfg.ImageY, cfg.ImageWidth, cfg.ImageHeight, cfg.ImageScale = f.x, f.y, f.w, f.h, max(f.w, f.h)
		}
		var shapes *canvasScene
		if scene := a.snapshotScene(); scene != nil && slices.ContainsFunc(scene.layers, func(l artworkLayer) bool { return !isRectangle(l.src) }) {
			shapes = sceneFor(slices.DeleteFunc(scene.layers, func(l artworkLayer) bool { return !isRectangle(l.src) }))
		}
		return previewInput{result: result, config: cfg, byRegion: a.byRegion.Get(), shapes: shapes}
	}, func(input, previous previewInput) {
		// Keep the last processed artwork for read-only placement. Scan jobs
		// still publish only their own paths, never the artwork underneath.
		if input.scan != nil && previous.scan == nil {
			if a.previewBusy.Peek() || a.previewError.Peek() != "" {
				a.editGeometry, a.editingParts = plotPreview{}, nil
			} else if a.outputParts != nil {
				a.editGeometry, a.editingParts = a.preview.Peek(), a.outputParts
			}
		}
		published = input
		a.outputReady = false
		a.outputParts = nil
		if input.shapes == nil && !input.result.Pending {
			a.finalTraces, a.finalGeometry = nil, plotPreview{}
		}
		if !sameClipGeometry(input, previous) || !sameShapes(input.shapes, previous.shapes) {
			a.clipApproved.Set(false)
		}
		a.resetPlayback()
		if a.previewCancel != nil {
			a.previewCancel()
		}
		a.previewVersion++
		version := a.previewVersion
		if input.scan != nil {
			shapeCache = nil
			a.geometryBusy.Set(false)
			a.previewBusy.Set(false)
			a.preview.Set(*input.scan)
			a.previewError.Set("")
			switch a.calibrationMode.Peek() {
			case readLadder:
				a.editorStatus.Set("笔压校准 · 录入线数并选择笔压")
			case adjustContact:
				a.editorStatus.Set(adjustContactTitle)
			default:
				a.editorStatus.Set(a.jobName() + " · 拖动绘制框定位")
			}
			if input.scanErr != nil {
				a.previewError.Set(input.scanErr.Error())
			}
			a.canvas.Repaint()
			return
		}
		if !input.result.HasImage || input.result.Pending || input.result.Error != "" {
			if !input.result.Pending {
				a.editGeometry, shapeCache, a.editingParts = plotPreview{}, nil, nil
			}
			a.geometryBusy.Set(false)
			a.preview.Set(plotPreview{})
			a.previewError.Set(input.result.Error)
			a.previewBusy.Set(a.traceBusy.Peek())
			if input.result.Error != "" {
				a.editorStatus.Set("路径生成失败")
			}
			a.canvas.Repaint()
			return
		}
		previewCtx, cancel := context.WithCancel(a.life)
		a.previewCancel = cancel
		cached := a.editGeometry
		source := a.traceSource
		parts := input.result.parts
		if input.result.frame.w == 0 {
			parts = slices.Clone(parts)
			parts[0].frame.x, parts[0].frame.y = input.config.ImageX, input.config.ImageY
		}
		combined, shapes, err := overlayShapes(previewCtx, parts, input.shapes, source, shapeCache)
		publish := func(result plotPreview, err error) {
			if version != a.previewVersion || previewCtx.Err() != nil {
				return
			}
			a.geometryBusy.Set(false)
			a.previewBusy.Set(a.traceBusy.Peek())
			if err != nil {
				a.preview.Set(plotPreview{})
				if errors.Is(err, ErrNoPaths) {
					a.previewError.Set("没有可绘制的路径，请降低轮廓阈值或最小落笔长度")
				} else {
					a.previewError.Set(err.Error())
				}
				a.editorStatus.Set("路径生成失败")
			} else {
				a.editGeometry, shapeCache = result, shapes
				a.editingParts = combined
				if result.OutSegments == 0 {
					a.clipApproved.Set(false)
				}
				a.preview.Set(result)
				a.previewError.Set("")
				a.editorStatus.Set(previewReadyStatus(result, a.arcFitting.Peek()))
				if a.finalPreview.Peek() || result.orderDirty && a.showTravel.Peek() {
					a.prepareShapeOutput(nil)
				}
			}
			a.canvas.Repaint()
		}
		if err != nil {
			publish(plotPreview{}, err)
			return
		}
		if cached.canPlace(combined, input.config, input.byRegion) {
			publish(prepareComponents(previewCtx, combined, input.config, input.byRegion, cached))
			return
		}
		a.geometryBusy.Set(true)
		a.previewBusy.Set(true)
		go func() {
			result, err := prepareComponents(previewCtx, combined, input.config, input.byRegion, cached)
			a.ctx.Post(func() { publish(result, err) })
		}()
	}, func(x, y previewInput) bool {
		return x.scan == nil && y.scan == nil && x.config == y.config && x.byRegion == y.byRegion &&
			x.result.HasImage == y.result.HasImage && x.result.Pending == y.result.Pending && x.result.Error == y.result.Error &&
			slices.Equal(x.result.parts, y.result.parts) && sameShapes(x.shapes, y.shapes)
	})

	ui.Watch(func() [2]bool { return [2]bool{a.finalPreview.Get(), a.showTravel.Get()} }, func(show, _ [2]bool) {
		if show[0] || show[1] && a.preview.Peek().orderDirty {
			a.prepareShapeOutput(nil)
		}
	})
	ui.WatchFunc(a.arcFitting.Get, func(_, _ bool) {
		if a.previewBusy.Get() || a.previewError.Get() != "" {
			return
		}
		preview := a.preview.Peek()
		if len(preview.Paths) > 0 {
			a.editorStatus.Set(previewReadyStatus(preview, a.arcFitting.Peek()))
		}
	}, nil)
}

func watchPreviewRepaint(a *appState) {
	ui.Watch(a.colorPreviewActive, func(active, _ bool) {
		if active && a.playing != nil {
			a.playing.Set(false)
		}
		if a.canvas.Valid() {
			a.canvas.Repaint()
		}
	})
	ui.WatchFunc(func() [7]bool {
		return [7]bool{a.showUnderlay.Get(), a.showContours.Get(), a.showHatches.Get(), a.showTravel.Get(), a.finalPreview.Get(), a.arcFitting.Get(), a.showClasses != nil && a.showClasses.Get()}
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
	saved, calibrationErr := loadCalibration()
	settings, settingsErr := loadAppSettings()
	if settingsErr != nil {
		if errorText != "" {
			errorText += "；"
		}
		errorText += "读取上次参数失败：" + settingsErr.Error()
		settings = defaultAppSettings()
	}
	saved.restore(&settings)
	life, cancel := context.WithCancel(context.Background())
	a := &appState{
		ctx: ctx, life: life, closeLife: cancel,
		image:                 ui.NewSignalFunc[image.Image](nil, func(a, b image.Image) bool { return a == b }),
		underlayBitmap:        ui.NewSignalFunc[*ui.Bitmap](nil, func(a, b *ui.Bitmap) bool { return a == b }),
		preprocessHeld:        ui.NewSignal(false),
		imageName:             ui.NewSignal("未导入图片"),
		imageInfo:             ui.NewSignal("支持 SVG / PNG / JPEG / GIF / WebP / BMP，可直接拖入画布"),
		mode:                  ui.NewSignal(settings.Mode),
		hatch:                 ui.NewSignal(settings.Hatch),
		crossHatch:            ui.NewSignal(settings.CrossHatch),
		clipApproved:          ui.NewSignal(false),
		needsStopConfirmation: ui.NewSignal(false),
		sceneState:            sceneState{selected: ui.NewSignal(0), layerRevision: ui.NewSignal(0), border: ui.NewSignal(imageBorder{}), rectWidth: ui.NewSignal(100.), rectHeight: ui.NewSignal(100.)},
		outlineFirst:          ui.NewSignal(settings.OutlineFirst),
		arcFitting:            ui.NewSignal(true),
		rotateSteps:           ui.NewSignal(settings.RotateSteps),
		brightness:            ui.NewSignal(settings.Brightness),
		contrast:              ui.NewSignal(settings.Contrast),
		gamma:                 ui.NewSignal(settings.Gamma),
		denoise:               ui.NewSignal(settings.Denoise),
		sharpen:               ui.NewSignal(settings.Sharpen),
		invert:                ui.NewSignal(settings.Invert),
		protectBW:             ui.NewSignal(settings.ProtectBW),
		showUnderlay:          ui.NewSignal(true), showContours: ui.NewSignal(true), showHatches: ui.NewSignal(true),
		showTravel:      ui.NewSignal(false),
		finalPreview:    ui.NewSignal(false),
		vectorTolerance: ui.NewSignal(settings.VectorTolerance),
		imageX:          ui.NewSignal(0.0), imageY: ui.NewSignal(0.0), imageScale: ui.NewSignal(100.0),
		arcTolerance: ui.NewSignal(settings.ArcTolerance),
		penWidth:     ui.NewSignal(settings.PenWidth), minStroke: ui.NewSignal(settings.MinStroke),
		hatchSpacing: ui.NewSignal(settings.HatchSpacing), hatchMaxSpacing: ui.NewSignal(settings.HatchMaxSpacing), hatchAngle: ui.NewSignal(settings.HatchAngle),
		hatchInsetMultiplier: ui.NewSignal(settings.HatchInsetMultiplier), edgeThreshold: ui.NewSignal(settings.EdgeThreshold),
		whiteThreshold: ui.NewSignal(settings.WhiteThreshold),
		penDownZ:       ui.NewSignal(settings.PenDownZ), penUpZ: ui.NewSignal(settings.PenUpZ),
		drawFeed: ui.NewSignal(settings.DrawFeed), travelFeed: ui.NewSignal(settings.TravelFeed),
		penHeightsConfirmed: ui.NewSignal(false),
		openPreprocess:      ui.NewSignal(true), openStyle: ui.NewSignal(true), openMachine: ui.NewSignal(true), openVector: ui.NewSignal(true),
		openOutput:  ui.NewSignal(true),
		openPen:     ui.NewSignal(true),
		showDevice:  ui.NewSignal(true),
		dragOver:    ui.NewSignal(false),
		previewZoom: ui.NewSignal(1.0),
		preview:     ui.NewSignalFunc(plotPreview{}, func(plotPreview, plotPreview) bool { return false }),
		traceResult: ui.NewSignalFunc(traceResult{}, func(traceResult, traceResult) bool { return false }),
		traceBusy:   ui.NewSignal(false), geometryBusy: ui.NewSignal(false), previewBusy: ui.NewSignal(false),
		previewError: ui.NewSignal(""), status: ui.NewSignal(""), errorText: ui.NewSignal(""),
		editorStatus: ui.NewSignal(status), editorError: ui.NewSignal(errorText),
		exportStatus: ui.NewSignal(""), exportError: ui.NewSignal(""), exporting: ui.NewSignal(false),
		busy: ui.NewSignal(false), connected: ui.NewSignal(false), deviceState: ui.NewSignal("未连接"), deviceError: ui.NewSignal(""),
		host: ui.NewSignal(host), serial: ui.NewSignal(serial), accessCode: ui.NewSignal(accessCode),
		clearBed: ui.NewSignal(false), surfaceReady: ui.NewSignal(false), homed: ui.NewSignal(false), xyClear: ui.NewSignal(false),
		machineX: ui.NewSignal(0.0), machineY: ui.NewSignal(0.0), machineZ: ui.NewSignal(0.0), jogStep: ui.NewSignal("0.1"),
		placementXY:  ui.NewSignal(point{plotHomeX, plotHomeY}),
		awaitingHome: ui.NewSignal(false), sdActive: ui.NewSignal(false), directActive: ui.NewSignal(false), paused: ui.NewSignal(false),
		outlineActive: ui.NewSignal(false), progress: ui.NewSignal(""),
		strokeStyle: ui.NewSignal(settings.StrokeStyle), regionAngle: ui.NewSignal(settings.RegionAngle),
		contourPasses: ui.NewSignal(float64(settings.ContourPasses)),
		protectText:   ui.NewSignal(settings.ProtectText), byRegion: ui.NewSignal(settings.ByRegion),
		showClasses: ui.NewSignal(false), correctionTool: ui.NewSignal("移动图像"), correction: ui.NewSignal(imageCorrection{}),
	}
	a.initScan()
	a.initLevel(settings, saved)
	if calibrationErr != nil {
		a.calibrationLoadError.Set("读取校准数据失败：" + calibrationErr.Error())
	}
	a.initPressure(settings)
	a.watchLift()
	a.initDeviceFlow()
	a.initPreviewFlow()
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
	c.PenDownZ, c.PenUpZ = a.penDownZ.Peek(), a.penUpZ.Peek()
	a.applyPressure(&c)
	c.DrawFeed, c.TravelFeed = a.drawFeed.Get(), a.travelFeed.Get()
	c.OutlineFirst = a.outlineFirst.Get()
	// Losing machine position must not shift artwork already laid out for the next job.
	if a.placementXY != nil {
		anchor := a.placementXY.Get()
		c.CenterAtCurrentXY = anchor != (point{plotHomeX, plotHomeY})
		c.CurrentX, c.CurrentY = anchor.x, anchor.y
	}
	if a.homed.Peek() {
		c.CurrentZ = a.machineZ.Peek()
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
		ui.Column().Style(s.Gap(2)).Children(func() {
			ui.Text("XPLOTTER").Style(s.FontSize(18), s.FontWeight(s.Bold), s.LetterSpacing(1.2))
			ui.Text("Bambu Lab A1").Style(hintStyle)
		})
		ui.Show(func() bool { return a.directActive.Get() || a.sdActive.Get() }, func() {
			ui.Button("停止").Style(s.TextColor(s.Palette.Danger), s.NoShrink(true)).Disabled(a.stopRequested).OnClick(a.stopPlot)
		})
		ui.PrimaryButton("导入图片").Disabled(a.scanning).OnClick(a.openImage)
		ui.Button("添加矩形").Disabled(a.scanning).OnClick(a.addRectangle)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(a.imageName).Style(s.FontSize(13), s.FontWeight(s.Medium), s.MaxLines(1), s.Ellipsis("…")).Tooltip(a.imageName)
			ui.Text(a.imageInfo).Style(hintStyle, s.MaxLines(1), s.Ellipsis("…"))
		})
		ui.Show(a.directActive, func() {
			ui.Button(func() string {
				if a.paused.Get() {
					return "继续直绘"
				}
				return "暂停直绘"
			}).Disabled(a.stopRequested).OnClick(a.toggleDirectPause)
		})
		ui.Show(a.sdActive, func() {
			ui.Button("暂停 SD").Disabled(a.sdControlDisabled).OnClick(func() { a.sdCommand("pause") })
			ui.Button("继续 SD").Disabled(a.sdControlDisabled).OnClick(func() { a.sdCommand("resume") })
		})
		ui.Checkbox(a.showDevice, "绘图仪面板").Style(checkboxLabelStyle).
			Tooltip("收起绘图仪面板可扩大预览")
		ui.Column().Style(s.Gap(2), s.MaxWidth(288)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Checkbox(a.clipApproved, "允许裁切").Style(checkboxLabelStyle).Disabled(func() bool {
					v := a.preview.Get()
					return v.OutSegments == 0 || len(v.Paths) == 0 || a.previewBusy.Get()
				}).Tooltip("仅限本次排版，跳过安全区外的笔迹")
				ui.Button("导出 G-code").Disabled(func() bool { return a.exporting.Get() || a.exportUnavailableReason() != "" }).
					Tooltip("导出全部可见图层，不受预览开关和预演进度影响").OnClick(a.exportGCode)
			})
			exportHint := ui.NewMemo(func() string {
				if a.exporting.Get() {
					return "正在导出 G-code…"
				}
				if reason := a.exportUnavailableReason(); reason != "" {
					return "无法导出：" + reason
				}
				if msg := a.exportStatus.Get(); msg != "" {
					return msg
				}
				return "离线导出 · 不启动设备"
			})
			ui.Text(exportHint).Style(hintStyle, s.MaxLines(2), s.Ellipsis("…")).Tooltip(exportHint)
		})
	})
}

func labeledSlider(label string, sig *ui.Signal[float64], lo, hi, step float64, format func(float64) string, hint string, disabled func() bool) ui.Element {
	var slider ui.Element
	ui.Column().Style(s.Gap(2)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(label).Style(s.FontSize(13), s.FontWeight(s.Medium))
			ui.Box().Style(s.Grow(1))
			ui.Text(func() string { return format(sig.Get()) }).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Accent))
		})
		slider = ui.StepSlider(sig, lo, hi, step).Label(label).Tooltip(hint)
		if disabled != nil {
			slider.Disabled(disabled)
		}
	})
	return slider
}

func labeledNumber(label string, sig *ui.Signal[float64], lo, hi, step float64, hint string, disabled func() bool) {
	ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Text(label).Style(s.FontSize(13), s.Grow(1))
		input := ui.NumberInput(sig, lo, hi, step).Label(label).Tooltip(hint)
		if disabled != nil {
			input.Disabled(disabled)
		}
	})
}

const (
	minHatchSpacing = .2
	maxDenseSpacing = 4
	maxHatchSpacing = 16
	hatchStep       = .05
)

func hatchSpacingControl(dense, sparse *ui.Signal[float64]) {
	const radius = 9
	const span = maxHatchSpacing - minHatchSpacing
	const ticksPerMM = 1 / hatchStep
	const hint = "间距越小，阴影越深。实际间距不小于笔尖线宽"
	set := func(handle *ui.Signal[float64], value float64) {
		value = math.Round(value*ticksPerMM) / ticksPerMM
		if handle == dense {
			dense.Set(max(minHatchSpacing, min(value, sparse.Peek(), maxDenseSpacing)))
		} else {
			sparse.Set(min(maxHatchSpacing, max(value, dense.Peek())))
		}
	}
	ui.Column().Style(s.Gap(2)).Children(func() {
		track := ui.Box().Style(s.Height(26)).Label("排线间距").Tooltip(hint)
		track.Draw(func(p *ui.Painter, r ui.Rect) {
			x := func(value float64) float32 {
				return r.X + radius + (r.W-2*radius)*float32((value-minHatchSpacing)/span)
			}
			lo, hi, y := x(dense.Peek()), x(sparse.Peek()), r.Y+r.H/2
			p.Fill(ui.Rect{X: r.X, Y: y - 3, W: r.W, H: 6}, s.Palette.Border, 3)
			p.Fill(ui.Rect{X: lo, Y: y - 3, W: hi - lo, H: 6}, s.Palette.Accent, 3)
			for _, center := range [...]float32{lo, hi} {
				p.Fill(ui.Rect{X: center - radius, Y: y - radius, W: 2 * radius, H: 2 * radius}, s.Palette.Accent, radius)
				p.Fill(ui.Rect{X: center - 6, Y: y - 6, W: 12, H: 12}, s.Palette.Background, 6)
			}
		})
		ui.Effect(func() {
			dense.Get()
			sparse.Get()
			track.Repaint()
		})
		var handle *ui.Signal[float64]
		var pressX float32
		track.OnPointer(func(ev ui.PointerEvent) {
			if ev.Button != 0 || ev.Kind != ui.PointerPress && ev.Kind != ui.PointerMove {
				return
			}
			width := max(1, track.Bounds().W-2*radius)
			value := minHatchSpacing + float64((ev.X-radius)/width)*span
			if ev.Kind == ui.PointerPress {
				pressX = ev.X
				lo, hi := dense.Peek(), sparse.Peek()
				if lo == hi && math.Abs(value-lo)*float64(width)/span <= radius {
					// Coincident thumbs: wait for the drag direction.
					handle = nil
					return
				}
				handle = dense
				if value > (lo+hi)/2 {
					handle = sparse
				}
			}
			if handle == nil {
				if ev.X == pressX {
					return
				}
				handle = dense
				if ev.X > pressX {
					handle = sparse
				}
			}
			set(handle, value)
		})
		ui.Row().Style(s.Gap(6)).Children(func() {
			field := func(label string, handle *ui.Signal[float64], limit float64) {
				ui.Column().Style(s.Grow(1), s.Gap(2)).Children(func() {
					ui.Text(label).Style(s.FontSize(13), s.FontWeight(s.Medium))
					// Keep partial input (e.g. "1" on the way to "12") out of the
					// model when the other handle would clamp it.
					entry := ui.NewSignal(handle.Peek())
					input := ui.NumberInput(entry, minHatchSpacing, limit, hatchStep).Label(label).Tooltip(hint)
					input.OnChange(func() { set(handle, entry.Peek()) })
					input.OnFocusLeave(func() { entry.Set(handle.Peek()) })
					ui.Watch(handle.Get, func(v, _ float64) {
						if !input.FocusWithin() {
							entry.Set(v)
						}
					})
				})
			}
			field("最密排线间距 mm", dense, maxDenseSpacing)
			field("最疏排线间距 mm", sparse, maxHatchSpacing)
		})
	})
}

func settingsPanel(a *appState) {
	noImage := func() bool { return a.image.Get() == nil }
	isVector := func() bool { return !a.hasRaster() }
	shape := func() bool { return isRectangle(a.image.Get()) }
	mm := func(v float64) string { return fmt.Sprintf("%.2f mm", v) }
	integer := func(v float64) string { return fmt.Sprintf("%.0f", v) }

	divider := func() { ui.Box().Style(s.Height(1), s.NoShrink(true), s.Background(s.Palette.Border)) }
	ui.Column().Style(panelStyle, s.Width(356), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Scroll), s.Gap(12)).Children(func() {
		scanControls(a)
		ui.Show(func() bool { return !a.scanning.Get() }, func() {
			ui.Show(a.levelActive, func() {
				ui.Text(func() string {
					if a.centerContactZ.Get() < 0 {
						return missingContact
					}
					return "绘图调平已启用 · 逐段补偿 Z，单段圆弧最长 30 mm"
				}).Style(hintStyle)
			})
			layerControls(a)
			ui.Column().Style(s.Gap(8), s.NoShrink(true)).Children(func() {
				ui.Show(func() bool { return !noImage() }, func() {
					divider()
					ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text("主选属性").Style(panelTitleStyle)
						ui.Text(a.imageName).Style(checkboxLabelStyle, s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…")).Tooltip(a.imageName)
					})
					ui.Show(func() bool { a.layerRevision.Get(); return len(a.selection) > 1 }, func() { ui.Text("尺寸和前处理仅作用于主选层").Style(hintStyle) })
					ui.Show(func() bool { a.layerRevision.Get(); return len(a.layers) > 0 && a.layers[a.selected.Peek()].hidden }, func() { ui.Text("主选层已隐藏，显示后可预览调整").Style(hintStyle) })
				})
				ui.Text("尺寸与定位").Style(s.FontWeight(s.Semibold))
				ui.Row().Style(s.Gap(6)).Children(func() {
					ui.Button("左转 90°").Tooltip("逆时针旋转 90°").Disabled(noImage).OnClick(func() { a.rotateBy(-1) })
					ui.Button("右转 90°").Tooltip("顺时针旋转 90°").Disabled(noImage).OnClick(func() { a.rotateBy(1) })
					ui.Button("适配纸张").Tooltip("将图像等比缩放到安全区内并居中，改变输出尺寸和位置").Disabled(noImage).OnClick(a.refitImage)
				})
				ui.Show(shape, func() {
					labeledNumber("矩形宽度 mm", a.rectWidth, .1, 256, .1, "水平长度", nil)
					labeledNumber("矩形高度 mm", a.rectHeight, .1, 256, .1, "垂直长度", nil)
					ui.Text("拖动右下角蓝点，独立调整宽高。").Style(hintStyle)
				})
				ui.Show(func() bool { return !shape() }, func() {
					labeledNumber("图像长边 mm", a.imageScale, .1, 256, .1, "等比调整纸面上的图像尺寸，不改变预览缩放", noImage)
					ui.Text("拖动图片定位，拖动右下角蓝点等比缩放。").Style(hintStyle)
				})
				ui.Row().Style(s.Gap(6)).Children(func() {
					ui.Button("按当前 XY 居中").Disabled(func() bool { return !a.homed.Get() }).Tooltip("仅按最近记录的 XY 定位图像，不移动打印头；任务中不是实时坐标").OnClick(func() {
						a.placementXY.Set(point{a.machineX.Peek(), a.machineY.Peek()})
					})
					ui.Button("恢复纸面定位").OnClick(func() {
						a.placementXY.Set(point{plotHomeX, plotHomeY})
					})
				})
				ui.Show(func() bool { return a.placementXY.Get() != (point{plotHomeX, plotHomeY}) }, func() {
					ui.Text(func() string {
						anchor := a.placementXY.Get()
						return fmt.Sprintf("定位中心 X %.2f、Y %.2f mm，点动后需重新选取。", anchor.x, anchor.y)
					}).Style(hintStyle)
				})

				borderControls(a)
				ui.Accordion(func() {
					ui.Show(func() bool { return svgArtworkFromImage(a.image.Get()) == nil }, func() {
						ui.AccordionItem("图像前处理", a.openPreprocess, func() {
							ui.Row().Style(s.Align(s.Center)).Children(func() {
								ui.Checkbox(a.preprocessPinned, "锁定彩色预览").Style(editorCheckStyle, s.Grow(1)).Disabled(func() bool { return !a.canPreviewColor() }).
									Tooltip("拖动时自动预览。勾选后松手仍显示调整后的颜色，不影响输出。")
								ui.Button("重置").Tooltip("重置图像前处理参数").OnClick(a.resetPreprocess)
							})
							ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
								ui.Checkbox(a.protectBW, "保护黑白").Style(checkboxLabelStyle).Tooltip("保留接近黑色的描线和接近白色的背景，主要调整中间调。反色仍会交换黑白。")
								ui.Checkbox(a.invert, "黑白反色").Style(checkboxLabelStyle).Tooltip("用于深色背景或黑纸白笔")
							})
							labeledSlider("亮度", a.brightness, -100, 100, 2,
								func(v float64) string { return fmt.Sprintf("%+.0f", v) },
								"调整色块整体深浅", nil).OnPress(a.preprocessHeld.Set)
							labeledSlider("对比度", a.contrast, .3, 3, .05,
								func(v float64) string { return fmt.Sprintf("%.2f×", v) },
								"拉开或缩小色块间的明暗差异", nil).OnPress(a.preprocessHeld.Set)
							labeledSlider("Gamma（中间调）", a.gamma, .3, 3, .05,
								func(v float64) string { return fmt.Sprintf("%.2f", v) },
								"小于 1 提亮中间调，大于 1 加深中间调", nil).OnPress(a.preprocessHeld.Set)
							labeledSlider("保边降噪", a.denoise, 0, 3, .25,
								func(v float64) string { return fmt.Sprintf("%.2f", v) },
								"平滑压缩噪点与网点纹理，保留清晰边界", nil).OnPress(a.preprocessHeld.Set)
							labeledSlider("细节锐化", a.sharpen, 0, 2, .1,
								func(v float64) string { return fmt.Sprintf("%.1f", v) },
								"增强模糊截图或柔焦照片中的细微边缘", nil).OnPress(a.preprocessHeld.Set)
						})
					})
					ui.Show(func() bool { return svgArtworkFromImage(a.image.Get()) != nil && !shape() }, func() {
						ui.AccordionItem("矢量路径优化", a.openVector, func() {
							ui.Text("直接使用 SVG 路径，跳过图像前处理与轮廓提取。").Style(hintStyle)
							labeledSlider("路径简化误差 mm", a.vectorTolerance, 0, .5, .01, mm,
								"移除误差范围内的冗余节点，按矢量几何展平曲线", nil)
						})
					})
				}).Style(s.NoShrink(true))
			})
			divider()
			ui.Text("全局绘制参数").Style(panelTitleStyle)
			ui.Accordion(func() {
				ui.AccordionItem("画笔与轮廓", a.openPen, func() {
					ui.Show(func() bool { return !isVector() }, func() {
						ui.Text("处理风格").Style(s.FontSize(13))
						ui.Select(a.mode, modeLabels()).Label("处理风格")
						ui.Text(func() string { return modeDescription(a.mode.Get()) }).Style(hintStyle)
					})
					labeledSlider("笔尖线宽 mm", a.penWidth, .1, 2, .05, mm,
						"决定预览线宽、路径简化精度与排线最小间距", nil)
					ui.Show(func() bool { return !isVector() }, func() {
						ui.Text("轮廓笔法").Style(s.FontSize(13))
						ui.Select(a.strokeStyle, strokeStyles).Label("轮廓笔法")
					})
					labeledSlider("轮廓粗细", a.contourPasses, 1, 3, 1, func(v float64) string {
						if !isVector() && a.strokeStyle.Get() == "自适应多线" {
							return "随原图变化"
						}
						return fmt.Sprintf("%.0f 笔 · %.2f mm", v, v*a.penWidth.Get())
					}, "固定笔数沿轮廓对称排列，间隔一个笔尖线宽。自适应多线由原图决定。", func() bool { return !isVector() && a.strokeStyle.Get() == "自适应多线" })
					ui.Show(func() bool { return !isVector() }, func() {
						labeledSlider("轮廓阈值（灵敏度）", a.edgeThreshold, 10, 240, 5, integer,
							"调低可保留更多细节，调高可减少杂线", nil)
						ui.Checkbox(a.protectText, "保护文字笔画与字腔").Style(checkboxLabelStyle)
						ui.Show(a.showClasses, func() {
							ui.Text(func() string {
								if a.pressureCount.Get() > 1 && a.hatchingEnabled() {
									return "蓝：保留笔画 · 橙：保留文字 · 排线按笔压着色"
								}
								return "蓝：笔画 · 橙：文字 · 绿：色块。退出最终效果后拖框。"
							}).Style(hintStyle)
							ui.Text("拖框修正 · 仅保留最后一框").Style(hintStyle)
							ui.Select(a.correctionTool, correctionTools).Label("拖框修正 · 保留最后一框")
							ui.Button("清除修正").OnClick(func() { a.correction.Set(imageCorrection{}); a.correctionTool.Set("移动图像") })
						})
					})
				})
				ui.Show(func() bool { return !isVector() }, func() {
					ui.AccordionItem("阴影与排线", a.openStyle, func() {
						ui.Show(func() bool {
							m := selectedMode(a.mode.Get())
							return m == modeAnimeXDoG || m == modeAnimeSkeleton
						}, func() {
							ui.Checkbox(a.hatch, "暗部叠加阴影排线").Style(checkboxLabelStyle)
						})
						ui.Show(a.hatchingEnabled, func() {
							labeledSlider("纯白留白阈值", a.whiteThreshold, 140, 255, 1, integer,
								"亮度达到此值时不再排线。调低可扩大留白", nil)
							hatchSpacingControl(a.hatchSpacing, a.hatchMaxSpacing)
							ui.Show(func() bool { return selectedMode(a.mode.Get()) != modeAnimeFlow }, func() {
								ui.Text("区域排线方向").Style(s.FontSize(13))
								ui.Select(a.regionAngle, regionAngles).Label("区域排线方向")
							})
							labeledSlider("主排线角度", a.hatchAngle, -90, 90, 5,
								func(v float64) string { return fmt.Sprintf("%.0f°", v) },
								"第一层排线的倾斜方向", nil)
							ui.Show(func() bool { return selectedMode(a.mode.Get()) != modeRealisticSketch }, func() {
								ui.Checkbox(a.crossHatch, "深暗部追加交叉排线").Style(checkboxLabelStyle).
									Tooltip("在最暗处增加一层垂直排线")
							})
							labeledSlider("排线端点收缩倍数", a.hatchInsetMultiplier, minHatchInsetMultiplier, maxHatchInsetMultiplier, .05,
								func(v float64) string { return fmt.Sprintf("%.2f×", v) },
								"每端内缩量 = 笔尖线宽 × 此倍数", nil)
						})
					})
				})
				ui.AccordionItem("路径优化", a.openOutput, func() {
					labeledSlider("最小落笔长度 mm", a.minStroke, 0, 5, .1,
						func(v float64) string { return fmt.Sprintf("%.1f mm", v) },
						"过滤过短的独立笔迹，避免出墨不稳或扎纸", nil)
					ui.Checkbox(a.arcFitting, "圆弧拟合（减少 G-code 线段）").Style(checkboxLabelStyle).
						Tooltip(func() string {
							if a.levelActive() {
								return "调平时按弧长分段，每段不超过 30 mm，沿弧线性调整 Z。"
							}
							return "把连续线段拟合为圆弧，不合并独立笔迹"
						})
					labeledSlider("圆弧拟合误差 mm", a.arcTolerance, minArcToleranceMM, maxArcToleranceMM, 0.005,
						func(v float64) string { return fmt.Sprintf("%.3f mm", v) },
						"", func() bool { return !a.arcFitting.Get() }).Tooltip(func() string {
						if !a.arcFitting.Get() {
							return "请先开启圆弧拟合，再调整拟合误差。"
						}
						return "拟合允许的最大径向误差；值越小越精确，值越大压缩线段越多"
					})
				})
			}).Style(s.NoShrink(true))
		})
	})
}

func (a *appState) hatchingEnabled() bool {
	m := selectedMode(a.mode.Get())
	return !a.scanning.Get() && a.hasRaster() && (m.hasHatching() || a.hatch.Get())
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
	results := func() bool { return a.scanning.Get() && a.calibrationMode.Get() == readLadder }
	ui.Show(results, func() { calibrationLadder(a) })
	ui.Show(func() bool { return !results() }, func() { drawingPreviewPanel(a) })
}

func drawingPreviewPanel(a *appState) {
	legendStyle := s.Of(s.FontSize(12), s.TextColor(func() s.Color {
		if a.colorPreviewActive() {
			return s.Palette.TextMuted
		}
		return s.Palette.Text
	}))
	pathDisabled := func() bool { return a.colorPreviewActive() || a.finalPreview.Get() }
	ui.Column().Style(panelStyle, s.Grow(1), s.MinWidth(0)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text("预览").Style(panelTitleStyle)
			ui.Box().Style(s.Grow(1))
			ui.Text("视图").Style(hintStyle)
			ui.Button("缩小").Disabled(func() bool { return a.previewZoom.Get() <= .5 }).OnClick(func() { a.zoomAtCenter(1 / 1.2) })
			ui.Text(func() string { return fmt.Sprintf("%.0f%%", 100*a.previewZoom.Get()) }).Style(s.FontSize(13), s.Width(42))
			ui.Button("放大").Disabled(func() bool { return a.previewZoom.Get() >= 8 }).OnClick(func() { a.zoomAtCenter(1.2) })
			ui.Button("适配").Tooltip("适配视图：显示整个工作区，不改变输出尺寸或位置").OnClick(a.resetPreviewZoom)
		})
		bitmapDisabled := func() bool { return a.scanning.Get() || pathDisabled() || a.image.Get() == nil || !a.hasRaster() }
		group := func(build func()) { ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(build) }
		ui.Row().Style(s.Align(s.Center), s.Gap(12), s.Wrap(true)).Children(func() {
			group(func() {
				ui.Checkbox(a.showUnderlay, "底图对照").Style(editorCheckStyle).Disabled(bitmapDisabled).
					Tooltip("显示处理后的底图。分类底图优先，落笔长度分色时暂时隐藏底图。不影响输出。")
				ui.Checkbox(a.showClasses, "分类底图").Style(editorCheckStyle).Disabled(bitmapDisabled).
					Tooltip("显示笔画、文字和排线笔压区域；仅影响预览")
			})
			group(func() {
				ui.Checkbox(a.showContours, "轮廓").Style(editorCheckStyle).Disabled(a.colorPreviewActive)
				ui.Checkbox(a.showHatches, "排线").Style(editorCheckStyle).Disabled(a.colorPreviewActive)
				ui.Checkbox(a.showTravel, "空驶").Style(editorCheckStyle).Disabled(pathDisabled).Tooltip("虚线表示抬笔移动")
				ui.Checkbox(a.showLengths, "落笔长度").Style(editorCheckStyle).Disabled(pathDisabled).
					Tooltip("按可见笔迹的实际长度分色，暂时隐藏底图。统计不含空驶与越界段，不改变输出。")
			})
			group(func() {
				ui.Checkbox(a.showSurface, "纸面等高线").Style(editorCheckStyle).Disabled(func() bool { return pathDisabled() || !a.levelActive() }).
					Tooltip("显示整个绘制区的纸面接触高度，5 × 5 采样范围外按边缘坡度外推，不影响输出")
				ui.Checkbox(a.finalPreview, "最终效果预览").Style(editorCheckStyle).Disabled(func() bool { return a.colorPreviewActive() || a.adjustingContact() }).
					Tooltip("只显示勾选的笔迹，隐藏底图、选框、空驶与越界段")
			})
		})
		ui.Show(func() bool {
			return a.surface.Get().bitmap != nil
		}, func() {
			ui.Text("原标定底图").Style(legendStyle)
			ui.Text(func() string {
				if a.relativeOnly.Get() || a.centerContactZ.Get() < 0 {
					m := a.level.Get()
					b, _ := plotBounds(defaultPlotConfig())
					lo, hi := m.heightRange(b)
					center := m.height(point{plotHomeX, plotHomeY})
					return fmt.Sprintf("原底图相对中心高差 %.3f 至 %.3f mm", lo-center, hi-center)
				}
				return a.surface.Get().legend
			}).Style(legendStyle)
			ui.Show(func() bool { return a.centerContactZ.Get() >= 0 }, func() {
				ui.Text(func() string { return fmt.Sprintf("当前中心接触 Z %.3f mm", a.centerContactZ.Get()) }).Style(legendStyle)
			})
		})
		ui.Show(func() bool {
			return a.showClasses.Get() && !a.finalPreview.Get() && a.hatchingEnabled() && a.pressureCount.Get() > 1
		}, func() {
			ui.Row().Style(s.Gap(10), s.Wrap(true), s.Align(s.Center)).Children(func() {
				for i, c := range pressureColors {
					ui.Show(func() bool { return i < int(a.pressureCount.Get()) }, func() {
						ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
							ui.Box().Style(s.Width(12), s.Height(12), s.Radius(2), s.Background(s.RGB(c.R, c.G, c.B)))
							ui.Text(func() string {
								t := a.preview.Get().Config.Pressure
								if !t.used(i) {
									return fmt.Sprintf("%d 档 · 未用", i+1)
								}
								return fmt.Sprintf("%d 档 · 灰度 %d", i+1, t.Gray[i])
							}).Style(legendStyle)
						})
					})
				}
			})
		})
		a.canvas = ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Background(s.Hex("#e5eaef")), s.Radius(6)).
			Ref(&a.canvas).
			Draw(func(p *ui.Painter, r ui.Rect) { drawPlotPreview(a, p, r) }).
			OnPointer(a.handleCanvasPointer).
			OnScroll(a.handleCanvasScroll).
			OnFileDragOver(func(over bool) {
				a.dragOver.Set(over && !a.scanning.Peek())
				a.canvas.Repaint()
			}).
			OnFileDrop(a.handleCanvasFileDrop)

		previewControls(a)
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
	bedRect := ui.Rect{X: bed.x, Y: bed.y, W: bed.size * bed.scale, H: bed.size * bed.scale}
	p.Fill(bedRect, s.Hex("#d7d7d1"), 3)
	p.Border(bedRect, s.Hex("#7d8581"), 1, 3)
	px := bed.x + float32(cfg.PaperX)*bed.scale
	py := bed.y + (bed.size-float32(cfg.PaperY+cfg.PaperHeight))*bed.scale
	pw, ph := float32(cfg.PaperWidth)*bed.scale, float32(cfg.PaperHeight)*bed.scale
	p.Fill(ui.Rect{X: px, Y: py, W: pw, H: ph}, s.Hex("#fffefa"), 1)
	p.Border(ui.Rect{X: px, Y: py, W: pw, H: ph}, s.Hex("#b9b5ab"), 1, 1)

	imageX, imageY, imageScale := a.displayedImagePlacement()
	offset := cfg.placementOffset()
	imageX, imageY = imageX+offset.x, imageY+offset.y
	rot := 0
	if a.rotateSteps != nil {
		rot = a.rotateSteps.Peek()
	}
	src := a.image.Peek()
	scanning := a.scanning != nil && a.scanning.Peek()
	showArtwork := !scanning || a.adjustingContact()
	if !showArtwork {
		src = nil
		imageScale = 0
	}
	box, selected := imagePreviewRect(src, rot, imageX, imageY, imageScale, bed)
	hidden := showArtwork && a.allHidden()
	if showArtwork && (len(a.layers) > 1 || isRectangle(src) || len(a.layers) == 1 && a.border.Peek().enabled) {
		l := a.activeLayer()
		l.x, l.y = imageX-offset.x, imageY-offset.y
		if d := a.imageDrag; d.mode == imageDragScale {
			if isRectangle(src) {
				l.w, l.h = d.previewWidth, d.previewHeight
			} else {
				factor := imageScale / d.scale
				l.w *= factor
				l.h *= factor
			}
		}
		box = l.box(bed, offset)
		imageScale = 0 // Composite paths already use machine coordinates.
	}
	preview := a.displayPreview()
	finalOnly := a.finalPreview != nil && a.finalPreview.Peek()
	var lengths *lengthGroups
	if a.lengths != nil {
		lengths = a.lengths.Get()
	}
	arcFitting := a.arcFitting != nil && a.arcFitting.Peek()
	showContours := a.showContours == nil || a.showContours.Peek()
	showHatches := a.showHatches == nil || a.showHatches.Peek()
	showTravel := a.showTravel == nil || a.showTravel.Peek()
	showUnderlay := a.showUnderlay == nil || a.showUnderlay.Peek()
	showClasses := a.showClasses != nil && a.showClasses.Peek()
	colorOnly := a.colorPreviewActive()
	busy := a.previewBusy != nil && a.previewBusy.Peek()
	p.Clip(bedRect, 0, func() {
		if colorOnly {
			if !a.drawPreviewBitmaps(p, bed, offset, box, false, true, true) {
				a.drawCurrentOriginals(p, bed, offset)
			}
			return
		}
		fallback := false
		if !finalOnly && a.imageDrag.mode == imageDragMove && len(a.layers) > 0 && len(preview.Paths) > 0 && !busy && (showContours || showHatches || showClasses || showUnderlay) {
			a.drawMovingParts(p, bed, offset, preview)
			a.drawSelection(p, box, bed, offset)
			return
		}
		if hidden {
			return
		}
		if src != nil {
			hasPaths := showContours && len(preview.ContourPaths) > 0 || showHatches && len(preview.HatchPaths) > 0
			if !finalOnly && showTravel && len(preview.Paths) > 1 {
				hasPaths = true
			}
			if len(preview.Paths) == 0 || finalOnly && busy || a.previewError != nil && a.previewError.Peek() != "" {
				fallback = true
			} else {
				bitmap := !finalOnly && lengths == nil && a.drawPreviewBitmaps(p, bed, offset, box, showClasses, showUnderlay, false)
				fallback = !hasPaths && !bitmap
			}
			if fallback {
				ink := a.drawCurrentOriginals(p, bed, offset)
				msg := ""
				if !showContours && !showHatches && (finalOnly || !showTravel && !showUnderlay && !showClasses) {
					msg = "未选择预览内容，正在显示原图"
				} else if !ink {
					msg = "原图为空白或透明，请检查图片"
				}
				if msg != "" {
					label := p.ShapeText(msg, s.FontSize(14), 0)
					left, right := max(r.X, bedRect.X), min(r.X+r.W, bedRect.X+bedRect.W)
					p.Text(label, (left+right-label.Width)/2, max(r.Y, bedRect.Y)+8, s.Hex("#465a67"))
				}
			}
		}
		if !finalOnly {
			if bounds, ok := plotBounds(cfg); ok {
				safe := ui.Rect{
					X: bed.x + float32(bounds.minX)*bed.scale, Y: bed.y + (bed.size-float32(bounds.maxY))*bed.scale,
					W: float32(bounds.maxX-bounds.minX) * bed.scale, H: float32(bounds.maxY-bounds.minY) * bed.scale,
				}
				p.Border(safe, s.Hex("#6a9688"), 1, 0)
			}
			if selected && !scanning {
				a.drawSelection(p, box, bed, offset)
				if d := a.imageDrag; d.mode == correctionDrag {
					p.Border(ui.Rect{X: min(d.start.X, d.end.X), Y: min(d.start.Y, d.end.Y), W: max(d.start.X, d.end.X) - min(d.start.X, d.end.X), H: max(d.start.Y, d.end.Y) - min(d.start.Y, d.end.Y)}, s.Hex("#ad4932"), 2, 0)
				}
			}
		}

		if fallback {
			return
		}
		visible := preview.Paths
		if a.playEnd != nil {
			if end := a.playEnd.Peek(); end > 0 && end < len(visible) {
				visible = visible[:end]
			}
		}
		if !finalOnly && showTravel {
			travelCapacity := previewTravelPointCount(visible, preview.Config, imageX, imageY, imageScale, bed)
			travel := make([][2]float32, 0, travelCapacity)
			for i := 1; i < len(visible); i++ {
				prev, next := visible[i-1], visible[i]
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

		width := float32(a.penWidth.Peek()) * bed.scale
		// Batch by pressure, not by stroke. Apply the pixel floor before scaling
		// so light and dark hatches stay distinct at fit-to-window zoom.
		drawPressure := func(lines [][]point, arcs [][]fittedArc, z []float64, ids []int, base float32, ink s.Color) {
			var batches [4][][2]float32
			cfg := preview.Config
			for i := range lines {
				if ids != nil && (ids[i] == 0 && !showContours || ids[i] != 0 && !showHatches) {
					continue
				}
				level := 0
				for level+1 < cfg.Pressure.Count && z[i] != cfg.pressureZ(level) {
					level++
				}
				var fitted [][]fittedArc
				if arcFitting && i < len(arcs) {
					fitted = arcs[i : i+1]
				}
				batches[level] = appendPreviewPaths(batches[level], lines[i:i+1], fitted, cfg, imageX, imageY, imageScale, bed)
			}
			for level, points := range batches {
				if len(points) > 0 {
					p.StrokePolyline(points, base*float32(255-cfg.Pressure.Gray[level])/255, ink)
				}
			}
		}
		if lengths != nil {
			// Draw the shortest strokes last so dense hatching cannot hide them.
			for i := len(lengthBands) - 1; i >= 0; i-- {
				group := lengths[i]
				if len(group.paths) == 0 {
					continue
				}
				if group.z != nil {
					drawPressure(group.paths, group.arcs, group.z, nil, max(lengthBands[i].minPixels, width), lengthBands[i].color)
					continue
				}
				capacity := previewPathPointCount(group.paths) + previewArcExtraPointCount(group.arcs, preview.Config, imageScale, bed)
				points := appendPreviewPaths(make([][2]float32, 0, capacity), group.paths, group.arcs, preview.Config, imageX, imageY, imageScale, bed)
				p.StrokePolyline(points, max(lengthBands[i].minPixels, float32(a.penWidth.Peek())*bed.scale), lengthBands[i].color)
			}
		} else if preview.Config.Pressure.Count > 1 && len(preview.PathZ) > 0 {
			drawPressure(visible, preview.ArcPaths, preview.PathZ, preview.RegionIDs, max(1, width), s.Hex("#173143"))
		} else if len(visible) < len(preview.Paths) {
			paths := appendPlayedPaths(preview, len(visible), showContours, showHatches, arcFitting, imageX, imageY, imageScale, bed)
			if len(paths) > 0 {
				p.StrokePolyline(paths, max(1.0, float32(a.penWidth.Peek())*bed.scale), s.Hex("#173143"))
			}
		} else if showContours || showHatches {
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

	showSurface := !colorOnly && a.surface != nil && a.surface.Get().bitmap != nil
	if showSurface {
		b, _ := plotBounds(cfg)
		first, last := point{b.minX, b.maxY}, point{b.maxX, b.minY}
		top := previewPoint(first, bed.x, bed.y, bed.scale, bed.size)
		p.Image(a.surface.Get().bitmap, ui.Rect{X: top[0], Y: top[1], W: float32(last.x-first.x) * bed.scale, H: float32(first.y-last.y) * bed.scale}, ui.FillBox)
	}
	if scanning {
		if !finalOnly {
			a.drawScanFrame(p, bed)
		}
	} else if a.dragOver != nil && a.dragOver.Peek() {
		p.Fill(r, s.RGBA(38, 124, 173, 0.14), 8)
		p.Border(r, s.Hex("#267cad"), 2.5, 8)
		dropTip := p.ShapeText("松开鼠标导入图片", s.FontSize(16), 0)
		p.Text(dropTip, r.X+(r.W-dropTip.Width)/2, r.Y+r.H/2-10, s.Hex("#173143"))
	} else if !colorOnly && !showSurface && (hidden || len(preview.Paths) == 0 && (a.image.Peek() == nil || preview.OutSegments > 0)) {
		msg := "点击「导入图片」或拖放图片到这里"
		if hidden {
			msg = "所有图层已隐藏"
		} else if preview.OutSegments > 0 {
			msg = "路径全部越界，请缩小图像或适配纸张"
		}
		layout := p.ShapeText(msg, s.FontSize(14), 0)
		p.Text(layout, r.X+(r.W-layout.Width)/2, r.Y+r.H/2, s.Hex("#465a67"))
	}
	// Machine coordinates stay fixed on the bed, independent of artwork placement.
	if !colorOnly && !finalOnly && a.homed.Peek() && !a.busy.Peek() && !a.sdActive.Peek() {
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
	if a.scanning != nil && a.scanning.Peek() && a.imageDrag.mode != previewDragPan && !(ev.Kind == ui.PointerPress && (ev.Button == 2 || ev.Mods&ui.Ctrl != 0 || a.finalPreview.Peek())) {
		a.handleScanPointer(ev)
		return
	}
	switch ev.Kind {
	case ui.PointerPress:
		if ev.Button == 2 || ev.Button == 0 && (ev.Mods&ui.Ctrl != 0 || a.finalPreview.Peek() || a.colorPreviewActive()) {
			a.imageDrag = imageDragState{mode: previewDragPan, start: ev.Window, x: a.previewPanX, y: a.previewPanY}
			return
		}
		if ev.Button != 0 || a.image.Peek() == nil || a.layersLocked() {
			return
		}
		bed := a.previewBed(a.canvas.Bounds(), 256)
		offset := a.plotConfig().placementOffset()
		active := a.activeLayer()
		box := active.box(bed, offset)
		if !active.hidden && a.showClasses != nil && a.showClasses.Peek() && a.correctionTool.Peek() != "移动图像" && svgArtworkFromImage(active.src) == nil && insideLayer(ev.Window, box) {
			a.imageDrag = imageDragState{mode: correctionDrag, start: ev.Window, end: ev.Window, box: box}
			return
		}
		mode := imageDragNone
		if !active.hidden && len(a.selection) <= 1 && math.Abs(float64(ev.Window.X-box.X-box.W)) <= 10 && math.Abs(float64(ev.Window.Y-box.Y-box.H)) <= 10 {
			mode = imageDragScale
		} else if a.pickLayer(ev.Window, bed, offset) {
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
			if isRectangle(a.image.Peek()) {
				d := &a.imageDrag
				d.width, d.height = a.rectWidth.Peek(), a.rectHeight.Peek()
				d.previewWidth, d.previewHeight = d.width, d.height
			}
		}
	case ui.PointerMove:
		drag := a.imageDrag
		if drag.mode == imageDragNone {
			return
		}
		if drag.mode == correctionDrag {
			a.imageDrag.end = ev.Window
			a.canvas.Repaint()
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
		if a.imageDrag.mode == correctionDrag {
			a.applyCorrection(ev.Window)
			return
		}
		a.finishImageDrag(true)
	case ui.PointerCancel:
		a.finishImageDrag(false)
	}
}

var strokeStyles = []string{"原样", "居中单线", "自适应多线"}
var regionAngles = []string{"固定", "按色相", "按灰度", "沿形体"}
var correctionTools = []string{"移动图像", "标为笔画", "标为文字", "标为色块"}

type imageCorrection struct {
	src      image.Image
	rotation int
	box      rect
	class    uint8
}

func (a *appState) applyCorrection(end ui.Point) {
	d := a.imageDrag
	a.finishImageDrag(false)
	box := d.box
	x := func(v float32) float64 { return min(1, max(0, float64((v-box.X)/box.W))) }
	y := func(v float32) float64 { return min(1, max(0, float64((v-box.Y)/box.H))) }
	bounds := rect{x(min(d.start.X, end.X)), y(min(d.start.Y, end.Y)), x(max(d.start.X, end.X)), y(max(d.start.Y, end.Y))}
	if bounds.maxX <= bounds.minX || bounds.maxY <= bounds.minY {
		return
	}
	for i, tool := range correctionTools {
		if i > 0 && tool == a.correctionTool.Peek() {
			a.correction.Set(imageCorrection{a.image.Peek(), a.rotateSteps.Peek(), bounds, uint8(i)})
			a.correctionTool.Set(correctionTools[0])
			return
		}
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
	if drag.width > 0 {
		topY = drag.y + drag.height
	}
	topXScreen := float64(bed.x) + drag.x*float64(bed.scale)
	topYScreen := float64(bed.y) + (float64(bed.size)-topY)*float64(bed.scale)
	dx := (float64(pointer.X) - topXScreen) / float64(bed.scale)
	dy := (float64(pointer.Y) - topYScreen) / float64(bed.scale)
	if drag.width > 0 {
		drag.previewWidth = max(.1, min(256., dx))
		drag.previewHeight = max(.1, min(256., dy))
		drag.previewY = drag.y + drag.height - drag.previewHeight
		return drag
	}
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
		if drag.mode == imageDragMove && drag.previewX == drag.x && drag.previewY == drag.y {
			a.canvas.Repaint()
			return
		}
		a.updatingLayers = len(a.layers) > 0
		if drag.mode == imageDragMove && len(a.selection) > 1 {
			for i := range a.selection {
				if i != a.selected.Peek() && !a.layers[i].hidden {
					a.layers[i].x += drag.previewX - drag.x
					a.layers[i].y += drag.previewY - drag.y
				}
			}
		}
		a.imageX.Set(drag.previewX)
		a.imageY.Set(drag.previewY)
		a.imageScale.Set(drag.previewScale)
		if drag.width > 0 {
			a.rectWidth.Set(drag.previewWidth)
			a.rectHeight.Set(drag.previewHeight)
		}
		a.saveLayer()
		if a.updatingLayers {
			a.layersChanged()
		}
	}
	a.canvas.Repaint()
}

func devicePanel(a *appState) {
	locked := func() bool { return a.motionBlockedReason() != "" }
	noPosition := func() bool { return locked() || !a.homed.Get() }
	noSurface := func() bool { return noPosition() || !a.surfaceReady.Get() || a.clearBed.Get() }
	noXY := func() bool { return noPosition() || !a.xyClear.Get() }
	ui.Column().Style(panelStyle, s.Width(320), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Scroll)).Children(func() {
		ui.Text("绘图仪").Style(panelTitleStyle)
		connectionControls(a)
		ui.Text("归零与笔尖校准").Style(panelTitleStyle)
		homeControls(a, locked, noPosition)
		zJogControls(a, noSurface)
		deviceMotionControls(a, noPosition, noSurface, noXY)
		confirmHeightControls(a, noSurface)
		drawingControls(a)
	})
}

func connectionControls(a *appState) {
	ui.Text("连接 Bambu Lab A1").Style(s.FontWeight(s.Semibold))
	ui.Text("请在可信局域网内连接，开启打印机的「仅局域网模式」和「开发者模式」。").Style(hintStyle)
	field := func(label, placeholder string, value *ui.Signal[string], password bool) {
		ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(label).Style(s.FontSize(13), s.Width(62))
			ui.TextInput(value).Password(password).Placeholder(placeholder).Label(label).Disabled(func() bool { return a.connected.Get() || a.busy.Get() }).Style(s.Grow(1), s.MinWidth(0))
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
		}).Disabled(func() bool { return a.busy.Get() || a.sdActive.Get() }).OnClick(a.connectDevice)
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
	ui.Show(a.uncertain, func() {
		ui.Text("状态未知，禁止移动。请在机身确认任务已结束、打印头停稳且无告警。").Style(s.FontSize(13), s.TextColor(s.Palette.Danger))
	})
	ui.Show(func() bool {
		if !a.connected.Get() || !a.sdActive.Get() || a.uncertain.Get() {
			return a.connected.Get()
		}
		state := a.deviceState.Get()
		return state == "FINISH" || state == "IDLE" || state == "FAILED"
	}, func() {
		ui.Button(func() string {
			if a.uncertain.Get() || a.sdActive.Get() {
				return "已在机身确认停稳，复核状态"
			}
			return "刷新设备状态"
		}).Disabled(func() bool { return a.busy.Get() || a.needsStopConfirmation.Get() }).OnClick(a.refreshDevice)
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
}

func homeControls(a *appState, locked, noPosition func() bool) {
	ui.Checkbox(a.clearBed, "已取下画笔且热床无障碍物").Style(checkboxLabelStyle).Disabled(func() bool {
		return locked() || a.homed.Get() || a.awaitingHome.Get()
	})
	ui.Button("归零并移至中心").Disabled(func() bool {
		return locked() || !a.clearBed.Get() || a.surfaceReady.Get() || a.homed.Get() || a.awaitingHome.Get()
	}).OnClick(func() { a.homePrinter() })
	ui.Text(func() string {
		if a.awaitingHome.Get() {
			return "请核对打印头已停稳并位于 X/Y 128、Z 90，再确认。"
		}
		return "若打印机已归零并停在 X/Y 128、Z 90，可直接确认；不会发送移动指令。"
	}).Style(hintStyle)
	ui.Button(func() string {
		if a.awaitingHome.Get() {
			return "确认已归零就位"
		}
		return "确认已归零（不移动）"
	}).Disabled(func() bool { return locked() || a.homed.Get() }).OnClick(a.confirmHome)
	ui.Checkbox(a.surfaceReady, "画纸已固定且画笔已安装").Style(checkboxLabelStyle).Disabled(noPosition)
}

func zJogControls(a *appState, noSurface func() bool) {
	ui.Text(func() string {
		if !a.homed.Get() {
			return "当前坐标未确认"
		}
		if a.scanning.Get() && a.calibrationMode.Get() == adjustContact {
			return fmt.Sprintf("预计坐标 · X %.3f  Y %.3f  Z %.3f mm", a.machineX.Get(), a.machineY.Get(), a.machineZ.Get())
		}
		return fmt.Sprintf("当前坐标 (估算) · X %.2f  Y %.2f  Z %.2f mm", a.machineX.Get(), a.machineY.Get(), a.machineZ.Get())
	}).Style(s.FontSize(12), s.FontWeight(s.Medium))
	ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text("Z 点动步长 mm").Style(s.FontSize(13))
		ui.Select(a.jogStep, []string{"10", "1", "0.1", "0.05"}).Label("Z 点动步长 mm").Style(s.Grow(1))
	})
	ui.Row().Style(s.Gap(6)).Children(func() {
		ui.Button("Z− 靠近纸面").Disabled(noSurface).OnClick(func() { a.jog("Z", -parseStep(a.jogStep.Peek())) })
		ui.Button("Z+ 远离纸面").Disabled(noSurface).OnClick(func() { a.jog("Z", parseStep(a.jogStep.Peek())) })
	})
}

func deviceMotionControls(a *appState, noPosition, noSurface, noXY func() bool) {
	ui.Checkbox(a.xyClear, "允许 XY 水平点动（确认笔尖和周围净空）").Style(checkboxLabelStyle).Disabled(noPosition)
	ui.Row().Style(s.Gap(6)).Children(func() {
		ui.Button("−X").Disabled(noXY).OnClick(func() { a.jog("X", -10) })
		ui.Button("+X").Disabled(noXY).OnClick(func() { a.jog("X", 10) })
		ui.Button("−Y").Disabled(noXY).OnClick(func() { a.jog("Y", -10) })
		ui.Button("+Y").Disabled(noXY).OnClick(func() { a.jog("Y", 10) })
	})
	ui.Button("将当前 Z 设为落笔高度").Disabled(func() bool {
		return noSurface() || a.calibrationBlocker() != "" || (a.levelActive() || a.scanning.Get()) && !(a.scanning.Get() && a.calibrationMode.Get() == drawLadder)
	}).OnClick(func() {
		if a.scanning.Peek() {
			a.calibrationZ.Set(a.machineZ.Peek())
			a.status.Set(fmt.Sprintf("已设校准最低 Z = %.3f mm", a.machineZ.Peek()))
			return
		}
		a.penDownZ.Set(a.machineZ.Peek())
		a.status.Set(fmt.Sprintf("已设落笔 Z = %.3f mm", a.machineZ.Peek()))
	})
	ui.Button("将当前 Z 设为抬笔高度").Disabled(noSurface).OnClick(func() {
		a.penUpZ.Set(a.machineZ.Peek())
		a.status.Set(fmt.Sprintf("已设抬笔 Z = %.3f mm", a.machineZ.Peek()))
	})
	ui.Accordion(func() {
		ui.AccordionItem("笔尖高度与运动速度", a.openMachine, func() {
			pressureControls(a)
			labeledNumber("抬笔 Z 高度 mm", a.penUpZ, 0, 256, .001, "修改落笔高度后自动设为最高落笔 Z 加 0.5 mm，可再手动调高", nil)
			labeledNumber("绘制速度 mm/min", a.drawFeed, 60, maxDrawFeed, 60, "落笔描线速度，上限 5000 mm/min", nil)
			labeledNumber("空移速度 mm/min", a.travelFeed, 60, maxTravelFeed, 60, "抬笔空移速度，上限 10000 mm/min", nil)
			ui.Text("绘制速度控制落笔路径；空移速度控制抬笔移动。速度过高可能导致笔尖跳动或线条偏移。").Style(hintStyle)
			ui.Text("独立 G-code 会在归零前暂停提示卸笔，归零后暂停提示装笔。").Style(hintStyle)
		})
	}).Style(s.NoShrink(true))
	ui.Row().Style(s.Gap(6)).Children(func() {
		ui.Button("试抬笔").Disabled(func() bool {
			return noSurface() || !validPenHeights(a.trialZ(), a.penUpZ.Get(), defaultPlotConfig().BedSize)
		}).OnClick(func() { a.jog("Z", a.penUpZ.Peek()-a.machineZ.Peek()) })
		ui.Button("试落笔").Disabled(func() bool {
			return noSurface() || !validPenHeights(a.trialZ(), a.penUpZ.Get(), 256) || a.trialZ() > plotHomeZ
		}).OnClick(func() { a.jog("Z", a.trialZ()-a.machineZ.Peek()) })
	})
}

func confirmHeightControls(a *appState, noSurface func() bool) {
	estimatedContactWarning(a)
	ui.Checkbox(a.penHeightsConfirmed, "落笔和抬笔高度已确认").Style(checkboxLabelStyle).
		Disabled(func() bool {
			return noSurface() || a.pressureProblem() != ""
		}).
		Tooltip("重启后可确认已保存高度；修改数值或更换纸笔后需重新校准并确认")
}

func drawingControls(a *appState) {
	ui.Box().Style(s.Height(1), s.Background(s.Palette.Border))
	ui.Show(a.hatchingEnabled, func() {
		ui.Text("绘制顺序").Style(panelTitleStyle)
		ui.Checkbox(a.outlineFirst, "先绘制轮廓").Style(checkboxLabelStyle).
			Tooltip("先画轮廓，再画排线；每层分别优化顺序和方向")
		ui.Checkbox(a.byRegion, "逐块画完再换区").Style(checkboxLabelStyle).
			Tooltip("同一区域的排线连续完成后再换区，不改变笔迹")
	})
	ui.Text("开始绘制").Style(panelTitleStyle)
	ui.Text("走边框仅检查位置，Z 为抬笔高度加 10 mm。").Style(hintStyle)
	ui.Button(func() string {
		if a.outlineActive.Get() {
			return "停止边框巡检"
		}
		return "抬笔走边框对位"
	}).Tooltip("抬笔沿外框循环对位。点击停止或拖动图像后，走完当前边再停。").Disabled(func() bool {
		if a.outlineActive.Get() {
			return false
		}
		return a.outlineUnavailableReason() != ""
	}).OnClick(func() {
		if a.outlineActive.Peek() {
			a.requestOutlineStop("手动停止")
		} else {
			a.startOutline()
		}
	})
	ui.Show(func() bool {
		return !a.busy.Get() && a.drawingUnavailableReason() == "" && a.outlineUnavailableReason() != ""
	}, func() {
		ui.Text(a.outlineUnavailableReason).Style(hintStyle)
	})
	ui.Text(a.drawingStatus).Style(s.FontSize(13), s.FontWeight(s.Medium))
	ui.PrimaryButton("上传 SD 卡并绘制").Disabled(func() bool {
		return a.drawingUnavailableReason() != ""
	}).OnClick(func() { a.uploadAndStart() })
	ui.Button("直接绘制（实验）").Tooltip("每包预计运动不超过 5 秒，M400 回执不保证机器已停稳。").Disabled(func() bool {
		return a.drawingUnavailableReason() != ""
	}).OnClick(func() { a.startDirect() })
}

func previewReadyStatus(preview plotPreview, arcFitting bool) string {
	before, after := preview.SegmentsBefore, preview.SegmentsAfter
	reduction := before - after
	if arcFitting {
		return fmt.Sprintf("预览就绪 · %d 条笔迹 · 当前 %d 段（拟合前 %d，减少 %d） · 越界 %d 段",
			len(preview.Paths), after, before, reduction, preview.OutSegments)
	}
	return fmt.Sprintf("预览就绪 · %d 条笔迹 · 当前 %d 段（拟合后 %d，可减少 %d） · 越界 %d 段",
		len(preview.Paths), before, after, reduction, preview.OutSegments)
}

func footer(a *appState) {
	alerts := func(signals ...*ui.Signal[string]) *ui.Memo[string] {
		return ui.NewMemo(func() string {
			var messages []string
			for _, sig := range signals {
				if msg := sig.Get(); msg != "" {
					messages = append(messages, msg)
				}
			}
			return strings.Join(messages, "\n")
		})
	}
	device := alerts(a.errorText, a.deviceError)
	editor := alerts(a.calibrationLoadError, a.editorError, a.exportError, a.previewError)
	message := ui.NewMemo(func() string {
		if device.Get() == "" {
			return editor.Get()
		}
		if editor.Get() == "" {
			return device.Get()
		}
		return device.Get() + "\n" + editor.Get()
	})
	expanded := ui.NewSignal(false)
	ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Padding(10), s.Background(s.Hex("#173143")), s.Radius(8)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(10)).Children(func() {
			ui.Show(func() bool { return a.status.Get() != "" }, func() {
				ui.Text(a.status).Style(s.FontSize(12), s.TextColor(s.Hex("#ffffff")), s.Grow(1), s.MinWidth(0), s.MaxLines(2), s.Ellipsis("…")).Tooltip(a.status)
			})
			ui.Text(a.progress).Style(s.FontSize(12), s.TextColor(s.Hex("#d9e6e8")), s.MaxWidth(280), s.MaxLines(1), s.Ellipsis("…")).Tooltip(a.progress)
			ui.Show(func() bool { return editor.Get() == "" }, func() {
				ui.Text(a.editorStatus).Style(s.FontSize(12), s.TextColor(s.Hex("#ffffff")), s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…")).Tooltip(a.editorStatus)
			})
			for _, alert := range []*ui.Memo[string]{device, editor} {
				ui.Show(func() bool { return alert.Get() != "" }, func() {
					ui.Text(alert).Role(ui.RoleAlert).Style(s.FontSize(12), s.TextColor(s.Hex("#ffb9ad")), s.MinWidth(0), s.MaxWidth(380), s.MaxLines(1), s.Ellipsis("…")).Tooltip(alert)
				})
			}
			ui.Show(func() bool { return message.Get() != "" }, func() {
				ui.Button(func() string {
					if expanded.Get() {
						return "收起错误"
					}
					return "展开错误"
				}).OnClick(func() { expanded.Set(!expanded.Peek()) })
				ui.Button("复制错误").OnClick(func() { a.ctx.Clipboard().SetText(message.Peek()) })
			})
		})
		ui.Show(func() bool { return expanded.Get() && message.Get() != "" }, func() {
			ui.Column().Style(s.MaxHeight(116), s.Overflow(s.Scroll)).Children(func() {
				ui.Text(message).Style(s.FontSize(13), s.TextColor(s.Hex("#ffb9ad")), s.NoShrink(true))
			})
		})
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
	if len(files) == 0 || a.scanning.Peek() {
		return
	}
	var paths []string
	for _, path := range files {
		if isSupportedImagePath(path) {
			paths = append(paths, path)
		}
	}
	if len(paths) > 0 {
		a.loadImageFiles(paths)
		return
	}
	a.editorError.Set("请拖入 SVG、PNG、JPEG、GIF、WebP 或 BMP 格式的图片")
}

func (a *appState) fileDialogParent() *mygo.Window {
	// An owned Windows file dialog disables its owner, including pause and stop.
	if a.busy.Peek() || a.sdActive.Peek() {
		return nil
	}
	return mainWindow
}

func (a *appState) openImage() {
	if a.scanning.Peek() {
		return
	}
	version := a.importVersion
	parent := a.fileDialogParent()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:   parent,
			Title:    "导入图片",
			Multiple: true,
			Filters: []mygo.FileFilter{
				{Name: "图片", Extensions: []string{"svg", "png", "jpg", "jpeg", "gif", "webp", "bmp"}},
			},
		})
		a.ctx.Post(func() {
			if version != a.importVersion {
				return
			}
			if err != nil {
				a.editorError.Set(err.Error())
				a.editorStatus.Set("导入图片失败")
			} else if len(paths) != 0 {
				a.loadImageFiles(paths)
			}
		})
	}()
}

func (a *appState) loadImageFiles(paths []string) {
	if a.scanning.Peek() {
		return
	}
	version := a.importVersion
	a.editorStatus.Set(fmt.Sprintf("正在导入 %d 张图片", len(paths)))
	go func() {
		var failures []string
		for _, path := range paths {
			img, err := readArtwork(path)
			if err != nil {
				failures = append(failures, filepath.Base(path)+"："+err.Error())
				continue
			}
			thumbnail := makeThumbnail(img)
			a.ctx.Post(func() { a.publishImport(version, path, img, thumbnail, nil) })
		}
		if len(failures) > 0 {
			a.ctx.Post(func() {
				if version == a.importVersion {
					a.editorError.Set(strings.Join(failures, "；"))
					a.editorStatus.Set("部分图片导入失败")
				}
			})
		}
	}()
}

func readArtwork(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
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
	return img, decodeErr
}

func (a *appState) rotateBy(delta int) {
	src := a.image.Peek()
	if src == nil {
		return
	}
	if isRectangle(src) {
		w, h := a.rectWidth.Peek(), a.rectHeight.Peek()
		a.rectWidth.Set(h)
		a.rectHeight.Set(w)
		a.imageX.Set(a.imageX.Peek() + (w-h)/2)
		a.imageY.Set(a.imageY.Peek() + (h-w)/2)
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
	if isRectangle(src) {
		a.rectWidth.Set(placement.Scale)
		a.rectHeight.Set(placement.Scale)
	}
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
	a.protectBW.Set(def.ProtectBW)
}

func (a *appState) connectDevice() {
	if a.connected.Peek() {
		if a.sdActive.Peek() {
			return
		}
		a.runAsync("正在断开设备…", func(context.Context) error {
			a.printer.Disconnect()
			a.ctx.Post(func() { a.status.Set("设备已断开") })
			return nil
		})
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
	if a.homed.Peek() || a.motionBlockedReason() != "" {
		return
	}
	a.recordHomePosition()
	a.clearBed.Set(false)
	a.xyClear.Set(false)
	a.homed.Set(true)
	a.awaitingHome.Set(false)
	a.status.Set("已确认打印机归零并位于中心，请确认纸张、画笔和落笔高度")
}

func (a *appState) homePrinter() {
	if a.motionBlockedReason() != "" || !a.clearBed.Peek() || a.surfaceReady.Peek() || a.homed.Peek() || a.awaitingHome.Peek() {
		return
	}
	a.clearBed.Set(false)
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
			if a.connected.Peek() {
				a.awaitingHome.Set(true)
				a.status.Set("归零指令已发送，待打印头停稳后请点击「确认已归零就位」")
			}
		})
		return nil
	})
}

func (a *appState) jog(axis string, delta float64) {
	if a.motionBlockedReason() != "" || !a.homed.Peek() || !finite(delta) {
		return
	}
	if axis == "Z" && (!a.surfaceReady.Peek() || a.clearBed.Peek()) || (axis == "X" || axis == "Y") && !a.xyClear.Peek() {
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
		target = math.Round(target*1000) / 1000
		minZ := math.Round(a.trialZ()*1000) / 1000
		if a.atContactStart() && !a.calibrationLocked() {
			if delta >= -.1 {
				// Fine approach at the selected corner may precede a known baseline.
				minZ = 0
			} else if !finite(minZ) {
				minZ = commandZ(a.penUpZ.Peek())
			}
		}
		if !finite(minZ) {
			a.errorText.Set(a.calibrationBlocker())
			return
		}
		if target < 0 || target > 256 || target < minZ {
			a.errorText.Set("Z 目标超出安全范围")
			return
		}
		code = fmt.Sprintf("G90\nG1 Z%.3f F%.0f\nM400", target, speed)
		a.xyClear.Set(false)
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
	a.invalidateContact()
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
			if !a.homed.Peek() {
				return
			}
			switch axis {
			case "X":
				a.machineX.Set(target)
			case "Y":
				a.machineY.Set(target)
			case "Z":
				a.machineZ.Set(target)
			}
			a.status.Set(fmt.Sprintf("点动指令已确认，预计 %s %.3f mm", axis, target))
		})
		return nil
	})
}

func (a *appState) drawingConfiguredReason() string {
	if reason := a.motionBlockedReason(); reason != "" {
		return reason
	}
	if !a.homed.Get() {
		return "请先归零并确认就位"
	}
	if !a.surfaceReady.Get() || a.clearBed.Get() {
		return "请先固定画纸并装好画笔"
	}
	if reason := a.pressureProblem(); reason != "" {
		return reason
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
	if a.busy.Get() || a.stopRequested.Get() {
		return a.status.Get()
	}
	if a.uncertain.Get() {
		return "状态未知，请先在机身确认停稳并复核状态。"
	}
	if a.sdActive.Get() {
		state := a.deviceState.Get()
		if !a.sdObserved {
			return "SD 启动指令已确认，等待设备报告进度"
		}
		return "SD 卡任务：" + state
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
	return a.exportUnavailableReason()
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
	if reason := a.outlineUnavailableReason(); reason != "" {
		a.errorText.Set(reason)
		a.status.Set("无法开始边框巡检")
		return
	}
	rectangle := a.outlineBounds.Peek()
	cfg := a.plotConfig()
	clearance, err := outlineClearance(cfg.CurrentZ, cfg.PenUpZ, cfg.BedSize)
	if err != nil {
		a.errorText.Set(err.Error())
		a.status.Set("无法开始边框巡检")
		return
	}

	a.contactZ.Set(-1)
	a.outlineStop.Store(false)
	a.outlineActive.Set(true)
	a.xyClear.Set(false)
	start := point{a.machineX.Peek(), a.machineY.Peek()}
	a.runAsync("正在走边框巡检…", func(ctx context.Context) error {
		moved, err := runOutline(ctx, a.printer, rectangle, start, cfg.CurrentZ,
			cfg.BedSize, clearance, cfg.TravelFeed,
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
			a.ctx.Post(func() { a.status.Set("抬笔巡检已结束，请确认打印头停稳") })
		}
		return err
	})
}

func (a *appState) jobName() string {
	if a.scanning.Peek() {
		if a.calibrationMode.Peek() == verifyPressure {
			return "验证笔压"
		}
		return "笔压校准"
	}
	if len(a.layers) > 1 {
		return fmt.Sprintf("画布 · %d 个对象", len(a.layers))
	}
	return a.imageName.Peek()
}

func (a *appState) currentJob() (plotJob, error) {
	if msg := a.calibrationBlocker(); msg != "" {
		return plotJob{}, errors.New(msg)
	}
	if a.allHidden() && !a.scanning.Peek() {
		return plotJob{}, ErrNoPaths
	}
	preview := a.preview.Peek()
	cfg := preview.Config
	if a.scanning == nil || !a.scanning.Peek() {
		cfg.PenDownZ = a.penDownZ.Peek()
	}
	cfg.PenUpZ = a.penUpZ.Peek()
	cfg.CurrentX, cfg.CurrentY, cfg.CurrentZ = a.machineX.Peek(), a.machineY.Peek(), a.machineZ.Peek()
	cfg.DrawFeed = a.drawFeed.Peek()
	cfg.TravelFeed = a.travelFeed.Peek()
	preview.Config = cfg
	job, err := newPlotJob(preview, a.clipApproved.Peek())
	if err == nil {
		if a.arcFitting != nil {
			job.ArcFitting = a.arcFitting.Peek()
		}
		a.levelJob(&job)
	}
	return job, err
}

func (a *appState) exportGCode() {
	parent := a.fileDialogParent()
	a.exportTo(func() (string, error) {
		return mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: parent, Title: "导出独立 G-code", DefaultPath: "xplotter.gcode", Filters: []mygo.FileFilter{{Name: "G-code", Extensions: []string{"gcode"}}}})
	})
}

// Capture the output before opening the picker. Export never owns the printer
// worker, its cancellation function or its pending stop.
func (a *appState) exportTo(choosePath func() (string, error)) {
	if a.exporting.Peek() {
		return
	}
	if reason := a.exportUnavailableReason(); reason != "" {
		a.exportError.Set(reason)
		return
	}
	if a.prepareShapeOutput(func() { a.exportTo(choosePath) }) {
		return
	}
	job, err := a.currentJob()
	if err != nil {
		a.exportError.Set(err.Error())
		return
	}
	run := a.scanSnapshot()
	a.exporting.Set(true)
	a.exportError.Set("")
	go func() {
		name, err := choosePath()
		if err == nil && name != "" {
			var output bytes.Buffer
			if err = writeGCode(&output, job, true); err == nil {
				err = writeFileAtomic(name, output.Bytes())
			}
		}
		a.ctx.Post(func() {
			a.exporting.Set(false)
			switch {
			case err != nil:
				a.exportError.Set("导出失败：" + err.Error())
				a.exportStatus.Set("导出失败")
			case name == "":
				a.exportStatus.Set("已取消导出，未写入文件")
			default:
				a.rememberLevel(run)
				a.exportStatus.Set("上次导出：" + filepath.Base(name))
			}
		})
	}()
}

func (a *appState) startDirect() {
	if reason := a.drawingUnavailableReason(); reason != "" {
		a.errorText.Set(reason)
		return
	}
	if a.prepareShapeOutput(a.startDirect) {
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
	run := a.scanSnapshot()
	artwork := a.jobName()
	a.progress.Set("准备直绘 · " + artwork)
	a.xyClear.Set(false)
	a.runAsync("正在直接绘制…", func(ctx context.Context) error {
		var output bytes.Buffer
		if err := writeGCode(&output, job, false); err != nil {
			return err
		}
		packets, err := gcodePackets(output.String(), 800, point{job.Config.CurrentX, job.Config.CurrentY}, job.Config.CurrentZ, directPacketSeconds)
		if err != nil {
			return err
		}
		if err := a.printer.startFreshMotion(ctx); err != nil {
			return err
		}
		// finishDirect retains the lease until any requested stop is sent.
		for i, packet := range packets {
			if err := gate.wait(ctx); err != nil {
				return err
			}
			if i == 0 {
				a.ctx.Post(func() { a.directIssued = true })
			}
			if err := a.printer.sendDirectPacket(ctx, packet); err != nil {
				return err
			}
			a.ctx.Post(func() { a.progress.Set(fmt.Sprintf("已发送 %d / %d 包 · %s", i+1, len(packets), artwork)) })
		}
		a.ctx.Post(func() { a.rememberLevel(run) })
		return nil
	})
}

func (a *appState) toggleDirectPause() {
	if a.gate == nil || a.stopRequested.Peek() {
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
	if a.prepareShapeOutput(a.uploadAndStart) {
		return
	}
	job, err := a.currentJob()
	if err != nil {
		a.errorText.Set(err.Error())
		return
	}
	host, access := strings.TrimSpace(a.host.Peek()), a.accessCode.Peek()
	run := a.scanSnapshot()
	a.progress.Set("SD · " + a.jobName())
	a.xyClear.Set(false)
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
		before := a.printer.Snapshot()
		a.ctx.Post(func() { a.beginSDStart(before) })
		err = a.printer.SendPrintCommand(ctx, "project_file", fields)
		a.ctx.Post(func() {
			a.finishSDStart(err)
			if err == nil {
				a.rememberLevel(run)
			}
		})
		return nil
	})
}

func (a *appState) invalidatePosition() {
	a.ctx.Post(func() {
		a.forgetPosition()
		a.uncertain.Set(true)
	})
}

func (a *appState) sdCommand(command string) {
	if !a.sdActive.Peek() || a.sdControlDisabled() || command != "pause" && command != "resume" {
		return
	}
	action := "暂停"
	if command == "resume" {
		action = "继续"
	}
	a.runAsync("正在请求"+action+" SD 任务…", func(ctx context.Context) error {
		if err := a.printer.SendPrintCommand(ctx, command, nil); err != nil {
			return err
		}
		a.ctx.Post(func() {
			if a.sdActive.Peek() && !a.stopRequested.Peek() {
				a.status.Set("设备已接收" + action + "指令，请以机身状态为准")
			}
		})
		return nil
	})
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
			if err != nil && !errors.Is(err, context.Canceled) {
				a.errorText.Set(err.Error())
				if !a.uncertain.Peek() {
					a.status.Set("操作失败")
				} else {
					a.status.Set("设备状态未知，请检查机身")
				}
			}
			if a.directActive.Peek() {
				a.finishDirect(err)
			} else if a.stopQueued {
				a.sendStop(false)
			} else if !a.sdActive.Peek() {
				a.progress.Set("")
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
