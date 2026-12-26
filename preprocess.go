package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"runtime"
	"sync"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
)

type preprocessOptions struct {
	RotateSteps int
	Brightness  float64 // -100 .. 100
	Contrast    float64 // 0.3 .. 3.0 (0 treated as 1.0)
	Gamma       float64 // 0.3 .. 3.0 (0 treated as 1.0)
	Denoise     float64 // 0 .. 3.0
	Sharpen     float64 // 0 .. 2.0
	Invert      bool
	ProtectBW   bool
}

func defaultPreprocessOptions() preprocessOptions {
	return preprocessOptions{
		Contrast:  1.0,
		Gamma:     1.0,
		Denoise:   0.5,
		ProtectBW: true,
	}
}

func (opt preprocessOptions) normalized() preprocessOptions {
	if opt.Contrast == 0 {
		opt.Contrast = 1.0
	}
	if opt.Gamma == 0 {
		opt.Gamma = 1.0
	}
	opt.RotateSteps = ((opt.RotateSteps % 4) + 4) % 4
	return opt
}

func validatePreprocessOptions(opt preprocessOptions) error {
	if !finiteTrace(opt.Brightness) || opt.Brightness < -100 || opt.Brightness > 100 {
		return errors.New("trace: brightness must be within -100..100")
	}
	if opt.Contrast != 0 && (!finiteTrace(opt.Contrast) || opt.Contrast < 0.2 || opt.Contrast > 4.0) {
		return errors.New("trace: contrast must be within 0.2..4.0")
	}
	if opt.Gamma != 0 && (!finiteTrace(opt.Gamma) || opt.Gamma < 0.2 || opt.Gamma > 4.0) {
		return errors.New("trace: gamma must be within 0.2..4.0")
	}
	if !finiteTrace(opt.Denoise) || opt.Denoise < 0 || opt.Denoise > 5.0 {
		return errors.New("trace: denoise must be within 0..5.0")
	}
	if !finiteTrace(opt.Sharpen) || opt.Sharpen < 0 || opt.Sharpen > 3.0 {
		return errors.New("trace: sharpen must be within 0..3.0")
	}
	return nil
}

func rotatedDimensions(w, h, rotateSteps int) (int, int) {
	if ((rotateSteps%4)+4)%4%2 == 1 {
		return h, w
	}
	return w, h
}

func rotateImage90(ctx context.Context, src image.Image, steps int) (image.Image, error) {
	if src == nil {
		return nil, errors.New("trace: nil image")
	}
	steps = ((steps % 4) + 4) % 4
	if steps == 0 {
		return src, nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dstW, dstH := rotatedDimensions(w, h, steps)
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	straight, _ := src.(*image.NRGBA)
	rgba, _ := src.(image.RGBA64Image)
	for y := 0; y < h; y++ {
		if y&31 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		for x := 0; x < w; x++ {
			var dx, dy int
			switch steps {
			case 1: // 90 deg clockwise
				dx, dy = h-1-y, x
			case 2: // 180 deg
				dx, dy = w-1-x, h-1-y
			case 3: // 270 deg clockwise (90 deg CCW)
				dx, dy = y, w-1-x
			}
			sx, sy := b.Min.X+x, b.Min.Y+y
			switch {
			case straight != nil: // Preserve unassociated colors, even at zero alpha.
				dst.SetNRGBA(dx, dy, straight.NRGBAAt(sx, sy))
			case rgba != nil:
				dst.SetRGBA64(dx, dy, rgba.RGBA64At(sx, sy))
			default:
				dst.Set(dx, dy, src.At(sx, sy))
			}
		}
	}
	return dst, nil
}

func buildToneLUT(opt preprocessOptions) [256]uint8 {
	opt = opt.normalized()
	var lut [256]uint8
	brightOffset := opt.Brightness * 2.55
	for i := range 256 {
		v := float64(i) + brightOffset
		v = (v-127.5)*opt.Contrast + 127.5
		if v < 0 {
			v = 0
		} else if v > 255 {
			v = 255
		}
		if opt.Gamma != 1.0 {
			v = 255.0 * math.Pow(v/255.0, opt.Gamma)
		}
		if opt.Invert {
			v = 255.0 - v
		}
		if v < 0 {
			v = 0
		} else if v > 255 {
			v = 255
		}
		lut[i] = uint8(v + 0.5)
	}
	return lut
}

// Judge the whole source color, not individual channels of saturated colors.
func protectTone(src, adjusted tracePixel, invert bool) tracePixel {
	d := min(max(src.r, src.g, src.b), 255-min(src.r, src.g, src.b))
	if d >= 48 {
		return adjusted
	}
	if invert {
		src = tracePixel{255 - src.r, 255 - src.g, 255 - src.b}
	}
	if d <= 12 {
		return src
	}
	t := (float64(d) - 12) / 36
	weight := t * t * (3 - 2*t)
	mix := func(a, b uint8) uint8 {
		return uint8(float64(a) + (float64(b)-float64(a))*weight + .5)
	}
	return tracePixel{mix(src.r, adjusted.r), mix(src.g, adjusted.g), mix(src.b, adjusted.b)}
}

func (r *traceRaster) setTone(i int, c tracePixel) {
	r.pix[i] = c
	r.lum[i] = .299*float64(c.r) + .587*float64(c.g) + .114*float64(c.b)
}

// Standard image types, including YCbCr, expose unboxed premultiplied samples.
func rasterReader(src image.Image) func(int, int) color.RGBA64 {
	if img, ok := src.(image.RGBA64Image); ok {
		return img.RGBA64At
	}
	return func(x, y int) color.RGBA64 {
		r, g, b, a := src.At(x, y).RGBA()
		return color.RGBA64{uint16(r), uint16(g), uint16(b), uint16(a)}
	}
}

func buildTraceRaster(ctx context.Context, src image.Image, opt preprocessOptions) (traceRaster, error) {
	if src == nil {
		return traceRaster{}, errors.New("trace: nil image")
	}
	if err := validatePreprocessOptions(opt); err != nil {
		return traceRaster{}, err
	}
	rotated, err := rotateImage90(ctx, src, opt.RotateSteps)
	if err != nil {
		return traceRaster{}, err
	}
	read := rasterReader(rotated)
	return toneRaster(ctx, rotated.Bounds(), opt, func(x, y int) tracePixel {
		red, green, blue, alpha := read(x, y).RGBA()
		inv := 65535 - alpha
		return tracePixel{uint8((red + inv + 128) / 257), uint8((green + inv + 128) / 257), uint8((blue + inv + 128) / 257)}
	})
}

// Filters replace the interior and preserve the uniform, tone-mapped paper border.
func paddedRaster(w, h int, bg tracePixel) traceRaster {
	r := traceRaster{w: w, h: h, pix: make([]tracePixel, w*h), lum: make([]float64, w*h)}
	lum := 0.299*float64(bg.r) + 0.587*float64(bg.g) + 0.114*float64(bg.b)
	for x := range w {
		i := (h-1)*w + x
		r.pix[x], r.pix[i] = bg, bg
		r.lum[x], r.lum[i] = lum, lum
	}
	for i := w; i < (h-1)*w; i += w {
		r.pix[i], r.pix[i+w-1] = bg, bg
		r.lum[i], r.lum[i+w-1] = lum, lum
	}
	return r
}

func toneRaster(ctx context.Context, b image.Rectangle, opt preprocessOptions, at func(int, int) tracePixel) (traceRaster, error) {
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || w > traceMaxPixels/h {
		return traceRaster{}, fmt.Errorf("trace: image dimensions %dx%d exceed limit", w, h)
	}
	lut := buildToneLUT(opt)
	bg := lut[255]
	if opt.ProtectBW {
		bg = 255
		if opt.Invert {
			bg = 0
		}
	}
	filter := opt.Denoise > 0 || opt.Sharpen > 0
	r := paddedRaster(w+2, h+2, tracePixel{bg, bg, bg})
	for y := range h {
		if err := ctx.Err(); err != nil {
			return traceRaster{}, err
		}
		for x := range w {
			c := at(b.Min.X+x, b.Min.Y+y)
			out := tracePixel{lut[c.r], lut[c.g], lut[c.b]}
			if opt.ProtectBW && !filter {
				out = protectTone(c, out, opt.Invert)
			}
			r.setTone((y+1)*r.w+x+1, out)
		}
	}

	if opt.Denoise > 0 {
		if err := applyBilateralDenoise(ctx, &r, opt.Denoise); err != nil {
			return traceRaster{}, err
		}
	}
	if opt.Sharpen > 0 {
		if err := applyUnsharpMask(ctx, &r, opt.Sharpen); err != nil {
			return traceRaster{}, err
		}
	}
	if opt.ProtectBW && filter {
		for y := range h {
			if err := ctx.Err(); err != nil {
				return traceRaster{}, err
			}
			for x := range w {
				i := (y+1)*r.w + x + 1
				r.setTone(i, protectTone(at(b.Min.X+x, b.Min.Y+y), r.pix[i], opt.Invert))
			}
		}
	}
	return r, nil
}

func applyBilateralDenoise(ctx context.Context, r *traceRaster, strength float64) error {
	w, h := r.w, r.h
	if err := ctx.Err(); err != nil {
		return err
	}
	srcPix, srcLum := r.pix, r.lum
	dst := paddedRaster(w, h, srcPix[0])

	sigmaSpace := (0.9 + strength*0.65) * r.pixelScale()
	sigmaRange := 10.0 + strength*18.0
	invSpace2 := -0.5 / (sigmaSpace * sigmaSpace)
	invRange2 := -0.5 / (sigmaRange * sigmaRange)

	// ponytail: quantize to 1/32 gray level; use finer bins if image paths drift.
	rangeWeights := make([]float64, 255*32+1)
	for i := range rangeWeights {
		delta := float64(i) / 32
		rangeWeights[i] = math.Exp(delta * delta * invRange2)
	}
	radius := min(5, int(math.Round(2*r.pixelScale())))
	var offsets [121]int
	var spatial [121]float64
	n := 0
	for dy := -radius; dy <= radius; dy++ {
		for dx := -radius; dx <= radius; dx++ {
			offsets[n] = dy*w + dx
			spatial[n] = math.Exp(float64(dx*dx+dy*dy) * invSpace2)
			n++
		}
	}

	// Each worker owns a horizontal band. Keep the summation order identical.
	workers := min(runtime.GOMAXPROCS(0), h-2, 1+(w-2)*(h-2)/(256*256))
	filter := func(band int) {
		var edge [121]int
		for y := 1 + band*(h-2)/workers; y < 1+(band+1)*(h-2)/workers; y++ {
			if ctx.Err() != nil {
				return
			}
			for x := 1; x < w-1; x++ {
				neighbors := offsets[:n]
				if x < radius || x+radius >= w || y < radius || y+radius >= h {
					k := 0
					for dy := -radius; dy <= radius; dy++ {
						row := (min(h-1, max(0, y+dy)) - y) * w
						for dx := -radius; dx <= radius; dx++ {
							edge[k] = row + min(w-1, max(0, x+dx)) - x
							k++
						}
					}
					neighbors = edge[:n]
				}
				ci := y*w + x
				cLum := srcLum[ci]
				var sumR, sumG, sumB, sumW float64
				for k, offset := range neighbors {
					ni := ci + offset
					dl := math.Abs(srcLum[ni]-cLum) * 32
					wt := spatial[k] * rangeWeights[int(dl+0.5)]
					p := srcPix[ni]
					sumR += float64(p.r) * wt
					sumG += float64(p.g) * wt
					sumB += float64(p.b) * wt
					sumW += wt
				}
				pr := uint8(sumR/sumW + 0.5)
				pg := uint8(sumG/sumW + 0.5)
				pb := uint8(sumB/sumW + 0.5)
				dst.pix[ci] = tracePixel{pr, pg, pb}
				dst.lum[ci] = 0.299*float64(pr) + 0.587*float64(pg) + 0.114*float64(pb)
			}
		}
	}
	var group sync.WaitGroup
	for i := 1; i < workers; i++ {
		group.Go(func() { filter(i) })
	}
	filter(0)
	group.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	*r = dst
	return nil
}

func applyUnsharpMask(ctx context.Context, r *traceRaster, amount float64) error {
	w, h := r.w, r.h
	dst := paddedRaster(w, h, r.pix[0])
	// Slide three vertical [1 2 1] sums; divide only after the horizontal pass.
	column := func(i int) (int, int, int) {
		a, b, c := r.pix[i-w], r.pix[i], r.pix[i+w]
		return int(a.r) + 2*int(b.r) + int(c.r), int(a.g) + 2*int(b.g) + int(c.g), int(a.b) + 2*int(b.b) + int(c.b)
	}
	sharpen := func(v uint8, sum int) uint8 {
		return uint8(min(255, max(0, int(float64(v)+amount*(float64(v)-float64(sum)/16)+0.5))))
	}
	for y := 1; y < h-1; y++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		lr, lg, lb := column(y * w)
		mr, mg, mb := column(y*w + 1)
		for i := y*w + 1; i < (y+1)*w-1; i++ {
			rr, rg, rb := column(i + 1)
			c := r.pix[i]
			nr := sharpen(c.r, lr+2*mr+rr)
			ng := sharpen(c.g, lg+2*mg+rg)
			nb := sharpen(c.b, lb+2*mb+rb)
			dst.pix[i] = tracePixel{nr, ng, nb}
			dst.lum[i] = 0.299*float64(nr) + 0.587*float64(ng) + 0.114*float64(nb)
			lr, lg, lb = mr, mg, mb
			mr, mg, mb = rr, rg, rb
		}
	}
	*r = dst
	return nil
}

type scaleCache struct {
	src, scaled image.Image
	side        int
	ink, invert bool
}

func (c *scaleCache) get(ctx context.Context, src image.Image, side int, opt traceOptions) (image.Image, error) {
	ink := opt.Mode != modeRealisticSketch
	invert := ink && opt.Preprocess.Invert
	return c.scaledRaster(ctx, src, side, ink, invert)
}

func (c *scaleCache) scaledRaster(ctx context.Context, src image.Image, side int, ink, invert bool) (image.Image, error) {
	if c.src == src && c.side == side && c.ink == ink && c.invert == invert {
		return c.scaled, nil
	}
	*c = scaleCache{}
	img, err := scaleRaster(ctx, src, side, ink, invert)
	if err == nil {
		*c = scaleCache{src, img, side, ink, invert}
	}
	return img, err
}

// Average the exact source footprint over white. For ink, give dark
// samples extra weight so a thin line survives a large reduction.
func scaleRaster(ctx context.Context, src image.Image, side int, ink, invert bool) (image.Image, error) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if max(w, h) <= side {
		return src, nil
	}
	scale := float64(side) / float64(max(w, h))
	rw, rh := max(1, int(math.Round(float64(w)*scale))), max(1, int(math.Round(float64(h)*scale)))
	dst, err := reduceRaster(ctx, src, rw, rh, ink, invert, false)
	if err != nil {
		return nil, err
	}
	return dst, nil
}

// Layers must retain coverage until after tone mapping. Weight premultiplied
// colors and coverage together so transparent samples cannot tint the result.
func reduceRaster(ctx context.Context, src image.Image, rw, rh int, ink, invert, layer bool) (*image.NRGBA, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	read := rasterReader(src)
	dst := image.NewNRGBA(image.Rect(0, 0, rw, rh))
	for y := range rh {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		y0, y1 := float64(y*h)/float64(rh), float64((y+1)*h)/float64(rh)
		for x := range rw {
			x0, x1 := float64(x*w)/float64(rw), float64((x+1)*w)/float64(rw)
			var red, green, blue, coverage, total float64
			for sy, end := int(y0), int(math.Ceil(y1)); sy < end; sy++ {
				wy := min(y1, float64(sy+1)) - max(y0, float64(sy))
				for sx, right := int(x0), int(math.Ceil(x1)); sx < right; sx++ {
					weight := wy * (min(x1, float64(sx+1)) - max(x0, float64(sx)))
					cr, cg, cb, ca := read(b.Min.X+sx, b.Min.Y+sy).RGBA()
					if !layer {
						inv := 65535 - ca
						cr, cg, cb, ca = cr+inv, cg+inv, cb+inv, 65535
					}
					r, g, bl, a := float64(cr), float64(cg), float64(cb), float64(ca)/65535
					if ink {
						lum := (.299*r + .587*g + .114*bl) / 65535
						dark := a - lum
						if invert {
							dark = lum
						}
						weight *= 1 + dark
					}
					red += r * weight
					green += g * weight
					blue += bl * weight
					coverage += a * weight
					total += weight
				}
			}
			if coverage > 0 {
				dst.SetNRGBA(x, y, color.NRGBA{uint8(red/coverage/257 + .5), uint8(green/coverage/257 + .5), uint8(blue/coverage/257 + .5), uint8(coverage/total*255 + .5)})
			}
		}
	}
	return dst, nil
}

func buildPreprocessPreview(ctx context.Context, src image.Image, opt preprocessOptions) (image.Image, error) {
	r, err := buildTraceRaster(ctx, src, opt)
	if err != nil {
		return nil, err
	}
	pw, ph := r.w-2, r.h-2
	img := image.NewNRGBA(image.Rect(0, 0, pw, ph))
	for y := 0; y < ph; y++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for x := 0; x < pw; x++ {
			c := r.pix[(y+1)*r.w+x+1]
			img.SetNRGBA(x, y, color.NRGBA{R: c.r, G: c.g, B: c.b, A: 255})
		}
	}
	return img, nil
}
