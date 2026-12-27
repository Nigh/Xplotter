package main

import "context"

// Labels include the one-pixel raster border and are shared with hatch generation.
// Only printable fill islands with a visible raster source can be assigned a pen.
type inkRegions struct {
	w, h   int
	labels []int32
	source map[int32]tracePixel
}

func (inks *inkRegions) idAt(u, v float64) int32 {
	if inks == nil || u < 0 || u > 1 || v < 0 || v > 1 {
		return 0
	}
	i := hatchPixelIndex(traceRaster{w: inks.w, h: inks.h}, u, v, 1, 1)
	id := inks.labels[i]
	if _, ok := inks.source[id]; !ok {
		return 0
	}
	return id
}

// Rebuild only the lookup for this generation. A pressure change may remove
// short runs, while a previously published preview is still using its lookup.
func (d *traceDetails) printableInks(ctx context.Context, scene *canvasScene, ids []int) (*inkRegions, error) {
	if len(ids) == 0 {
		return d.inks, ctx.Err()
	}
	inks := *d.inks
	type run struct{ x, y, width int }
	longest := make(map[int32]run)
	for i, id := range ids {
		if i&8191 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if i == 0 || id != ids[i-1] {
			longest[int32(id)] = run{}
		}
	}
	for y := 1; y < inks.h-1; y++ {
		if y&31 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		for x := 1; x < inks.w-1; {
			i := y*inks.w + x
			id := inks.labels[i]
			start := x
			for x < inks.w-1 && inks.labels[y*inks.w+x] == id {
				x++
			}
			if id == 0 || d.inkClasses[i] != classFill {
				continue
			}
			if prev, ok := longest[id]; ok && x-start > prev.width {
				longest[id] = run{start, y, x - start}
			}
		}
	}
	inks.source = make(map[int32]tracePixel, len(longest))
	for id, best := range longest {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if best.width == 0 {
			continue
		}
		u := (float64(best.x-1) + float64(best.width)/2) / float64(inks.w-2)
		v := (float64(best.y) - .5) / float64(inks.h-2)
		if rgb, _, x, _ := scene.inkAt(u, v); x >= 0 {
			inks.source[id] = rgb
		}
	}
	return &inks, nil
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

// Component and source coordinates both start at the top left. Composite
// original premultiplied samples over white, before any tone adjustments.
// Negative source coordinates mean that only transparent pixels were hit.
func (scene *canvasScene) inkAt(u, v float64) (tracePixel, uint64, float64, float64) {
	f := scene.frame
	red, green, blue := uint32(65535), uint32(65535), uint32(65535)
	var id uint64
	ax, ay := -1., -1.
	for _, l := range scene.layers {
		if l.hidden || svgArtworkFromImage(l.src) != nil {
			continue
		}
		x := (u*f.w - (l.x - f.x)) / l.w
		y := (v*f.h - (f.h - l.h - (l.y - f.y))) / l.h
		if x < -1e-12 || x > 1+1e-12 || y < -1e-12 || y > 1+1e-12 {
			continue
		}
		x, y = rotateInkPoint(max(0, min(1, x)), max(0, min(1, y)), -l.pre.RotateSteps)
		bounds := l.src.Bounds()
		px := bounds.Min.X + min(bounds.Dx()-1, int(x*float64(bounds.Dx())))
		py := bounds.Min.Y + min(bounds.Dy()-1, int(y*float64(bounds.Dy())))
		r, g, b, a := rasterReader(l.src)(px, py).RGBA()
		if a == 0 {
			continue
		}
		inv := 65535 - a
		red = r + (red*inv+32767)/65535
		green = g + (green*inv+32767)/65535
		blue = b + (blue*inv+32767)/65535
		id, ax, ay = l.id, x, y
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
