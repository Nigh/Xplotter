package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode"
)

type svgArtwork struct {
	Width, Height float64
	Paths         [][]point
}

type svgPreviewImage struct {
	rectangle bool
	bounds    image.Rectangle
	artwork   svgArtwork
}

func (img *svgPreviewImage) ColorModel() color.Model { return color.NRGBAModel }
func (img *svgPreviewImage) Bounds() image.Rectangle { return img.bounds }
func (img *svgPreviewImage) At(int, int) color.Color { return color.NRGBA{} }

func newSVGPreviewImage(art svgArtwork) image.Image {
	longSide := math.Max(art.Width, art.Height)
	width := max(1, int(math.Round(art.Width/longSide*traceMaxSide)))
	height := max(1, int(math.Round(art.Height/longSide*traceMaxSide)))
	return &svgPreviewImage{bounds: image.Rect(0, 0, width, height), artwork: art}
}

func svgArtworkFromImage(img image.Image) *svgArtwork {
	source, ok := img.(*svgPreviewImage)
	if !ok {
		return nil
	}
	return &source.artwork
}

const svgMaxPoints = 200_000

type svgMatrix struct{ a, b, c, d, e, f float64 }

var svgIdentity = svgMatrix{a: 1, d: 1}

func (m svgMatrix) mul(n svgMatrix) svgMatrix {
	return svgMatrix{m.a*n.a + m.c*n.b, m.b*n.a + m.d*n.b, m.a*n.c + m.c*n.d, m.b*n.c + m.d*n.d, m.a*n.e + m.c*n.f + m.e, m.b*n.e + m.d*n.f + m.f}
}
func (m svgMatrix) apply(p point) point {
	return point{m.a*p.x + m.c*p.y + m.e, m.b*p.x + m.d*p.y + m.f}
}

type svgParser struct {
	out           svgArtwork
	points, depth int
	err           error
}

func decodeSVG(src io.Reader) (svgArtwork, error) {
	if src == nil {
		return svgArtwork{}, errors.New("svg: nil reader")
	}
	data, err := io.ReadAll(io.LimitReader(src, traceMaxBytes+1))
	if err != nil {
		return svgArtwork{}, fmt.Errorf("svg: read: %w", err)
	}
	if len(data) > traceMaxBytes {
		return svgArtwork{}, errors.New("svg: file exceeds 128 MiB limit")
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	for {
		t, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				break
			}
			return svgArtwork{}, fmt.Errorf("svg: XML: %w", err)
		}
		if d, ok := t.(xml.Directive); ok && strings.Contains(strings.ToLower(string(d)), "doctype") {
			return svgArtwork{}, errors.New("svg: directives are not allowed")
		}
	}
	dec = xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	var root xml.StartElement
	for {
		t, err := dec.Token()
		if err != nil {
			return svgArtwork{}, fmt.Errorf("svg: XML: %w", err)
		}
		if start, ok := t.(xml.StartElement); ok {
			root = start
			break
		}
	}
	if root.Name.Local != "svg" {
		return svgArtwork{}, errors.New("svg: root must be <svg>")
	}
	view, hasView := attr(root, "viewBox")
	var x, y, w, h float64
	if hasView {
		vals, ok := svgNumbers(view)
		if !ok || len(vals) != 4 || vals[2] <= 0 || vals[3] <= 0 {
			return svgArtwork{}, errors.New("svg: invalid viewBox")
		}
		x, y, w, h = vals[0], vals[1], vals[2], vals[3]
	} else {
		var a, b bool
		w, a = svgLengthAttr(root, "width")
		h, b = svgLengthAttr(root, "height")
		if !a || !b || w <= 0 || h <= 0 {
			return svgArtwork{}, errors.New("svg: width, height or viewBox required")
		}
	}
	if !finiteTrace(w) || !finiteTrace(h) || w > traceMaxPixels/h {
		return svgArtwork{}, errors.New("svg: dimensions exceed limit")
	}
	p := svgParser{out: svgArtwork{Width: w, Height: h}}
	rootMatrix := svgMatrix{a: 1, d: 1, e: -x, f: -y}
	if err := p.element(dec, root, rootMatrix, true, false); err != nil {
		return svgArtwork{}, err
	}
	if p.err != nil {
		return svgArtwork{}, p.err
	}
	if len(p.out.Paths) == 0 {
		return svgArtwork{}, errors.New("svg: no drawable paths")
	}
	return p.out, nil
}

func attr(e xml.StartElement, name string) (string, bool) {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value, true
		}
	}
	return "", false
}
func svgLengthAttr(e xml.StartElement, name string) (float64, bool) {
	s, ok := attr(e, name)
	if !ok {
		return 0, false
	}
	return svgLength(s)
}
func svgLength(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	i := 0
	for i < len(s) && (s[i] == '+' || s[i] == '-' || s[i] == '.' || s[i] >= '0' && s[i] <= '9' || s[i] == 'e' || s[i] == 'E') {
		i++
	}
	if i == 0 {
		return 0, false
	}
	unit := strings.TrimSpace(s[i:])
	v, e := strconv.ParseFloat(s[:i], 64)
	if e != nil || !finiteTrace(v) {
		return 0, false
	}
	switch unit {
	case "", "px":
	case "in":
		v *= 96
	case "cm":
		v *= 96 / 2.54
	case "mm":
		v *= 96 / 25.4
	case "pt":
		v *= 96 / 72
	case "pc":
		v *= 16
	default:
		return 0, false
	}
	return v, finiteTrace(v)
}
func svgNumbers(s string) ([]float64, bool) {
	l := svgPathLexer{s: s}
	v := make([]float64, 0)
	for {
		l.skip()
		if l.i == len(s) {
			return v, true
		}
		n, ok := l.number()
		if !ok || len(v) >= svgMaxPoints*2 {
			return nil, false
		}
		v = append(v, n)
	}
}
func (p *svgParser) addPath(path []point, m svgMatrix) {
	if len(path) == 0 {
		return
	}
	if p.points+len(path) > svgMaxPoints {
		p.err = errors.New("svg: too many points")
		return
	}
	for i := range path {
		path[i] = m.apply(path[i])
		if !finiteTrace(path[i].x) || !finiteTrace(path[i].y) {
			p.err = errors.New("svg: non-finite transformed point")
			return
		}
	}
	p.points += len(path)
	p.out.Paths = append(p.out.Paths, path)
}
func styleHidden(e xml.StartElement, visible bool) bool {
	if v, ok := attr(e, "display"); ok && strings.TrimSpace(v) == "none" {
		return true
	}
	if v, ok := attr(e, "visibility"); ok && (v == "hidden" || v == "collapse") {
		return true
	}
	if v, ok := attr(e, "style"); ok {
		for _, decl := range strings.Split(v, ";") {
			kv := strings.SplitN(decl, ":", 2)
			if len(kv) == 2 && (strings.TrimSpace(kv[0]) == "display" && strings.TrimSpace(kv[1]) == "none" || strings.TrimSpace(kv[0]) == "visibility" && (strings.TrimSpace(kv[1]) == "hidden" || strings.TrimSpace(kv[1]) == "collapse")) {
				return true
			}
		}
	}
	return !visible
}
func (p *svgParser) element(d *xml.Decoder, e xml.StartElement, m svgMatrix, visible, defs bool) error {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > 256 {
		return errors.New("svg: nesting limit exceeded")
	}
	name := e.Name.Local
	if name == "script" || name == "image" || name == "filter" || name == "foreignObject" {
		return fmt.Errorf("svg: unsafe element <%s>", name)
	}
	if name == "defs" || name == "metadata" || name == "title" || name == "desc" {
		defs = true
	}
	if name == "use" {
		return errors.New("svg: use references are not supported")
	}
	if v, ok := attr(e, "transform"); ok {
		tm, err := svgTransform(v)
		if err != nil {
			return err
		}
		m = m.mul(tm)
	}
	if styleHidden(e, visible) {
		visible = false
	}
	if visible && !defs {
		switch name {
		case "path":
			if s, ok := attr(e, "d"); ok {
				paths, err := svgPath(s)
				if err != nil {
					return err
				}
				for _, path := range paths {
					p.addPath(path, m)
				}
			}
		case "rect":
			q, err := svgRect(e)
			if err != nil {
				return err
			}
			p.addPath(q, m)
		case "line":
			q, err := svgLine(e)
			if err != nil {
				return err
			}
			p.addPath(q, m)
		case "polyline", "polygon":
			q, err := svgPoly(e, name == "polygon")
			if err != nil {
				return err
			}
			p.addPath(q, m)
		case "circle", "ellipse":
			q, err := svgEllipse(e, name == "circle")
			if err != nil {
				return err
			}
			p.addPath(q, m)
		case "svg", "g", "a", "switch", "style", "defs", "metadata", "title", "desc", "clipPath", "mask", "pattern", "linearGradient", "radialGradient", "stop":
		default:
			return fmt.Errorf("svg: unsupported drawing element <%s>", name)
		}
	}
	for {
		t, err := d.Token()
		if err != nil {
			return err
		}
		switch v := t.(type) {
		case xml.StartElement:
			if err := p.element(d, v, m, visible, defs); err != nil {
				return err
			}
		case xml.EndElement:
			if v.Name == e.Name {
				return nil
			}
		case xml.Directive:
			return errors.New("svg: directives are not allowed")
		}
	}
}
func svgNums(e xml.StartElement, names ...string) ([]float64, error) {
	v := make([]float64, len(names))
	for i, n := range names {
		s, ok := attr(e, n)
		if !ok {
			s = "0"
		}
		x, ok := svgLength(s)
		if !ok {
			return nil, fmt.Errorf("svg: invalid %s", n)
		}
		v[i] = x
	}
	return v, nil
}
func svgRect(e xml.StartElement) ([]point, error) {
	v, err := svgNums(e, "x", "y", "width", "height")
	if err != nil {
		return nil, err
	}
	x, y, w, h := v[0], v[1], v[2], v[3]
	if w < 0 || h < 0 {
		return nil, errors.New("svg: negative rectangle size")
	}
	if w == 0 || h == 0 {
		return nil, nil
	}
	return []point{{x, y}, {x + w, y}, {x + w, y + h}, {x, y + h}, {x, y}}, nil
}
func svgLine(e xml.StartElement) ([]point, error) {
	v, err := svgNums(e, "x1", "y1", "x2", "y2")
	if err != nil {
		return nil, err
	}
	return []point{{v[0], v[1]}, {v[2], v[3]}}, nil
}
func svgPoly(e xml.StartElement, close bool) ([]point, error) {
	s, ok := attr(e, "points")
	if !ok {
		return nil, errors.New("svg: missing points")
	}
	v, ok := svgNumbers(s)
	if !ok || len(v) < 4 || len(v)%2 != 0 {
		return nil, errors.New("svg: invalid points")
	}
	q := make([]point, 0, len(v)/2+1)
	for i := 0; i < len(v); i += 2 {
		q = append(q, point{v[i], v[i+1]})
	}
	if close {
		q = append(q, q[0])
	}
	return q, nil
}
func svgEllipse(e xml.StartElement, circle bool) ([]point, error) {
	names := []string{"cx", "cy", "rx", "ry"}
	if circle {
		names = []string{"cx", "cy", "r"}
	}
	v, err := svgNums(e, names...)
	if err != nil {
		return nil, err
	}
	rx, ry := v[2], v[2]
	if !circle {
		ry = v[3]
	}
	if rx < 0 || ry < 0 {
		return nil, errors.New("svg: negative radius")
	}
	if rx == 0 || ry == 0 {
		return nil, nil
	}
	q := make([]point, 33)
	for i := range q {
		a := 2 * math.Pi * float64(i) / 32
		q[i] = point{v[0] + rx*math.Cos(a), v[1] + ry*math.Sin(a)}
	}
	return q, nil
}

func svgTransform(s string) (svgMatrix, error) {
	m := svgIdentity
	s = strings.TrimSpace(s)
	for len(s) > 0 {
		i := strings.IndexByte(s, '(')
		if i < 0 {
			return m, errors.New("svg: invalid transform")
		}
		name := strings.TrimSpace(s[:i])
		j := strings.IndexByte(s[i+1:], ')')
		if j < 0 {
			return m, errors.New("svg: invalid transform")
		}
		v, ok := svgNumbers(s[i+1 : i+1+j])
		if !ok {
			return m, errors.New("svg: invalid transform numbers")
		}
		var n svgMatrix
		switch name {
		case "matrix":
			if len(v) != 6 {
				return m, errors.New("svg: invalid matrix")
			}
			n = svgMatrix{v[0], v[1], v[2], v[3], v[4], v[5]}
		case "translate":
			if len(v) < 1 || len(v) > 2 {
				return m, errors.New("svg: invalid translate")
			}
			n = svgIdentity
			n.e = v[0]
			if len(v) == 2 {
				n.f = v[1]
			}
		case "scale":
			if len(v) < 1 || len(v) > 2 {
				return m, errors.New("svg: invalid scale")
			}
			n = svgIdentity
			n.a = v[0]
			n.d = v[0]
			if len(v) == 2 {
				n.d = v[1]
			}
		case "rotate":
			if len(v) != 1 && len(v) != 3 {
				return m, errors.New("svg: invalid rotate")
			}
			a := v[0] * math.Pi / 180
			n = svgMatrix{a: math.Cos(a), b: math.Sin(a), c: -math.Sin(a), d: math.Cos(a)}
			if len(v) == 3 {
				n = svgIdentity.mul(svgMatrix{e: v[1], f: v[2]}).mul(n).mul(svgMatrix{e: -v[1], f: -v[2]})
			}
		case "skewX", "skewY":
			if len(v) != 1 {
				return m, errors.New("svg: invalid skew")
			}
			t := math.Tan(v[0] * math.Pi / 180)
			n = svgIdentity
			if name == "skewX" {
				n.c = t
			} else {
				n.b = t
			}
		default:
			return m, fmt.Errorf("svg: unsupported transform %q", name)
		}
		m = m.mul(n)
		s = strings.TrimSpace(s[i+j+2:])
	}
	return m, nil
}

// Path tokenizer and flattening.
type svgPathLexer struct {
	s string
	i int
}

func (l *svgPathLexer) skip() {
	for l.i < len(l.s) && (unicode.IsSpace(rune(l.s[l.i])) || l.s[l.i] == ',') {
		l.i++
	}
}
func (l *svgPathLexer) number() (float64, bool) {
	l.skip()
	if l.i >= len(l.s) {
		return 0, false
	}
	start := l.i
	if l.s[l.i] == '+' || l.s[l.i] == '-' {
		l.i++
	}
	digits := false
	for l.i < len(l.s) && l.s[l.i] >= '0' && l.s[l.i] <= '9' {
		l.i++
		digits = true
	}
	if l.i < len(l.s) && l.s[l.i] == '.' {
		l.i++
		for l.i < len(l.s) && l.s[l.i] >= '0' && l.s[l.i] <= '9' {
			l.i++
			digits = true
		}
	}
	if !digits {
		l.i = start
		return 0, false
	}
	if l.i < len(l.s) && (l.s[l.i] == 'e' || l.s[l.i] == 'E') {
		e := l.i
		l.i++
		if l.i < len(l.s) && (l.s[l.i] == '+' || l.s[l.i] == '-') {
			l.i++
		}
		b := l.i
		for l.i < len(l.s) && l.s[l.i] >= '0' && l.s[l.i] <= '9' {
			l.i++
		}
		if b == l.i {
			l.i = e
		}
	}
	v, err := strconv.ParseFloat(l.s[start:l.i], 64)
	return v, err == nil && finiteTrace(v)
}
func svgPath(s string) ([][]point, error) {
	l := svgPathLexer{s: s}
	var paths [][]point
	var out []point
	flush := func() {
		if len(out) > 1 {
			paths = append(paths, out)
		}
		out = nil
	}
	cur, start := point{}, point{}
	prev := byte(0)
	var cubic, quad point
	cmd := byte(0)
	segments := 0
	add := func(p point) {
		if len(out) == 0 || out[len(out)-1] != p {
			out = append(out, p)
		}
	}
	read := func() (float64, error) {
		v, ok := l.number()
		if !ok {
			return 0, errors.New("svg: malformed path data")
		}
		return v, nil
	}
	for {
		l.skip()
		if l.i >= len(s) {
			break
		}
		if (s[l.i] >= 'A' && s[l.i] <= 'Z') || (s[l.i] >= 'a' && s[l.i] <= 'z') {
			cmd = s[l.i]
			l.i++
		}
		if cmd == 0 {
			return nil, errors.New("svg: malformed path data")
		}
		rel := cmd >= 'a' && cmd <= 'z'
		upper := cmd
		if rel {
			upper -= 32
		}
		if upper == 'Z' {
			cur = start
			add(cur)
			prev = 'Z'
			cmd = 0
			continue
		}
		base := cur
		var e error
		xy := func() (point, error) {
			x, e := read()
			if e != nil {
				return point{}, e
			}
			y, e := read()
			if e != nil {
				return point{}, e
			}
			if rel {
				return point{base.x + x, base.y + y}, nil
			}
			return point{x, y}, nil
		}
		switch upper {
		case 'M', 'L', 'T':
			p, e := xy()
			if e != nil {
				return nil, e
			}
			if upper == 'M' {
				flush()
				cur = p
				start = p
				add(p)
				cmd = 'L'
				if rel {
					cmd = 'l'
				}
			} else if upper == 'T' {
				ctrl := cur
				if prev == 'Q' || prev == 'T' {
					ctrl = point{2*cur.x - quad.x, 2*cur.y - quad.y}
				}
				end := p
				for k := 1; k <= 12; k++ {
					t := float64(k) / 12
					u := 1 - t
					add(point{u*u*cur.x + 2*u*t*ctrl.x + t*t*end.x, u*u*cur.y + 2*u*t*ctrl.y + t*t*end.y})
				}
				cur = end
				quad = ctrl
			} else {
				cur = p
				add(p)
			}
			prev = upper
		case 'H', 'V':
			v, e := read()
			if e != nil {
				return nil, e
			}
			if upper == 'H' {
				if rel {
					v += cur.x
				}
				cur.x = v
			} else {
				if rel {
					v += cur.y
				}
				cur.y = v
			}
			add(cur)
			prev = upper
		case 'C', 'S':
			var c1, c2, end point
			if upper == 'C' {
				c1, e = xy()
				if e != nil {
					return nil, e
				}
				c2, e = xy()
				if e != nil {
					return nil, e
				}
			} else {
				c1 = cur
				if prev == 'C' || prev == 'S' {
					c1 = point{2*cur.x - cubic.x, 2*cur.y - cubic.y}
				}
				c2, e = xy()
				if e != nil {
					return nil, e
				}
			}
			end, e = xy()
			if e != nil {
				return nil, e
			}
			from := cur
			for k := 1; k <= 16; k++ {
				t := float64(k) / 16
				u := 1 - t
				add(point{u*u*u*from.x + 3*u*u*t*c1.x + 3*u*t*t*c2.x + t*t*t*end.x, u*u*u*from.y + 3*u*u*t*c1.y + 3*u*t*t*c2.y + t*t*t*end.y})
			}
			cur = end
			cubic = c2
			prev = upper
		case 'Q':
			c, e := xy()
			if e != nil {
				return nil, e
			}
			end, e := xy()
			if e != nil {
				return nil, e
			}
			from := cur
			for k := 1; k <= 12; k++ {
				t := float64(k) / 12
				u := 1 - t
				add(point{u*u*from.x + 2*u*t*c.x + t*t*end.x, u*u*from.y + 2*u*t*c.y + t*t*end.y})
			}
			cur = end
			quad = c
			prev = upper
		case 'A':
			rx, e := read()
			if e != nil {
				return nil, e
			}
			ry, e := read()
			if e != nil {
				return nil, e
			}
			rot, e := read()
			if e != nil {
				return nil, e
			}
			large, e := read()
			if e != nil {
				return nil, e
			}
			sweep, e := read()
			if e != nil {
				return nil, e
			}
			end, e := xy()
			if e != nil {
				return nil, e
			}
			if (large != 0 && large != 1) || (sweep != 0 && sweep != 1) {
				return nil, errors.New("svg: invalid arc flags")
			}
			arcPoints(&out, cur, end, math.Abs(rx), math.Abs(ry), rot, large == 1, sweep == 1)
			cur = end
			prev = 'A'
		default:
			return nil, fmt.Errorf("svg: unsupported path command %q", cmd)
		}
		segments++
		if segments > 10_000 {
			return nil, errors.New("svg: too many path commands")
		}
	}
	flush()
	return paths, nil
}
func arcPoints(out *[]point, p0, p1 point, rx, ry, angle float64, large, sweep bool) {
	if rx == 0 || ry == 0 || p0 == p1 {
		*out = append(*out, p1)
		return
	}
	phi := angle * math.Pi / 180
	co, si := math.Cos(phi), math.Sin(phi)
	dx, dy := (p0.x-p1.x)/2, (p0.y-p1.y)/2
	xp, yp := co*dx+si*dy, -si*dx+co*dy
	lam := xp*xp/(rx*rx) + yp*yp/(ry*ry)
	if lam > 1 {
		z := math.Sqrt(lam)
		rx *= z
		ry *= z
	}
	num := rx*rx*ry*ry - rx*rx*yp*yp - ry*ry*xp*xp
	den := rx*rx*yp*yp + ry*ry*xp*xp
	if den == 0 {
		*out = append(*out, p1)
		return
	}
	factor := math.Sqrt(math.Max(0, num/den))
	if large == sweep {
		factor = -factor
	}
	cxp := factor * rx * yp / ry
	cyp := -factor * ry * xp / rx
	cx := co*cxp - si*cyp + (p0.x+p1.x)/2
	cy := si*cxp + co*cyp + (p0.y+p1.y)/2
	u := point{(xp - cxp) / rx, (yp - cyp) / ry}
	v := point{(-xp - cxp) / rx, (-yp - cyp) / ry}
	start := math.Atan2(u.y, u.x)
	delta := math.Atan2(u.x*v.y-u.y*v.x, u.x*v.x+u.y*v.y)
	if !sweep && delta > 0 {
		delta -= 2 * math.Pi
	}
	if sweep && delta < 0 {
		delta += 2 * math.Pi
	}
	n := int(math.Ceil(math.Abs(delta) / (math.Pi / 12)))
	if n < 1 {
		n = 1
	}
	if n > 24 {
		n = 24
	}
	for i := 1; i <= n; i++ {
		t := start + delta*float64(i)/float64(n)
		*out = append(*out, point{cx + co*rx*math.Cos(t) - si*ry*math.Sin(t), cy + si*rx*math.Cos(t) + co*ry*math.Sin(t)})
	}
}
func traceSVGPaths(ctx context.Context, art svgArtwork, opt traceOptions, toleranceMM float64) ([][]point, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !finiteTrace(art.Width) || !finiteTrace(art.Height) || art.Width <= 0 || art.Height <= 0 ||
		!finiteTrace(opt.WidthMM) || !finiteTrace(opt.HeightMM) || opt.WidthMM <= 0 || opt.HeightMM <= 0 ||
		!finiteTrace(toleranceMM) || toleranceMM < 0 ||
		!finiteTrace(opt.MinStrokeMM) || opt.MinStrokeMM < 0 {
		return nil, errors.New("svg: invalid vector dimensions or optimization settings")
	}

	steps := ((opt.Preprocess.RotateSteps % 4) + 4) % 4
	width, height := art.Width, art.Height
	if steps%2 != 0 {
		width, height = height, width
	}
	paths := make([][]point, 0, len(art.Paths))
	for _, src := range art.Paths {
		if len(src) < 2 {
			continue
		}
		dst := make([]point, 0, len(src))
		for i, p := range src {
			if i&4095 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			switch steps {
			case 1:
				p.x, p.y = art.Height-p.y, p.x
			case 2:
				p.x, p.y = art.Width-p.x, art.Height-p.y
			case 3:
				p.x, p.y = p.y, art.Width-p.x
			}
			p = point{p.x * opt.WidthMM / width, opt.HeightMM - p.y*opt.HeightMM/height}
			if !finiteTrace(p.x) || !finiteTrace(p.y) {
				return nil, errors.New("svg: vector path contains invalid coordinates")
			}
			if len(dst) == 0 || dst[len(dst)-1] != p {
				dst = append(dst, p)
			}
		}
		dst = simplifySVGPath(dst, toleranceMM)
		if len(dst) >= 2 {
			paths = append(paths, dst)
		}
	}
	if opt.MinStrokeMM > 0 {
		paths = filterShortPaths(paths, opt.MinStrokeMM)
	}
	return expandContours(ctx, paths, opt)
}

func simplifySVGPath(src []point, tolerance float64) []point {
	if len(src) < 3 || tolerance <= 0 {
		return src
	}
	keep := make([]bool, len(src))
	keep[0], keep[len(src)-1] = true, true
	stack := [][2]int{{0, len(src) - 1}}
	tolerance2 := tolerance * tolerance
	for len(stack) > 0 {
		last := len(stack) - 1
		start, end := stack[last][0], stack[last][1]
		stack = stack[:last]
		farthest, distance := 0, tolerance2
		for i := start + 1; i < end; i++ {
			d := svgPointSegmentDistance2(src[i], src[start], src[end])
			if d > distance {
				farthest, distance = i, d
			}
		}
		if farthest != 0 {
			keep[farthest] = true
			stack = append(stack, [2]int{start, farthest}, [2]int{farthest, end})
		}
	}
	dst := make([]point, 0, len(src))
	for i, p := range src {
		if keep[i] {
			dst = append(dst, p)
		}
	}
	return dst
}

func svgPointSegmentDistance2(p, a, b point) float64 {
	dx, dy := b.x-a.x, b.y-a.y
	length2 := dx*dx + dy*dy
	if length2 == 0 {
		dx, dy = p.x-a.x, p.y-a.y
		return dx*dx + dy*dy
	}
	t := ((p.x-a.x)*dx + (p.y-a.y)*dy) / length2
	t = max(0, min(1, t))
	dx = p.x - (a.x + t*dx)
	dy = p.y - (a.y + t*dy)
	return dx*dx + dy*dy
}
