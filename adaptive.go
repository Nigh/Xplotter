package main

import "math"

type hatchHistogram [255]int

// Count only runs long enough to print. A sample owns half a step on each
// side, just as it does when splitting the line at pressure transitions.
func (h *hatchHistogram) record(samples []uint8, step, lo, hi, minStroke float64) {
	if hi <= lo || hi-lo < minStroke {
		return
	}
	// Interpolated endpoints may extend past the first and last samples.
	start := min(len(samples)-1, max(0, int(lo/step+.5)))
	end := max(1, min(len(samples), int(math.Ceil(hi/step+.5))))
	for _, gray := range samples[start:end] {
		h[gray]++
	}
}

func (h *hatchHistogram) tones(t pressureTones) pressureTones {
	type cluster struct {
		sum, count float64
	}
	var bins [255]cluster
	clusters := bins[:0]
	for gray, n := range h {
		if n > 0 {
			clusters = append(clusters, cluster{float64(gray) * float64(n), float64(n)})
		}
	}
	if len(clusters) == 0 {
		return t
	}
	center := func(i int) float64 { return clusters[i].sum / clusters[i].count }
	for len(clusters) > 1 {
		at, gap := 0, center(1)-center(0)
		for i := 1; i+1 < len(clusters); i++ {
			if d := center(i+1) - center(i); d < gap {
				at, gap = i, d
			}
		}
		if gap >= 12 && len(clusters) <= t.Count {
			break
		}
		clusters[at].sum += clusters[at+1].sum
		clusters[at].count += clusters[at+1].count
		copy(clusters[at+1:], clusters[at+2:])
		clusters = clusters[:len(clusters)-1]
	}

	if len(clusters) == 1 {
		// Use calibrated anchors without applying manual sample rounding.
		t.Used = 1<<t.Count - 1
		t.Used = 1 << t.level(center(0))
		return t
	}
	t.Used = 0
	prev := 0
	for i := range clusters {
		index := int(math.Round(float64(i*(t.Count-1)) / float64(len(clusters)-1)))
		t.Used |= 1 << index
		t.Gray[index] = int(math.Round(center(i)))
		// Keep unused calibration slots ordered, but never select them.
		for j := prev + 1; j < index; j++ {
			t.Gray[j] = t.Gray[prev] + int(math.Round(float64((j-prev)*(t.Gray[index]-t.Gray[prev]))/float64(index-prev)))
		}
		prev = index
	}
	return t
}
