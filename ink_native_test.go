package main

import (
	"fmt"
	"image"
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
			fill := func(label, value string) {
				t.Helper()
				panelClick(label)
				tt.Key(ui.Ctrl, ui.KeyA)
				tt.Type(value)
				tt.Frame()
			}
			rejected := func(message string) {
				t.Helper()
				if b, ok := tt.AccessByRole(ui.RoleButton, "保存范围"); !ok || !b.Disabled || !tt.HasText(message) {
					t.Fatalf("expected disabled save and %q, got %v", message, tt.Texts())
				}
			}
			settle := func() {
				t.Helper()
				waitPreviewFrame(t, tt, func() bool { return !a.previewBusy.Peek() })
				if msg := a.previewError.Peek() + a.editorError.Peek(); msg != "" {
					t.Fatal(msg)
				}
			}
			click("画笔管理")
			if !tt.HasText("手动输入笔压") || tt.HasText("笔型") || tt.HasText("画纸调平与接触高度") {
				t.Fatal("unexpected pen menu", tt.Texts())
			}
			const blue = "启用画笔 蓝 #0000FF"
			const red = "启用画笔 红 #FF0000"
			panelClick("启用画笔 黑 #000000")
			if !a.inks.Peek().enabled("#000000") || a.inkError.Peek() == "" || !tt.HasText(a.inkError.Peek()) {
				t.Fatal("last pen was not protected", tt.Texts())
			}
			panelClick("选用画笔 蓝 #0000FF")
			if a.multiColor.Peek() || a.inks.Peek().enabled("#0000FF") {
				t.Fatal("editing enabled an inactive pen")
			}
			panelClick(red)
			if !a.multiColor.Peek() || a.inkTarget.Peek() != "#0000FF" || a.penHex.Peek() != "#0000FF" {
				t.Fatal("switch changed the pen being edited")
			}
			panelClick("添加挡位")
			fill("第 2 挡下压量", "0.100")
			click("保存画笔")
			click("图像处理")
			click("画笔分配")
			tt.Advance(250 * time.Millisecond)
			panelClick(red)
			if a.multiColor.Peek() || !tt.HasText("已启用 1 支 · 单色绘制") {
				t.Fatal("pen panels disagree on enabled pens", tt.Texts())
			}
			panelClick("选用画笔 蓝 #0000FF")
			panelClick("添加颜色范围")
			panelClick("保存范围")
			panelClick("添加颜色范围")
			rejected("与第 1 个 HSL 范围重叠（蓝 #0000FF）")
			panelClick("选择范围画笔")
			click("红 #FF0000")
			if b, ok := tt.AccessByRole(ui.RoleButton, "保存范围"); !ok || b.Disabled || tt.HasText("斜纹不可选") {
				t.Fatal("inactive pen still blocks another pen's range", tt.Texts())
			}
			panelClick("保存范围")
			panelClick(blue)
			panelClick(red)
			if a.inks.Peek().enabled("#FF0000") || !tt.HasText("范围 2（红 #FF0000）与第 1 个 HSL 范围重叠（蓝 #0000FF）") || !tt.HasText(a.inkError.Peek()) {
				t.Fatal("switch accepted overlapping pens or hid error", tt.Texts())
			}
			saved := func() *inkMapping {
				t.Helper()
				m, err := loadPenColors()
				if err != nil {
					t.Fatal(err)
				}
				return m
			}
			if m := saved(); m.enabled("#FF0000") || !m.enabled("#0000FF") || len(m.rules) != 2 || m.rules[1].hex != "#FF0000" {
				t.Fatal("failed toggle changed saved assignments", m.rules)
			}
			panelClick("删除第 2 个范围")
			if m := saved(); len(m.rules) != 1 || m.rules[0].hex != "#0000FF" {
				t.Fatal("deletion did not persist", m.rules)
			}
			panelClick("清除当前笔分配")
			if m := saved(); len(m.rules) != 0 {
				t.Fatal("clearing pen did not persist", m.rules)
			}
			panelClick(red)
			if !tt.HasText("已启用 3 支 · 多色绘制") || a.inkError.Peek() != "" {
				t.Fatal("resolved pen conflict not reflected", tt.Texts())
			}
			a.penWidth.Set(1.1)
			a.finishImport(0, "轮廓.svg", newSVGPreviewImage(svgArtwork{
				Width: 10, Height: 10, Paths: [][]point{{{1, 2.5}, {9, 2.5}}, {{1, 7.5}, {9, 7.5}}},
			}), nil)
			a.imageX.Set(20)
			a.imageY.Set(24)
			a.imageScale.Set(60)
			settle()
			panelClick("选用画笔 蓝 #0000FF")
			panelClick("轮廓第 2 挡")
			panelClick("指定全部轮廓")
			settle()
			if m := a.inks.Peek(); m.contourHex != "#0000FF" || m.contourLevel != 2 {
				t.Fatal("wrong common contour pen or pressure", m.contourHex, m.contourLevel)
			}
			panelClick("清除统一笔")
			settle()
			panelClick("分笔画布操作")
			click("指定单轮廓")
			inkClick(a, tt, .5, .25)
			settle()
			if m := a.inks.Peek(); len(m.contours) != 1 || m.contours[0].hex != "#0000FF" || m.contours[0].level != 2 {
				t.Fatal("single contour not assigned", a.inkInfo.Peek())
			}
			panelClick("清除当前笔分配")
			settle()
			if a.inks.Peek().referenced("#0000FF") {
				t.Fatal("blue contour was not cleared")
			}
			a.finishImport(0, "色块.png", colorArtwork(), nil)
			a.imageX.Set(38)
			a.imageY.Set(98)
			a.imageScale.Set(180)
			settle()
			panelClick("添加颜色范围")
			panelClick("范围第 1 挡")
			rejected("至少选择一个")
			panelClick("范围第 1 挡")
			panelClick("范围第 2 挡")
			fill("色相起点", "360")
			rejected("0–359°")
			fill("色相起点", "350")
			fill("色相终点", "10")
			fill("饱和度起点", "20")
			fill("亮度终点", "95")
			panelClick("保存范围")
			settle()
			want := hatchRule{bounds: hslRange{350, 10, 20, 100, 0, 95}, hex: "#0000FF", levels: 3}
			if rules := a.inks.Peek().rules; len(rules) != 1 || rules[0] != want {
				t.Fatal("wrong crossing range or levels", rules)
			}
			panelClick("添加颜色范围")
			rejected("与第 1 个 HSL 范围重叠（蓝 #0000FF）")
			fill("色相起点", "10")
			fill("色相终点", "350")
			panelClick("保存范围")
			settle()
			if rules := a.inks.Peek().rules; len(rules) != 2 || rules[1].hex != want.hex {
				t.Fatal("adjacent ranges cannot share a pen", rules)
			}
			panelClick("编辑第 2 个范围")
			panelClick("选择范围画笔")
			click("红 #FF0000")
			fill("色相起点", "9")
			rejected("与第 1 个 HSL 范围重叠（蓝 #0000FF）")
			if a.inks.Peek().rules[1].hex != want.hex {
				t.Fatal("invalid edit changed the applied pen")
			}
			fill("色相起点", "90")
			fill("色相终点", "160")
			panelClick("保存范围")
			settle()
			if rules := a.inks.Peek().rules; len(rules) != 2 || rules[0] != want || rules[1] != (hatchRule{bounds: hslRange{90, 160, 0, 100, 0, 100}, hex: "#FF0000", levels: 1}) {
				t.Fatal("editing one range changed the wrong assignment", rules)
			}
			panelClick("添加颜色范围")
			fill("色相起点", "180")
			fill("色相终点", "240")
			panelClick("保存范围")
			settle()
			panelClick("删除第 3 个范围")
			settle()
			if m := saved(); len(m.rules) != 2 || m.rules[0] != want || m.rules[1] != a.inks.Peek().rules[1] {
				t.Fatal("range not deleted")
			}
			click("最终效果预览")
			settle()
			if !a.finalPreview.Peek() {
				t.Fatal("final preview inactive")
			}
			img := tt.Image()
			scale := float32(img.Bounds().Dx()) / size[0]
			box := a.activeLayer().box(a.previewBed(a.canvas.Bounds(), 256), point{})
			for i, block := range []float32{0, 2} {
				area := image.Rect(int((box.X+box.W*(block+.2)/3)*scale), int((box.Y+box.H*.2)*scale), int((box.X+box.W*(block+.8)/3)*scale), int((box.Y+box.H*.8)*scale))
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
			line := a.layers[0].box(a.previewBed(a.canvas.Bounds(), 256), point{})
			tt.ClickAt(ui.Point{X: line.X + line.W/2, Y: line.Y + line.H/4})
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
			plan := &probeReceipt{pens: a.previewPens.Peek(), origin: point{72, 70}, gap: 4, liftOffset: 4}
			a.colorRun = &colorRun{jobs: jobs, direct: true, plan: plan, preview: a.preview.Peek(), name: "色块"}
			a.waitForPen()
			tt.Frame()
			const confirm = "已停稳、已换指定画笔，画纸未移动"
			const next = "选用当前笔，标定第 2 框"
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
			tt.Frame()
			if !a.showDevice.Peek() || !a.changingPen.Peek() || a.probePoint() != (point{81, 70}) || d.packets.Len() != 0 {
				t.Fatal("wrong second square or motion before positioning")
			}
			if b, ok := tt.AccessByRole(ui.RoleButton, "绘制当前笔"); !ok || !b.Disabled {
				t.Fatal("unmeasured replacement was enabled")
			}
			d.acceptSquare(t)
			click("绘制当前笔")
			d.drain(t)
			if !a.waitingForPen.Peek() || a.penChangeConfirmed.Peek() || !tt.HasText("下一色：蓝 #0000FF") || d.packets.Len() == 0 {
				t.Fatal("incorrect next pen", a.status.Peek(), a.errorText.Peek())
			}
			click(cancel)
			if a.colorRun != nil || a.waitingForPen.Peek() || d.stops != 0 || tt.HasText(next) {
				t.Fatal("cancel did not release idle queue")
			}
			panelClick("清空分配")
			settle()
			if len(saved().rules) != 0 || len(a.inks.Peek().rules) != 0 || len(a.previewPens.Peek()) != 1 {
				t.Fatal("unmatched colors still produce hatch passes", a.drawingOrder())
			}
		})
	}
}
