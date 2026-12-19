package main

import (
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestRunningSDAllowsEditingButNotMotion(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		a.printer = newPrinterClient(nil)
		a.printer.snapshot = printerSnapshot{Connected: true, State: "IDLE", StateAt: time.Now()}
		a.applyPrinterSnapshot(a.printer.snapshot)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			header(a)
			ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
				settingsPanel(a)
				previewPanel(a)
				devicePanel(a)
			})
			footer(a)
		})
	}, 1920, 1080)
	defer tt.Close()
	defer a.closeLife()
	a.confirmHome()
	a.surfaceReady.Set(true)
	tt.Frame()
	a.penHeightsConfirmed.Set(true)
	a.beginSDStart(a.printer.Snapshot())
	a.printer.handleReport([]byte(`{"print":{"gcode_state":"RUNNING"}}`))
	a.applyPrinterSnapshot(a.printer.Snapshot())
	a.finishSDStart(nil)
	a.errorText.Set("暂停请求未确认")
	a.finishImport(0, "bad.png", nil, errors.New("损坏"))
	tt.Frame()
	if !tt.HasText("暂停请求未确认") || !tt.HasText("bad.png：损坏") || !tt.HasText("SD 卡任务：RUNNING") {
		t.Fatalf("device or editor feedback lost: %v", tt.Texts())
	}
	next := image.NewGray(image.Rect(0, 0, 100, 80))
	a.finishImport(0, "next.png", next, nil)
	v := deviceTestPreview()
	v.OutSegments = 1
	a.preview.Set(v)
	tt.Frame()
	if a.image.Peek() != next || a.editorError.Peek() != "" || a.errorText.Peek() != "暂停请求未确认" {
		t.Fatal("import ignored or cleared the running job's feedback")
	}
	if err := tt.Click("允许裁切"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, label := range []string{"导入图片", "右转 90°", "适配纸张", "导出 G-code", "暂停 SD", "继续 SD", "停止", "恢复纸面定位"} {
		if button, ok := tt.AccessByRole(ui.RoleButton, label); !ok || button.Disabled {
			t.Fatalf("%s blocked during SD drawing", label)
		}
	}
	for _, label := range []string{"上传 SD 卡并绘制", "直接绘制（实验）", "抬笔走边框对位", "Z+ 远离纸面", "断开"} {
		if button, ok := tt.AccessByRole(ui.RoleButton, label); !ok || !button.Disabled {
			t.Fatalf("%s available during SD drawing", label)
		}
	}
	b := a.canvas.Bounds()
	start := ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2}
	end := ui.Point{X: start.X + 20, Y: start.Y + 16}
	x := a.imageX.Peek()
	tt.Press(start, 0)
	tt.MoveTo(end)
	tt.Release(end)
	if a.imageX.Peek() <= x || !a.sdActive.Peek() || a.stopRequested.Peek() {
		t.Fatalf("drag x %g -> %g, canvas %+v, active=%v stop=%v", x, a.imageX.Peek(), b, a.sdActive.Peek(), a.stopRequested.Peek())
	}
	a.showClasses.Set(true)
	a.correctionTool.Set("标为文字")
	tt.Frame()
	tt.Press(start, 0)
	tt.MoveTo(end)
	tt.Release(end)
	if a.correction.Peek().src != next {
		t.Fatal("correction drag blocked during SD drawing")
	}
}

func TestExportDuringDirectPauseKeepsSnapshotAndStop(t *testing.T) {
	a, tt := deviceTestState(t)
	a.confirmHome()
	a.placementXY.Set(point{140, 130})
	a.preview.Set(deviceTestPreview())
	a.drawFeed.Set(1200)
	a.drawBorder.Set(false)
	a.arcFitting.Set(false)
	a.gate = &plotGate{resume: make(chan struct{}, 1)}
	a.directActive.Set(true)
	a.toggleDirectPause()
	a.runAsync("直绘已暂停", a.gate.wait)
	path := filepath.Join(t.TempDir(), "next.gcode")
	picker := make(chan struct{})
	a.exportTo(func() (string, error) {
		<-picker
		return path, nil
	})
	a.finishImport(0, "another.png", image.NewGray(image.Rect(0, 0, 40, 60)), nil)
	a.drawFeed.Set(2400)
	a.preview.Set(plotPreview{})
	a.stopPlot()
	close(picker)
	drainDeviceTask(t, a, tt)
	deadline := time.Now().Add(2 * time.Second)
	for a.exporting.Peek() && time.Now().Before(deadline) {
		tt.Frame()
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "G1 X50.000 Y50.000 F1200") {
		t.Fatalf("wrong offline export after edit: %v / %s / %s", err, a.exportError.Peek(), data)
	}
	if a.directActive.Peek() || a.gate != nil || !strings.Contains(a.status.Peek(), "已取消直绘") || a.imageName.Peek() != "another.png" {
		t.Fatalf("export took over direct stop or blocked import: %q", a.status.Peek())
	}
	a.forgetPosition()
	if a.plotConfig().placementOffset() != (point{12, 2}) {
		t.Fatal("losing machine position shifted the next drawing")
	}
}
