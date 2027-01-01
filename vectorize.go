package main

import (
	"context"
	"errors"
	"math"
)

func separableGaussian(ctx context.Context, src []float64, w, h int, sigma float64) ([]float64, error) {
	if sigma <= 0 || w <= 0 || h <= 0 {
		out := make([]float64, len(src))
		copy(out, src)
		return out, nil
	}
	// Preserve the exact small kernels used by XDoG.
	if sigma >= 5 {
		return boxGaussian(ctx, src, make([]float64, w*h), w, h, sigma)
	}
	radius := max(1, int(math.Ceil(sigma*2.5)))
	kernel := make([]float64, 2*radius+1)
	var sum float64
	inv2s2 := -0.5 / (sigma * sigma)
	for i := -radius; i <= radius; i++ {
		v := math.Exp(float64(i*i) * inv2s2)
		kernel[i+radius] = v
		sum += v
	}
	for i := range kernel {
		kernel[i] /= sum
	}

	tmp := make([]float64, w*h)
	for y := 0; y < h; y++ {
		if y&31 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		row := y * w
		for x := 0; x < w; x++ {
			var acc float64
			for k := -radius; k <= radius; k++ {
				xx := min(w-1, max(0, x+k))
				acc += src[row+xx] * kernel[k+radius]
			}
			tmp[row+x] = acc
		}
	}

	dst := make([]float64, w*h)
	for y := 0; y < h; y++ {
		if y&31 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		for x := 0; x < w; x++ {
			var acc float64
			for k := -radius; k <= radius; k++ {
				yy := min(h-1, max(0, y+k))
				acc += tmp[yy*w+x] * kernel[k+radius]
			}
			dst[y*w+x] = acc
		}
	}
	return dst, nil
}

// Approximate a wide Gaussian by three boxes. A box of radius r contributes
// r*(r+1)/3 variance per axis; mix adjacent radii to match the requested sigma.
// dst may alias src: every pass buffers rows before overwriting them.
func boxGaussian(ctx context.Context, src, dst []float64, w, h int, sigma float64) ([]float64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r := int((math.Sqrt(4*sigma*sigma+1) - 1) / 2)
	small := int(math.Round(1.5 * (float64((r+1)*(r+2)) - sigma*sigma) / float64(r+1)))
	// A panoramic original can fit the pixel budget while the blur ring
	// (whose radius grows with the long side) exceeds it many times over.
	if 2*r+3 > traceMaxPixels/w {
		return nil, errors.New("原图过宽，滤波缓冲区超出限制，请关闭「按原分辨率处理」")
	}
	rows := make([]float64, (2*r+3)*w)
	sums := make([]float64, w)
	for pass := range 3 {
		radius := r
		if pass >= small {
			radius++
		}
		size := 2*radius + 1
		scale := 1 / float64(size*size)
		if pass != 0 {
			clear(rows)
			clear(sums)
		}
		// Keep horizontal sums in a ring. The output trails the input by
		// radius rows, so the second and third passes can run in place.
		for y := -radius; y < h+radius; y++ {
			if (y+radius)&31 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			in := src[min(h-1, max(0, y))*w:][:w]
			row := rows[(y+radius)%size*w:][:w]
			sum := in[0] * float64(radius+1)
			for x := 1; x <= radius; x++ {
				sum += in[min(x, w-1)]
			}
			for x, old := range row {
				sums[x] += sum - old
				row[x] = sum
				sum += in[min(w-1, x+radius+1)] - in[max(0, x-radius)]
			}
			if y >= radius {
				out := dst[(y-radius)*w:][:w]
				for x, v := range sums {
					out[x] = v * scale
				}
			}
		}
		src = dst
	}
	return dst, nil
}

// xdogMask extracts single-response dark strokes and region boundaries using Extended DoG.
// Higher threshold keeps only bolder lines; lower threshold reveals finer details.
func xdogMask(ctx context.Context, r traceRaster, threshold float64) ([]bool, error) {
	mask, err := xdogResponse(ctx, r, threshold)
	if err != nil {
		return nil, err
	}
	return cleanTraceMask(ctx, r, mask)
}

// Keep the raw response until any color-only edges have been merged.
func xdogResponse(ctx context.Context, r traceRaster, threshold float64) ([]bool, error) {
	w, h := r.w, r.h
	g1, err := separableGaussian(ctx, r.lum, w, h, 0.85*r.pixelScale())
	if err != nil {
		return nil, err
	}
	g2, err := separableGaussian(ctx, r.lum, w, h, 1.7*r.pixelScale())
	if err != nil {
		return nil, err
	}
	const tau = 0.982
	minDrop := 1.2 + (threshold/240.0)*14.0
	mask := make([]bool, w*h)
	for y := 1; y < h-1; y++ {
		if y&63 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		for x := 1; x < w-1; x++ {
			i := y*w + x
			diff := g1[i] - tau*g2[i]
			if diff < -minDrop && r.lum[i] < 245 {
				mask[i] = true
			}
		}
	}
	return mask, nil
}

// chromaEdgeMask detects color-only boundaries (e.g. equal-luminance cel regions)
// without firing on grayscale ink lines.
func chromaEdgeMask(ctx context.Context, r traceRaster, threshold float64) []bool {
	w, h := r.w, r.h
	// Opponent color channels: c1 = R - G, c2 = G - B, c3 = B - R (all 0 on gray/black/white)
	mag := make([]float64, w*h)
	// Sobel gradients from 8-bit channel differences stay within int16 range.
	gxAll := make([]int16, w*h)
	gyAll := make([]int16, w*h)
	for y := 1; y < h-1; y++ {
		if y&31 == 0 && ctx.Err() != nil {
			return nil
		}
		for x := 1; x < w-1; x++ {
			i := y*w + x
			var c1x, c1y, c2x, c2y int
			for dy := -1; dy <= 1; dy++ {
				row := (y+dy)*w + x
				for dx := -1; dx <= 1; dx++ {
					p := r.pix[row+dx]
					c1, c2 := int(p.r)-int(p.g), int(p.g)-int(p.b)
					xWeight, yWeight := dx, dy
					if dy == 0 {
						xWeight *= 2
					}
					if dx == 0 {
						yWeight *= 2
					}
					c1x += c1 * xWeight
					c1y += c1 * yWeight
					c2x += c2 * xWeight
					c2y += c2 * yWeight
				}
			}
			c3x, c3y := -c1x-c2x, -c1y-c2y
			gx2 := c1x*c1x + c2x*c2x + c3x*c3x
			gy2 := c1y*c1y + c2y*c2y + c3y*c3y
			dirX, dirY := c1x, c1y
			strongest := c1x*c1x + c1y*c1y
			if candidate := c2x*c2x + c2y*c2y; candidate > strongest {
				strongest, dirX, dirY = candidate, c2x, c2y
			}
			if candidate := c3x*c3x + c3y*c3y; candidate > strongest {
				dirX, dirY = c3x, c3y
			}
			gxAll[i], gyAll[i] = int16(dirX), int16(dirY)
			mag[i] = math.Sqrt(float64(gx2+gy2)/3.0) / 4.0
		}
	}
	return gradientEdges(ctx, w, h, mag, gxAll, gyAll, threshold, false)
}

// adaptiveSkeletonMask extracts clean single centerlines from line-art without turning dark fills into blobs.
func adaptiveSkeletonMask(ctx context.Context, r traceRaster, threshold float64) ([]bool, error) {
	w, h := r.w, r.h
	// Replicate interior edge pixels into the 1px sentinel border so local Gaussian doesn't create a false bright border.
	repLum := make([]float64, len(r.lum))
	var hist [256]int
	for i, v := range r.lum {
		if i&16383 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		repLum[i] = v
		hist[min(255, max(0, int(v)))]++
	}
	if w >= 3 && h >= 3 {
		for x := 1; x < w-1; x++ {
			repLum[x] = repLum[w+x]
			repLum[(h-1)*w+x] = repLum[(h-2)*w+x]
		}
		for y := 0; y < h; y++ {
			repLum[y*w] = repLum[y*w+1]
			repLum[y*w+w-1] = repLum[y*w+w-2]
		}
	}
	sigma := 7 * r.pixelScale()
	localBg, err := separableGaussian(ctx, repLum, w, h, sigma)
	if err != nil {
		return nil, err
	}
	// Margin C scales modestly with threshold (higher threshold requires darker strokes vs local background).
	cMargin := 4.0 + (threshold/240.0)*26.0
	mask := make([]bool, w*h)
	otsuT := otsu(&hist)
	// Reinforce a dark core only across a short run bounded by lighter
	// pixels on both sides. A broad fill keeps its local-contrast outline.
	maxWidth := int(math.Round(4 * sigma))
	reinforce := func(start, step, room int) {
		limit := min(room, maxWidth)
		n := 1
		for n <= limit && r.lum[start+n*step] <= otsuT {
			n++
		}
		if n > limit {
			return
		}
		for j := start; j < start+n*step; j += step {
			if r.lum[j] <= otsuT*0.6 && localBg[j] > otsuT*0.25 {
				mask[j] = true
			}
		}
	}
	for y := 1; y < h-1; y++ {
		if y&31 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		for x := 1; x < w-1; x++ {
			i := y*w + x
			if localBg[i]-r.lum[i] > cMargin && r.lum[i] < 235 {
				mask[i] = true
			}
			if otsuT < 220 && r.lum[i] <= otsuT {
				if x > 1 && r.lum[i-1] > otsuT {
					reinforce(i, 1, w-2-x)
				}
				if y > 1 && r.lum[i-w] > otsuT {
					reinforce(i, w, h-2-y)
				}
			}
		}
	}
	return cleanTraceMask(ctx, r, mask)
}

func cleanTraceMask(ctx context.Context, r traceRaster, mask []bool) ([]bool, error) {
	w, h := r.w, r.h
	if err := removeSmallMaskComponents(ctx, mask, w, h, int(math.Round(4*r.pixelScale()))); err != nil {
		return nil, err
	}
	if err := thin(ctx, mask, w, h); err != nil {
		return nil, err
	}
	return mask, nil
}

func removeSmallMaskComponents(ctx context.Context, mask []bool, w, h, minPixels int) error {
	if minPixels <= 1 {
		return nil
	}
	return visitMaskComponents(ctx, mask, w, h, func(indices []int) {
		if len(indices) < minPixels {
			for _, i := range indices {
				mask[i] = false
			}
		}
	})
}

func visitMaskComponents(ctx context.Context, mask []bool, w, h int, visit func([]int)) error {
	visited := make([]bool, len(mask))
	queue := make([]int, 0, 64)
	for i := 0; i < len(mask); i++ {
		if i&8191 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if !mask[i] || visited[i] {
			continue
		}
		queue = queue[:0]
		queue = append(queue, i)
		visited[i] = true
		for head := 0; head < len(queue); head++ {
			if head&8191 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			cur := queue[head]
			cx, cy := cur%w, cur/w
			for dy := -1; dy <= 1; dy++ {
				yy := cy + dy
				if yy < 0 || yy >= h {
					continue
				}
				for dx := -1; dx <= 1; dx++ {
					if dx == 0 && dy == 0 {
						continue
					}
					xx := cx + dx
					if xx < 0 || xx >= w {
						continue
					}
					ni := yy*w + xx
					if mask[ni] && !visited[ni] {
						visited[ni] = true
						queue = append(queue, ni)
					}
				}
			}
		}
		visit(queue)
	}
	return nil
}
