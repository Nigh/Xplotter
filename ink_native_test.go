package main

import (
	"fmt"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestNativeViewPenAndColors(t *testing.T) {
	for _, size := range [][2]float32{{1420, 900}, {1120, 720}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("APPDATA", dir)
			t.Setenv("XDG_CONFIG_HOME", dir)
			var a *appState
			tt := ui.NewTester(func() {
				a = newAppState(ui.Current())
				a.printer = newPrinterClient(nil)
				editorWorkspace(a)
				watchPreviewCalculation(a)
				watchPreviewRepaint(a)
			}, size[0], size[1])
			defer tt.Close()
			defer a.closeLife()
			tt.SetScale(1.25)
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(label, err)
				}
			}
			// Bring the requested control into the left panel's viewport, not
			// the scrollbar of a nested list.
			panelClick := func(label string) {
				t.Helper()
				box, ok := tt.Find(label)
				if !ok {
					t.Fatalf("missing %s", label)
				}
				tt.Scroll(ui.Point{X: 21, Y: 240}, 0, box.Center().Y-260)
				tt.Advance(200 * time.Millisecond)
				click(label)
			}
			settle := func() {
				t.Helper()
				waitPreviewFrame(t, tt, func() bool { return !a.previewBusy.Peek() })
				if msg := a.previewError.Peek() + a.editorError.Peek(); msg != "" {
					t.Fatal(msg)
				}
			}
			if a.penKind.Peek() != gel || tt.HasText("笔压档数") {
				t.Fatal("expected single-pressure gel controls")
			}
			panelClick("中性笔")
			click("秀丽笔")
			if a.penKind.Peek() != brush || !tt.HasText("笔压档数") {
				t.Fatal("brush selection did not enable levels")
			}
			panelClick("多色配置")
			tt.Advance(250 * time.Millisecond)
			panelClick("多色绘制")
			if !a.multiColor.Peek() {
				t.Fatal("color switch did not activate")
			}
			a.penWidth.Set(1.1)
			a.finishImport(0, "色块.png", colorArtwork(), nil)
			a.imageX.Set(38)
			a.imageY.Set(98)
			a.imageScale.Set(180)
			settle()
			panelClick("选用画笔 蓝 #0000FF")
			panelClick("色块配色操作")
			click("指定同原色")
			inkClick(a, tt, 1.0/6, .5)
			settle()
			panelClick("选用画笔 红 #FF0000")
			panelClick("色块配色操作")
			click("指定单块")
			inkClick(a, tt, .5, .5)
			settle()
			if !strings.Contains(a.inkInfo.Peek(), "红 #FF0000 · 单块") {
				t.Fatal(a.inkInfo.Peek())
			}
			click("最终效果预览")
			settle()
			if !a.finalPreview.Peek() {
				t.Fatal("final preview inactive")
			}
			img := tt.Image()
			scale := float32(img.Bounds().Dx()) / size[0]
			box := a.activeLayer().box(a.previewBed(a.canvas.Bounds(), 256), point{})
			for i := range 2 {
				area := image.Rect(int((box.X+box.W*(float32(i)+.2)/3)*scale), int((box.Y+box.H*.2)*scale), int((box.X+box.W*(float32(i)+.8)/3)*scale), int((box.Y+box.H*.8)*scale))
				pixels := 0
				for y := area.Min.Y; y < area.Max.Y; y++ {
					for x := area.Min.X; x < area.Max.X; x++ {
						c := img.RGBAAt(x, y)
						contrast := int(c.B) - int(c.R)
						if i == 0 && contrast > 60 || i == 1 && contrast < -60 {
							pixels++
						}
					}
				}
				if pixels < 10 {
					t.Fatalf("missing color %d at %v: %d pixels, %s", i, area, pixels, a.drawingOrder())
				}
			}
			m := a.inks.Peek()
			inkClick(a, tt, 1.0/6, .5)
			if a.inks.Peek() != m {
				t.Fatal("final preview allowed assignments")
			}
			click("绘图仪面板")
			if a.showDevice.Peek() {
				t.Fatal("device panel still open")
			}
			d := &colorDevice{appState: a, tt: tt, freshState: "IDLE"}
			a.printer.snapshot = printerSnapshot{Connected: true, State: "IDLE", StateAt: time.Now()}
			a.printer.connected = func() bool { return true }
			a.printer.publish = d.publish
			a.applyPrinterSnapshot(a.printer.snapshot)
			job, err := a.currentJob()
			if err != nil {
				t.Fatal(err)
			}
			jobs, err := job.colorBatches()
			if err != nil || len(jobs) != 3 {
				t.Fatal("batches", len(jobs), err)
			}
			a.colorRun = &colorRun{jobs: jobs, direct: true, kind: brush, name: "色块"}
			a.waitForPen()
			tt.Frame()
			const confirm = "已停稳、已换好指定画笔且高度正确"
			const next = "换笔完成，继续绘制"
			const cancel = "取消剩余颜色"
			for _, label := range []string{"请先目视确认打印头已在 X128、Y128、Z90 停稳，再换笔", confirm, next, cancel, "下一色：红 #FF0000"} {
				r, ok := tt.Find(label)
				if !ok || r.Empty() || r.X < 0 || r.X+r.W > size[0] || r.Y < 0 || r.Y+r.H > size[1] {
					t.Fatalf("missing or clipped %s: %v", label, r)
				}
			}
			if b, ok := tt.AccessByRole(ui.RoleButton, next); !ok || !b.Disabled {
				t.Fatal("confirmation gate missing")
			}
			if tt.Image().Bounds().Empty() {
				t.Fatal("empty change bar frame")
			}
			click(confirm)
			if b, ok := tt.AccessByRole(ui.RoleButton, next); !ok || b.Disabled {
				t.Fatal("change still disabled")
			}
			click(next)
			d.drain(t)
			if !a.waitingForPen.Peek() || a.penChangeConfirmed.Peek() || !tt.HasText("下一色：蓝 #0000FF") || d.packets.Len() == 0 {
				t.Fatal("incorrect next pen", a.status.Peek(), a.errorText.Peek())
			}
			click(cancel)
			if a.colorRun != nil || a.waitingForPen.Peek() || d.stops != 0 || tt.HasText(next) {
				t.Fatal("cancel did not release idle queue")
			}
		})
	}
}
