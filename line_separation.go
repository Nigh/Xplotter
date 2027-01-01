package main

import (
	"context"
	"image"
	"image/color"
)

// Classify once at source resolution. Zero is paper, one is uncovered ink,
// and the other labels identify the first matching range of each pen.
type lineSeparation struct {
	bounds image.Rectangle
	read   func(int, int) color.RGBA64
	labels []int32
	used   []bool
}

// A masked view preserves the original color and alpha without allocating
// a full-size copy for each pen. Every other pixel is transparent.
type linePlane struct {
	*lineSeparation
	id int32
}

func (p *linePlane) Bounds() image.Rectangle { return p.bounds }
func (p *linePlane) ColorModel() color.Model { return color.RGBA64Model }
func (p *linePlane) At(x, y int) color.Color { return p.RGBA64At(x, y) }
func (p *linePlane) RGBA64At(x, y int) color.RGBA64 {
	if image.Pt(x, y).In(p.bounds) && p.labels[(y-p.bounds.Min.Y)*p.bounds.Dx()+x-p.bounds.Min.X] == p.id {
		return p.read(x, y)
	}
	return color.RGBA64{}
}

func lineRGB(c color.RGBA64) tracePixel {
	inv := uint32(65535-c.A) + 128
	return tracePixel{uint8((uint32(c.R) + inv) / 257), uint8((uint32(c.G) + inv) / 257), uint8((uint32(c.B) + inv) / 257)}
}

// Estimate the paper before masking out other pens. Otherwise every hole
// left by a colored stroke in a gray scan becomes a black outline.
func linePaper(b image.Rectangle, read func(int, int) color.RGBA64, invert bool) int {
	var hist [64]int
	samples := 0
	add := func(x, y int) {
		samples++
		c := read(x, y)
		if c.A == 0 {
			hist[0]++
			return
		}
		rgb := lineRGB(c)
		d := lineContrast(rgb, invert)
		if d < 64 && max(rgb.r, rgb.g, rgb.b)-min(rgb.r, rgb.g, rgb.b) <= 12 {
			hist[d]++
		}
	}
	for x := b.Min.X; x < b.Max.X; x += max(1, b.Dx()/256) {
		add(x, b.Min.Y)
		add(x, b.Max.Y-1)
	}
	for y := b.Min.Y; y < b.Max.Y; y += max(1, b.Dy()/256) {
		add(b.Min.X, y)
		add(b.Max.X-1, y)
	}
	// Include the spread of the paper tone, but not dark marks crossing
	// the border. A median alone leaves half of a noisy scan as ink.
	neutral := 0
	for _, n := range hist {
		neutral += n
	}
	if neutral*2 <= samples {
		return 0
	}
	seen := 0
	for d, n := range hist {
		seen += n
		if seen*2 > neutral {
			limit := min(len(hist)-1, d+10)
			for d < limit && seen*10 < neutral*9 {
				d++
				seen += hist[d]
			}
			return d
		}
	}
	return 0
}

// Reject neutral ringing next to much stronger chromatic ink on the
// unmasked original. A genuine gray line on its own remains selectable.
func (s *lineSeparation) colorFringe(x, y, d int, invert bool) bool {
	for _, v := range [...]image.Point{{-1, 0}, {1, 0}, {0, -1}, {0, 1}} {
		q := image.Pt(x+v.X, y+v.Y)
		if !q.In(s.bounds) {
			continue
		}
		c := s.read(q.X, q.Y)
		if c.A == 0 {
			continue
		}
		p := lineRGB(c)
		if int(lineContrast(p, invert)) > max(32, d*2) && max(p.r, p.g, p.b)-min(p.r, p.g, p.b) > 32 {
			return true
		}
	}
	return false
}

func separateLineInks(ctx context.Context, src image.Image, opt traceOptions) (*lineSeparation, error) {
	b := src.Bounds()
	s := &lineSeparation{bounds: b, read: rasterReader(src), labels: make([]int32, b.Dx()*b.Dy()), used: make([]bool, len(opt.HSL.ranges)+2)}
	invert := opt.Preprocess.Invert
	paper := linePaper(b, s.read, invert)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		row := (y - b.Min.Y) * b.Dx()
		for x := b.Min.X; x < b.Max.X; x++ {
			i := row + x - b.Min.X
			if i&4095 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			c := s.read(x, y)
			if c.A == 0 {
				continue
			}
			rgb := lineRGB(c)
			d := int(lineContrast(rgb, invert))
			if d == 0 {
				continue
			}
			if c.A == 65535 && d < 102 && max(rgb.r, rgb.g, rgb.b)-min(rgb.r, rgb.g, rgb.b) <= 12 {
				if d <= paper+max(1, int(opt.EdgeThreshold/24)) || s.colorFringe(x, y, d, invert) {
					continue
				}
			}
			id := int32(opt.HSL.match(rgb) + 1)
			if opt.HSL.groups != nil {
				id = opt.HSL.groups[id]
			}
			s.labels[i] = id
			s.used[id] = true
		}
	}
	return s, ctx.Err()
}
