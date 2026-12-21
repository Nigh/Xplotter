package main

import (
	"context"
	"image"
	"image/color"
	"math"
	"slices"
)

const (
	classPaper uint8 = iota
	classStroke
	classText
	classFill
	pendingInk
	smallMark
)

var pressureColors = [4]color.NRGBA{
	{109, 40, 217, 160},
	{219, 39, 119, 160},
	{5, 150, 105, 160},
	{234, 179, 8, 160},
}

func classPalette() color.Palette {
	return color.Palette{
		color.White,
		color.NRGBA{37, 99, 235, 175},
		color.NRGBA{234, 88, 12, 190},
		color.NRGBA{5, 150, 105, 135},
	}
}

func classBitmap(r traceRaster, classes []uint8) image.Image {
	// Share the finished classification buffer, skipping the sentinel frame.
	return &image.Paletted{
		Pix: classes[r.w+1:], Stride: r.w, Rect: image.Rect(0, 0, r.w-2, r.h-2),
		Palette: classPalette(),
	}
}

func pressureClassBitmap(r traceRaster, classes []uint8, excluded []bool, opt traceOptions) image.Image {
	if opt.Pressure.Count <= 1 {
		return classBitmap(r, classes)
	}

	// Keep the original entries for paper and ink excluded from hatching.
	// Each pressure adds a stroke, text and fill triplet in class order.
	palette := classPalette()
	for _, c := range pressureColors[:opt.Pressure.Count] {
		for _, ink := range palette[classStroke:classFill] {
			base := ink.(color.NRGBA)
			tint := func(v, b uint8) uint8 { return uint8((2*int(v) + int(b)) / 3) }
			palette = append(palette, color.NRGBA{tint(c.R, base.R), tint(c.G, base.G), tint(c.B, base.B), base.A})
		}
		palette = append(palette, c)
	}

	img := image.NewPaletted(image.Rect(0, 0, r.w-2, r.h-2), palette)
	for y := 1; y < r.h-1; y++ {
		row := img.Pix[(y-1)*img.Stride:][:img.Stride]
		for x := range row {
			i := y*r.w + x + 1
			class := classes[i]
			if class != classPaper && (excluded == nil || !excluded[i]) {
				class += (1 + opt.Pressure.level(r.lum[i])) * classFill
			}
			row[x] = class
		}
	}
	return img
}

// Chessboard distance to paper or a contrast boundary. A square of radius
// d-1 around each sample is inside the ink, also on diagonal strokes.
func inkDistances(ctx context.Context, d []uint16, w int) error {
	for _, step := range [2]int{1, -1} {
		start, end := w, len(d)-w
		if step < 0 {
			start, end = end-1, start-1
		}
		for i := start; i != end; i += step {
			if i&16383 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			if d[i] > 1 {
				j := i - step*w
				d[i] = min(d[i], 1+min(d[i-step], d[j-1], d[j], d[j+1]))
			}
		}
	}
	return nil
}

type glyphCandidate struct {
	box   image.Rectangle
	width int
	text  bool
}

// Only promote strokes with a similar neighbor on the same baseline. Nearby
// detached dots, short bars and enclosed strokes belong to the same group.
func groupGlyphs(ctx context.Context, glyphs []glyphCandidate, classes []uint8, w, h int) error {
	slices.SortFunc(glyphs, func(a, b glyphCandidate) int { return a.box.Min.X - b.box.Min.X })
	if len(glyphs) < 2 {
		return ctx.Err()
	}
	// Compare with the nearest preceding glyph at each plausible baseline,
	// not every component in the image.
	last := make([]*glyphCandidate, h)
	for i := range glyphs {
		if i&255 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		b := &glyphs[i]
		height, base := b.box.Dy(), b.box.Max.Y
		for y := max(1, base-height/4); y <= min(h-1, base+height/4); y++ {
			a := last[y]
			if a == nil || max(height, a.box.Dy())*2 > min(height, a.box.Dy())*3 ||
				max(a.width, b.width) > 2*min(a.width, b.width)+1 {
				continue
			}
			if gap := b.box.Min.X - a.box.Max.X; gap >= 0 && gap <= height {
				a.text, b.text = true, true
			}
		}
		last[base] = b
	}
	for _, a := range glyphs {
		if !a.text {
			continue
		}
		box := a.box.Inset(-a.box.Dy() / 2).Intersect(image.Rect(1, 1, w-1, h-1))
		for y := box.Min.Y; y < box.Max.Y; y++ {
			for k := y*w + box.Min.X; k < y*w+box.Max.X; k++ {
				if classes[k] == classStroke || classes[k] == smallMark {
					classes[k] = classText
				}
			}
		}
	}
	return ctx.Err()
}

func detectInk(ctx context.Context, r traceRaster, opt traceOptions, classes []uint8, d []uint16) error {
	w, h := r.w, r.h
	delta := min(48., 12+opt.EdgeThreshold*.2)
	for y := 1; y < h-1; y++ {
		if y&31 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		for i := y*w + 1; i < (y+1)*w-1; i++ {
			v := r.lum[i]
			if v >= opt.WhiteThreshold {
				continue
			}
			classes[i], d[i] = pendingInk, 65534
			for _, j := range [4]int{i - 1, i + 1, i - w, i + w} {
				if math.Abs(r.lum[j]-v) > delta {
					d[i] = 1
					break
				}
			}
		}
	}
	if err := inkDistances(ctx, d, w); err != nil {
		return err
	}
	var glyphs []glyphCandidate
	var queue []int32
	neighbors := [8]int{-w - 1, -w, -w + 1, -1, 1, w - 1, w, w + 1}
	for seed, label := range classes {
		if seed&16383 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if label != pendingInk {
			continue
		}
		classes[seed] = classFill
		queue = append(queue[:0], int32(seed))
		box := image.Rectangle{Min: image.Pt(w, h)}
		lo, hi := r.lum[seed], r.lum[seed]
		radius, edges, contrast := 0, 0, 0.
		for head := 0; head < len(queue); head++ {
			if head&16383 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			i := int(queue[head])
			x, y := i%w, i/w
			box.Min.X, box.Min.Y = min(box.Min.X, x), min(box.Min.Y, y)
			box.Max.X, box.Max.Y = max(box.Max.X, x+1), max(box.Max.Y, y+1)
			radius = max(radius, int(d[i]))
			lo, hi = min(lo, r.lum[i]), max(hi, r.lum[i])
			for _, offset := range neighbors {
				j := i + offset
				diff := r.lum[j] - r.lum[i]
				if classes[j] == classPaper || math.Abs(diff) > delta {
					if j < w || j >= len(classes)-w || j%w == 0 || j%w == w-1 {
						continue // the sentinel is not evidence of contrast
					}
					contrast += diff
					edges++
				} else if classes[j] == pendingInk {
					classes[j] = classFill
					queue = append(queue, int32(j))
				}
			}
		}
		// A long gradient, bright rim, or weakly contrasted photographic
		// detail is not confident ink. Keep its original contour and tone.
		if hi-lo > 2*delta || contrast <= float64(edges)*delta {
			continue
		}
		long, short := max(box.Dx(), box.Dy()), min(box.Dx(), box.Dy())
		width := 2*radius - 1
		if long >= 3*width && (long >= 3*short || len(queue)*6 < box.Dx()*box.Dy()*5) {
			label = classStroke
			if box.Dy() >= 5 && box.Dx()*2 <= box.Dy()*3 {
				glyphs = append(glyphs, glyphCandidate{box: box, width: width})
			}
		} else if float64(long) <= 12*r.pixelScale() {
			label = smallMark
		} else {
			continue
		}
		for _, i := range queue {
			classes[i] = label
		}
	}
	return groupGlyphs(ctx, glyphs, classes, w, h)
}

func classifyStrokes(ctx context.Context, r traceRaster, opt traceOptions, original [][]point) (paths [][]point, excluded []bool, classes []uint8, err error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	opt = opt.withDefaults()
	classes = make([]uint8, len(r.lum))
	d := make([]uint16, len(classes))
	if err := detectInk(ctx, r, opt, classes, d); err != nil {
		return nil, nil, nil, err
	}
	multi := opt.StrokeStyle == "自适应多线"
	center := multi || opt.StrokeStyle == "居中单线"
	regions := opt.RegionAngle != "" && opt.RegionAngle != "固定"
	// Select by pixel center in the rotated, unpadded bitmap. Corrections
	// never fill counters, white gaps or the sentinel border.
	pixel := func(v float64, n int) int { return 1 + int(math.Ceil(v*float64(n-2)-.5)) }
	b := opt.Override
	box := image.Rect(pixel(b.minX, r.w), pixel(b.minY, r.h), pixel(b.maxX, r.w), pixel(b.maxY, r.h))
	var replace []bool
	for i, class := range classes {
		if i&16383 == 0 && ctx.Err() != nil {
			return nil, nil, nil, ctx.Err()
		}
		if class == classPaper {
			continue
		}
		forced := opt.OverrideClass >= classStroke && opt.OverrideClass <= classFill && image.Pt(i%r.w, i/r.w).In(box)
		if forced {
			class = opt.OverrideClass
		} else if class == smallMark {
			class = classFill
		}
		classes[i] = class
		if class == classFill {
			d[i] = 0
			continue
		}
		redraw := center || forced || class == classText && opt.ProtectText
		if regions || redraw {
			if excluded == nil {
				excluded = make([]bool, len(classes))
			}
			excluded[i] = true
		}
		if redraw {
			if replace == nil {
				replace = make([]bool, len(classes))
			}
			replace[i] = true
			if multi && forced && class == classText {
				d[i] = 1
			}
		} else {
			d[i] = 0
		}
	}
	if replace == nil {
		return original, excluded, classes, nil
	}
	if !box.Empty() {
		if err := inkDistances(ctx, d, r.w); err != nil {
			return nil, nil, nil, err
		}
	}
	paths, err = redrawInk(ctx, r, opt, original, replace, classes, d)
	return paths, excluded, classes, err
}
