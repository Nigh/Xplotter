package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func layerEditor(t *testing.T) *appState {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		ui.Row().Children(func() {
			ui.Column().Children(func() { layerControls(a) })
			previewPanel(a)
		})
	}, 1000, 700)
	t.Cleanup(tt.Close)
	t.Cleanup(a.closeLife)
	for i, name := range []string{"a", "b", "c"} {
		a.finishImport(0, name, image.NewGray(image.Rect(0, 0, 8, 8)), nil)
		a.imageScale.Set(10)
		a.imageX.Set(float64(i * 20))
		a.imageY.Set(float64(i * 30))
	}
	tt.Frame()
	return a
}

func TestLayerGroupEdits(t *testing.T) {
	a := layerEditor(t)
	a.selectLayer(0)
	a.toggleLayer(1)
	a.moveLayers(1)
	if a.layers[0].name != "c" || a.layers[1].name != "a" || a.layers[2].name != "b" || a.selected.Peek() != 2 || !a.selection[1] {
		t.Fatal("group order or selection changed")
	}
	a.moveLayers(-1)
	if a.layers[2].name != "c" || a.selected.Peek() != 1 {
		t.Fatal("move down")
	}
	a.toggleLayer(1)
	if a.selected.Peek() != 0 {
		t.Fatal("primary not restored")
	}
	a.toggleLayer(1)
	d := imageDragState{mode: imageDragMove, x: 20, y: 30, previewX: 27, previewY: 27, previewScale: 10}
	a.imageDrag = d
	if l := a.displayLayer(0); l.x != 7 || l.y != -3 {
		t.Fatal("group drag preview", l)
	}
	a.finishImageDrag(false)
	if a.layers[0].x != 0 || a.imageX.Peek() != 20 {
		t.Fatal("cancel changed group")
	}
	a.imageDrag = d
	a.finishImageDrag(true)
	if a.layers[0].x != 7 || a.layers[0].y != -3 || a.layers[1].x != 27 || a.layers[2].x != 40 {
		t.Fatal("group move", a.layers)
	}
	a.toggleHidden(1)
	if s := a.snapshotScene(); len(s.layers) != 2 || s.layers[1].name != "c" {
		t.Fatal("hidden primary is visible")
	}
	a.toggleHidden(0)
	a.toggleHidden(2)
	if !a.allHidden() || a.snapshotScene() != nil || a.hasRaster() {
		t.Fatal("hidden raster still active")
	}
	a.toggleHidden(2)
	if s := a.snapshotScene(); len(s.layers) != 1 || s.frame.x != 40 {
		t.Fatal("sole visible layer misplaced")
	}
	a.scanning.Set(true)
	a.deleteLayer()
	a.toggleHidden(2)
	if len(a.layers) != 3 || a.allHidden() {
		t.Fatal("scan permits edits")
	}
	a.scanning.Set(false)
	a.deleteLayer()
	if len(a.layers) != 1 || a.imageName.Peek() != "c" || !a.selection[0] {
		t.Fatal("group delete")
	}
	a.deleteLayer()
	if a.image.Peek() != nil || len(a.selection) != 0 || a.allHidden() {
		t.Fatal("delete last")
	}
}

func TestLayerVisibilityAndSelection(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		ui.Row().Children(func() {
			ui.Column().Children(func() {
				layerControls(a)
				borderControls(a)
			})
			previewPanel(a)
		})
		watchPreviewCalculation(a)
		watchPreviewRepaint(a)
	}, 1100, 800)
	defer tt.Close()
	defer a.closeLife()
	settle := func() {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			tt.Frame()
			if !a.previewBusy.Peek() {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("preview timeout")
			}
			time.Sleep(time.Millisecond)
		}
	}
	for _, name := range []string{"back.svg", "front.svg"} {
		a.finishImport(0, name, newSVGPreviewImage(svgArtwork{Width: 1, Height: 1, Paths: [][]point{{{0, 0}, {1, 1}}}}), nil)
		a.imageX.Set(50)
		a.imageY.Set(50)
		a.imageScale.Set(40)
	}
	settle()
	version := a.traceVersion
	if err := tt.Click("back.svg"); err != nil {
		t.Fatal(err)
	}
	settle()
	if a.selected.Peek() != 0 || a.traceVersion != version {
		t.Fatal("selection retraced artwork")
	}
	bed := previewBedLayout{scale: 1, size: 256}
	center := ui.Point{X: 70, Y: 186}
	a.pickLayer(center, bed, point{})
	if a.selected.Peek() != 1 {
		t.Fatal("overlap did not pick front")
	}
	a.toggleHidden(1)
	a.pickLayer(center, bed, point{})
	if a.selected.Peek() != 0 {
		t.Fatal("picked hidden front")
	}
	settle()
	if err := tt.Click("边框"); err != nil {
		t.Fatal(err)
	}
	settle()
	if !a.border.Peek().enabled || !tt.HasText("统一边距") {
		t.Fatal("border controls did not enable frame")
	}
	a.toggleHidden(0)
	settle()
	if a.editorStatus.Peek() != "所有图层已隐藏" || len(a.preview.Peek().Paths) != 0 || a.pathsUnavailableReason() == "" {
		t.Fatalf("hidden scene still available: %q", a.editorStatus.Peek())
	}
	a.toggleHidden(0)
	settle()
	if len(a.preview.Peek().Paths) != 2 {
		t.Fatalf("image and border not restored: %s", a.previewError.Peek())
	}
}

func TestBorderSnapshotAndOutput(t *testing.T) {
	a := layerEditor(t)
	a.toggleLayer(1)
	a.toggleLayer(0)
	a.deleteLayer()
	svg := newSVGPreviewImage(svgArtwork{Width: 3, Height: 4, Paths: [][]point{{{0, 0}, {3, 4}}}})
	a.finishImport(0, "frame.svg", svg, nil)
	a.imageX.Set(10)
	a.imageY.Set(20)
	a.imageScale.Set(40)
	if !a.border.Peek().linked || a.snapshotScene() != nil {
		t.Fatal("import did not default to linked, disabled border")
	}
	b := imageBorder{true, false, 1, 2, 3, 4}
	a.clipApproved.Set(true)
	a.outputReady = true
	if !a.setBorder(b) || a.clipApproved.Peek() || a.outputReady {
		t.Fatal("border failed to invalidate output")
	}
	for _, v := range []float64{-1, 256.1, math.NaN(), math.Inf(1)} {
		if a.setBorder(imageBorder{left: v}) || a.border.Peek() != b {
			t.Fatalf("invalid margin accepted: %v", v)
		}
	}
	scene := a.snapshotScene()
	if len(scene.layers) != 2 || len(a.layers) != 1 || !isRectangle(scene.layers[1].src) {
		t.Fatal("border not derived from owner")
	}
	if f := scene.frame; f.x != 9 || f.y != 16 || f.w != 34 || f.h != 46 {
		t.Fatalf("unexpected border: %+v", f)
	}
	check := func(scene *canvasScene) plotPreview {
		t.Helper()
		cfg := defaultPlotConfig()
		scene.setFrame(&cfg)
		in := traceInput{scene: scene, options: traceOptions{PenWidthMM: cfg.PenWidth}}
		v, _, err := in.components().finalPreview(context.Background(), scene, cfg, false, plotPreview{})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := check(scene)
	job, err := newPlotJob(v, false)
	if err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	if err := writeGCode(&data, job, false); err != nil {
		t.Fatal(err)
	}
	if len(v.ContourPaths) != 2 || !strings.Contains(data.String(), "G1 X43.000 Y62.000") || !strings.Contains(data.String(), "G1 X9.000 Y16.000") {
		t.Fatalf("border missing from preview or output: %s", data.String())
	}
	a.imageX.Set(5)
	if _, err := newPlotJob(check(a.snapshotScene()), false); !errors.Is(err, ErrUnapprovedCut) {
		t.Fatalf("unapproved border clip: %v", err)
	}
	a.imageX.Set(10)
	a.rotateSteps.Set(1)
	if f := a.snapshotScene().frame; f.w != 44 || f.h != 36 || f.x != 9 || f.y != 16 {
		t.Fatal("rotation moved margins", f)
	}
	a.toggleHidden(0)
	if a.snapshotScene() != nil {
		t.Fatal("hidden border visible")
	}
	a.toggleHidden(0)
	a.addRectangle()
	if a.setBorder(b) {
		t.Fatal("manual rectangle accepted border")
	}
	a.selectLayer(0)
	if a.border.Peek() != b {
		t.Fatal("did not restore border")
	}
	b.linked = true
	a.setBorder(b)
	if a.border.Peek() != (imageBorder{true, true, 1, 1, 1, 1}) {
		t.Fatal("relink did not use left margin")
	}
	b.enabled = false
	a.setBorder(b)
	if len(a.snapshotScene().layers) != 2 || a.border.Peek().bottom != 1 {
		t.Fatal("disabled border lost margin or emitted path")
	}
}

func TestLayerAlign(t *testing.T) {
	a := layerEditor(t)
	a.toggleLayer(0)
	for axis := range alignLabels {
		a.layers[2].x, a.layers[2].y = 40, 60
		a.imageX.Set(0)
		a.imageY.Set(0)
		a.imageScale.Set(20)
		a.alignLayers(axis)
		l, r := a.layers[0], a.layers[2]
		f := float64(axis%3) / 2
		if axis < 3 && (l.x != 30*f || r.x != 40*f || l.y != 0 || r.y != 60) || axis >= 3 && (l.y != 50*f || r.y != 60*f || l.x != 0 || r.x != 40) {
			t.Fatalf("%s: %+v %+v", alignLabels[axis], l, r)
		}
	}
}
