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
	"slices"
	"strconv"
	"strings"
	"unicode"
)

type svgArtwork struct {
	Width, Height float64
	Paths         [][]point
	strokes       []color.NRGBA // aligned with Paths, before compositing on paper
	strokeWidths  []float64     // transformed widths in viewBox units
	strokeProblem string
	// Only curved paths need source geometry in addition to their preview.
	curved map[int]svgPathData
}

type svgPathData struct {
	knots  []point
	curves []svgCurve
}

type svgCurve struct {
	end    int // index of the endpoint in knots
	c1, c2 point
	arc    *svgArc // nil for cubic Béziers
}

type svgArc struct {
	ellipse      svgMatrix // maps the unit circle to the transformed ellipse
	start, sweep float64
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
	stroke        svgStrokeStyle
	points, depth int
	err           error
}

func (p *svgParser) token(d *xml.Decoder) (xml.Token, error) {
	t, err := d.Token()
	if pi, ok := t.(xml.ProcInst); ok && pi.Target == "xml-stylesheet" {
		p.out.strokeProblem = svgStrokeProblem
	}
	return t, err
}

func decodeSVG(src io.Reader) (svgArtwork, error) {
	if src == nil {
		return svgArtwork{}, errors.New("svg: nil reader")
	}
	input := &io.LimitedReader{R: src, N: traceMaxBytes + 1}
	dec := xml.NewDecoder(input)
	p := svgParser{stroke: svgStrokeStyle{
		color: svgPaint{alpha: 1}, width: 1, strokeOpacity: 1, opacity: 1, ownOpacity: 1,
	}}
	var root xml.StartElement
	for {
		t, err := p.token(dec)
		if err != nil {
			return svgArtwork{}, fmt.Errorf("svg: XML: %w", err)
		}
		if _, ok := t.(xml.Directive); ok {
			return svgArtwork{}, errors.New("svg: directives are not allowed")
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
	p.out.Width, p.out.Height = w, h
	rootMatrix := svgMatrix{a: 1, d: 1, e: -x, f: -y}
	if err := p.element(dec, root, rootMatrix, true, false); err != nil {
		return svgArtwork{}, err
	}
	// Consume the trailer too: malformed XML and oversized files can otherwise
	// hide behind a valid closing tag.
	for {
		t, err := p.token(dec)
		if input.N == 0 {
			return svgArtwork{}, errors.New("svg: file exceeds 128 MiB limit")
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return svgArtwork{}, fmt.Errorf("svg: XML: %w", err)
		}
		switch v := t.(type) {
		case xml.Directive, xml.StartElement:
			return svgArtwork{}, errors.New("svg: unexpected content after root")
		case xml.CharData:
			if len(bytes.TrimSpace(v)) != 0 {
				return svgArtwork{}, errors.New("svg: unexpected text after root")
			}
		}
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
func (p *svgParser) addPath(data svgPathData, m svgMatrix) {
	path := data.knots
	if len(path) == 0 || p.err != nil {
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
	if len(data.curves) != 0 {
		for i := range data.curves {
			c := &data.curves[i]
			if c.arc != nil {
				c.arc.ellipse = m.mul(c.arc.ellipse)
			} else {
				c.c1, c.c2 = m.apply(c.c1), m.apply(c.c2)
			}
		}
		// The source preview needs subpixel accuracy, not plotter accuracy.
		tol := max(p.out.Width, p.out.Height) / (4 * traceMaxSide)
		path, p.err = data.flatten(context.Background(), svgIdentity, tol, svgMaxPoints-p.points)
		if p.err != nil {
			return
		}
		if p.out.curved == nil {
			p.out.curved = make(map[int]svgPathData)
		}
		p.out.curved[len(p.out.Paths)] = data
	}
	p.points += len(path)
	p.out.Paths = append(p.out.Paths, path)
	stroke, ok := p.stroke.resolve()
	if !ok {
		p.out.strokeProblem = svgStrokeProblem
	}
	p.out.strokes = append(p.out.strokes, stroke)
	// Use the narrowest scale for skewed or non-uniform transformations.
	scale := math.Abs(math.Hypot(m.a+m.d, m.b-m.c)-math.Hypot(m.a-m.d, m.b+m.c)) / 2
	p.out.strokeWidths = append(p.out.strokeWidths, p.stroke.width*scale)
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
	parent := p.stroke
	p.depth++
	defer func() {
		p.depth--
		p.stroke = parent
	}()
	if p.depth > 256 {
		return errors.New("svg: nesting limit exceeded")
	}
	name := e.Name.Local
	if name == "style" {
		p.out.strokeProblem = svgStrokeProblem
	}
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
		p.stroke = parent.child(e, p.out.Width, p.out.Height)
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
			p.addPath(svgPathData{knots: q}, m)
		case "line":
			q, err := svgLine(e)
			if err != nil {
				return err
			}
			p.addPath(svgPathData{knots: q}, m)
		case "polyline", "polygon":
			q, err := svgPoly(e, name == "polygon")
			if err != nil {
				return err
			}
			p.addPath(svgPathData{knots: q}, m)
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
		if p.err != nil {
			return p.err
		}
	}
	for {
		t, err := p.token(d)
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
func svgEllipse(e xml.StartElement, circle bool) (svgPathData, error) {
	names := []string{"cx", "cy", "rx", "ry"}
	if circle {
		names = []string{"cx", "cy", "r"}
	}
	v, err := svgNums(e, names...)
	if err != nil {
		return svgPathData{}, err
	}
	rx, ry := v[2], v[2]
	if !circle {
		ry = v[3]
	}
	if rx < 0 || ry < 0 {
		return svgPathData{}, errors.New("svg: negative radius")
	}
	if rx == 0 || ry == 0 {
		return svgPathData{}, nil
	}
	start := point{v[0] + rx, v[1]}
	arc := &svgArc{ellipse: svgMatrix{a: rx, d: ry, e: v[0], f: v[1]}, sweep: 2 * math.Pi}
	return svgPathData{knots: []point{start, start}, curves: []svgCurve{{end: 1, arc: arc}}}, nil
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
				n.e = v[1] - n.a*v[1] - n.c*v[2]
				n.f = v[2] - n.b*v[1] - n.d*v[2]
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
func svgPath(s string) ([]svgPathData, error) {
	l := svgPathLexer{s: s}
	var paths []svgPathData
	var out []point
	var curves []svgCurve
	flush := func() {
		if len(out) > 1 {
			paths = append(paths, svgPathData{knots: out, curves: curves})
		}
		out, curves = nil, nil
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
	curve := func(end point, c svgCurve) {
		if len(out) == 0 {
			add(cur)
		}
		c.end = len(out)
		curves = append(curves, c)
		out = append(out, end)
	}
	quadratic := func(ctrl, end point) {
		// Degree elevation is exact; all Béziers share one flatness test.
		third := func(p point) point {
			return point{p.x/3 + (2.0/3)*ctrl.x, p.y/3 + (2.0/3)*ctrl.y}
		}
		curve(end, svgCurve{c1: third(cur), c2: third(end)})
		quad = ctrl
		cur = end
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
		segments++
		if segments > 10_000 {
			return nil, errors.New("svg: too many path commands")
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
				quadratic(ctrl, p)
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
			curve(end, svgCurve{c1: c1, c2: c2})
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
			quadratic(c, end)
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
			if rx == 0 || ry == 0 || cur == end {
				add(end)
			} else {
				arc := svgEndpointArc(cur, end, math.Abs(rx), math.Abs(ry), rot, large == 1, sweep == 1)
				curve(end, svgCurve{arc: arc})
			}
			cur = end
			prev = 'A'
		default:
			return nil, fmt.Errorf("svg: unsupported path command %q", cmd)
		}
	}
	flush()
	return paths, nil
}

func svgEndpointArc(p0, p1 point, rx, ry, angle float64, large, sweep bool) *svgArc {
	si, co := math.Sincos(math.Mod(angle, 360) * (math.Pi / 180))
	dx, dy := (p0.x-p1.x)/2, (p0.y-p1.y)/2
	xp, yp := co*dx+si*dy, -si*dx+co*dy
	// Normalize before correcting undersized radii to avoid fourth powers.
	x, y := xp/rx, yp/ry
	r := math.Hypot(x, y)
	if r > 1 {
		rx, ry = rx*r, ry*r
	}
	factor := math.Sqrt(max(0, 1-r*r))
	if large == sweep {
		factor = -factor
	}
	cxp := factor * rx * (y / r)
	cyp := -factor * ry * (x / r)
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
	return &svgArc{ellipse: svgMatrix{co * rx, si * rx, -si * ry, co * ry, cx, cy}, start: start, sweep: delta}
}

type svgFlattener struct {
	ctx       context.Context
	points    []point
	limit     int
	tolerance float64
}

func (f *svgFlattener) add(p point) error {
	if len(f.points) >= f.limit {
		return errors.New("svg: too many points")
	}
	if len(f.points)&1023 == 0 {
		if err := f.ctx.Err(); err != nil {
			return err
		}
	}
	if !finiteTrace(p.x) || !finiteTrace(p.y) {
		return errors.New("svg: vector path contains invalid coordinates")
	}
	f.points = append(f.points, p)
	return nil
}

func (f *svgFlattener) cubic(a, b, c, d point, depth int) error {
	// A Bézier stays inside its control hull. Test against the segment, not
	// its infinite line, so collinear reversals and closed loops survive.
	tol2 := f.tolerance * f.tolerance
	if segmentDistanceSquared(b, a, d) <= tol2 && segmentDistanceSquared(c, a, d) <= tol2 {
		return f.add(d)
	}
	if depth >= 32 {
		return errors.New("svg: curve subdivision limit exceeded")
	}
	mid := func(p, q point) point { return point{p.x*.5 + q.x*.5, p.y*.5 + q.y*.5} }
	ab, bc, cd := mid(a, b), mid(b, c), mid(c, d)
	left, right := mid(ab, bc), mid(bc, cd)
	center := mid(left, right)
	if err := f.cubic(a, ab, left, center, depth+1); err != nil {
		return err
	}
	return f.cubic(center, right, cd, d, depth+1)
}

func (f *svgFlattener) arc(arc *svgArc, m svgMatrix, end point) error {
	m = m.mul(arc.ellipse)
	// Largest singular value bounds how far this affine map can stretch
	// a unit-circle chord error, including under shear and unequal scaling.
	r := (math.Hypot(m.a+m.d, m.b-m.c) + math.Hypot(m.a-m.d, m.b+m.c)) * .5
	if !finiteTrace(r) || !finiteTrace(arc.start) || !finiteTrace(arc.sweep) || !finiteTrace(m.e) || !finiteTrace(m.f) {
		return errors.New("svg: invalid arc")
	}
	if r == 0 {
		return f.add(end)
	}
	// r*(1-cos(step/2)) <= tolerance, without cancellation for small steps.
	step := 4 * math.Asin(math.Sqrt(min(.5, f.tolerance/r*.5)))
	count := max(1, math.Ceil(math.Abs(arc.sweep)/step))
	if math.Abs(arc.sweep) == 2*math.Pi {
		count = 4 * math.Ceil(count/4) // include all four axis endpoints
	}
	if !finiteTrace(count) || count > float64(f.limit-len(f.points)) {
		return errors.New("svg: too many points")
	}
	n := int(count)
	f.points = slices.Grow(f.points, n)
	for i := 1; i < n; i++ {
		s, c := math.Sincos(arc.start + arc.sweep*float64(i)/float64(n))
		if err := f.add(m.apply(point{c, s})); err != nil {
			return err
		}
	}
	return f.add(end)
}

func (data svgPathData) flatten(ctx context.Context, m svgMatrix, tolerance float64, limit int) ([]point, error) {
	if len(data.knots) > limit {
		return nil, errors.New("svg: too many points")
	}
	f := svgFlattener{ctx: ctx, points: make([]point, 0, len(data.knots)), limit: limit, tolerance: tolerance}
	curves := data.curves
	for i, p := range data.knots {
		end := m.apply(p)
		var err error
		if len(curves) == 0 || curves[0].end != i {
			err = f.add(end)
		} else {
			c := curves[0]
			curves = curves[1:]
			if c.arc != nil {
				err = f.arc(c.arc, m, end)
			} else {
				err = f.cubic(f.points[len(f.points)-1], m.apply(c.c1), m.apply(c.c2), end, 0)
			}
		}
		if err != nil {
			return nil, err
		}
	}
	return f.points, nil
}

func traceSVGPaths(ctx context.Context, art svgArtwork, opt traceOptions, toleranceMM float64) ([][]point, error) {
	return traceSVGLayer(ctx, art, opt, toleranceMM, nil)
}

func traceSVGLayer(ctx context.Context, art svgArtwork, opt traceOptions, toleranceMM float64, span *vectorSpan) ([][]point, error) {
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

	w, h := opt.WidthMM, opt.HeightMM
	var m svgMatrix
	switch opt.Preprocess.RotateSteps & 3 {
	case 0:
		m = svgMatrix{a: w / art.Width, d: -h / art.Height, f: h}
	case 1:
		m = svgMatrix{b: -h / art.Width, c: -w / art.Height, e: w, f: h}
	case 2:
		m = svgMatrix{a: -w / art.Width, d: h / art.Height, e: w}
	case 3:
		m = svgMatrix{b: h / art.Width, c: w / art.Height}
	}
	paths := make([][]point, 0, len(art.Paths))
	remaining := svgMaxPoints
	for i, src := range art.Paths {
		if len(src) < 2 {
			continue
		}
		data, curved := art.curved[i]
		flatness, simplifyMM := toleranceMM, toleranceMM
		if !curved {
			data.knots = src
		} else if toleranceMM == 0 {
			// Zero disables simplification, but still needs a finite chord error.
			flatness = minArcToleranceMM
		} else {
			// Bound total deviation from the original, not just from the samples.
			flatness, simplifyMM = toleranceMM/2, toleranceMM/2
		}
		dst, err := data.flatten(ctx, m, flatness, remaining)
		if err != nil {
			return nil, err
		}
		remaining -= len(dst)
		dst, err = simplify(ctx, slices.Compact(dst), simplifyMM)
		if err != nil {
			return nil, err
		}
		if len(dst) < 2 || !reachesLength(dst, opt.MinStrokeMM) {
			continue
		}
		if span != nil && i != len(paths) {
			// No source table is needed until filtering shifts an index.
			if span.sources == nil {
				span.sources = make([]int, len(paths), len(art.Paths))
				for j := range span.sources {
					span.sources[j] = j
				}
			}
			span.sources = append(span.sources, i)
		}
		paths = append(paths, dst)
	}
	return expandContours(ctx, paths, opt)
}
