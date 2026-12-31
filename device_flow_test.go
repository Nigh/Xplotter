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

func TestConfirmHomeAfterLongHoming(t *testing.T) {
	a, tt := deviceTestState(t)
	d := captureDevice(a, tt)
	a.clearBed.Set(true)
	tt.Frame()
	if err := tt.Click("归零并移至中心"); err != nil {
		t.Fatal(err)
	}
	d.drain(t)
	if !a.awaitingHome.Peek() || a.homed.Peek() || strings.Count(d.packets.String(), "G28") != 1 {
		t.Fatal("expected one homing command and a visual check", d.packets.String())
	}
	a.printer.snapshot.StateAt = time.Now().Add(-time.Minute)
	d.packets.Reset()
	if err := tt.Click("确认已归零就位"); err != nil {
		t.Fatal(err)
	}
	a.confirmHome() // Double click while the status request is pending.
	d.drain(t)
	if !a.homed.Peek() || a.awaitingHome.Peek() || d.pushes != 2 || d.packets.Len() != 0 || a.errorText.Peek() != "" ||
		a.machineX.Peek() != plotHomeX || a.machineY.Peek() != plotHomeY || a.machineZ.Peek() != plotHomeZ {
		t.Fatal("confirmation should only query status once", d.pushes, d.packets.String(), a.status.Peek(), a.errorText.Peek())
	}
	if b, ok := tt.AccessByRole(ui.RoleCheckBox, "画纸已固定且画笔已安装"); !ok || b.Disabled || a.surfaceReady.Peek() {
		t.Fatal("confirmation must enable, not perform, the paper and pen check")
	}
}

func TestConfirmHomeRefreshFailure(t *testing.T) {
	for _, state := range []string{"RUNNING", "alarm", "timeout", "disconnect"} {
		t.Run(state, func(t *testing.T) {
			a, tt := deviceTestState(t)
			d := captureDevice(a, tt)
			a.awaitingHome.Set(true)
			a.printer.snapshot.StateAt = time.Now().Add(-time.Minute)
			tt.Frame()
			a.printer.publish = func(_ context.Context, _ string, body []byte) error {
				if !strings.Contains(string(body), `"command":"pushall"`) {
					return fmt.Errorf("unexpected command %s", body)
				}
				switch state {
				case "RUNNING":
					d.report(state)
				case "alarm":
					a.printer.handleReport([]byte(`{"print":{"gcode_state":"IDLE","print_error":42}}`))
				case "disconnect":
					a.printer.Disconnect()
				default:
					return context.DeadlineExceeded
				}
				return nil
			}
			if err := tt.Click("确认已归零就位"); err != nil {
				t.Fatal(err)
			}
			d.drain(t)
			if a.homed.Peek() || a.machineZ.Peek() != 0 || a.errorText.Peek() == "" {
				t.Fatal("failed check unlocked position or lacked feedback", a.status.Peek(), a.errorText.Peek())
			}
			if state == "timeout" {
				a.printer.publish = d.publish
				if err := tt.Click("确认已归零就位"); err != nil {
					t.Fatal(err)
				}
				d.drain(t)
				if !a.homed.Peek() || d.packets.Len() != 0 || d.pushes != 1 {
					t.Fatal("retry required manual refresh or movement")
				}
			}
		})
	}
}

func TestTrustCurrentPosition(t *testing.T) {
	a, tt := deviceTestState(t)
	d := captureDevice(a, tt)
	const trust = "信任当前位置（不移动）"
	fill := func(axis, value string) {
		t.Helper()
		if err := tt.Click("当前 " + axis); err != nil {
			t.Fatal(err)
		}
		tt.Key(ui.Ctrl, ui.KeyA)
		tt.Type(value)
		tt.Frame()
	}
	disabled := func() {
		t.Helper()
		if b, ok := tt.AccessByRole(ui.RoleButton, trust); !ok || !b.Disabled {
			t.Fatal("invalid position accepted", b)
		}
	}
	tt.Frame()
	disabled()
	fill("X", "105.25")
	fill("Y", "71")
	disabled()
	for _, bad := range []string{"NaN", "-0.01", "256.1"} {
		fill("Z", bad)
		disabled()
	}
	fill("Z", "2.45")
	a.printer.snapshot.StateAt = time.Now().Add(-2 * printerStateMaxAge)
	if err := tt.Click(trust); err != nil {
		t.Fatal(err)
	}
	d.drain(t)
	if !a.homed.Peek() || a.machineX.Peek() != 105.25 || a.machineY.Peek() != 71 || a.machineZ.Peek() != 2.45 ||
		a.placementXY.Peek() != (point{128, 128}) || a.surfaceReady.Peek() || a.xyClear.Peek() || d.packets.Len() != 0 || d.pushes != 1 {
		t.Fatal("confirmation moved device, shifted artwork or bypassed installation", a.status.Peek())
	}
	a.surfaceReady.Set(true)
	a.jog("Z", .1)
	d.drain(t)
	if !strings.Contains(d.packets.String(), "G1 Z2.550 F120") || strings.Contains(d.packets.String(), "G28") {
		t.Fatal("jog did not start at confirmed position", d.packets.String())
	}
	a.applyPrinterSnapshot(printerSnapshot{})
	tt.Frame()
	if a.homed.Peek() || a.surfaceReady.Peek() {
		t.Fatal("disconnect kept position or installation")
	}
}

func TestIdleDevicePanelTracksAlarmDeltas(t *testing.T) {
	a, tt := deviceTestState(t)
	d := captureDevice(a, tt)
	report := func(fields string) {
		t.Helper()
		a.printer.handleReport([]byte(`{"print":{` + fields + `}}`))
		tt.Frame()
	}
	checkButton := func(label string, enabled bool) {
		t.Helper()
		if b, ok := tt.AccessByRole(ui.RoleButton, label); !ok || b.Disabled == enabled {
			t.Fatalf("expected %s enabled=%t: %s", label, enabled, a.motionBlockedReason())
		}
	}
	report(`"gcode_state":"IDLE","hms":[{"attr":50331648,"code":196609}],"print_error":0`)
	if !tt.HasText("设备通知：HMS 0300-0000-0003-0001") {
		t.Fatal("missing informational HMS code")
	}
	checkButton("确认已归零（不移动）", true)
	report(`"print_error":"0x03004009"`)
	checkButton("确认已归零（不移动）", false)
	if !tt.HasText("已连接 · 设备异常") || !tt.HasText("0300-4009") {
		t.Fatal("panel hid the reason for blocking IDLE", a.deviceError.Peek())
	}
	report(`"print_error":0,"hms":[]`)
	checkButton("确认已归零（不移动）", true)
	a.confirmHome()
	a.surfaceReady.Set(true)
	a.preview.Set(deviceTestPreview())
	tt.Frame()
	a.penHeightsConfirmed.Set(true)
	report(`"print_error":"0x0500C010"`)
	checkButton("上传 SD 卡并绘制", false)
	checkButton("直接绘制（实验）", true)
	checkButton("Z+ 远离纸面", true)
	if !tt.HasText("0500-C010") || !a.homed.Peek() {
		t.Fatal("card error hidden or discarded position")
	}
	a.jog("Z", .1)
	d.drain(t)
	if !strings.Contains(d.packets.String(), "G1 Z90.100 F120") || d.pushes != 1 {
		t.Fatal("jog did not use a fresh device state", d.packets.String(), a.errorText.Peek())
	}
	report(`"gcode_state":"IDLE","hms":[],"print_error":"0"`)
	a.penHeightsConfirmed.Set(true)
	tt.Frame()
	checkButton("上传 SD 卡并绘制", true)
	if tt.HasText("0500-C010") || !tt.HasText("已连接 · IDLE") {
		t.Fatal("panel retained a cleared card error")
	}
}

func TestSDScanJobConflict(t *testing.T) {
	d := sheetWorkspace(t, nil)
	d.printer.handleReport([]byte(`{"print":{"gcode_state":"IDLE","print_error":83902468,"hms":[]}}`))
	d.tt.Frame()
	if !d.tt.HasText("0500-4004") || d.motionBlockedReason() != "" {
		t.Fatal("old refusal must be visible but not block confirmed idle", d.motionBlockedReason())
	}
	d.confirmHome()
	d.surfaceReady.Set(true)
	d.tt.Frame()
	d.clickSheet(t, "画笔管理")
	d.clickSheet(t, "试画与扫描")
	d.labContact.Set(1.5)
	d.settleSheet(t)
	d.clickSheet(t, "落笔和抬笔高度已确认")
	d.clickSheet(t, "上传 SD 卡并画样线")
	d.finishSD()
	if !d.labPrinted.Peek() || d.starts != 1 {
		t.Fatal("previous refusal prevented the next scan", d.status.Peek())
	}
}

func TestSDNewConflictDoesNotClaimOtherJob(t *testing.T) {
	d := newColorDevice(t)
	d.onCommand = func(_ context.Context, _ string, id string) error {
		d.printer.handleReport([]byte(`{"print":{"print_error":83902468}}`))
		d.ack(id, "success")
		return nil
	}
	d.uploadAndStart()
	d.drain(t)
	d.finishSD()
	d.uploadAndStart()
	if d.starts != 1 || !d.uncertain.Peek() || !d.sdActive.Peek() || d.waitingForPen.Peek() ||
		d.homed.Peek() || !strings.Contains(d.status.Peek(), "0500-4004") {
		t.Fatal("another job's reports advanced or unlocked this run", d.status.Peek())
	}
}

func TestSDStartRejectionAndUncertainDelivery(t *testing.T) {
	for _, rejected := range []bool{true, false} {
		a, _ := deviceTestState(t)
		p := a.printer
		p.publish = func(context.Context, string, []byte) error {
			if rejected {
				p.handleReport([]byte(`{"print":{"sequence_id":"1","result":"fail","errno":42,"reason":"bad project"}}`))
				return nil
			}
			return context.DeadlineExceeded
		}
		a.confirmHome()
		a.beginSDStart(p.Snapshot())
		err := p.SendPrintCommand(context.Background(), "project_file", nil)
		a.finishSDStart(err)
		if rejected {
			if !errors.Is(err, errCommandRejected) || !strings.Contains(a.errorText.Peek(), "42：bad project") || a.sdActive.Peek() || p.activeTask || !a.homed.Peek() {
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

func TestSDSinglePenFinishBeforeAcknowledgement(t *testing.T) {
	for _, result := range []string{"success", "rejected", "lost"} {
		t.Run(result, func(t *testing.T) {
			a, tt := deviceTestState(t)
			d := captureDevice(a, tt)
			a.confirmHome()
			a.printedLayout = a.currentLayout()
			a.printer.activeTask = true
			a.beginSDStart(a.printer.Snapshot())
			d.finishSD()
			if !a.sdActive.Peek() || !a.printer.activeTask || a.sheetDone.Peek() {
				t.Fatal("early FINISH consumed a pending start")
			}
			switch result {
			case "success":
				a.finishSDStart(nil)
			case "rejected":
				a.finishSDStart(errCommandRejected)
			case "lost":
				a.finishSDStart(errSDStartUnknown)
				d.finishSD()
			}
			if a.sheetDone.Peek() != (result == "success") || a.homed.Peek() != (result == "success") ||
				a.uncertain.Peek() != (result == "lost") || a.sdActive.Peek() != (result == "lost") {
				t.Fatal("wrong completion or position after early FINISH", a.status.Peek())
			}
		})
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

func TestSDScanStartsWithoutManualReview(t *testing.T) {
	d := sheetWorkspace(t, nil)
	d.host.Set("2001:db8::12")
	d.confirmHome()
	d.surfaceReady.Set(true)
	d.tt.Frame()
	d.clickSheet(t, "画笔管理")
	d.clickSheet(t, "试画与扫描")
	d.labContact.Set(1.5)
	d.settleSheet(t)
	d.clickSheet(t, "落笔和抬笔高度已确认")
	d.clickSheet(t, "上传 SD 卡并画样线")
	const review = "已在机身确认停稳，复核状态"
	if d.starts != 1 || !d.printer.activeTask || d.tt.HasText(review) || d.labPrinted.Peek() {
		t.Fatal("start must send one SD command, not prompt for manual review", d.status.Peek(), d.errorText.Peek())
	}
	if len(d.names[0]) != len("xplotter-1234567890.gcode.3mf") || !strings.HasPrefix(d.names[0], "xplotter-") || !strings.HasSuffix(d.names[0], ".gcode.3mf") {
		t.Fatal("unexpected A1 project name", d.names)
	}
	for _, state := range []string{"IDLE", "FINISH"} {
		d.report(state)
		d.tt.Frame()
		d.refreshDevice()
		if d.busy.Peek() || !d.sdActive.Peek() || d.labPrinted.Peek() || d.tt.HasText(review) {
			t.Fatal("stale report allowed review or completed scan before start", state)
		}
	}
	d.tt.Advance(printerStateMaxAge)
	if !d.tt.HasText(review) || d.starts != 1 || !d.sdActive.Peek() {
		t.Fatal("missing recovery or repeated start after delayed progress")
	}
	d.report("RUNNING")
	d.tt.Frame()
	if d.tt.HasText(review) || d.drawingStatus() != "SD 卡任务：RUNNING" || d.sdControlDisabled() {
		t.Fatal("late running report did not replace recovery", d.drawingStatus())
	}
	d.report("FINISH")
	d.tt.Frame()
	if !d.labPrinted.Peek() || d.sdActive.Peek() || d.starts != 1 {
		t.Fatal("scan did not complete on printer report")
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

func TestDrawingOfflineAndOutlineReadiness(t *testing.T) {
	a, tt := deviceTestState(t)
	a.preview.Set(deviceTestPreview())
	a.connected.Set(false)
	tt.Frame()
	if a.plotUnavailableReason() != "" || a.drawingUnavailableReason() == "" {
		t.Fatal("offline drawing must be blocked even for valid paths")
	}
	a.connected.Set(true)
	a.confirmHome()
	a.surfaceReady.Set(true)
	a.penDownZ.Set(4)
	a.liftOffset.Set(236)
	tt.Frame()
	a.penHeightsConfirmed.Set(true)
	if a.outlineUnavailableReason() != "" || a.drawingUnavailableReason() == "" || a.plotUnavailableReason() == "" {
		t.Fatal("inspection needs 10 mm headroom, drawing needs 20 mm")
	}
}
