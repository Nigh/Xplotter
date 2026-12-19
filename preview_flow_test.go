package main

import (
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestImportRetainsLatestArtworkAndLayoutOnFailure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		footer(a)
	}, 1120, 220)
	defer tt.Close()
	defer a.closeLife()
	current := image.NewGray(image.Rect(0, 0, 64, 32))
	a.importVersion = 2
	a.finishImport(2, "B.png", current, nil)
	a.imageX.Set(34)
	a.clipApproved.Set(true)
	a.finishImport(1, "A.png", image.NewGray(image.Rect(0, 0, 16, 16)), nil)
	broken := filepath.Join(dir, "broken.png")
	if err := os.WriteFile(broken, []byte("invalid PNG"), 0600); err != nil {
		t.Fatal(err)
	}
	a.importVersion++
	img, err := readArtwork(broken)
	a.finishImport(3, broken, img, err)
	tt.Frame()
	if a.image.Peek() != current || a.imageName.Peek() != "B.png" || a.imageX.Peek() != 34 || !a.clipApproved.Peek() {
		t.Fatal("obsolete or invalid import replaced the active artwork or its layout")
	}
	if !strings.Contains(a.editorError.Peek(), "broken.png") {
		t.Fatalf("missing import error: %q", a.editorError.Peek())
	}
	for _, label := range []string{"展开错误", "复制错误"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	if got := a.ctx.Clipboard().Text(); got != a.editorError.Peek() {
		t.Fatalf("incomplete error copied: %q", got)
	}
}

func TestClipApprovalFollowsPhysicalPlacement(t *testing.T) {
	input := previewInput{result: traceResult{Paths: [][]point{{{0, 8}, {20, 8}}}}, config: defaultPlotConfig()}
	next := input
	next.config.DrawFeed *= 2
	next.config.CurrentX++
	if !sameClipGeometry(input, next) {
		t.Fatal("speed or machine position changed a fixed placement")
	}
	next.config.CenterAtCurrentXY = true
	if sameClipGeometry(input, next) {
		t.Fatal("changed XY anchor reused clipping approval")
	}
	next = input
	next.config.ImageX++
	if sameClipGeometry(input, next) {
		t.Fatal("still-clipped paths moved without revoking clipping approval")
	}
	next = input
	next.result.Paths = [][]point{{{0, 9}, {20, 9}}}
	if sameClipGeometry(input, next) {
		t.Fatal("re-traced paths reused clipping approval")
	}
}

func TestPreviewUpdatesArcSegmentsAndLifts(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	line := make([]point, 65)
	for i := range line {
		angle := math.Pi / 2 * float64(i) / 64
		r := 20 + .02*math.Sin(8*angle)
		line[i] = point{50 + r*math.Cos(angle), 50 + r*math.Sin(angle)}
	}
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		a.image.Set(newSVGPreviewImage(svgArtwork{Width: 100, Height: 100, Paths: [][]point{line}}))
		a.imageX.Set(10)
		a.imageY.Set(10)
		a.vectorTolerance.Set(0)
		a.arcTolerance.Set(.005)
		a.arcFitting.Set(true)
		previewPanel(a)
		watchPreviewCalculation(a)
	}, 1100, 800)
	defer tt.Close()
	defer a.closeLife()
	check := func(tol float64) int {
		t.Helper()
		a.arcTolerance.Set(tol)
		deadline := time.Now().Add(2 * time.Second)
		for {
			tt.Frame()
			v := a.preview.Peek()
			if !a.previewBusy.Peek() && v.Config.ArcTolerance == tol {
				if !tt.HasText(fmt.Sprintf("轮廓 1 笔 / %d 段 · 排线 0 笔", v.SegmentsAfter)) || !tt.HasText("抬笔 1 次 · 空驶 0.0 mm") {
					t.Fatalf("stale preview: %v", tt.Texts())
				}
				return v.SegmentsAfter
			}
			if time.Now().After(deadline) {
				t.Fatalf("preview failed: %s", a.previewError.Peek())
			}
			time.Sleep(time.Millisecond)
		}
	}
	if precise, loose := check(.005), check(.05); loose >= precise {
		t.Fatalf("segments: %d then %d", precise, loose)
	}
	a.drawBorder.Set(true)
	tt.Frame()
	lifts, travel := previewMotion(a.preview.Peek(), true)
	if lifts != 2 || !tt.HasText(fmt.Sprintf("抬笔 2 次 · 空驶 %.1f mm", travel)) {
		t.Fatal("border lift missing")
	}
}

func TestPreviewMotionIncludesBorderAndInterstrokeGaps(t *testing.T) {
	v := plotPreview{Paths: [][]point{{{10, 20}, {20, 20}}, {{23, 24}, {10, 10}}}}
	if lifts, mm := previewMotion(v, false); lifts != 2 || mm != 5 {
		t.Fatalf("motion = %d lifts, %g mm", lifts, mm)
	}
	if lifts, mm := previewMotion(v, true); lifts != 3 || mm != 15 {
		t.Fatalf("motion with border = %d lifts, %g mm", lifts, mm)
	}
}

func TestRegionPlaybackPausesBeforeReturnVisit(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var a *appState
	paths := [][]point{{{20, 30}, {180, 30}}, {{20, 60}, {180, 60}}, {{20, 90}, {180, 90}}, {{20, 120}, {180, 120}}}
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		a.penWidth.Set(2)
		a.drawBorder.Set(false)
		a.arcFitting.Set(false)
		a.finalPreview.Set(true)
		a.preview.Set(plotPreview{Paths: paths, RegionIDs: []int{7, 7, 0, 7}, ContourPaths: paths[2:3], HatchPaths: [][]point{paths[0], paths[1], paths[3]}})
		previewPanel(a)
	}, 640, 640)
	defer tt.Close()
	defer a.closeLife()
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	ink := func(y float64) bool {
		bed := a.previewBed(a.canvas.Bounds(), 256)
		p := previewPoint(point{100, y}, bed.x, bed.y, bed.scale, bed.size)
		r, _, _, _ := tt.Image().At(int(p[0]), int(p[1])).RGBA()
		return r < 32000
	}
	click("区域播放")
	if !ink(30) || !ink(60) || ink(90) || ink(120) {
		t.Fatal("first step must show only the first contiguous region")
	}
	click("暂停预演")
	tt.Advance(time.Second)
	if ink(90) || ink(120) {
		t.Fatal("timer advanced while paused")
	}
	click("下一块")
	if !ink(90) || ink(120) {
		t.Fatal("contour and return visit played out of order")
	}
	click("看全部")
	if !ink(120) || len(a.preview.Peek().Paths) != 4 {
		t.Fatal("playback changed output paths")
	}
}
