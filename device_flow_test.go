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

func deviceTestState(t *testing.T) (*appState, *ui.Tester) {
	t.Helper()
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
		devicePanel(a)
	}, 450, 2000)
	t.Cleanup(func() {
		a.closeLife()
		tt.Close()
	})
	return a, tt
}

func deviceTestPreview() plotPreview {
	return plotPreview{Config: defaultPlotConfig(), Paths: [][]point{{{10, 10}, {50, 50}}}}
}

func TestSDStartRejectionAndUncertainDelivery(t *testing.T) {
	for _, rejected := range []bool{true, false} {
		a, _ := deviceTestState(t)
		p := a.printer
		p.publish = func(context.Context, string, []byte) error {
			if rejected {
				p.handleReport([]byte(`{"print":{"sequence_id":"1","result":"fail"}}`))
				return nil
			}
			return context.DeadlineExceeded
		}
		a.confirmHome()
		a.beginSDStart(p.Snapshot())
		err := p.SendPrintCommand(context.Background(), "project_file", nil)
		a.finishSDStart(err)
		if rejected {
			if !errors.Is(err, errCommandRejected) || a.sdActive.Peek() || p.activeTask || !a.homed.Peek() {
				t.Fatalf("rejected project remained active or discarded position: %v", err)
			}
			continue
		}
		if !errors.Is(err, errSDStartUnknown) || !a.sdActive.Peek() || !p.activeTask || !a.uncertain.Peek() {
			t.Fatalf("lost acknowledgement treated as rejection: %v", err)
		}
		if a.homed.Peek() || p.StartMotion(context.Background()) == nil || p.SendGCode(context.Background(), "G90") == nil {
			t.Fatal("unknown project allowed motion")
		}
		a.applyPrinterSnapshot(printerSnapshot{})
		if a.sdActive.Peek() || !a.uncertain.Peek() || !strings.Contains(a.status.Peek(), "仍在继续") {
			t.Fatal("disconnect implied the SD task had stopped")
		}
	}
}

func TestSDStartIgnoresPreviousFinish(t *testing.T) {
	a, _ := deviceTestState(t)
	p := a.printer
	p.handleReport([]byte(`{"print":{"gcode_state":"FINISH"}}`))
	a.beginSDStart(p.Snapshot())
	a.finishSDStart(nil)
	p.handleReport([]byte(`{"print":{"gcode_state":"FINISH"}}`))
	a.applyPrinterSnapshot(p.Snapshot())
	if !a.sdActive.Peek() {
		t.Fatal("previous FINISH unlocked pending job")
	}
	for _, state := range []string{"RUNNING", "FINISH"} {
		p.handleReport([]byte(fmt.Sprintf(`{"print":{"gcode_state":%q}}`, state)))
		a.applyPrinterSnapshot(p.Snapshot())
	}
	if a.sdActive.Peek() {
		t.Fatal("observed running job did not complete")
	}
}

func TestStopWhilePausePendingIsSentOnce(t *testing.T) {
	a, tt := deviceTestState(t)
	p := a.printer
	a.beginSDStart(p.Snapshot())
	p.activeTask = true
	p.handleReport([]byte(`{"print":{"gcode_state":"RUNNING"}}`))
	a.applyPrinterSnapshot(p.Snapshot())
	paused := make(chan string, 1)
	var commands []string
	p.publish = func(_ context.Context, _ string, body []byte) error {
		var msg struct{ Print map[string]string }
		if err := json.Unmarshal(body, &msg); err != nil {
			return err
		}
		command := msg.Print["command"]
		commands = append(commands, command)
		if command == "pause" {
			paused <- msg.Print["sequence_id"]
		} else {
			p.handleReport([]byte(fmt.Sprintf(`{"print":{"sequence_id":%q,"result":"success"}}`, msg.Print["sequence_id"])))
		}
		return nil
	}
	a.sdCommand("pause")
	select {
	case seq := <-paused:
		a.stopPlot()
		a.stopPlot()
		if !a.stopRequested.Peek() || !a.sdControlDisabled() {
			t.Fatal("stop did not take priority over new controls")
		}
		p.handleReport([]byte(fmt.Sprintf(`{"print":{"sequence_id":%q,"result":"success"}}`, seq)))
	case <-time.After(2 * time.Second):
		t.Fatal("pause not dispatched")
	}
	drainDeviceTask(t, a, tt)
	if strings.Join(commands, ",") != "pause,stop" || !a.uncertain.Peek() || !a.sdActive.Peek() {
		t.Fatalf("incorrect command order or acknowledgement reported a stop: %v", commands)
	}
	p.handleReport([]byte(`{"print":{"gcode_state":"FAILED","fail_reason":50348044,"print_error":0,"hms":[]}}`))
	a.applyPrinterSnapshot(p.Snapshot())
	if a.sdActive.Peek() || a.stopRequested.Peek() || a.uncertain.Peek() || a.homed.Peek() {
		t.Fatal("confirmed cancellation did not end the task with unknown position")
	}
}

func drainDeviceTask(t *testing.T, a *appState, tt *ui.Tester) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for a.busy.Peek() && time.Now().Before(deadline) {
		tt.Frame()
	}
	if a.busy.Peek() {
		t.Fatal("device task still pending")
	}
}

func TestDirectCancellationRequiresOperatorAfterLostStop(t *testing.T) {
	a, tt := deviceTestState(t)
	a.confirmHome()
	p := a.printer
	if err := p.StartMotion(context.Background()); err != nil {
		t.Fatal(err)
	}
	var sent string
	p.publish = func(_ context.Context, _ string, body []byte) error {
		var msg struct{ Print map[string]string }
		if err := json.Unmarshal(body, &msg); err != nil {
			return err
		}
		sent += msg.Print["command"]
		return context.DeadlineExceeded
	}
	a.directActive.Set(true)
	a.directIssued = true
	gate := &plotGate{resume: make(chan struct{}, 1)}
	gate.paused.Store(true)
	a.runAsync("已暂停", gate.wait)
	a.stopPlot()
	a.stopPlot()
	drainDeviceTask(t, a, tt)
	a.confirmHome()
	if sent != "stop" || p.motion || a.homed.Peek() || !a.uncertain.Peek() || a.errorText.Peek() == "" {
		t.Fatalf("lost stop permitted motion or hid failure: %q / %s", sent, a.status.Peek())
	}
	p.publish = func(context.Context, string, []byte) error {
		p.handleReport([]byte(`{"print":{"gcode_state":"IDLE"}}`))
		return nil
	}
	a.refreshDevice()
	drainDeviceTask(t, a, tt)
	if a.uncertain.Peek() || a.homed.Peek() {
		t.Fatal("verified idle should allow re-homing but not restore estimated position")
	}
}

func TestCalibrationIsIndependentOfPlacement(t *testing.T) {
	a, tt := deviceTestState(t)
	a.clearBed.Set(true)
	a.confirmHome()
	a.surfaceReady.Set(true)
	a.placementXY.Set(point{140, 130})
	tt.Frame()
	a.penHeightsConfirmed.Set(true)
	a.penDownZ.Set(1)
	tt.Frame()
	if a.clearBed.Peek() || a.penHeightsConfirmed.Peek() || a.plotConfig().placementOffset() != (point{12, 2}) {
		t.Fatal("height edit moved layout or retained stale confirmations")
	}
	a.penHeightsConfirmed.Set(true)
	a.surfaceReady.Set(false)
	tt.Frame()
	if a.penHeightsConfirmed.Peek() || a.plotConfig().placementOffset() != (point{12, 2}) {
		t.Fatal("removing pen moved layout or retained calibration")
	}
}

func TestOfflineExportAndOutlineReadiness(t *testing.T) {
	a, tt := deviceTestState(t)
	a.preview.Set(deviceTestPreview())
	a.connected.Set(false)
	tt.Frame()
	if a.exportUnavailableReason() != "" || a.drawingUnavailableReason() == "" {
		t.Fatal("offline export and motion gates must differ")
	}
	a.connected.Set(true)
	a.confirmHome()
	a.surfaceReady.Set(true)
	a.penUpZ.Set(240)
	tt.Frame()
	a.penHeightsConfirmed.Set(true)
	if a.outlineUnavailableReason() != "" || a.drawingUnavailableReason() == "" || a.exportUnavailableReason() == "" {
		t.Fatal("inspection needs 10 mm headroom, drawing and export need 20 mm")
	}
}
