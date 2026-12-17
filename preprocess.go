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
}

func defaultPreprocessOptions() preprocessOptions {
	return preprocessOptions{
		Contrast: 1.0,
		Gamma:    1.0,
		Denoise:  0.5,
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
	for y := 0; y < h; y++ {
		if y&31 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		for x := 0; x < w; x++ {
			c := color.NRGBAModel.Convert(src.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			var dx, dy int
			switch steps {
			case 1: // 90 deg clockwise
				dx, dy = h-1-y, x
			case 2: // 180 deg
				dx, dy = w-1-x, h-1-y
			case 3: // 270 deg clockwise (90 deg CCW)
				dx, dy = y, w-1-x
			}
			dst.SetNRGBA(dx, dy, c)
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
	b := rotated.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || w > traceMaxPixels/h {
		return traceRaster{}, fmt.Errorf("trace: image dimensions %dx%d exceed limit", w, h)
	}
	r := traceRaster{
		w:   w + 2,
		h:   h + 2,
		pix: make([]tracePixel, (w+2)*(h+2)),
		lum: make([]float64, (w+2)*(h+2)),
	}
	lut := buildToneLUT(opt)
	bg := lut[255]
	bgLum := 0.299*float64(bg) + 0.587*float64(bg) + 0.114*float64(bg)
	for i := range r.pix {
		r.pix[i] = tracePixel{bg, bg, bg}
		r.lum[i] = bgLum
	}
	for y := range h {
		if y&15 == 0 {
			if err := ctx.Err(); err != nil {
				return traceRaster{}, err
			}
		}
		for x := range w {
			red, green, blue, alpha := rotated.At(b.Min.X+x, b.Min.Y+y).RGBA()
			inv := 65535 - alpha
			pr, pg, pb := lut[(red+inv+128)/257], lut[(green+inv+128)/257], lut[(blue+inv+128)/257]
			i := (y+1)*r.w + x + 1
			r.pix[i] = tracePixel{pr, pg, pb}
			r.lum[i] = 0.299*float64(pr) + 0.587*float64(pg) + 0.114*float64(pb)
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
	return r, nil
}

func applyBilateralDenoise(ctx context.Context, r *traceRaster, strength float64) error {
	w, h := r.w, r.h
	srcPix := r.pix
	srcLum := r.lum
	dstPix := make([]tracePixel, len(srcPix))
	dstLum := make([]float64, len(srcLum))
	copy(dstPix, srcPix)
	copy(dstLum, srcLum)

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
	var spatial [11][11]float64
	for dy := -radius; dy <= radius; dy++ {
		for dx := -radius; dx <= radius; dx++ {
			spatial[dy+radius][dx+radius] = math.Exp(float64(dx*dx+dy*dy) * invSpace2)
		}
	}

	for y := 1; y < h-1; y++ {
		if y&15 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		for x := 1; x < w-1; x++ {
			ci := y*w + x
			cLum := srcLum[ci]
			var sumR, sumG, sumB, sumW float64
			for dy := -radius; dy <= radius; dy++ {
				yy := min(h-1, max(0, y+dy))
				for dx := -radius; dx <= radius; dx++ {
					xx := min(w-1, max(0, x+dx))
					ni := yy*w + xx
					dl := math.Abs(srcLum[ni]-cLum) * 32
					weightIndex := int(dl + 0.5)
					wt := spatial[dy+radius][dx+radius] * rangeWeights[weightIndex]
					p := srcPix[ni]
					sumR += float64(p.r) * wt
					sumG += float64(p.g) * wt
					sumB += float64(p.b) * wt
					sumW += wt
				}
			}
			pr := uint8(min(255, max(0, int(sumR/sumW+0.5))))
			pg := uint8(min(255, max(0, int(sumG/sumW+0.5))))
			pb := uint8(min(255, max(0, int(sumB/sumW+0.5))))
			dstPix[ci] = tracePixel{pr, pg, pb}
			dstLum[ci] = 0.299*float64(pr) + 0.587*float64(pg) + 0.114*float64(pb)
		}
	}
	r.pix = dstPix
	r.lum = dstLum
	return nil
}

func applyUnsharpMask(ctx context.Context, r *traceRaster, amount float64) error {
	w, h := r.w, r.h
	srcPix := r.pix
	dstPix := make([]tracePixel, len(srcPix))
	dstLum := make([]float64, len(r.lum))
	copy(dstPix, srcPix)
	copy(dstLum, r.lum)

	k := [3]float64{0.25, 0.5, 0.25}
	for y := 1; y < h-1; y++ {
		if y&31 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		for x := 1; x < w-1; x++ {
			var br, bg, bb float64
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					wt := k[dx+1] * k[dy+1]
					p := srcPix[(y+dy)*w+x+dx]
					br += float64(p.r) * wt
					bg += float64(p.g) * wt
					bb += float64(p.b) * wt
				}
			}
			c := srcPix[y*w+x]
			nr := uint8(min(255, max(0, int(float64(c.r)+amount*(float64(c.r)-br)+0.5))))
			ng := uint8(min(255, max(0, int(float64(c.g)+amount*(float64(c.g)-bg)+0.5))))
			nb := uint8(min(255, max(0, int(float64(c.b)+amount*(float64(c.b)-bb)+0.5))))
			ci := y*w + x
			dstPix[ci] = tracePixel{nr, ng, nb}
			dstLum[ci] = 0.299*float64(nr) + 0.587*float64(ng) + 0.114*float64(nb)
		}
	}
	r.pix = dstPix
	r.lum = dstLum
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
	dst := image.NewNRGBA(image.Rect(0, 0, rw, rh))
	for y := range rh {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		y0, y1 := float64(y*h)/float64(rh), float64((y+1)*h)/float64(rh)
		for x := range rw {
			x0, x1 := float64(x*w)/float64(rw), float64((x+1)*w)/float64(rw)
			var red, green, blue, total float64
			for sy := int(y0); sy < int(math.Ceil(y1)); sy++ {
				wy := min(y1, float64(sy+1)) - max(y0, float64(sy))
				for sx := int(x0); sx < int(math.Ceil(x1)); sx++ {
					weight := wy * (min(x1, float64(sx+1)) - max(x0, float64(sx)))
					cr, cg, cb, ca := src.At(b.Min.X+sx, b.Min.Y+sy).RGBA()
					inv := 65535 - ca
					r, g, bl := float64(cr+inv), float64(cg+inv), float64(cb+inv)
					if ink {
						dark := 1 - (.299*r+.587*g+.114*bl)/65535
						if invert {
							dark = 1 - dark
						}
						weight *= 1 + dark
					}
					red += r * weight
					green += g * weight
					blue += bl * weight
					total += weight
				}
			}
			dst.SetNRGBA(x, y, color.NRGBA{uint8(red/total/257 + .5), uint8(green/total/257 + .5), uint8(blue/total/257 + .5), 255})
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
		for x := 0; x < pw; x++ {
			l := uint8(min(255, max(0, int(r.lum[(y+1)*r.w+x+1]+0.5))))
			// Subtle semi-transparent neutral tint so vector paths stay sharp on top
			img.SetNRGBA(x, y, color.NRGBA{R: l, G: l, B: l, A: 140})
		}
	}
	return img, nil
}
