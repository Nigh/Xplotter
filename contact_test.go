package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestContactRectangle(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		a.printer = newPrinterClient(nil)
		a.printer.snapshot = printerSnapshot{Connected: true, State: "IDLE", StateAt: time.Now()}
		a.printer.connected = func() bool { return true }
		a.applyPrinterSnapshot(a.printer.snapshot)
		settingsPanel(a)
	}, 330, 2400)
	defer tt.Close()
	defer a.closeLife()
	var commands []string
	fail := false
	a.printer.publish = func(_ context.Context, _ string, body []byte) error {
		var msg struct{ Print map[string]string }
		if err := json.Unmarshal(body, &msg); err != nil {
			return err
		}
		if msg.Print == nil {
			a.printer.handleReport([]byte(`{"print":{"gcode_state":"IDLE"}}`))
			return nil
		}
		if fail {
			return errors.New("lost connection")
		}
		commands = append(commands, strings.Join(strings.Fields(msg.Print["param"]), " "))
		a.printer.handleReport([]byte(fmt.Sprintf(`{"print":{"sequence_id":%q,"result":"success"}}`, msg.Print["sequence_id"])))
		return nil
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		drainDeviceTask(t, a, tt)
		tt.Frame()
	}
	click("笔压校准")
	if a.contactReady() == "" {
		t.Fatal("unhomed move enabled")
	}
	a.confirmHome()
	a.surfaceReady.Set(true)
	a.machineZ.Set(1.2)
	a.penUpZ.Set(1.8)
	a.drawFeed.Set(4800)
	a.levelBox.Set(levelMap{X: 110, Y: 100, W: 40, H: 70})
	tt.Frame()
	if a.contactProblem() == "" {
		t.Fatal("draw enabled away from start")
	}
	var confirmed contactSeries
	for i, p := range []point{{110, 156}, {142, 156}, {142, 100}, {110, 100}, {126, 128}} {
		if got := contactCorner(a.levelFrame(), i); got != p {
			t.Fatalf("point %d: got %v, want %v", i, got, p)
		}
		click("抬笔并定位到试画起点")
		want := fmt.Sprintf("G90 G0 Z1.800 F1200 G0 X%.3f Y%.3f F3000 M400", p.x, p.y)
		if len(commands) != 1 || commands[0] != want || a.contactProblem() == "" {
			t.Fatalf("unsafe approach %v %s", commands, a.errorText.Peek())
		}
		commands = nil
		a.machineZ.Set(1.2 + float64(i)*.025)
		tt.Frame()
		trials := 1
		if i == 0 {
			trials = 2
		}
		for trial := range trials {
			click("下降 0.1 mm 并试画矩形")
			z := float64(1100+i*25-trial*100) / 1000
			want = fmt.Sprintf("G90 G1 Z%.3f F120 G1 X%.3f F4800 G1 Y%.3f G1 X%.3f G1 Y%.3f G0 Z1.800 F1200 M400", z, p.x+8, p.y+14, p.x, p.y)
			if len(commands) != 1 || commands[0] != want || a.machineZ.Peek() != 1.8 || a.contactZ.Peek() != z {
				t.Fatalf("point %d trial %d: %v %v %s", i, trial, commands, a.contactZ.Peek(), a.errorText.Peek())
			}
			commands = nil
			confirmed.Z[i] = z
		}
		click("确认矩形完整")
		confirmed.Count++
		if a.contacts.Peek() != confirmed || a.contactZ.Peek() >= 0 || len(commands) != 0 || a.penHeightsConfirmed.Peek() {
			t.Fatalf("point %d: %v commands %v", i, a.contacts.Peek(), commands)
		}
	}
	if a.contactReady() == "" || a.contactProblem() == "" {
		t.Fatal("motion enabled after fifth confirmation")
	}
	m := a.scanSnapshot()
	if m.BaseZ != .8 || m.Lines != 20 || m.SpanTicks != 120 || a.penUpZ.Peek() != 1.9 {
		t.Fatalf("five-point range: %+v lift %.3f", m, a.penUpZ.Peek())
	}
	click("重置五点试画")
	if a.contacts.Peek() != (contactSeries{}) || a.contactReady() != "" {
		t.Fatal("reset did not restart series")
	}
	a.machineX.Set(110)
	a.machineY.Set(156)
	a.contactZ.Set(.05)
	tt.Frame()
	if a.contactProblem() == "" {
		t.Fatal("negative Z accepted")
	}
	a.contacts.Set(contactSeries{Count: 1, Z: [5]float64{1}})
	a.levelBox.Set(levelMap{X: 109, Y: 100, W: 40, H: 70})
	tt.Frame()
	if a.contactZ.Peek() >= 0 || a.contacts.Peek() != (contactSeries{}) {
		t.Fatal("stale trial after frame move")
	}
	fail = true
	click("抬笔并定位到试画起点")
	if a.homed.Peek() || !a.uncertain.Peek() {
		t.Fatal("failed motion retained position")
	}
}
