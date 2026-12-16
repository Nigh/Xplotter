package main

import (
	"context"
	"math"
	"sort"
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
	g1, err := separableGaussian(ctx, r.lum, w, h, 0.85)
	if err != nil {
		return nil, err
	}
	g2, err := separableGaussian(ctx, r.lum, w, h, 1.7)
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
	if err := removeSmallMaskComponents(ctx, mask, w, h, 4); err != nil {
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
	high := threshold
	if high <= 0 {
		high = 80
	}
	low := high * 0.5
	nms := make([]float64, w*h)
	for y := 1; y < h-1; y++ {
		if y&63 == 0 && ctx.Err() != nil {
			return nil
		}
		for x := 1; x < w-1; x++ {
			i := y*w + x
			if mag[i] < low {
				continue
			}
			angle := math.Atan2(float64(gyAll[i]), float64(gxAll[i])) * 180 / math.Pi
			if angle < 0 {
				angle += 180
			}
			var a, b int
			switch {
			case angle < 22.5 || angle >= 157.5:
				a, b = i-1, i+1
			case angle < 67.5:
				a, b = i-w+1, i+w-1
			case angle < 112.5:
				a, b = i-w, i+w
			default:
				a, b = i-w-1, i+w+1
			}
			if mag[i] >= mag[a] && mag[i] >= mag[b] {
				nms[i] = mag[i]
			}
		}
	}
	mask, queue := make([]bool, w*h), make([]int, 0)
	for i, v := range nms {
		if v >= high {
			mask[i] = true
			queue = append(queue, i)
		}
	}
	for head := 0; head < len(queue); head++ {
		i := queue[head]
		x, y := i%w, i/w
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				xx, yy := x+dx, y+dy
				if xx < 1 || yy < 1 || xx >= w-1 || yy >= h-1 {
					continue
				}
				j := yy*w + xx
				if !mask[j] && nms[j] >= low {
					mask[j] = true
					queue = append(queue, j)
				}
			}
		}
	}
	return mask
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
	localBg, err := separableGaussian(ctx, repLum, w, h, 7.0)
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
	if err := removeSmallMaskComponents(ctx, mask, w, h, 4); err != nil {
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

// marchingSquaresContours extracts smooth sub-pixel iso-contours across multiple tonal levels.
func marchingSquaresContours(ctx context.Context, r traceRaster, opt traceOptions) ([][]point, error) {
	// Downsample raster if large so sub-pixel contours remain smooth and fast without micro-jaggies.
	gw, gh, grid := downsampleLuminance(r, 640)
	smoothed, err := separableGaussian(ctx, grid, gw, gh, 0.9)
	if err != nil {
		return nil, err
	}
	levels := opt.ContourLevels
	if levels < 2 {
		levels = 5
	}
	thresholds := make([]float64, levels)
	if levels == 1 {
		thresholds[0] = 128
	} else {
		lo, hi := 35.0, min(230.0, opt.WhiteThreshold-10)
		if hi <= lo {
			lo, hi = 35.0, 220.0
		}
		for i := range levels {
			thresholds[i] = lo + float64(i)*(hi-lo)/float64(levels-1)
		}
	}

	sx := opt.WidthMM / float64(max(1, gw-3))
	sy := opt.HeightMM / float64(max(1, gh-3))
	toMM := func(gx, gy float64) point {
		x := max(0, min(opt.WidthMM, (gx-1)*sx))
		y := max(0, min(opt.HeightMM, opt.HeightMM-(gy-1)*sy))
		return point{x, y}
	}
	interp := func(v1, v2, thresh float64) float64 {
		d := v2 - v1
		if math.Abs(d) < 1e-6 {
			return 0.5
		}
		t := (thresh - v1) / d
		return max(0, min(1, t))
	}

	var allSegs [][]point
	for _, thresh := range thresholds {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for y := 0; y < gh-1; y++ {
			for x := 0; x < gw-1; x++ {
				tl := smoothed[y*gw+x]
				tr := smoothed[y*gw+x+1]
				br := smoothed[(y+1)*gw+x+1]
				bl := smoothed[(y+1)*gw+x]

				idx := 0
				if tl < thresh {
					idx |= 8
				}
				if tr < thresh {
					idx |= 4
				}
				if br < thresh {
					idx |= 2
				}
				if bl < thresh {
					idx |= 1
				}
				if idx == 0 || idx == 15 {
					continue
				}

				top := toMM(float64(x)+interp(tl, tr, thresh), float64(y))
				right := toMM(float64(x+1), float64(y)+interp(tr, br, thresh))
				bottom := toMM(float64(x)+interp(bl, br, thresh), float64(y+1))
				left := toMM(float64(x), float64(y)+interp(tl, bl, thresh))

				addSeg := func(a, b point) {
					if !samePoint(a, b) {
						allSegs = append(allSegs, []point{a, b})
					}
				}
				switch idx {
				case 1, 14:
					addSeg(left, bottom)
				case 2, 13:
					addSeg(bottom, right)
				case 3, 12:
					addSeg(left, right)
				case 4, 11:
					addSeg(top, right)
				case 5:
					avg := (tl + tr + br + bl) * 0.25
					if avg < thresh {
						addSeg(top, left)
						addSeg(bottom, right)
					} else {
						addSeg(top, right)
						addSeg(left, bottom)
					}
				case 6, 9:
					addSeg(top, bottom)
				case 7, 8:
					addSeg(top, left)
				case 10:
					avg := (tl + tr + br + bl) * 0.25
					if avg < thresh {
						addSeg(top, right)
						addSeg(left, bottom)
					} else {
						addSeg(top, left)
						addSeg(bottom, right)
					}
				}
			}
		}
	}
	return assemblePolylines(ctx, allSegs, 0.03)
}

func downsampleLuminance(r traceRaster, maxSide int) (int, int, []float64) {
	cw, ch := r.w-2, r.h-2
	if max(cw, ch) <= maxSide {
		out := make([]float64, len(r.lum))
		copy(out, r.lum)
		return r.w, r.h, out
	}
	scale := float64(maxSide) / float64(max(cw, ch))
	nw, nh := max(8, int(math.Round(float64(cw)*scale))), max(8, int(math.Round(float64(ch)*scale)))
	gw, gh := nw+2, nh+2
	out := make([]float64, gw*gh)
	for i := range out {
		out[i] = 255
	}
	for y := 0; y < nh; y++ {
		sy := min(ch-1, int(float64(y)*float64(ch)/float64(nh)))
		for x := 0; x < nw; x++ {
			sx := min(cw-1, int(float64(x)*float64(cw)/float64(nw)))
			out[(y+1)*gw+x+1] = r.lum[(sy+1)*r.w+sx+1]
		}
	}
	return gw, gh, out
}

// flowFieldPaths generates Edge Tangent Flow streamlines guided by local structure tensors.
func flowFieldPaths(ctx context.Context, r traceRaster, opt traceOptions) ([][]point, error) {
	w, h := r.w, r.h
	blurred, err := separableGaussian(ctx, r.lum, w, h, 1.0)
	if err != nil {
		return nil, err
	}

	jxx := make([]float64, w*h)
	jyy := make([]float64, w*h)
	jxy := make([]float64, w*h)
	for y := 1; y < h-1; y++ {
		if y&31 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		for x := 1; x < w-1; x++ {
			i := y*w + x
			gx := (blurred[i-w+1] + 2*blurred[i+1] + blurred[i+w+1]) - (blurred[i-w-1] + 2*blurred[i-1] + blurred[i+w-1])
			gy := (blurred[i+w-1] + 2*blurred[i+w] + blurred[i+w+1]) - (blurred[i-w-1] + 2*blurred[i-w] + blurred[i-w+1])
			jxx[i] = gx * gx
			jyy[i] = gy * gy
			jxy[i] = gx * gy
		}
	}
	sxx, err := separableGaussian(ctx, jxx, w, h, 2.2)
	if err != nil {
		return nil, err
	}
	syy, err := separableGaussian(ctx, jyy, w, h, 2.2)
	if err != nil {
		return nil, err
	}
	sxy, err := separableGaussian(ctx, jxy, w, h, 2.2)
	if err != nil {
		return nil, err
	}

	vx := make([]float64, w*h)
	vy := make([]float64, w*h)
	for i := range vx {
		theta := 0.5*math.Atan2(2.0*sxy[i], sxx[i]-syy[i]) + math.Pi*0.5
		vx[i] = math.Cos(theta)
		vy[i] = math.Sin(theta)
	}

	cw, ch := w-2, h-2
	white := opt.WhiteThreshold
	if white <= 0 {
		white = 242
	}
	minDistMM := max(0.35, opt.FlowSpacingMM)
	if opt.PenWidthMM > 0 {
		minDistMM = max(minDistMM, opt.PenWidthMM*1.1)
	}

	occCell := minDistMM
	gridW := max(1, int(math.Ceil(opt.WidthMM/occCell))+1)
	gridH := max(1, int(math.Ceil(opt.HeightMM/occCell))+1)
	occupied := make([]bool, gridW*gridH)

	isOccupied := func(xMM, yMM float64) bool {
		gx := int(xMM / occCell)
		gy := int(yMM / occCell)
		if gx < 0 || gy < 0 || gx >= gridW || gy >= gridH {
			return true
		}
		return occupied[gy*gridW+gx]
	}
	markOccupied := func(xMM, yMM float64) {
		gx := int(xMM / occCell)
		gy := int(yMM / occCell)
		if gx >= 0 && gy >= 0 && gx < gridW && gy < gridH {
			occupied[gy*gridW+gx] = true
		}
	}

	toneAtMM := func(xMM, yMM float64) float64 {
		px := min(cw-1, max(0, int(xMM/opt.WidthMM*float64(cw))))
		py := min(ch-1, max(0, int(yMM/opt.HeightMM*float64(ch))))
		lum := r.lum[(py+1)*w+px+1]
		if lum >= white {
			return 0
		}
		return (white - lum) / white
	}
	tangentAtMM := func(xMM, yMM float64) (float64, float64) {
		px := min(cw-1, max(0, int(xMM/opt.WidthMM*float64(cw))))
		py := min(ch-1, max(0, int(yMM/opt.HeightMM*float64(ch))))
		idx := (py+1)*w + px + 1
		return vx[idx], vy[idx]
	}

	type seed struct {
		tone float64
		x, y float64
	}
	seedStep := minDistMM * 0.75
	seeds := make([]seed, 0)
	for sy := seedStep * 0.5; sy < opt.HeightMM; sy += seedStep {
		for sx := seedStep * 0.5; sx < opt.WidthMM; sx += seedStep {
			t := toneAtMM(sx, sy)
			if t > 0.08 {
				seeds = append(seeds, seed{tone: t, x: sx, y: sy})
			}
		}
	}
	sort.Slice(seeds, func(i, j int) bool { return seeds[i].tone > seeds[j].tone })

	const stepMM = 0.35
	polylines := make([][]point, 0)
	for idx, sd := range seeds {
		if idx&255 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if isOccupied(sd.x, sd.y) {
			continue
		}
		maxSteps := int(18 + 85*sd.tone)
		var backward, forward []point

		for _, dir := range []float64{-1, 1} {
			cx, cy := sd.x, sd.y
			lastX, lastY := 0.0, 0.0
			var pts []point
			for range maxSteps {
				tx, ty := tangentAtMM(cx, cy)
				tx *= dir
				ty *= dir
				if lastX != 0 || lastY != 0 {
					if tx*lastX+ty*lastY < 0 {
						tx, ty = -tx, -ty
					}
				}
				lastX, lastY = tx, ty
				// Convert image-down Y tangent to bed-up Y? Tangent in image space has +Y down; keep consistent:
				// Wait: in image space, gx is +X right, gy is +Y down; so +ty goes down in image (+py), which is -Y in plotter coords.
				cx += tx * stepMM
				cy += ty * stepMM
				if cx < 0 || cx > opt.WidthMM || cy < 0 || cy > opt.HeightMM {
					break
				}
				if toneAtMM(cx, cy) < 0.04 {
					break
				}
				if isOccupied(cx, cy) {
					break
				}
				markOccupied(cx, cy)
				pts = append(pts, point{cx, opt.HeightMM - cy})
			}
			if dir < 0 {
				backward = pts
			} else {
				forward = pts
			}
		}

		if len(backward)+len(forward) < 2 {
			continue
		}
		markOccupied(sd.x, sd.y)
		line := make([]point, 0, len(backward)+1+len(forward))
		for i := len(backward) - 1; i >= 0; i-- {
			line = append(line, backward[i])
		}
		line = append(line, point{sd.x, opt.HeightMM - sd.y})
		line = append(line, forward...)
		polylines = append(polylines, line)
	}
	return polylines, nil
}
