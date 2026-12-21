package main

import (
	"math"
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
	a.contacts.Set(contactSeries{Count: 5, Z: [5]float64{0, 1, 1, 1, 1}})
	tt.Frame()
	if a.exportUnavailableReason() == "" {
		t.Fatal("negative range allowed")
	}
	a.contacts.Set(contactSeries{Count: 5, Z: [5]float64{90, 89, 89, 89, 89}})
	tt.Frame()
	if a.exportUnavailableReason() == "" {
		t.Fatal("scan above home allowed")
	}
	a.contacts.Set(contactSeries{Count: 3})
	tt.Frame()
	if a.exportUnavailableReason() == "" {
		t.Fatal("incomplete scan used manual range")
	}
}

func TestAutomaticPenLift(t *testing.T) {
	a, tt := deviceTestState(t)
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
	a.penUpZ.Set(8)
	a.pressureGray[1].Set(90)
	tt.Frame()
	if a.penUpZ.Peek() != 8 {
		t.Fatal("gray edit reset lift")
	}
	a.penDownZ.Set(.1)
	tt.Frame()
	if a.penUpZ.Peek() != 2.085 {
		t.Fatal("lower pressure ignored highest level")
	}
	a.pressureCount.Set(1)
	tt.Frame()
	if a.penUpZ.Peek() != .6 {
		t.Fatal("inactive pressure included")
	}
	a.editorTab.Set(1)
	tt.Frame()
	a.calibrationZ.Set(.5)
	tt.Frame()
	if a.penUpZ.Peek() != 1.4 {
		t.Fatal("scan highest mark not used")
	}
}
