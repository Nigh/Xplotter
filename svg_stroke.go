package main

import (
	"encoding/xml"
	"image/color"
	"math"
	"strconv"
	"strings"

	"golang.org/x/image/colornames"
)

const svgStrokeProblem = "SVG 描边无法解析，请将样式表或渐变转换为内联纯色描边"

func (art *svgArtwork) stroke(i int) (tracePixel, bool) {
	if art == nil || art.strokeProblem != "" || i < 0 || i >= len(art.strokes) {
		return tracePixel{}, false
	}
	r, g, b, a := art.strokes[i].RGBA()
	paper := 65535 - a + 128
	c := tracePixel{uint8((r + paper) / 257), uint8((g + paper) / 257), uint8((b + paper) / 257)}
	return c, c != (tracePixel{255, 255, 255})
}

// Keep alpha unrounded until the element and all its ancestors are applied.
// NaN marks unsupported values; an overriding child may still be drawable.
type svgPaint struct {
	r, g, b uint8
	alpha   float64
}

type svgStrokeStyle struct {
	stroke, color        svgPaint
	currentColor         bool
	width, strokeOpacity float64
	opacity, ownOpacity  float64 // accumulated opacity and the local value for explicit inherit
}

func (s svgStrokeStyle) child(e xml.StartElement, viewportWidth, viewportHeight float64) svgStrokeStyle {
	stroke, ink, width, strokeOpacity, opacity := "inherit", "inherit", "inherit", "inherit", "1"
	set := func(name, value string) {
		switch name {
		case "stroke":
			stroke = value
		case "color":
			ink = value
		case "stroke-width":
			width = value
		case "stroke-opacity":
			strokeOpacity = value
		case "opacity":
			opacity = value
		}
	}
	for _, a := range e.Attr {
		set(a.Name.Local, a.Value)
	}
	if style, ok := attr(e, "style"); ok {
		for decl := range strings.SplitSeq(style, ";") {
			if name, value, ok := strings.Cut(decl, ":"); ok {
				set(strings.ToLower(strings.TrimSpace(name)), value)
			}
		}
	}
	clean := func(v string) string { return strings.ToLower(strings.TrimSpace(v)) }
	if v := clean(ink); v != "inherit" && v != "currentcolor" {
		s.color = svgSolidColor(v)
	}
	if v := clean(stroke); v != "inherit" {
		s.currentColor = v == "currentcolor"
		switch v {
		case "none", "currentcolor":
			s.stroke = svgPaint{}
		default:
			s.stroke = svgSolidColor(v)
		}
	}
	if v := clean(width); v != "inherit" {
		value, percent := strings.CutSuffix(v, "%")
		w, ok := svgLength(value)
		if percent {
			w *= math.Hypot(viewportWidth, viewportHeight) / (100 * math.Sqrt2)
		}
		if !ok || w < 0 {
			w = math.NaN()
		}
		s.width = w
	}
	if v := clean(strokeOpacity); v != "inherit" {
		s.strokeOpacity = svgFraction(v, 1)
	}
	if v := clean(opacity); v != "inherit" {
		s.ownOpacity = svgFraction(v, 1)
	}
	s.opacity *= s.ownOpacity
	return s
}

func (s svgStrokeStyle) resolve() (color.NRGBA, bool) {
	paint := s.stroke
	if s.currentColor {
		paint = s.color
	}
	if paint.alpha == 0 || s.width == 0 || s.strokeOpacity == 0 || s.opacity == 0 {
		return color.NRGBA{}, true
	}
	alpha := paint.alpha * s.strokeOpacity * s.opacity
	if !finiteTrace(alpha) || !finiteTrace(s.width) {
		return color.NRGBA{}, false
	}
	return color.NRGBA{R: paint.r, G: paint.g, B: paint.b, A: uint8(math.Round(alpha * 255))}, true
}

func svgFraction(v string, scale float64) float64 {
	if strings.HasSuffix(v, "%") {
		v, scale = v[:len(v)-1], 100
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil || !finiteTrace(n) || n < 0 || n > scale || strings.ContainsAny(v, "_xX") {
		return math.NaN()
	}
	return n / scale
}

func svgSolidColor(v string) svgPaint {
	bad := svgPaint{alpha: math.NaN()}
	if v == "transparent" {
		return svgPaint{}
	}
	if c, ok := colornames.Map[v]; ok {
		return svgPaint{c.R, c.G, c.B, 1}
	}
	if digits, ok := strings.CutPrefix(v, "#"); ok {
		step := 1
		switch len(digits) {
		case 3, 4:
		case 6, 8:
			step = 2
		default:
			return bad
		}
		rgba := [4]uint8{0, 0, 0, 255}
		for i := 0; i < len(digits); i += step {
			n, err := strconv.ParseUint(digits[i:i+step], 16, 8)
			if err != nil {
				return bad
			}
			if step == 1 {
				n *= 17
			}
			rgba[i/step] = uint8(n)
		}
		return svgPaint{rgba[0], rgba[1], rgba[2], float64(rgba[3]) / 255}
	}
	name, args, ok := strings.Cut(v, "(")
	if !ok || (name != "rgb" && name != "rgba") || !strings.HasSuffix(args, ")") {
		return bad
	}
	args = args[:len(args)-1]
	alpha := 1.0
	var channels [3]string
	if strings.Contains(args, ",") {
		for i := range channels {
			channels[i], args, ok = strings.Cut(args, ",")
			if i < 2 && !ok {
				return bad
			}
		}
		if ok {
			alpha = svgFraction(strings.TrimSpace(args), 1)
		}
	} else {
		rgb, a, hasAlpha := strings.Cut(args, "/")
		if hasAlpha {
			alpha = svgFraction(strings.TrimSpace(a), 1)
		}
		i := 0
		for field := range strings.FieldsSeq(rgb) {
			if i == len(channels) {
				return bad
			}
			channels[i] = field
			i++
		}
	}
	var rgb [3]uint8
	for i, channel := range channels {
		x := svgFraction(strings.TrimSpace(channel), 255)
		if !finiteTrace(x) {
			return bad
		}
		rgb[i] = uint8(math.Round(255 * x))
	}
	return svgPaint{rgb[0], rgb[1], rgb[2], alpha}
}
