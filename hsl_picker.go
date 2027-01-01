package main

import (
	"math"

	"github.com/egoist/mygo/ui"
)

type hslSwatch struct {
	rgb   tracePixel
	valid bool
}

// Keeping the occupied bins, rather than just the ends of the previous
// selection, makes the result independent of the order of clicks.
type hslSamples struct {
	hues                   [360]bool
	smin, smax, lmin, lmax int
}

func (s *hslSamples) add(rgb tracePixel) {
	h, sat, light := rgb.hsl()
	if s.smax == 0 {
		s.smin, s.lmin = 99, 99
	}
	s.hues[h] = true
	s.smin, s.smax = min(s.smin, sat), min(100, max(s.smax, sat+1))
	s.lmin, s.lmax = min(s.lmin, light), min(100, max(s.lmax, light+1))
}

func (s *hslSamples) bounds() hslRange {
	// The shortest circular interval is the complement of the widest gap.
	// Prefer the unsplit rectangle in a tie. Include the last sampled bin.
	first, last, gap, lo, hi := -1, -1, -1, 0, 0
	for h := range s.hues {
		if !s.hues[h] {
			continue
		}
		if first == -1 {
			first = h
		} else if h-last > gap {
			gap, lo, hi = h-last, h, last+1
		}
		last = h
	}
	if first+360-last >= gap {
		lo, hi = first, last+1
	}
	return hslRange{lo, hi, s.smin, s.smax, s.lmin, s.lmax}
}

type pickSnapshot struct {
	samples   hslSamples
	fields    [6]string
	hueOrigin int
}

type hslPicker struct {
	startMode    int
	hover        *ui.Signal[hslSwatch]
	count        *ui.Signal[int]
	history      []pickSnapshot
	samples      hslSamples
	last         ui.Point
	down, picked bool
}

func (d *hslEditor) forgetSamples() {
	p := &d.picker
	p.samples, p.history, p.down, p.picked = hslSamples{}, nil, false, false
	p.count.Set(0)
}

func (d *hslEditor) undoPick() {
	d.blocked.Set(-1)
	p := &d.picker
	i := len(p.history) - 1
	if i < 0 {
		return
	}
	prev := &p.history[i]
	p.samples = prev.samples
	d.restoreFields(prev.fields)
	d.hueOrigin.Set(prev.hueOrigin)
	p.history = p.history[:i]
	p.count.Set(i)
}

func (d *hslEditor) pick(rgb tracePixel) {
	p := &d.picker
	if !p.picked {
		prev := pickSnapshot{samples: p.samples, fields: d.fieldValues(), hueOrigin: d.hueOrigin.Peek()}
		p.history = append(p.history, prev)
		p.count.Set(len(p.history))
		p.picked = true
	}
	p.samples.add(rgb)
}

func (src *hslSource) uv(q ui.Point) point {
	return point{float64(q.X-src.box.X) / float64(src.box.W), float64(q.Y-src.box.Y) / float64(src.box.H)}
}

// Include points exactly five pixels away after normalized-space roundoff.
const strokePickLimit2 = 5*5 + 1e-9

func (src *hslSource) swatch(q ui.Point) hslSwatch {
	if !src.visible.Contains(q) {
		return hslSwatch{}
	}
	uv := src.uv(q)
	if src.svg != nil {
		var best hslSwatch
		limit := float64(strokePickLimit2)
		src.nearStrokes(uv, uv, func(rgb tracePixel, d float64) {
			if d <= limit {
				best, limit = hslSwatch{rgb, true}, d
			}
		})
		return best
	}
	return src.pixel(uv.x, uv.y)
}

// Undo the rotation, keeping distances in screen pixels on both axes.
func (src *hslSource) nearStrokes(from, to point, visit func(tracePixel, float64)) {
	steps := src.frame.pre.RotateSteps
	w, h := float64(src.box.W), float64(src.box.H)
	if steps&1 != 0 {
		w, h = h, w
	}
	screen := func(p point) point {
		u, v := rotateInkPoint(p.x, p.y, -steps)
		return point{u * w, v * h}
	}
	a, b := screen(from), screen(to)
	art := src.svg
	sx, sy := w/art.Width, h/art.Height
	for i, path := range art.Paths {
		rgb, ok := art.stroke(i)
		if !ok || len(path) < 2 {
			continue
		}
		best := math.Inf(1)
		prev := point{path[0].x * sx, path[0].y * sy}
		for _, q := range path[1:] {
			next := point{q.x * sx, q.y * sy}
			best = min(best, strokeDistanceSquared(a, b, prev, next))
			if best == 0 || a != b && best <= strokePickLimit2 {
				break
			}
			prev = next
		}
		if best <= strokePickLimit2 {
			visit(rgb, best)
		}
	}
}

func strokeDistanceSquared(a, b, c, d point) float64 {
	if a == b {
		return segmentDistanceSquared(a, c, d)
	}
	cross := func(p, q, r point) float64 { return (q.x-p.x)*(r.y-p.y) - (q.y-p.y)*(r.x-p.x) }
	if cross(a, b, c)*cross(a, b, d) < 0 && cross(c, d, a)*cross(c, d, b) < 0 {
		return 0
	}
	return min(segmentDistanceSquared(a, c, d), segmentDistanceSquared(b, c, d), segmentDistanceSquared(c, a, b), segmentDistanceSquared(d, a, b))
}

// The native pointer stream may coalesce a whole drag into one move. Walk
// the intervals between source pixel boundaries, including those of rotated
// and overlapping layers. Sample their composite, never the displayed mask.
func (src *hslSource) along(from, to point, add func(tracePixel)) {
	if src.svg != nil {
		src.nearStrokes(from, to, func(rgb tracePixel, _ float64) { add(rgb) })
		return
	}
	src.layers.walkPixels(from, to, func(u, v, span float64) bool {
		if c := src.pixel(u, v); c.valid {
			add(c.rgb)
		}
		return true
	})
}

// Visit every source cell crossed by the segment. span is its fraction of
// the segment, not a sample count: even grazing a corner can change ink.
func (layers inkLayers) walkPixels(from, to point, visit func(u, v, span float64) bool) bool {
	type crossing struct {
		next, step float64
		remaining  int
	}
	var local [4]crossing
	axes := local[:0]
	axis := func(start, delta float64, size int) {
		if delta == 0 {
			return
		}
		if delta < 0 {
			start, delta = 1-start, -delta
		}
		start *= float64(size)
		delta *= float64(size)
		i := max(0, int(math.Floor(start))+1)
		if i <= size && float64(i) < start+delta {
			axes = append(axes, crossing{(float64(i) - start) / delta, 1 / delta, size - i + 1})
		}
	}
	dx, dy := to.x-from.x, to.y-from.y
	for _, l := range layers {
		if len(layers) > 1 {
			cover := rect{l.x / l.sx, l.y / l.sy, (l.x + 1) / l.sx, (l.y + 1) / l.sy}
			if _, _, _, _, ok := clipSegment(from, to, cover); !ok {
				continue
			}
		}
		w, h := l.bounds.Dx(), l.bounds.Dy()
		if l.rotation&1 != 0 {
			w, h = h, w
		}
		axis(from.x*l.sx-l.x, dx*l.sx, w)
		axis(from.y*l.sy-l.y, dy*l.sy, h)
	}
	for t := 0.; t < 1; {
		end := 1.
		for _, a := range axes {
			end = min(end, a.next)
		}
		mid := (t + end) * .5
		if !visit(from.x+dx*mid, from.y+dy*mid, end-t) {
			return false
		}
		for i := range axes {
			a := &axes[i]
			if a.next <= end+1e-12 {
				a.remaining--
				if a.remaining == 0 {
					a.next = 1
				} else {
					a.next += a.step
				}
			}
		}
		t = end
	}
	return true
}

func (a *appState) hoverHSL(x, y float32) {
	d := a.hslEdit.Peek()
	if d == nil {
		return
	}
	if src := a.hslSource.Peek(); src != nil {
		r := a.canvas.Bounds()
		d.picker.hover.Set(src.swatch(ui.Point{X: r.X + x, Y: r.Y + y}))
	}
}

func (a *appState) handleHSLPointer(ev ui.PointerEvent) {
	d := a.hslEdit.Peek()
	p := &d.picker
	if ev.Kind == ui.PointerCancel {
		if p.down && p.picked {
			d.undoPick()
			d.mode.Set(p.startMode)
		}
		p.hover.Set(hslSwatch{})
		p.down = false
		return
	}
	src := a.hslSource.Peek()
	if ev.Button != 0 || src == nil {
		return
	}
	if ev.Kind == ui.PointerPress {
		d.blocked.Set(-1)
		p.last, p.down, p.picked = ev.Window, true, false
		p.startMode = d.mode.Peek()
	}
	if !p.down {
		return
	}
	if visible := src.visible; p.last != ev.Window && !visible.Empty() {
		lo := src.uv(ui.Point{X: visible.X, Y: visible.Y})
		hi := src.uv(ui.Point{X: visible.X + visible.W, Y: visible.Y + visible.H})
		if start, end, _, _, ok := clipSegment(src.uv(p.last), src.uv(ev.Window), rect{lo.x, lo.y, hi.x, hi.y}); ok {
			src.along(start, end, d.pick)
		}
	}
	c := src.swatch(ev.Window)
	p.hover.Set(c)
	if c.valid {
		d.pick(c.rgb)
	}
	if p.picked {
		b := p.samples.bounds()
		if hit := a.inks.Peek().collision(d.index, b, d.hex.Peek()); hit >= 0 {
			d.undoPick()
			d.mode.Set(p.startMode)
			d.blocked.Set(hit)
			p.down, p.picked = false, false
			return
		}
		d.showSelection()
		d.setBounds(b)
		if ev.Kind == ui.PointerRelease {
			d.hueOrigin.Set(b.spectrumOrigin())
		}
	}
	p.last = ev.Window
	if ev.Kind == ui.PointerRelease {
		p.down = false
	}
}
