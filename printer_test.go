package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestStartFreshMotionRefreshesStateAndAcquiresLease(t *testing.T) {
	p := newPrinterClient(nil)
	p.snapshot = printerSnapshot{Connected: true, State: "RUNNING", StateAt: time.Now().Add(-printerStateMaxAge)}
	p.serial = "SN123"
	p.connected = func() bool { return true }
	p.publish = func(ctx context.Context, topic string, payload []byte) error {
		if topic != "device/SN123/request" {
			t.Errorf("status topic = %q", topic)
		}
		var request struct {
			Pushing struct {
				Command string `json:"command"`
			} `json:"pushing"`
		}
		if err := json.Unmarshal(payload, &request); err != nil {
			return err
		}
		if request.Pushing.Command != "pushall" {
			t.Errorf("status command = %q", request.Pushing.Command)
		}
		p.handleReport([]byte(`{"print":{"gcode_state":"FINISH"}}`))
		return nil
	}
	if err := p.startFreshMotion(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !p.motion {
		t.Fatal("fresh motion lease was not acquired")
	}
	p.EndMotion()
}

func TestRunOutlineStopsAfterCompletedEdge(t *testing.T) {
	p := newPrinterClient(nil)
	p.snapshot = printerSnapshot{Connected: true, State: "RUNNING", StateAt: time.Now().Add(-printerStateMaxAge)}
	p.serial = "SN123"
	p.connected = func() bool { return true }
	var commands []string
	p.publish = func(_ context.Context, _ string, payload []byte) error {
		var message map[string]json.RawMessage
		if err := json.Unmarshal(payload, &message); err != nil {
			return err
		}
		if _, ok := message["pushing"]; ok {
			p.handleReport([]byte(`{"print":{"gcode_state":"FINISH"}}`))
			return nil
		}
		var request struct {
			Print struct {
				Param    string `json:"param"`
				Sequence string `json:"sequence_id"`
			} `json:"print"`
		}
		if err := json.Unmarshal(payload, &request); err != nil {
			return err
		}
		commands = append(commands, request.Print.Param)
		p.handleReport([]byte(fmt.Sprintf(`{"print":{"sequence_id":%q,"result":"success"}}`, request.Print.Sequence)))
		return nil
	}

	updates := 0
	moved, err := runOutline(context.Background(), p,
		[5]point{{10, 10}, {20, 10}, {20, 20}, {10, 20}, {10, 10}},
		point{10, 10}, 103, 256, 104, maxTravelFeed,
		func() bool { return updates >= 3 },
		func(point, float64) { updates++ },
	)
	if err != nil {
		t.Fatal(err)
	}
	if !moved {
		t.Fatal("outline motion was not recorded")
	}
	if len(commands) != 2 || !strings.Contains(commands[0], "G0 Z104.000") || !strings.Contains(commands[1], "G0 X20.000 Y10.000") {
		t.Fatalf("stop did not finish only current edge: %q", commands)
	}
	if p.motion {
		t.Fatal("outline left motion lease active")
	}

	commands = nil
	_, err = runOutline(context.Background(), p, [5]point{{10, 10}, {20, 10}, {20, 20}, {10, 20}, {10, 10}}, point{10, 10}, 105, 256, 104, maxTravelFeed, func() bool { return len(commands) > 0 }, nil)
	if err != nil || len(commands) != 1 || !strings.Contains(commands[0], "G0 Z104.000") {
		t.Fatalf("descending outline: %v %v", commands, err)
	}
	commands = nil
	start, final := point{15, 15}, point{}
	moved, err = runOutline(context.Background(), p,
		[5]point{{10, 10}, {20, 10}, {20, 20}, {10, 20}, {10, 10}},
		start, 104, 256, 104, maxTravelFeed, func() bool { return len(commands) >= 6 },
		func(position point, _ float64) { final = position },
	)
	if err != nil || !moved || !samePoint(final, point{20, 10}) || p.motion {
		t.Fatalf("second lap stopped at %+v; moved=%t, motion=%t, err=%v", final, moved, p.motion, err)
	}
	if len(commands) != 6 || commands[4] != commands[0] || commands[5] != commands[1] {
		t.Fatalf("expected a second lap without returning to center: %q", commands)
	}
	if _, err := runOutline(context.Background(), p,
		[5]point{{10, 10}, {20, 10}, {20, 20}, {10, 20}, {10, 10}},
		start, 104, 256, 104, maxTravelFeed+1, nil, nil,
	); err == nil {
		t.Fatal("outline accepted travel feed above 10000 mm/min")
	}
}

func TestStartFreshMotionRejectsBusyPrinter(t *testing.T) {
	p := newPrinterClient(nil)
	p.snapshot = printerSnapshot{Connected: true}
	p.serial = "SN123"
	p.connected = func() bool { return true }
	p.publish = func(context.Context, string, []byte) error {
		p.handleReport([]byte(`{"print":{"gcode_state":"RUNNING"}}`))
		return nil
	}
	if err := p.startFreshMotion(context.Background()); err == nil {
		t.Fatal("fresh busy printer allowed motion")
	}
	if p.motion {
		t.Fatal("busy printer acquired a motion lease")
	}
}

func TestWaitForFreshIdleWaitsForStatusReport(t *testing.T) {
	p := newPrinterClient(nil)
	p.snapshot = printerSnapshot{
		Connected: true, State: "IDLE", StateAt: time.Now().Add(-printerStateMaxAge - time.Second),
	}
	time.AfterFunc(10*time.Millisecond, func() {
		p.handleReport([]byte(`{"print":{"gcode_state":"IDLE"}}`))
	})
	if err := p.WaitForFreshIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWaitForFreshIdleRejectsFreshBusyState(t *testing.T) {
	p := newPrinterClient(nil)
	p.snapshot = printerSnapshot{Connected: true, State: "RUNNING", StateAt: time.Now()}
	if err := p.WaitForFreshIdle(context.Background()); err == nil || !strings.Contains(err.Error(), "RUNNING") {
		t.Fatalf("busy state error = %v", err)
	}
}

func TestIdleMotionAfterStatusRefresh(t *testing.T) {
	for _, fields := range []string{
		`"hms":[{"attr":50331648,"code":196609},{"attr":50331648,"code":262145}],"print_error":"00000000"`,
		`"hms":null,"print_error":null`,
		`"hms":[],"print_error":50348044`,
		`"print_error":"0x0500400E"`,
		`"print_error":"0x05004002"`,
		`"print_error":83902468`,
		`"print_error":"0x0500C010"`,
	} {
		t.Run(fields, func(t *testing.T) {
			p := newPrinterClient(nil)
			p.snapshot.Connected = true
			p.connected = func() bool { return true }
			p.handleReport([]byte(`{"print":{"gcode_state":"IDLE","hms":[{"code":65539}],"print_error":42}}`))
			p.publish = func(context.Context, string, []byte) error {
				p.handleReport([]byte(`{"print":{"command":"push_status","msg":0,"gcode_state":"IDLE",` + fields + `}}`))
				return nil
			}
			if err := p.startFreshMotion(context.Background()); err != nil {
				t.Fatal(err)
			}
			p.EndMotion()
		})
	}
}

func TestIdleJobConflictRequiresCurrentState(t *testing.T) {
	p := newPrinterClient(nil)
	p.snapshot.Connected = true
	p.handleReport([]byte(`{"print":{"gcode_state":"IDLE","print_error":0}}`))
	p.handleReport([]byte(`{"print":{"print_error":83902468}}`))
	if p.StartMotion(context.Background()) == nil {
		t.Fatal("new conflict reused an older IDLE")
	}
	for _, state := range []string{"PREPARE", "RUNNING", "PAUSE", "FAILED"} {
		p.handleReport([]byte(`{"print":{"gcode_state":"` + state + `"}}`))
		if err := p.StartMotion(context.Background()); err == nil || !strings.Contains(err.Error(), "0500-4004") {
			t.Fatalf("conflict during %s: %v", state, err)
		}
	}
	p.handleReport([]byte(`{"print":{"gcode_state":"IDLE","hms":[{"code":65537}]}}`))
	if p.StartMotion(context.Background()) == nil {
		t.Fatal("previous refusal masked HMS fault")
	}
	p.handleReport([]byte(`{"print":{"gcode_state":"IDLE","hms":[]}}`))
	if err := p.StartMotion(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.EndMotion()
}

func TestIdleAlarmDeltasAndReconnect(t *testing.T) {
	p := newPrinterClient(nil)
	p.snapshot.Connected = true
	p.handleReport([]byte(`{"print":{"gcode_state":"IDLE","print_error":"0x03004009","hms":[{"attr":50331648,"code":196609},{"attr":50331648,"code":131075}]}}`))
	p.handleReport([]byte(`{"print":{"command":"push_status","msg":1,"gcode_state":"IDLE"}}`))
	err := p.WaitForFreshIdle(context.Background())
	if err == nil || !strings.Contains(err.Error(), "0300-4009") || !strings.Contains(err.Error(), "0300-0000-0002-0003") {
		t.Fatalf("missing alarm diagnostics: %v", err)
	}
	before := p.Snapshot()
	p.handleReport([]byte(`{"print":{"hms":[]}}`))
	if p.Snapshot().StateAt != before.StateAt || p.StartMotion(context.Background()) == nil {
		t.Fatal("HMS delta refreshed status or cleared print_error")
	}
	p.handleReport([]byte(`{"print":{"print_error":0}}`))
	if err := p.StartMotion(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.EndMotion()
	for _, fields := range []string{`"hms":[{"code":1}]`, `"hms":[{"code":65537}]`, `"hms":[{"code":327681}]`, `"hms":{}`, `"print_error":7`, `"print_error":"bad"`} {
		p.handleReport([]byte(`{"print":{"command":"push_status","msg":0,"gcode_state":"IDLE",` + fields + `}}`))
		if p.StartMotion(context.Background()) == nil {
			t.Fatal("unresolved alarm accepted", fields)
		}
	}
	p.Disconnect()
	p.setConnected()
	if p.StartMotion(context.Background()) == nil {
		t.Fatal("reconnect reused old motion clearance")
	}
	p.handleReport([]byte(`{"print":{"gcode_state":"IDLE"}}`))
	if err := p.StartMotion(context.Background()); err != nil {
		t.Fatal("previous connection leaked an alarm", err)
	}
}

func TestSDStorageErrorOnlyBlocksSDWhenIdle(t *testing.T) {
	for _, fields := range []string{`"print_error":83935248`, `"hms":[{"attr":83886336,"code":196613}]`} {
		p := newPrinterClient(nil)
		p.snapshot.Connected = true
		p.connected = func() bool { return true }
		p.publish = func(context.Context, string, []byte) error {
			t.Fatal("sent SD job despite card error")
			return nil
		}
		p.handleReport([]byte(`{"print":{"gcode_state":"IDLE",` + fields + `}}`))
		if err := p.SendPrintCommand(context.Background(), "project_file", nil); err == nil || !strings.Contains(err.Error(), "SD 卡") {
			t.Fatalf("wrong storage diagnostic: %v", err)
		}
		if err := p.StartMotion(context.Background()); err != nil {
			t.Fatal(err)
		}
		p.EndMotion()
		for _, state := range []string{"RUNNING", "PAUSE", "PREPARE", "FAILED"} {
			p.handleReport([]byte(`{"print":{"gcode_state":"` + state + `"}}`))
			if p.StartMotion(context.Background()) == nil {
				t.Fatalf("storage error bypassed %s", state)
			}
		}
	}
}

func TestRefreshAfterForcedStop(t *testing.T) {
	p := newPrinterClient(nil)
	p.snapshot = printerSnapshot{Connected: true, State: "RUNNING", StateAt: time.Now()}
	p.connected = func() bool { return true }
	p.publish = func(context.Context, string, []byte) error {
		time.AfterFunc(time.Millisecond, func() {
			p.handleReport([]byte(`{"print":{"gcode_state":"FAILED","fail_reason":"50348044","print_error":0,"hms":[]}}`))
		})
		return nil
	}
	if err := p.startFreshMotion(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.EndMotion()
	p.handleReport([]byte(`{"print":{"hms":[{"code":1}]}}`))
	if p.StartMotion(context.Background()) == nil {
		t.Fatal("alarm did not revoke cancellation clearance")
	}
	for _, fields := range []string{
		`"gcode_state":"FAILED"`,
		`"gcode_state":"FAILED","fail_reason":50348044,"print_error":42,"hms":[]`,
		`"gcode_state":"FAILED","fail_reason":50348044,"print_error":0`,
		`"gcode_state":"PAUSE","fail_reason":50348044,"print_error":0,"hms":[]`,
	} {
		p.handleReport([]byte(`{"print":{` + fields + `}}`))
		if p.StartMotion(context.Background()) == nil {
			t.Fatalf("unsafe state allowed: %s", fields)
		}
	}
}

func TestManualStopWithoutReason(t *testing.T) {
	p := newPrinterClient(nil)
	p.snapshot.Connected = true
	p.connected = func() bool { return true }
	report := []byte(`{"print":{"gcode_state":"FAILED","print_error":0,"hms":[]}}`)
	p.publish = func(context.Context, string, []byte) error { p.handleReport(report); return nil }
	p.handleReport(report)
	if p.StartMotion(context.Background()) == nil || !p.confirmManualStop() {
		t.Fatal("missing manual confirmation gate")
	}
	if err := p.startFreshMotion(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.EndMotion()
	p.handleReport([]byte(`{"print":{"hms":[{"code":1}]}}`))
	if p.confirmManualStop() || p.StartMotion(context.Background()) == nil {
		t.Fatal("active alarm accepted")
	}
	p.handleReport(report)
	if p.Snapshot().idle() {
		t.Fatal("confirmation survived alarm")
	}
	for _, msg := range []string{
		`{"print":{"gcode_state":"FAILED","print_error":0}}`,
		`{"print":{"gcode_state":"FAILED","print_error":null,"hms":[]}}`,
		`{"print":{"gcode_state":"FAILED","print_error":0,"hms":null}}`,
		`{"print":{"gcode_state":"FAILED","print_error":1,"hms":[]}}`,
		`{"print":{"gcode_state":"FAILED","print_error":0,"fail_reason":"42","hms":[]}}`,
		`{"print":{"gcode_state":"RUNNING","print_error":0,"hms":[]}}`,
	} {
		p.handleReport([]byte(msg))
		if p.confirmManualStop() {
			t.Fatal(msg)
		}
	}
}

func TestRefreshNeverReusesCachedIdle(t *testing.T) {
	p := newPrinterClient(nil)
	p.snapshot = printerSnapshot{Connected: true, State: "IDLE", StateAt: time.Now().Add(-time.Second)}
	p.connected = func() bool { return true }
	p.publish = func(context.Context, string, []byte) error { return nil }
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if err := p.refreshIdle(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cached status accepted: %v", err)
	}
}

func TestStartMotionRequiresFreshIdleState(t *testing.T) {
	p := newPrinterClient(nil)
	p.snapshot = printerSnapshot{Connected: true, State: "IDLE", StateAt: time.Now().Add(-printerStateMaxAge - time.Second)}
	if err := p.StartMotion(context.Background()); err == nil {
		t.Fatal("stale status allowed motion")
	}
	p.snapshot.StateAt = time.Now()
	if err := p.StartMotion(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.snapshot.State = "RUNNING"
	if err := p.StartMotion(context.Background()); err == nil {
		t.Fatal("second motion lease allowed")
	}
	p.EndMotion()
}

func TestFormatGCodePacket(t *testing.T) {
	got, err := formatGCode("G90\r\nG1 X1\n")
	if err != nil {
		t.Fatal(err)
	}
	if got != "G90 \nG1 X1 \n" || len(got) > 800 {
		t.Fatalf("unexpected packet %q", got)
	}
	if _, err := formatGCode(strings.Repeat("G", 800)); err == nil {
		t.Fatal("oversized formatted packet allowed")
	}
	if _, err := formatGCode("\r\n"); err == nil {
		t.Fatal("empty packet allowed")
	}
}

func TestDirectPacketBarrier(t *testing.T) {
	packets, err := gcodePackets("G1 X200 F1200\nM400", 800, point{}, 0, directPacketSeconds)
	if err != nil || len(packets) != 2 || packets[0].seconds != 5 || packets[1].seconds != 5 {
		t.Fatalf("expected two five-second moves: %+v, %v", packets, err)
	}
	p := newPrinterClient(nil)
	p.snapshot = printerSnapshot{Connected: true, State: "IDLE", StateAt: time.Now()}
	p.connected = func() bool { return true }
	var sent []string
	p.publish = func(_ context.Context, _ string, body []byte) error {
		var msg struct{ Print map[string]string }
		if err := json.Unmarshal(body, &msg); err != nil {
			return err
		}
		sent = append(sent, strings.TrimSpace(msg.Print["param"]))
		result := "success"
		if len(sent) == 4 {
			result = "failed"
		}
		p.handleReport([]byte(fmt.Sprintf(`{"print":{"sequence_id":%q,"result":%q}}`, msg.Print["sequence_id"], result)))
		return nil
	}
	if err := p.sendDirectPacket(context.Background(), packets[0]); err != nil {
		t.Fatal(err)
	}
	if err := p.sendDirectPacket(context.Background(), packets[1]); err == nil {
		t.Fatal("final barrier rejection ignored")
	}
	if strings.Join(sent, "|") != "G1 X100.000 Y0.000 F1200|M400|G1 X200.000 Y0.000 F1200|M400" {
		t.Fatalf("unexpected command order: %q", sent)
	}
}

func TestSendGCodeSerializesBambuPacket(t *testing.T) {
	p := newPrinterClient(nil)
	p.snapshot = printerSnapshot{Connected: true, State: "IDLE", StateAt: time.Now()}
	p.serial = "SN123"
	p.connected = func() bool { return true }
	var topic string
	var payload []byte
	p.publish = func(_ context.Context, gotTopic string, body []byte) error {
		topic, payload = gotTopic, append([]byte(nil), body...)
		var msg struct {
			Print struct {
				Sequence string `json:"sequence_id"`
			} `json:"print"`
		}
		if err := json.Unmarshal(body, &msg); err != nil {
			return err
		}
		p.handleReport([]byte(fmt.Sprintf(`{"print":{"sequence_id":%q,"result":"success"}}`, msg.Print.Sequence)))
		return nil
	}
	if err := p.SendGCode(context.Background(), "G90\nG1 Z90 F1200"); err != nil {
		t.Fatal(err)
	}
	if topic != "device/SN123/request" {
		t.Fatalf("topic = %q", topic)
	}
	var msg struct {
		Print struct {
			Command  string `json:"command"`
			Param    string `json:"param"`
			Sequence string `json:"sequence_id"`
		} `json:"print"`
	}
	if err := json.Unmarshal(payload, &msg); err != nil {
		t.Fatal(err)
	}
	if msg.Print.Command != "gcode_line" || msg.Print.Param != "G90 \nG1 Z90 F1200 \n" || msg.Print.Sequence != "1" {
		t.Fatalf("serialized packet = %+v", msg.Print)
	}
}

func TestReportAcknowledgesOnlyMatchingSequence(t *testing.T) {
	p := newPrinterClient(nil)
	p.sequence = 12
	p.pending = make(chan commandResult, 1)
	p.handleReport([]byte(`{"print":{"sequence_id":"11","result":1}}`))
	p.handleReport([]byte(`{"print":{"sequence_id":"12","gcode_state":"IDLE"}}`))
	select {
	case <-p.pending:
		t.Fatal("wrong sequence acknowledged")
	default:
	}
	p.handleReport([]byte(`{"print":{"sequence_id":"12","result":1}}`))
	select {
	case result := <-p.pending:
		if result.err == nil {
			t.Fatal("failure result reported success")
		}
	default:
		t.Fatal("matching sequence not acknowledged")
	}
}

func TestSuccessfulStringResultAcknowledges(t *testing.T) {
	p := newPrinterClient(nil)
	p.sequence = 7
	p.pending = make(chan commandResult, 1)
	p.handleReport([]byte(`{"print":{"sequence_id":"7","result":"success"}}`))
	select {
	case result := <-p.pending:
		if result.err != nil {
			t.Fatalf("success result rejected: %v", result.err)
		}
	default:
		t.Fatal("success result not acknowledged")
	}
}

func TestPauseRequiresActiveTaskAndWorksDuringSDPrint(t *testing.T) {
	p := newPrinterClient(nil)
	p.snapshot = printerSnapshot{Connected: true, State: "RUNNING", StateAt: time.Now()}
	p.serial = "SN123"
	p.connected = func() bool { return true }
	commands := make([]string, 0, 3)
	p.publish = func(_ context.Context, _ string, payload []byte) error {
		var msg struct {
			Print struct {
				Command  string `json:"command"`
				Sequence string `json:"sequence_id"`
			} `json:"print"`
		}
		if err := json.Unmarshal(payload, &msg); err != nil {
			return err
		}
		commands = append(commands, msg.Print.Command)
		p.handleReport([]byte(fmt.Sprintf(`{"print":{"sequence_id":"%s","result":"success"}}`, msg.Print.Sequence)))
		return nil
	}
	if err := p.SendPrintCommand(context.Background(), "pause", nil); err == nil {
		t.Fatal("pause allowed without active SD task")
	}
	p.snapshot.State = "IDLE"
	if err := p.SendPrintCommand(context.Background(), "project_file", nil); err != nil {
		t.Fatal(err)
	}
	p.snapshot.State = "RUNNING"
	for _, command := range []string{"pause", "resume", "stop"} {
		if err := p.SendPrintCommand(context.Background(), command, nil); err != nil {
			t.Fatalf("%s rejected during SD task: %v", command, err)
		}
	}
	if strings.Join(commands, ",") != "project_file,pause,resume,stop" {
		t.Fatalf("commands = %v", commands)
	}
}

func TestConcurrentMotionCommandIsRejectedNotQueued(t *testing.T) {
	p := newPrinterClient(nil)
	p.snapshot = printerSnapshot{Connected: true, State: "IDLE", StateAt: time.Now()}
	p.serial = "SN123"
	p.connected = func() bool { return true }
	published := make(chan struct{})
	var sequence string
	publishCount := 0
	p.publish = func(_ context.Context, _ string, payload []byte) error {
		publishCount++
		var msg struct {
			Print struct {
				Sequence string `json:"sequence_id"`
			} `json:"print"`
		}
		if err := json.Unmarshal(payload, &msg); err != nil {
			return err
		}
		sequence = msg.Print.Sequence
		close(published)
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	first := make(chan error, 1)
	go func() { first <- p.SendGCode(ctx, "G90") }()
	<-published
	if err := p.SendGCode(ctx, "G91"); err == nil {
		t.Fatal("concurrent command was queued")
	}
	if publishCount != 1 {
		t.Fatalf("published %d commands before first acknowledgement", publishCount)
	}
	p.handleReport([]byte(fmt.Sprintf(`{"print":{"sequence_id":%q,"result":"success"}}`, sequence)))
	if err := <-first; err != nil {
		t.Fatal(err)
	}
}

func TestConnectionLossFailsPendingWithoutRetry(t *testing.T) {
	p := newPrinterClient(nil)
	p.snapshot = printerSnapshot{Connected: true, State: "IDLE", StateAt: time.Now()}
	p.serial = "SN123"
	p.connected = func() bool { return true }
	published := make(chan struct{})
	publishCount := 0
	p.publish = func(context.Context, string, []byte) error {
		publishCount++
		close(published)
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- p.SendGCode(ctx, "G90") }()
	<-published
	p.disconnected(errors.New("test disconnect"))
	if err := <-done; err == nil || !strings.Contains(err.Error(), "connection lost") {
		t.Fatalf("pending command error = %v", err)
	}
	if publishCount != 1 {
		t.Fatalf("command retried %d times", publishCount)
	}
}

func TestCommandTimeoutDoesNotRetry(t *testing.T) {
	p := newPrinterClient(nil)
	p.snapshot = printerSnapshot{Connected: true, State: "IDLE", StateAt: time.Now()}
	p.serial = "SN123"
	p.connected = func() bool { return true }
	publishCount := 0
	p.publish = func(context.Context, string, []byte) error { publishCount++; return nil }
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if err := p.SendGCode(ctx, "G90"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout error = %v", err)
	}
	if publishCount != 1 {
		t.Fatalf("command retried %d times", publishCount)
	}
}

func TestCommandDoesNotRetryOnWrongSequence(t *testing.T) {
	p := newPrinterClient(nil)
	p.snapshot = printerSnapshot{Connected: true, State: "IDLE", StateAt: time.Now()}
	p.serial = "SN123"
	p.connected = func() bool { return true }
	publishCount := 0
	p.publish = func(_ context.Context, topic string, _ []byte) error {
		publishCount++
		if topic != "device/SN123/request" {
			t.Fatalf("unexpected topic %q", topic)
		}
		p.handleReport([]byte(`{"print":{"sequence_id":"999","result":0}}`))
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := p.SendGCode(ctx, "G90"); err == nil {
		t.Fatal("wrong sequence completed command")
	}
	if publishCount != 1 {
		t.Fatalf("command published %d times; want exactly one", publishCount)
	}
}
