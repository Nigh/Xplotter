package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io/fs"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// Capture actual MQTT payloads and FTPS archives; no network client is used.
// Worker writes are read only after drainDeviceTask or a channel handoff.
type colorDevice struct {
	*appState
	tt                    *ui.Tester
	pushes, starts, stops int
	uploads, names        []string
	packets               strings.Builder
	freshState            string
	uploadHost, uploadMD5 string
	onCommand             func(context.Context, string, string) error
}

func captureDevice(a *appState, tt *ui.Tester) *colorDevice {
	d := &colorDevice{appState: a, tt: tt, freshState: "IDLE"}
	a.host.Set("192.0.2.10")
	a.printer.onChange = func(s printerSnapshot) { a.ctx.Post(func() { a.applyPrinterSnapshot(s) }) }
	a.printer.publish = d.publish
	a.uploadProject = func(_ context.Context, host, _, filename string, data []byte, _ *tls.Config) error {
		d.uploadHost = host
		d.uploadMD5 = fmt.Sprintf("%x", md5.Sum(data))
		z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return err
		}
		code, err := fs.ReadFile(z, projectGCodePath)
		if err != nil {
			return err
		}
		d.uploads = append(d.uploads, string(code))
		d.names = append(d.names, filename)
		return nil
	}
	return d
}

func newColorDevice(t *testing.T) *colorDevice {
	t.Helper()
	a, tt := deviceTestState(t)
	d := captureDevice(a, tt)
	a.confirmHome()
	a.surfaceReady.Set(true)
	a.liftOffset.Set(7.5)
	a.drawFeed.Set(1200)
	a.travelFeed.Set(3000)
	a.placementXY.Set(point{140, 130})
	a.multiColor.Set(true)
	v := plotPreview{Config: defaultPlotConfig(), PenIndices: []int{0, 1, 2}}
	v.Config.inks = a.inks.Peek()
	for _, x := range []float64{120, 130, 140} {
		v.Paths = append(v.Paths, []point{{x, 120}, {x + 1, 120}})
	}
	a.preview.Set(v)
	tt.Frame()
	a.penHeightsConfirmed.Set(true)
	if a.drawingUnavailableReason() == "" {
		t.Fatal("single-pen height confirmation bypassed multi-pen probe")
	}
	d.acceptFirst(t)
	if reason := a.drawingUnavailableReason(); reason != "" {
		t.Fatal(reason)
	}
	return d
}

// Transport tests start at the last completed square. TestFourPenSheet
// exercises the positioning, physical stroke and confirmation gates together.
func (d *colorDevice) acceptSquare(t *testing.T) {
	t.Helper()
	d.tt.Frame()
	p := d.probePoint()
	d.machineX.Set(p.x)
	d.machineY.Set(p.y)
	d.machineZ.Set(d.trialLift(1.5))
	d.contactZ.Set(1.5)
	d.confirmProbe()
	d.tt.Frame()
	if d.measured.Peek() == nil {
		t.Fatalf("square not confirmed: %s / %s", d.contactReady(), d.errorText.Peek())
	}
}

func (d *colorDevice) acceptFirst(t *testing.T) {
	t.Helper()
	d.reviewContact()
	d.tt.Frame()
	d.probeSlot.Set(0)
	d.acceptSquare(t)
}

func (d *colorDevice) acceptChange(t *testing.T) {
	t.Helper()
	d.penChangeConfirmed.Set(true)
	d.beginPenProbe()
	d.continuePenChange()
	if d.busy.Peek() || !d.waitingForPen.Peek() || !d.changingPen.Peek() || !d.resumeDisabled() {
		t.Fatal("replacement pen started without a local square")
	}
	d.acceptSquare(t)
}

func (d *colorDevice) publish(ctx context.Context, _ string, body []byte) error {
	var msg struct {
		Pushing struct{ Command string }
		Print   struct {
			Command, Param, File, URL, MD5 string
			ID                             string `json:"sequence_id"`
			Name                           string `json:"subtask_name"`
		}
	}
	if err := json.Unmarshal(body, &msg); err != nil {
		return err
	}
	if msg.Pushing.Command == "pushall" {
		d.pushes++
		d.report(d.freshState)
		return nil
	}
	p := msg.Print
	switch p.Command {
	case "gcode_line":
		d.packets.WriteString(strings.ReplaceAll(p.Param, " \n", "\n"))
	case "project_file":
		u, err := url.Parse(p.URL)
		if err != nil || u.Scheme != "ftp" || u.Hostname() != d.uploadHost || u.User != nil || u.Path != p.File ||
			len(d.names) <= d.starts || p.File != "/"+d.names[d.starts] || p.Param != projectGCodePath || p.Name != "Xplotter" || p.MD5 != d.uploadMD5 {
			return fmt.Errorf("wrong project %s / %s / %s", p.URL, p.File, p.Param)
		}
		d.starts++
	case "stop":
		d.stops++
	default:
		return fmt.Errorf("unexpected command %q", p.Command)
	}
	if d.onCommand != nil {
		return d.onCommand(ctx, p.Command, p.ID)
	}
	d.ack(p.ID, "success")
	return nil
}

func (d *colorDevice) ack(id, result string) {
	d.printer.handleReport([]byte(fmt.Sprintf(`{"print":{"sequence_id":%q,"result":%q}}`, id, result)))
}

func (d *colorDevice) report(state string) {
	d.printer.handleReport([]byte(fmt.Sprintf(`{"print":{"gcode_state":%q}}`, state)))
}

func (d *colorDevice) drain(t *testing.T) {
	t.Helper()
	drainDeviceTask(t, d.appState, d.tt)
	d.tt.Frame()
}

func (d *colorDevice) finishSD() {
	d.report("RUNNING")
	d.report("FINISH")
	d.tt.Frame()
}

func TestMultiColorDeviceBatches(t *testing.T) {
	for _, direct := range []bool{true, false} {
		t.Run(fmt.Sprintf("direct=%t", direct), func(t *testing.T) {
			d := newColorDevice(t)
			order := strings.Split(d.drawingOrder(), "\n")
			for i, pen := range []string{"首支笔：黑 #000000", "随后：红 #FF0000", "随后：蓝 #0000FF"} {
				if len(order) != 3 || !strings.HasPrefix(order[i], pen) || !strings.HasSuffix(order[i], fmt.Sprintf("第 %d 框", i+1)) {
					t.Fatal(order)
				}
			}
			if direct {
				d.startDirect()
			} else {
				d.uploadAndStart()
			}
			for i, hex := range []string{"#000000", "#FF0000", "#0000FF"} {
				if i > 0 {
					d.acceptChange(t)
					d.continuePenChange()
					d.continuePenChange()
					if d.waitingForPen.Peek() || d.penChangeConfirmed.Peek() || d.penHeightsConfirmed.Peek() || !d.homed.Peek() || d.placementXY.Peek() != (point{140, 130}) {
						t.Fatal("confirmation not consumed or editor position changed")
					}
				}
				d.drain(t)
				if d.pushes != i+1 || d.errorText.Peek() != "" || d.stops != 0 {
					t.Fatalf("batch %d: fresh checks=%d, stops=%d, %s / %s", i, d.pushes, d.stops, d.status.Peek(), d.errorText.Peek())
				}
				var code string
				if direct {
					if d.printer.motion || d.directActive.Peek() || d.gate != nil || d.paused.Peek() || len(d.uploads) != 0 {
						t.Fatal("direct lease or gate retained")
					}
					code = d.packets.String()
					d.packets.Reset()
				} else {
					if d.starts != i+1 || len(d.uploads) != i+1 || !d.printer.activeTask || !d.sdActive.Peek() || d.waitingForPen.Peek() || !strings.Contains(d.progress.Peek(), hex) {
						t.Fatalf("wrong SD dispatch or premature change: %v / %s", d.names, d.progress.Peek())
					}
					if !strings.HasSuffix(d.names[i], ".gcode.3mf") || slices.Contains(d.names[:i], d.names[i]) {
						t.Fatal(d.names)
					}
					code = d.uploads[i]
					d.finishSD()
					if d.sdActive.Peek() || d.printer.activeTask {
						t.Fatal("SD lease retained after completion")
					}
				}
				// Direct packets may have extra barriers for the five-second motion cap.
				motions := strings.ReplaceAll(strings.TrimSuffix(code, "M400\n"), "M400\n", "")
				if strings.Count(code, "G1 X") != 1 || !strings.Contains(code, fmt.Sprintf("G1 X%d.000 Y120.000 F1200", 121+10*i)) ||
					!strings.HasSuffix(code, "M400\n") || !strings.HasSuffix(motions, "G0 Z29.000 F1200\nG0 X128.000 Y128.000 F3000\nG0 Z90.000 F1200\n") {
					t.Fatalf("batch %d changed path, speed or center return: %s", i, code)
				}
				if i == 2 {
					if d.waitingForPen.Peek() || d.colorRun != nil || d.awaitingHome.Peek() != direct || d.homed.Peek() == direct {
						t.Fatal("wrong final confirmation or retained snapshot")
					}
					continue
				}
				if !d.waitingForPen.Peek() || d.penChangeConfirmed.Peek() || d.homed.Peek() || d.penHeightsConfirmed.Peek() || d.awaitingHome.Peek() ||
					!strings.Contains(d.status.Peek(), hex) || !strings.Contains(d.status.Peek(), fmt.Sprintf("第 %d/3 色", i+1)) {
					t.Fatal(d.status.Peek())
				}
				d.continuePenChange()
				d.toggleDirectPause()
				d.sdCommand("resume")
				d.refreshDevice()
				d.confirmHome()
				d.jog("Z", 1)
				d.connectDevice()
				if d.busy.Peek() || d.homed.Peek() || !d.waitingForPen.Peek() || d.drawingUnavailableReason() == "" || d.outlineUnavailableReason() == "" || !d.calibrationLocked() || !d.sdControlDisabled() {
					t.Fatal("ordinary controls bypassed pen change")
				}
				if i == 0 {
					d.finishImport(0, "next.png", image.NewGray(image.Rect(0, 0, 40, 40)), nil)
					d.inks.Set(&inkMapping{colors: []penColor{{"黄", "#FFFF00"}}})
					d.preview.Set(plotPreview{})
					d.drawFeed.Set(2400)
					d.liftOffset.Set(12)
				}
			}
		})
	}
}

func TestMultiColorSDProof(t *testing.T) {
	d := newColorDevice(t)
	d.freshState = "FINISH"
	d.uploadAndStart()
	d.drain(t)
	if d.waitingForPen.Peek() || !d.sdActive.Peek() {
		t.Fatal("ACK alone advanced job")
	}
	d.report("FINISH")
	old := d.printer.Snapshot()
	d.tt.Frame()
	if d.waitingForPen.Peek() || !d.sdActive.Peek() || !strings.Contains(d.drawingStatus(), "未确认本色完成") {
		t.Fatal(d.drawingStatus())
	}
	d.sdCommand("resume")
	if d.busy.Peek() {
		t.Fatal("ordinary resume admitted without running report")
	}
	d.report("PREPARE")
	d.tt.Frame()
	d.applyPrinterSnapshot(old)
	if d.waitingForPen.Peek() || d.deviceState.Peek() != "PREPARE" {
		t.Fatal("out-of-order FINISH accepted")
	}
	d.report("FINISH")
	d.tt.Frame()
	if !d.waitingForPen.Peek() {
		t.Fatal("missing wait after confirmed run")
	}
	d.acceptChange(t)
	d.continuePenChange()
	d.drain(t)
	d.applyPrinterSnapshot(old)
	d.report("FINISH")
	d.tt.Frame()
	if d.waitingForPen.Peek() || !d.sdActive.Peek() {
		t.Fatal("previous terminal unlocked next file")
	}
	d.tt.Advance(printerStateMaxAge)
	d.refreshDevice()
	d.drain(t)
	if d.colorRun != nil || d.waitingForPen.Peek() || d.homed.Peek() || d.sdActive.Peek() || d.printer.activeTask || d.starts != 2 {
		t.Fatal("manual review must abort remaining jobs")
	}
}

func TestMultiColorSDEarlyFinish(t *testing.T) {
	for _, result := range []string{"success", "fail", "unknown"} {
		t.Run(result, func(t *testing.T) {
			d := newColorDevice(t)
			pending := make(chan string, 1)
			release := make(chan struct{})
			d.onCommand = func(ctx context.Context, _, id string) error {
				d.report("PAUSE")
				d.report("FINISH")
				pending <- id
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-release:
				}
				if result == "unknown" {
					return context.DeadlineExceeded
				}
				d.ack(id, result)
				return nil
			}
			d.uploadAndStart()
			select {
			case <-pending:
			case <-time.After(2 * time.Second):
				t.Fatal("missing project_file")
			}
			d.tt.Frame()
			if d.waitingForPen.Peek() || !d.sdActive.Peek() || !d.printer.activeTask {
				t.Fatal("terminal report before ACK released lease")
			}
			close(release)
			d.drain(t)
			if d.waitingForPen.Peek() != (result == "success") || (d.colorRun != nil) != (result == "success") {
				t.Fatalf("wrong ACK outcome: %s", d.status.Peek())
			}
			if result == "unknown" {
				d.report("FINISH")
				d.tt.Frame()
				if !d.sdActive.Peek() || !d.printer.activeTask || !d.uncertain.Peek() || d.homed.Peek() {
					t.Fatal("unknown start lost lock")
				}
			} else if d.sdActive.Peek() || d.printer.activeTask || d.uncertain.Peek() {
				t.Fatal("known outcome kept stale lease")
			}
		})
	}
}

func TestMultiColorSDInterruption(t *testing.T) {
	for _, state := range []string{"FAILED", "IDLE", "disconnect", "stop"} {
		t.Run(state, func(t *testing.T) {
			d := newColorDevice(t)
			d.uploadAndStart()
			d.drain(t)
			d.report("RUNNING")
			d.tt.Frame()
			switch state {
			case "disconnect":
				d.printer.disconnected(errors.New("lost"))
			case "stop":
				d.stopPlot()
				d.stopPlot()
				d.drain(t)
				if d.stops != 1 || !d.uncertain.Peek() || !d.sdActive.Peek() || !d.printer.activeTask {
					t.Fatal("stop receipt released lease")
				}
				d.report("FINISH")
			default:
				d.report(state)
			}
			d.tt.Frame()
			if d.colorRun != nil || d.waitingForPen.Peek() || d.homed.Peek() || d.sdActive.Peek() || d.starts != 1 || d.uncertain.Peek() != (state == "disconnect") {
				t.Fatalf("unsafe state: %s", d.status.Peek())
			}
		})
	}
}

func TestMultiColorWaitInvalidation(t *testing.T) {
	for _, reason := range []string{"cancel", "disconnect", "FAILED", "RUNNING", "alarm", "error"} {
		t.Run(reason, func(t *testing.T) {
			d := newColorDevice(t)
			d.startDirect()
			d.drain(t)
			if !d.waitingForPen.Peek() {
				t.Fatal(d.status.Peek())
			}
			d.acceptChange(t)
			switch reason {
			case "cancel":
				d.stopPlot()
			case "disconnect":
				d.printer.disconnected(errors.New("lost"))
			case "alarm":
				d.printer.handleReport([]byte(`{"print":{"hms":[{"code":1}]}}`))
			case "error":
				d.printer.handleReport([]byte(`{"print":{"print_error":7}}`))
			default:
				d.report(reason)
			}
			// Recheck the live snapshot even before the UI receives the report.
			d.continuePenChange()
			d.tt.Frame()
			if d.colorRun != nil || d.waitingForPen.Peek() || d.penChangeConfirmed.Peek() || d.busy.Peek() || d.homed.Peek() || d.pushes != 1 || d.stops != 0 {
				t.Fatal("invalidated wait moved or sent stop")
			}
		})
	}
}

func TestMultiColorFreshIdleRequired(t *testing.T) {
	for _, direct := range []bool{true, false} {
		d := newColorDevice(t)
		d.startDrawing(direct)
		d.drain(t)
		if !direct {
			d.finishSD()
		}
		d.freshState = "RUNNING"
		d.packets.Reset()
		d.acceptChange(t)
		d.continuePenChange()
		d.drain(t)
		if d.pushes != 2 || d.starts > 1 || d.packets.Len() != 0 || d.colorRun != nil || d.printer.motion || d.homed.Peek() || d.errorText.Peek() == "" {
			t.Fatal("fresh busy report allowed movement or position confirmation")
		}
	}
}

func TestMultiColorStopDuringUpload(t *testing.T) {
	for _, cancel := range []bool{true, false} {
		d := newColorDevice(t)
		entered := make(chan struct{})
		d.uploadProject = func(ctx context.Context, _, _, _ string, _ []byte, _ *tls.Config) error {
			close(entered)
			if !cancel {
				return errors.New("upload failed")
			}
			<-ctx.Done()
			return nil // Even an upload that finished while cancelled must not start.
		}
		d.uploadAndStart()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("no upload")
		}
		if cancel {
			d.stopPlot()
		}
		d.drain(t)
		if d.starts != 0 || d.stops != 0 || d.printer.activeTask || d.sdActive.Peek() || d.stopRequested.Peek() || d.colorRun != nil || !cancel && d.errorText.Peek() == "" {
			t.Fatal("cancelled/failed upload sent a start or stop, retained queue, or hid error")
		}
	}
}

func TestMultiColorStopInFlight(t *testing.T) {
	for _, direct := range []bool{true, false} {
		d := newColorDevice(t)
		issued := make(chan struct{})
		d.onCommand = func(ctx context.Context, command, id string) error {
			if command == "stop" {
				d.ack(id, "success")
				return nil
			}
			close(issued)
			<-ctx.Done()
			return ctx.Err()
		}
		d.startDrawing(direct)
		select {
		case <-issued:
		case <-time.After(2 * time.Second):
			t.Fatal("no send")
		}
		// The worker has submitted the command, but UI posts have not run yet.
		d.stopPlot()
		d.stopPlot()
		d.drain(t)
		if d.stops != 1 || d.waitingForPen.Peek() || d.colorRun != nil || d.homed.Peek() || !d.uncertain.Peek() || d.printer.motion || d.printer.activeTask == direct {
			t.Fatalf("unsafe stop (%t): stops=%d status=%s", direct, d.stops, d.status.Peek())
		}
	}
}

func TestMultiColorEmptyFirstAndSingle(t *testing.T) {
	d := newColorDevice(t)
	v := d.preview.Peek()
	v.PenIndices = []int{1, 1, 2}
	d.preview.Set(v)
	if got := d.drawingOrder(); !strings.HasPrefix(got, "首支笔：红 #FF0000") || !strings.Contains(got, "第 1 框\n随后：蓝 #0000FF") || !strings.HasSuffix(got, "第 2 框") {
		t.Fatal(got)
	}
	if d.drawingUnavailableReason() == "" {
		t.Fatal("stale black pen measurement accepted")
	}
	d.acceptFirst(t)
	d.uploadAndStart()
	d.drain(t)
	d.finishSD()
	if !d.waitingForPen.Peek() || !strings.Contains(d.status.Peek(), "红 #FF0000") || len(d.uploads) != 1 || strings.Count(d.uploads[0], "G1 X") != 2 {
		t.Fatal("empty default started or red split")
	}
	d.stopPlot()
	d.confirmHome()
	d.surfaceReady.Set(true)
	v.PenIndices = nil
	d.preview.Set(v)
	d.tt.Frame()
	d.penHeightsConfirmed.Set(true)
	d.startDirect()
	d.drain(t)
	if !d.awaitingHome.Peek() || d.colorRun != nil || d.waitingForPen.Peek() || strings.Count(d.packets.String(), "G1 X") != 3 {
		t.Fatal("single-color job split or requested change")
	}
}

func TestMultiColorCalibration(t *testing.T) {
	d := newColorDevice(t)
	d.calibrationMode.Set(drawLadder)
	d.editorTab.Set(1)
	d.tt.Frame()
	v, err := d.scanPreview(defaultPlotConfig())
	if err != nil {
		t.Fatal(err)
	}
	d.preview.Set(v)
	d.penHeightsConfirmed.Set(true)
	d.levelCounts[0].Set("7")
	d.uploadAndStart()
	d.drain(t)
	if d.calibrationMode.Peek() != drawLadder || d.levelCounts[0].Peek() != "7" {
		t.Fatal("start acknowledgement alone discarded calibration entries")
	}
	d.finishSD()
	if d.colorRun != nil || d.waitingForPen.Peek() || d.lastLevel.Peek().W == 0 || d.starts != 1 || len(d.uploads) != 1 || d.calibrationMode.Peek() != readLadder || d.levelCounts[0].Peek() != "" {
		t.Fatalf("calibration split or lost: %s / %s", d.status.Peek(), d.errorText.Peek())
	}
}

func TestMultiColorDirectFailureAndLease(t *testing.T) {
	t.Run("lease held by another operation", func(t *testing.T) {
		d := newColorDevice(t)
		if err := d.printer.StartMotion(t.Context()); err != nil {
			t.Fatal(err)
		}
		d.startDirect()
		d.drain(t)
		if !d.printer.motion || d.stops != 0 || d.packets.Len() > 0 || d.colorRun != nil {
			t.Fatal("failed acquisition released or stopped a different operation")
		}
		d.printer.EndMotion()
	})
	t.Run("packet rejected", func(t *testing.T) {
		d := newColorDevice(t)
		d.onCommand = func(_ context.Context, command, id string) error {
			if command == "stop" {
				d.ack(id, "success")
			} else {
				d.ack(id, "fail")
			}
			return nil
		}
		d.startDirect()
		d.drain(t)
		if d.colorRun != nil || d.waitingForPen.Peek() || d.printer.motion || !d.uncertain.Peek() || d.homed.Peek() || d.stops != 1 || d.errorText.Peek() == "" {
			t.Fatal("rejected packet retained colors, lost error or failed to stop")
		}
	})
}

func TestMultiColorFirstPenChangedByFinalOutput(t *testing.T) {
	a, tt, _, settle := previewEditor(t)
	a.printer = newPrinterClient(nil)
	a.printer.snapshot = printerSnapshot{Connected: true, State: "IDLE", StateAt: time.Now()}
	a.printer.connected = func() bool { return true }
	a.applyPrinterSnapshot(a.printer.Snapshot())
	a.confirmHome()
	a.surfaceReady.Set(true)
	a.multiColor.Set(true)
	a.finishImport(0, "gray.png", image.NewGray(image.Rect(0, 0, 40, 40)), nil)
	a.imageScale.Set(30)
	a.imageX.Set(40)
	a.imageY.Set(40)
	a.addRectangle()
	a.imageX.Set(51)
	a.imageY.Set(50)
	a.rectWidth.Set(10)
	a.rectHeight.Set(10)
	settle()
	// The editing preview advertises only red. Merging the rectangle
	// produces default-pen strokes; the first click must not dispatch them.
	v := a.preview.Peek()
	if len(v.Paths) == 0 || v.Config.inks == nil || len(v.Config.inks.colors) < 2 {
		t.Fatal("missing editing paths or palette")
	}
	v.PenIndices = make([]int, len(v.Paths))
	for i := range v.PenIndices {
		v.PenIndices[i] = 1
	}
	a.preview.Set(v)
	pens := a.previewPens.Peek()
	a.measured.Set(&probeReceipt{pens: pens, base: 1.5, level: a.level.Peek(), depths: pens[0].profile.Depths, liftOffset: a.liftOffset.Peek()})
	if reason := a.drawingUnavailableReason(); reason != "" {
		t.Fatal(reason)
	}
	d := &colorDevice{appState: a, tt: tt, freshState: "IDLE"}
	a.printer.publish = d.publish
	a.startDirect()
	settle()
	d.drain(t)
	if !strings.Contains(a.status.Peek(), "再次点击") || d.pushes != 0 || d.packets.Len() > 0 || a.previewPens.Peek()[0].color.Hex != "#000000" {
		t.Fatalf("changed first pen dispatched without review: %s / %s", a.status.Peek(), a.errorText.Peek())
	}
	if a.needsPenProbe() {
		d.acceptFirst(t)
		settle()
	} else {
		a.penHeightsConfirmed.Set(true)
	}
	a.startDirect()
	d.drain(t)
	if d.pushes != 1 || d.packets.Len() == 0 {
		t.Fatalf("reviewed start not accepted: %s / %s", a.status.Peek(), a.errorText.Peek())
	}
}

func TestMultiColorFrozenPenPressures(t *testing.T) {
	d := newColorDevice(t)
	red := penProfile{Depths: depthSelection{Count: 3, Ticks: [4]int{40, 30, 20}}, Widths: [4]float64{.8, .5, .2}}
	blue := penProfile{Depths: depthSelection{Count: 4, Ticks: [4]int{50, 35, 10, 5}}}
	m := &inkMapping{colors: initialColors, profiles: map[string]penProfile{
		"#000000": {Depths: depthSelection{Count: 1}, Widths: [4]float64{1}},
		"#FF0000": red, "#0000FF": blue,
	}}
	d.inks.Set(m)
	cfg := d.plotConfig()
	if cfg.Pressure.Count != 4 {
		t.Fatalf("reference tones: %+v", cfg.Pressure)
	}
	v := plotPreview{Config: cfg, PenIndices: []int{1, 1, 1, 1, 2, 2}}
	for i, level := range []int{0, 1, 2, 3, 0, 3} {
		x := float64(100 + i*5)
		v.Paths = append(v.Paths, []point{{x, 110}, {x + 1, 110}})
		v.PathZ = append(v.PathZ, cfg.pressureZ(level))
	}
	for i, want := range []float32{8, 5, 5, 2} {
		if got := cfg.strokeWidth(1, i, 3, 10); got != want || cfg.strokeWidth(2, i, 3, 10) != 3 {
			t.Fatalf("tone %d: red width %g, want %g; unmeasured blue must use global width", i, got, want)
		}
	}
	d.preview.Set(v)
	d.acceptFirst(t)
	d.uploadAndStart()
	d.drain(t)
	if d.starts != 1 {
		t.Fatal(d.errorText.Peek(), d.status.Peek())
	}
	for i, want := range []string{"1.300", "1.350", "1.350", "1.400"} {
		if !strings.Contains(d.uploads[0], fmt.Sprintf("X%d.000 Y110.000 F3000\nG1 Z%s ", 100+i*5, want)) {
			t.Fatalf("red stroke %d: %s", i, d.uploads[0])
		}
	}
	d.finishSD()
	// The editor no longer describes the sheet in the printer.
	m.profiles["#0000FF"] = red
	d.acceptChange(t)
	if got := d.measured.Peek().depths; got != blue.Depths {
		t.Fatalf("replacement pen measured with edited settings: %+v", got)
	}
	d.continuePenChange()
	d.drain(t)
	if d.starts != 2 || !strings.Contains(d.uploads[1], "G1 Z1.250 ") || !strings.Contains(d.uploads[1], "G1 Z1.475 ") {
		t.Fatalf("wrong frozen blue heights: %v / %s", d.uploads, d.errorText.Peek())
	}
	d.finishSD()
}

func TestMultiColorOnlyOnePenUsed(t *testing.T) {
	d := newColorDevice(t)
	black := penProfile{Depths: depthSelection{Count: 2, Ticks: [4]int{20, 0}}}
	red := penProfile{Depths: depthSelection{Count: 4, Ticks: [4]int{30, 20, 10, 0}}}
	m := &inkMapping{colors: initialColors[:2], profiles: map[string]penProfile{"#000000": black, "#FF0000": red}}
	d.inks.Set(m)
	d.centerContactZ.Set(1.5)
	d.activateProfile(black)
	d.tt.Frame()
	cfg := d.plotConfig()
	v := plotPreview{Config: cfg, Paths: [][]point{{{10, 10}, {20, 10}}, {{10, 20}, {20, 20}}}, PathZ: []float64{cfg.pressureZ(1), cfg.pressureZ(2)}}
	d.preview.Set(v)
	job, err := d.currentJob()
	if err != nil || job.downZ(0) != 1.4 || job.downZ(1) != 1.5 || v.PathZ[0] != cfg.pressureZ(1) {
		t.Fatalf("unused pen changed default output or preview: %v / %v", job.PathZ, err)
	}
	v.PenIndices = []int{1, 1}
	d.preview.Set(v)
	d.penHeightsConfirmed.Set(true)
	if !d.needsPenProbe() || d.drawingUnavailableReason() == "" {
		t.Fatal("single non-default pen reused the default measurement")
	}
	d.acceptFirst(t)
	if d.measured.Peek().depths != red.Depths {
		t.Fatal("wrong single pen measured")
	}
	job, err = d.currentJob()
	if err != nil {
		t.Fatal(err)
	}
	var code strings.Builder
	if writeGCode(&code, job) == nil || code.Len() != 0 {
		t.Fatal("unresolved tonal keys reached the device")
	}
	m2 := *m
	m2.profiles = map[string]penProfile{"#000000": black, "#FF0000": black}
	v.Config.inks = &m2
	d.preview.Set(v)
	if d.receiptProblem() == "" {
		t.Fatal("different depths with the same pen color reused a stale confirmation")
	}
}

func TestMultiColorUnsafeLaterBatch(t *testing.T) {
	for _, direct := range []bool{true, false} {
		d := newColorDevice(t)
		v := d.preview.Peek()
		v.PathZ = []float64{1, 1, 9}
		d.preview.Set(v)
		d.startDrawing(direct)
		d.drain(t)
		if d.pushes != 0 || len(d.uploads) != 0 || d.packets.Len() != 0 || d.colorRun != nil || d.errorText.Peek() == "" {
			t.Fatal("unsafe last stroke did not prevent first batch")
		}
	}
}
