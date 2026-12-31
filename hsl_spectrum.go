package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var hslNames = [...]string{"色相", "饱和度", "亮度"}

// An editor is a draft, not a palette. Only 保存范围 publishes a hatch rule.
type hslEditor struct {
	panel     ui.Element
	index     int
	rule      hatchRule
	fields    [6]*ui.Signal[string]
	hueOrigin *ui.Signal[int]
	mode      *ui.Signal[int]
	picker    hslPicker
}

func newHSLEditor(index int, rule hatchRule) *hslEditor {
	d := &hslEditor{index: index, rule: rule, mode: ui.NewSignal(hslHighlight), hueOrigin: ui.NewSignal(rule.bounds.spectrumOrigin())}
	for i, n := range rule.bounds.values() {
		d.fields[i] = ui.NewSignal(strconv.Itoa(n))
	}
	d.picker.count = ui.NewSignal(0)
	d.picker.hover = ui.NewSignal(hslSwatch{})
	return d
}

func (b hslRange) values() [6]int {
	return [6]int{b.HMin, b.HMax, b.SMin, b.SMax, b.LMin, b.LMax}
}

func (d *hslEditor) showSelection() {
	if d.mode.Peek() == hslOriginal {
		d.mode.Set(hslHighlight)
	}
}

func (d *hslEditor) manualEdit() {
	d.forgetSamples()
	d.showSelection()
}

func (d *hslEditor) fieldValues() (values [6]string) {
	for i, f := range d.fields {
		values[i] = f.Peek()
	}
	return
}

func (d *hslEditor) restoreFields(values [6]string) {
	for i, v := range values {
		d.fields[i].Set(v)
	}
}

func (d *hslEditor) setBounds(b hslRange) {
	for i, n := range b.values() {
		d.fields[i].Set(strconv.Itoa(n))
	}
}

func (d *hslEditor) readBounds() (hslRange, string) {
	var v [6]int
	for i, field := range d.fields {
		n, err := strconv.Atoi(strings.TrimSpace(field.Get()))
		if err != nil {
			return hslRange{}, hslNames[i/2] + "请填写整数"
		}
		v[i] = n
	}
	b := hslRange{v[0], v[1], v[2], v[3], v[4], v[5]}
	if err := b.validate(); err != nil {
		return hslRange{}, err.Error()
	}
	return b, ""
}

// Hue in degrees; saturation and lightness in [0,1]. Only the UI needs
// inverse conversion: picking and printing both use tracePixel.hsl.
func spectrumColor(h, sat, light float64) color.RGBA {
	a := sat * min(light, 1-light)
	channel := func(n float64) uint8 {
		k := math.Mod(n+h/30, 12)
		return uint8(math.Round(255 * (light - a*max(-1, min(k-3, 9-k, 1)))))
	}
	return color.RGBA{channel(0), channel(8), channel(4), 255}
}

func hueSpectrum(offset int) *ui.Bitmap {
	img := image.NewRGBA(image.Rect(0, 0, 360, 101))
	for y := range 101 {
		for x := range 360 {
			img.SetRGBA(x, y, spectrumColor(float64(x+offset), float64(100-y)/100, .5))
		}
	}
	return ui.NewBitmap(img)
}

func (b hslRange) hueWidth() int {
	if b.HMax < b.HMin {
		return 360 - b.HMin + b.HMax
	}
	return b.HMax - b.HMin
}

// Put the seam outside the sampled arc. Center red when possible. A long
// arc may cover both 0° and 180°; then cut in the middle of the unused gap.
func (b hslRange) spectrumOrigin() int {
	if (b.hue(0) || b.hue(359)) && !b.hue(180) {
		return 180
	}
	if b.HMin > b.HMax {
		return (b.HMin + b.HMax) / 2
	}
	return 0
}

func lightSpectrum(b hslRange) *ui.Bitmap {
	img := image.NewRGBA(image.Rect(0, 0, 101, 1))
	hue, sat := float64(b.HMin)+float64(b.hueWidth())/2, float64(b.SMin+b.SMax)/200
	if b.hueWidth() == 360 {
		sat = 0
	}
	for x := range 101 {
		img.SetRGBA(x, 0, spectrumColor(hue, sat, float64(x)/100))
	}
	return ui.NewBitmap(img)
}

func hslSpectrum(a *appState, d *hslEditor) {
	ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
		label := "框选色相与饱和度"
		if d.index >= 0 {
			label = fmt.Sprintf("编辑范围 %d", d.index+1)
		}
		ui.Text(label).Style(checkboxLabelStyle, s.FontWeight(s.Semibold), s.Grow(1))
		ui.Button(func() string {
			if d.hueOrigin.Get() != 0 {
				return "还原色谱"
			}
			return "平移色谱"
		}).Style(s.Padding(4, 8)).Tooltip("平移色谱，方便框选跨 0° 的红色。不会改变范围。").OnClick(func() {
			if d.hueOrigin.Peek() != 0 {
				d.hueOrigin.Set(0)
				return
			}
			b, _ := d.readBounds()
			shift := b.spectrumOrigin()
			if shift == 0 {
				shift = 180
			}
			d.hueOrigin.Set(shift)
		})
		ui.Button("重置").Label("重置范围").Style(s.Padding(4, 8)).Tooltip("恢复全部色彩，清空取色记录").OnClick(func() {
			d.manualEdit()
			d.hueOrigin.Set(0)
			d.setBounds(fullHSL())
		})
	})
	ui.Text("横向色相 · 向上更鲜艳 · 拖动角点微调").Style(hintStyle)
	plane := spectrumControl(d, false)
	var strip ui.Element
	ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text("L 亮度").Style(checkboxLabelStyle)
		strip = spectrumControl(d, true)
	})
	ui.Watch(func() hslRange {
		b, _ := d.readBounds()
		return b
	}, func(b, _ hslRange) {
		plane.Repaint()
		strip.Repaint()
		if a.canvas.Valid() {
			a.canvas.Repaint()
		}
	})
	ui.Watch(d.hueOrigin.Get, func(_, _ int) { plane.Repaint() })
	ui.Watch(d.picker.hover.Get, func(_, _ hslSwatch) {
		plane.Repaint()
		strip.Repaint()
	})
}

// Coordinates are integer bin edges. A wrapped hue has x1 > 360; the
// two pieces share one pair of real edges and never get handles at the seam.
type spectrumBox struct{ x0, x1, y0, y1 int }

func (b hslRange) spectrumBox(offset int, light bool) spectrumBox {
	if light {
		return spectrumBox{b.LMin, b.LMax, 0, 100}
	}
	lo := (b.HMin + 360 - offset) % 360
	if b.hueWidth() == 360 {
		lo = 0
	}
	return spectrumBox{lo, lo + b.hueWidth(), 100 - b.SMax, 100 - b.SMin}
}

func spectrumControl(d *hslEditor, light bool) ui.Element {
	name, width, height := "色相与饱和度色谱", 360, 104
	if light {
		name, width, height = "亮度色带", 100, 24
	}
	offset := func() int {
		if light {
			return 0
		}
		return d.hueOrigin.Peek()
	}
	var bitmap *ui.Bitmap
	var key hslRange
	el := ui.Box().Role(ui.RoleImage).Label(name).Style(s.Height(height), s.Grow(1), s.NoShrink(true), s.Cursor(s.CursorCrosshair))
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		b, problem := d.readBounds()
		if problem != "" {
			b = fullHSL()
		}
		// Saturation and hue are shown at 50% lightness, including when
		// picking pure white or black. The lower strip shows the third axis.
		shift := offset()
		if light {
			k := b
			k.LMin, k.LMax = 0, 0
			if bitmap == nil || key != k {
				bitmap, key = lightSpectrum(b), k
			}
		} else if bitmap == nil || key.HMin != shift {
			bitmap, key.HMin = hueSpectrum(shift), shift
		}
		p.Image(bitmap, r, ui.FillBox)
		if problem == "" {
			b.spectrumBox(shift, light).paint(p, r, width, light)
		}
		if c := d.picker.hover.Peek(); c.valid {
			// Locate the source color without changing the selection.
			h, sat, l := c.rgb.hsl()
			x, y := float32((h+360-shift)%360)/360, float32(100-sat)/100
			if light {
				x, y = float32(l)/100, .5
			}
			cx := max(r.X+5, min(r.X+r.W-5, r.X+x*r.W))
			cy := max(r.Y+5, min(r.Y+r.H-5, r.Y+y*r.H))
			ring := ui.Rect{X: cx - 5, Y: cy - 5, W: 10, H: 10}
			p.Fill(ring, s.RGB(c.rgb.r, c.rgb.g, c.rgb.b), 5)
			p.Border(ring, s.Hex("#101820"), 2.5, 5)
			p.Border(ring, s.Hex("#ffffff"), 1, 5)
		}
	})
	var original [6]string
	var b hslRange
	var anchorX, anchorY, cornerX, cornerY, mode int
	var grab ui.Point
	var dragging, resize bool
	el.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerCancel {
			if dragging {
				d.restoreFields(original)
				d.mode.Set(mode)
				dragging = false
			}
			return
		}
		r := el.Bounds()
		if ev.Button != 0 || r.Empty() {
			return
		}
		bin := func(v, span float32, n int) int {
			// Fully saturated and neutral colors sit on the very edges.
			if v < 2 {
				return 0
			}
			if v >= span-2 {
				return n - 1
			}
			return int(v / span * float32(n))
		}
		x, y := bin(ev.X, r.W, width), bin(ev.Y, r.H, 100)
		shift := offset()
		if ev.Kind == ui.PointerPress {
			original, mode = d.fieldValues(), d.mode.Peek()
			b, _ = d.readBounds()
			if b == (hslRange{}) {
				b = fullHSL()
			}
			dragging, resize = true, false
			anchorX, anchorY = x, y
			box := b.spectrumBox(shift, light)
			if box.x1-box.x0 < width || box.y1-box.y0 < 100 {
				ax, cx, nearX := spectrumHandle(ev.X, r.W, width, box.x0, box.x1)
				ay, cy, nearY := spectrumHandle(ev.Y, r.H, 100, box.y0, box.y1)
				if nearX && (light || nearY) {
					resize, grab = true, ev.Window
					anchorX, anchorY, cornerX, cornerY = ax, ay, cx, cy
				}
			}
		}
		if !dragging {
			return
		}
		if resize {
			// Move from the exact bin edge, not the pointer location in the
			// handle. Selecting a handle without moving must not shift the box.
			move := func(value, n int, delta, span float32) int {
				base := value / n * n
				return max(base, min(base+n-1, value+int(math.Round(float64(delta/span)*float64(n)))))
			}
			x = move(cornerX, width, ev.Window.X-grab.X, r.W)
			x = max(anchorX-width+1, min(anchorX+width-1, x))
			y = move(cornerY, 100, ev.Window.Y-grab.Y, r.H)
		}
		out := b
		lo, hi := min(anchorX, x), max(anchorX, x)+1
		if light {
			out.LMin, out.LMax = lo, hi
		} else {
			out.HMin, out.HMax = (lo+shift)%360, (hi+shift-1)%360+1
			if hi-lo == 360 {
				out.HMin, out.HMax = 0, 360
			} else if resize && b.HMax == 0 && out.HMax == 360 {
				out.HMax = 0
			}
			out.SMin, out.SMax = 99-max(y, anchorY), 100-min(y, anchorY)
		}
		if out != b || !resize {
			d.showSelection()
		}
		d.setBounds(out)
		if ev.Kind == ui.PointerRelease {
			dragging = false
			if out != b || !resize {
				d.forgetSamples()
			}
		}
	})
	return el
}

// Return the fixed and moving bins, retaining continuous coordinates across
// the hue seam. Only the distance on screen wraps, not the selection.
func spectrumHandle(v, size float32, n, lo, hi int) (int, int, bool) {
	left := math.Abs(float64(v - size*float32(lo)/float32(n)))
	right := math.Abs(float64(v - size*float32((hi-1)%n+1)/float32(n)))
	if left < right {
		return hi - 1, lo, left <= 6
	}
	return lo, hi - 1, right <= 6
}

func (b spectrumBox) paint(p *ui.Painter, r ui.Rect, width int, light bool) {
	x := func(v int) float32 { return r.X + r.W*float32(v)/float32(width) }
	y := func(v int) float32 { return r.Y + r.H*float32(v)/100 }
	top, bottom := y(b.y0), y(b.y1)
	left, right := x(b.x0), x((b.x1-1)%width+1)
	dark, white := s.RGBA(8, 17, 31, .54), s.Hex("#ffffff")
	shade := func(x0, y0, x1, y1 float32) {
		if x1 > x0 && y1 > y0 {
			p.Fill(ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}, dark, 0)
		}
	}
	shade(r.X, r.Y, r.X+r.W, top)
	shade(r.X, bottom, r.X+r.W, r.Y+r.H)
	outline := func(x0, x1 float32) {
		box := ui.Rect{X: x0, Y: top, W: max(1, x1-x0), H: max(1, bottom-top)}
		p.Border(box, s.Hex("#182534"), 3, 0)
		p.Border(box, white, 1, 0)
	}
	if b.x1 > width {
		shade(right, top, left, bottom)
		outline(r.X, right)
		outline(left, r.X+r.W)
	} else {
		shade(r.X, top, left, bottom)
		shade(right, top, r.X+r.W, bottom)
		outline(left, right)
	}
	if b.x1-b.x0 == width && b.y1-b.y0 == 100 {
		return
	}
	knob := func(cx, cy float32) {
		cx = max(r.X+3.5, min(r.X+r.W-3.5, cx))
		cy = max(r.Y+3.5, min(r.Y+r.H-3.5, cy))
		box := ui.Rect{X: cx - 3.5, Y: cy - 3.5, W: 7, H: 7}
		p.Fill(box, white, 3.5)
		p.Border(box, s.Hex("#172433"), 1.25, 3.5)
	}
	for _, cx := range [...]float32{left, right} {
		if light {
			knob(cx, r.Y+r.H/2)
		} else {
			knob(cx, top)
			knob(cx, bottom)
		}
	}
}
