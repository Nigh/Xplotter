package main

import (
	"context"
	"math"
)

func separableGaussian(ctx context.Context, src []float64, w, h int, sigma float64) ([]float64, error) {
	if sigma <= 0 || w <= 0 || h <= 0 {
		out := make([]float64, len(src))
		copy(out, src)
		return out, nil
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

// xdogMask extracts single-response dark strokes and region boundaries using Extended DoG.
// Higher threshold keeps only bolder lines; lower threshold reveals finer details.
func xdogMask(ctx context.Context, r traceRaster, threshold float64) ([]bool, error) {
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
	if err := removeSmallMaskComponents(ctx, mask, w, h, int(math.Round(4*r.pixelScale()))); err != nil {
		return nil, err
	}
	if err := thin(ctx, mask, w, h); err != nil {
		return nil, err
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
	copy(repLum, r.lum)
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
	localBg, err := separableGaussian(ctx, repLum, w, h, 7*r.pixelScale())
	if err != nil {
		return nil, err
	}
	// Margin C scales modestly with threshold (higher threshold requires darker strokes vs local background).
	cMargin := 4.0 + (threshold/240.0)*26.0
	mask := make([]bool, w*h)
	darkCount := 0
	for y := 1; y < h-1; y++ {
		if y&63 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		for x := 1; x < w-1; x++ {
			i := y*w + x
			if localBg[i]-r.lum[i] > cMargin && r.lum[i] < 235 {
				mask[i] = true
				darkCount++
			}
		}
	}
	// For clean high-contrast pure black-on-white loops, reinforce with Otsu-bounded core strokes
	// where local background was darkened inside thick (>12px) strokes.
	otsuT := otsu(r.lum)
	if otsuT < 220 {
		for y := 1; y < h-1; y++ {
			for x := 1; x < w-1; x++ {
				i := y*w + x
				if r.lum[i] <= otsuT*0.6 && localBg[i] > otsuT*0.25 {
					mask[i] = true
				}
			}
		}
	}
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
		if len(queue) < minPixels {
			for _, idx := range queue {
				mask[idx] = false
			}
		}
	}
	return nil
}
