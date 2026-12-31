package main

import "fmt"

const (
	levelMinW       = 40.0
	levelMinH       = 70.0
	levelHalfWidth  = 3.0
	levelHalfHeight = 6.4
)

type levelMap struct {
	X, Y, W, H                  float64
	Counts                      [25]int // top row first, as seen on paper
	BaseZ                       float64 // lowest (bottom) line of the printed ladder
	Lines, StepTicks, SpanTicks int
	Wide                        bool `json:"wide,omitempty"`
}

func levelMinHeight(wide bool) float64 {
	if wide {
		return 2 * levelMinH
	}
	return levelMinH
}

func (m levelMap) valid() bool {
	b, _ := plotBounds(defaultPlotConfig())
	if m.Lines == 0 {
		if m.Wide || m.StepTicks != 0 || m.SpanTicks != 0 {
			return false
		}
	} else if m.Lines < 5 || m.Lines > maxLevelLines || m.StepTicks < 1 || m.StepTicks > 20 || m.SpanTicks > 18000 || m.SpanTicks < (m.Lines-1)*m.StepTicks || m.SpanTicks%m.StepTicks != 0 {
		return false
	}
	if !inSettingsRange(m.BaseZ, 0, plotHomeZ-m.span()+1e-9) || !inSettingsRange(m.X, b.minX, b.maxX) || !inSettingsRange(m.Y, b.minY, b.maxY) ||
		!inSettingsRange(m.W, levelMinW, b.maxX-m.X+1e-9) || !inSettingsRange(m.H, levelMinHeight(m.Wide), b.maxY-m.Y+1e-9) {
		return false
	}
	for _, n := range m.Counts {
		if n < 0 || n > m.lines() {
			return false
		}
	}
	return true
}

func (m *levelMap) sample(i int) point {
	w, h := m.inset()
	return point{m.X + w + float64(i%5)*(m.W-2*w)/4,
		m.Y + m.H - h - float64(i/5)*(m.H-2*h)/4}
}

// Continue the boundary slope outside the samples. At corners use the tangent
// plane, not a bilinear cross term that grows quadratically with distance.
func (m *levelMap) height(p point) float64 {
	if m.W == 0 {
		return 0
	}
	first := m.sample(0)
	w, h := m.inset()
	x := 4 * (p.x - first.x) / (m.W - 2*w)
	y := 4 * (first.y - p.y) / (m.H - 2*h)
	col, row := max(0, min(3, int(x))), max(0, min(3, int(y)))
	u, v := x-float64(col), y-float64(row)
	i := row*5 + col
	a, b, c, d := m.Counts[i], m.Counts[i+1], m.Counts[i+5], m.Counts[i+6]
	du, dv := u-max(0, min(1, u)), v-max(0, min(1, v))
	scale := .025
	if m.Lines != 0 {
		a, b, c, d = m.ticks(a), m.ticks(b), m.ticks(c), m.ticks(d)
		scale = depthTick
	}
	return scale * (float64(a) + u*float64(b-a) + v*float64(c-a) + (u*v-du*dv)*float64(a-b-c+d))
}

func levelPreview(cfg plotConfig, frame levelMap) (plotPreview, error) {
	if !frame.valid() {
		return plotPreview{}, fmt.Errorf("调平框须在绘制区内，且至少为 %.0f × %.0f mm", levelMinW, levelMinHeight(frame.Wide))
	}
	if err := validateConfig(cfg); err != nil {
		return plotPreview{}, err
	}
	check := cfg
	check.PenDownZ += frame.span()
	if err := validateDrawingHeights(check); err != nil {
		return plotPreview{}, fmt.Errorf("调平最高 Z %.3f mm 不安全：%w", check.PenDownZ, err)
	}
	halfHeight := levelHalfHeight
	if frame.Wide {
		halfHeight *= 2
	}
	count := frame.lines()
	n := 25 * count
	v := plotPreview{Config: cfg, Paths: make([][]point, n), PathZ: make([]float64, n), ArcPaths: make([][]fittedArc, n), SegmentsBefore: n, SegmentsAfter: n}
	lines := make([][2]point, n)
	for i := range frame.Counts {
		p := frame.sample(i)
		for j := range count {
			k := i*count + j
			y := p.y + halfHeight - 2*halfHeight*float64(j)/float64(count-1)
			half := levelHalfWidth
			if (count-j)%5 != 0 {
				half -= 1
			}
			if j%2 != 0 {
				half = -half
			}
			lines[k] = [2]point{{p.x - half, y}, {p.x + half, y}}
			v.Paths[k] = lines[k][:]
			v.PathZ[k] = cfg.PenDownZ + float64(frame.ticks(count-j))*depthTick
		}
	}
	v.ContourPaths = v.Paths
	return v, nil
}

// The bottom line is #1, so N continuous lines put first ink N-1 steps above it.
func (m *levelMap) contact(p point) float64 {
	if m.Lines == 0 {
		return m.BaseZ + (m.height(p) - .025)
	}
	return m.BaseZ + m.height(p)
}

func (m *levelMap) correction(p point) float64 {
	return m.height(p) - m.height(point{plotHomeX, plotHomeY})
}

func (a *appState) levelActive() bool { return a.level.Get().W != 0 }

func (a *appState) levelJob(job *plotJob) {
	if a.level == nil || a.scanning.Peek() && a.calibrationMode.Peek() != verifyPressure {
		return
	}
	m := a.level.Peek()
	if m == (levelMap{}) {
		return
	}
	job.Level = &m
}
