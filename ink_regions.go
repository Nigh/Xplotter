package main

import (
	"image"
	"image/color"
)

// Indexed by local hatch island ID. Zero is reserved for paper.
type inkRegions struct {
	rules []int
}

// Cache the transform and the unboxed reader once per raster layer, not
// once per sample. SVG contours never cover a bitmap's source color.
type inkLayer struct {
	id           uint64
	x, y, sx, sy float64
	rotation     int
	bounds       image.Rectangle
	read         func(int, int) color.RGBA64
}

type inkLayers []inkLayer

func (scene *canvasScene) inkLayers() inkLayers {
	f := scene.frame
	layers := make(inkLayers, 0, len(scene.layers))
	for _, l := range scene.layers {
		if l.hidden || svgArtworkFromImage(l.src) != nil {
			continue
		}
		layers = append(layers, inkLayer{
			id: l.id, rotation: -l.pre.RotateSteps,
			x: (l.x - f.x) / l.w, y: (f.h - l.h - (l.y - f.y)) / l.h,
			sx: f.w / l.w, sy: f.h / l.h,
			bounds: l.src.Bounds(), read: rasterReader(l.src),
		})
	}
	return layers
}

// Same clockwise quarter-turns as rotateImage90, in normalized image space.
func rotateInkPoint(u, v float64, steps int) (float64, float64) {
	switch steps & 3 {
	case 1:
		return 1 - v, u
	case 2:
		return 1 - u, 1 - v
	case 3:
		return v, 1 - u
	}
	return u, v
}

func (scene *canvasScene) inkAt(u, v float64) (tracePixel, uint64, float64, float64) {
	return scene.inkLayers().at(u, v)
}

// Component and source coordinates both start at the top left. Composite
// original premultiplied samples over white, before any tone adjustments.
// Negative source coordinates mean that only transparent pixels were hit.
func (layers inkLayers) at(u, v float64) (tracePixel, uint64, float64, float64) {
	red, green, blue := uint32(65535), uint32(65535), uint32(65535)
	var id uint64
	ax, ay := -1., -1.
	for i := range layers {
		l := &layers[i]
		x, y := u*l.sx-l.x, v*l.sy-l.y
		if x < -1e-12 || x > 1+1e-12 || y < -1e-12 || y > 1+1e-12 {
			continue
		}
		x, y = rotateInkPoint(max(0, min(1, x)), max(0, min(1, y)), l.rotation)
		bounds := l.bounds
		px := bounds.Min.X + min(bounds.Dx()-1, int(x*float64(bounds.Dx())))
		py := bounds.Min.Y + min(bounds.Dy()-1, int(y*float64(bounds.Dy())))
		r, g, b, a := l.read(px, py).RGBA()
		if a == 0 {
			continue
		}
		id, ax, ay = l.id, x, y
		if a == 65535 {
			red, green, blue = r, g, b
			continue
		}
		inv := 65535 - a
		red = r + (red*inv+32767)/65535
		green = g + (green*inv+32767)/65535
		blue = b + (blue*inv+32767)/65535
	}
	return tracePixel{uint8((red + 128) / 257), uint8((green + 128) / 257), uint8((blue + 128) / 257)}, id, ax, ay
}

func (scene *canvasScene) inkPosition(id uint64, u, v float64) (float64, float64, bool) {
	f := scene.frame
	for _, l := range scene.layers {
		if l.hidden || l.id != id {
			continue
		}
		x, y := rotateInkPoint(u, v, l.pre.RotateSteps)
		x = (l.x - f.x + x*l.w) / f.w
		y = (f.h - l.h - (l.y - f.y) + y*l.h) / f.h
		x, y = max(0, min(1, x)), max(0, min(1, y))
		_, top, _, _ := scene.inkAt(x, y)
		return x, y, top == id && id != 0
	}
	return 0, 0, false
}
