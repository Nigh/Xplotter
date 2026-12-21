package main

import (
	"context"
	"slices"
)

func sameShapes(a, b *canvasScene) bool {
	return a == b || a != nil && b != nil && slices.Equal(a.layers, b.layers)
}

func (c *canvasScene) setFrame(cfg *plotConfig) {
	f := c.frame
	cfg.ImageX, cfg.ImageY, cfg.ImageWidth, cfg.ImageHeight, cfg.ImageScale = f.x, f.y, f.w, f.h, max(f.w, f.h)
}

// Keep editing rectangles independent of the raster grid and of one another.
func overlayShapes(ctx context.Context, parts []plotComponent, shapes *canvasScene, source traceInput, previous componentCache) ([]plotComponent, componentCache, error) {
	if shapes == nil {
		return parts, nil, nil
	}
	extra := make(componentCache, len(shapes.layers))
	for i, l := range shapes.layers {
		source.scene = sceneFor(shapes.layers[i : i+1])
		source.options.WidthMM, source.options.HeightMM = l.w, l.h
		extra[i] = componentTrace{scene: source.scene, opt: source.options, tolerance: source.vectorTolerance}
	}
	if !extra.reuse(previous) {
		if err := extra.resolve(ctx, new(scaleCache)); err != nil {
			return nil, nil, err
		}
	}
	return slices.Concat(parts, extra.publish(shapes).parts), extra, nil
}

func (a *appState) prepareShapeOutput(resume func()) bool {
	if a.scanning.Peek() || a.outputReady || a.previewBusy.Peek() {
		return false
	}
	v := a.preview.Peek()
	scene := a.snapshotScene()
	source := a.traceSource
	mixed := scene != nil && source.scene != nil && len(scene.layers) != len(source.scene.layers)
	if !mixed && !v.orderDirty {
		return false
	}
	cfg := v.Config
	byRegion := a.byRegion.Peek()
	version := a.previewVersion
	ctx, cancel := context.WithCancel(a.life)
	if a.previewCancel != nil {
		a.previewCancel()
	}
	a.previewCancel = cancel
	a.previewBusy.Set(true)
	a.editorStatus.Set("正在更新绘制顺序…")
	var cache componentCache
	if mixed {
		source.scene = scene
		cache = source.components()
		cache.reuse(slices.Concat(a.finalTraces, a.traces))
		scene.setFrame(&cfg)
		a.editorStatus.Set("正在合并图形并计算避让…")
	}
	previous := a.finalGeometry
	go func() {
		var err error
		var parts []plotComponent
		if mixed {
			v, parts, err = cache.finalPreview(ctx, scene, cfg, byRegion, previous)
		}
		if err == nil {
			v, err = v.ordered(ctx)
		}
		a.ctx.Post(func() {
			defer cancel()
			if version != a.previewVersion || ctx.Err() != nil {
				return
			}
			a.previewBusy.Set(false)
			if err != nil {
				a.editorError.Set(err.Error())
				a.previewError.Set(err.Error())
				a.editorStatus.Set("合并路径失败")
				a.canvas.Repaint()
				return
			}
			if v.OutSegments > a.preview.Peek().OutSegments {
				a.clipApproved.Set(false)
			}
			if mixed {
				a.finalTraces, a.finalGeometry, a.outputParts = cache, v, parts
				a.playEnd.Set(0)
			} else {
				a.editGeometry = v
			}
			a.preview.Set(v)
			a.outputReady = true
			a.editorError.Set("")
			a.editorStatus.Set(previewReadyStatus(v, a.arcFitting.Peek()))
			a.canvas.Repaint()
			if resume != nil {
				resume()
			}
		})
	}()
	return true
}

func (cache componentCache) finalPreview(ctx context.Context, scene *canvasScene, cfg plotConfig, byRegion bool, previous plotPreview) (plotPreview, []plotComponent, error) {
	if err := cache.resolve(ctx, new(scaleCache)); err != nil {
		return plotPreview{}, nil, err
	}
	result := cache.publish(scene)
	if result.tones.Count > 1 {
		cfg.Pressure.pressureTones = result.tones
	}
	v, err := prepareComponents(ctx, result.parts, cfg, byRegion, previous)
	return v, result.parts, err
}
