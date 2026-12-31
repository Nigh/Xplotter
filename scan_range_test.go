package main

import (
	"math"
	"strings"
	"testing"
)

func TestAdaptiveScanRange(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
	a.editorTab.Set(1)
	settle()
	for _, tc := range []struct {
		lo, hi, pad, step float64
		lines             int
		bottom, top       float64
	}{
		{1, 1, 0, .025, 5, .95, 1.05},
		{0, 0, 0, .005, 5, 0, .02},
		{1, 1.1, .05, .025, 9, .95, 1.15},
		{1.012, 1.083, .01, .01, 11, 1, 1.1},
		{1, 1.2, .2, .025, 20, .8, 1.4},
		{1, 1.2, .2, .005, 20, .8, 1.4},
	} {
		a.contactOffset.Set(tc.pad)
		a.zResolution.Set(tc.step)
		a.contacts.Set(contactSeries{Count: 5, Z: [5]float64{tc.hi, tc.lo, tc.hi, tc.lo, tc.lo}})
		settle()
		m := a.scanSnapshot()
		if !m.valid() || m.lines() != tc.lines || math.Abs(m.BaseZ-tc.bottom) > 1e-9 || math.Abs(m.BaseZ+m.span()-tc.top) > 1e-9 || math.Abs(a.penUpZ.Peek()-tc.top-.5) > 1e-9 {
			t.Fatalf("%+v: range %+v up=%g", tc, m, a.penUpZ.Peek())
		}
		job, err := a.currentJob()
		if err != nil || len(job.PathZ) != 25*tc.lines {
			t.Fatalf("%+v: %v paths=%d", tc, err, len(job.PathZ))
		}
		for j := range tc.lines {
			z := job.PathZ[j]
			n := tc.lines - j
			if j > 0 && job.PathZ[j-1]-z < tc.step-1e-9 || math.Abs(z/tc.step-math.Round(z/tc.step)) > 1e-8 {
				t.Fatalf("non-quantized step: %v", job.PathZ[:tc.lines])
			}
			width := job.Paths[j][1].x - job.Paths[j][0].x
			if (width > 0) != (j%2 == 0) || (math.Abs(width) == 6) != (n%5 == 0) {
				t.Fatalf("mark %d width %g", n, width)
			}
			m.Counts[12] = n
			if math.Abs(m.contact(m.sample(12))-z) > 1e-9 {
				t.Fatalf("count %d does not recover printed Z %.3f", n, z)
			}
		}
	}
	a.penHeightsConfirmed.Set(true)
	a.contacts.Set(contactSeries{Count: 5, Z: [5]float64{1.2, .9, 1.2, 1, 1}})
	settle()
	if a.penHeightsConfirmed.Peek() || a.penUpZ.Peek() != 1.9 {
		t.Fatal("changing only the bottom of a ladder kept an outdated height confirmation")
	}
	a.contacts.Set(contactSeries{Count: 5, Z: [5]float64{0, 1, 1, 1, 1}})
	tt.Frame()
	if a.plotUnavailableReason() == "" {
		t.Fatal("negative range allowed")
	}
	a.contacts.Set(contactSeries{Count: 5, Z: [5]float64{90, 89, 89, 89, 89}})
	tt.Frame()
	if a.plotUnavailableReason() == "" {
		t.Fatal("scan above home allowed")
	}
	a.contacts.Set(contactSeries{Count: 3})
	tt.Frame()
	if a.plotUnavailableReason() == "" {
		t.Fatal("incomplete scan used manual range")
	}
}

func TestAutomaticPenLift(t *testing.T) {
	a, tt := deviceTestState(t)
	a.switchPen(brush)
	tt.Frame()
	a.penDownZ.Set(1.25)
	tt.Frame()
	if a.penUpZ.Peek() != 1.75 {
		t.Fatal(a.penUpZ.Peek())
	}
	a.pressureCount.Set(3)
	tt.Frame()
	a.extraZ[1].Set(1.585)
	tt.Frame()
	if a.penUpZ.Peek() != 2.085 {
		t.Fatal(a.penUpZ.Peek())
	}
	a.liftOffset.Set(.1)
	a.pressureGray[1].Set(90)
	tt.Frame()
	if a.penUpZ.Peek() != 1.685 {
		t.Fatal("gray edit reset lift")
	}
	a.penDownZ.Set(.1)
	tt.Frame()
	if a.penUpZ.Peek() != 1.685 {
		t.Fatal("lower pressure ignored highest level")
	}
	a.pressureCount.Set(1)
	tt.Frame()
	if a.penUpZ.Peek() != .2 {
		t.Fatal("inactive pressure included")
	}
	a.editorTab.Set(1)
	tt.Frame()
	a.calibrationZ.Set(.5)
	tt.Frame()
	if a.penUpZ.Peek() != 1 {
		t.Fatal("scan highest mark not used")
	}
	a.editorTab.Set(0)
	tt.Frame()
	if a.penUpZ.Peek() != .2 || a.settingsSnapshot().LiftOffset != .1 {
		t.Fatal("scan replaced the manual offset or drawing height")
	}
}

func TestPenScanPatterns(t *testing.T) {
	a, _, _, settle := previewEditor(t)
	for _, tc := range []struct {
		kind          penKind
		lines         int
		step, spacing float64
	}{
		{gel, 17, .025, .8}, {brush, 5, .1, 6.4},
	} {
		if tc.kind == brush {
			a.switchPen(brush)
		}
		a.penDownZ.Set(1)
		a.editorTab.Set(1)
		a.calibrationZ.Set(1)
		settle()
		m := a.scanSnapshot()
		if !m.valid() || m.Wide != (tc.kind == brush) || m.Lines != tc.lines || m.BaseZ != 1 || m.SpanTicks != 80 || float64(m.StepTicks)*depthTick != tc.step {
			t.Fatalf("%s ladder: %+v", tc.kind, m)
		}
		job, err := a.currentJob()
		if err != nil || len(job.Paths) != 25*tc.lines || len(job.PathZ) != len(job.Paths) || job.Level != nil {
			t.Fatalf("%s ladder: paths=%d heights=%d: %v", tc.kind, len(job.Paths), len(job.PathZ), err)
		}
		for i, path := range job.Paths {
			j := i % tc.lines
			if math.Abs(job.PathZ[i]-(1.4-float64(j)*tc.step)) > 1e-9 ||
				j > 0 && math.Abs(job.Paths[i-1][0].y-path[0].y-tc.spacing) > 1e-9 {
				t.Fatalf("%s mark %d: %v Z=%.3f", tc.kind, i, path, job.PathZ[i])
			}
		}
		a.editorTab.Set(0)
		settle()
	}
}

func TestContactSquareClearanceAndPreview(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
	a.editorTab.Set(1)
	for _, kind := range []penKind{gel, brush} {
		a.switchPen(kind)
		a.levelBox.Set(levelMap{X: 5, Y: 5, W: 68, H: 140, Wide: kind == brush})
		a.calibrationZ.Set(1)
		settle()
		m := a.scanSnapshot()
		bed := a.previewBed(a.canvas.Bounds(), 256)
		img := tt.Image()
		for i, cp := range contactPoints {
			c, p := m.sample(cp.sample), contactCorner(m, i)
			if p.y+2.5 != c.y || (p.x < c.x) != (i == 1 || i == 2) {
				t.Fatalf("%s point %d: wrong offset %v from %v", kind, i, p, c)
			}
			for _, line := range a.preview.Peek().Paths {
				if line[0].y >= p.y && line[0].y <= p.y+5 && min(line[0].x, line[1].x) < p.x+7 && max(line[0].x, line[1].x) > p.x-2 {
					t.Fatalf("%s point %d: tick %v too close to square at %v", kind, i, line, p)
				}
			}
			if i != 0 {
				continue
			}
			for _, q := range []point{{p.x, c.y}, {p.x + 5, c.y}, {p.x + 2.5, p.y}, {p.x + 2.5, p.y + 5}} {
				xy := previewPoint(q, bed.x, bed.y, bed.scale, bed.size)
				orange := false
				for dy := -1; dy <= 1; dy++ {
					for dx := -1; dx <= 1; dx++ {
						pixel := img.RGBAAt(int(xy[0])+dx, int(xy[1])+dy)
						orange = orange || int(pixel.R)-int(pixel.G) > 45 && int(pixel.G)-int(pixel.B) > 35
					}
				}
				if !orange {
					t.Fatalf("%s missing trial square edge at %v", kind, q)
				}
			}
		}
	}
}

func TestPenWideScanQuantization(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
	a.switchPen(brush)
	a.editorTab.Set(1)
	a.levelBox.Set(levelMap{X: 5, Y: 5, W: 40, H: 140, Wide: true})
	settle()
	points := contactSeries{Count: 5, Z: [5]float64{1, 1.1, 1.2, 3.5, 1.3}}
	a.contacts.Set(points)
	settle()
	m := a.scanSnapshot()
	if !m.valid() || !m.Wide || m.Lines != 20 || m.SpanTicks != 580 || !strings.Contains(a.scanDescription(), "0.100–0.200 mm") {
		t.Fatalf("wrong quantized ladder: %+v %s", m, a.scanDescription())
	}
	job, err := a.currentJob()
	if err != nil || len(job.Paths) != 500 {
		t.Fatalf("wide output: %d paths: %v", len(job.Paths), err)
	}
	for i := range m.Counts {
		center := m.sample(i)
		for j := range m.Lines {
			k := i*m.Lines + j
			m.Counts[i] = m.Lines - j
			if math.Abs(m.contact(center)-job.PathZ[k]) > 1e-9 {
				t.Fatalf("sample %d line %d: %.3f vs printed %.3f", i, j, m.contact(center), job.PathZ[k])
			}
			for _, p := range job.Paths[k] {
				// Each sample owns a disjoint 8 × 28 mm cell in the minimum frame.
				if math.Abs(p.x-center.x) >= 4 || math.Abs(p.y-center.y) >= 14 || !pointInRect(rect{5, 5, 45, 145}, p) {
					t.Fatalf("mark %d outside cell: %v", k, p)
				}
			}
		}
	}
	m.H = 139.99
	if _, err := levelPreview(defaultPlotConfig(), m); err == nil || !strings.Contains(err.Error(), "40 × 140") {
		t.Fatalf("short frame: %v", err)
	}
	for _, z := range []float64{0, 90} {
		points.Z[0] = z
		a.contacts.Set(points)
		tt.Frame()
		if a.plotUnavailableReason() == "" {
			t.Fatalf("unsafe scan from %.3f accepted", z)
		}
	}
}
