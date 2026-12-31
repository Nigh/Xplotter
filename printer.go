package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

const printerStateMaxAge = 15 * time.Second

var serialPattern = regexp.MustCompile(`^[A-Za-z0-9]+$`)

var (
	errCommandRejected = errors.New("打印机拒绝了指令")
	errSDStartUnknown  = errors.New("SD 任务启动状态未知，请检查机身")
)

type printerSnapshot struct {
	reportNumber           uint64
	Connected              bool
	State                  string
	StateAt                time.Time
	LastError              string
	cancelled              bool
	hms                    hmsStatus
	manualStop, confirmed  bool
	failReason, printError string
}

func (s printerSnapshot) idle() bool {
	return (s.State == "IDLE" || s.State == "FINISH") && !s.alarm() ||
		s.State == "FAILED" && (s.cancelled || s.manualStop && s.confirmed)
}

// Bambu HMS encodes severity in the upper 16 bits. Notifications (3)
// and information (4) are not motion faults. Unknown levels fail closed.
type hmsStatus struct {
	alarm, notice string
	sdFault       bool
}

func parseHMS(raw json.RawMessage) hmsStatus {
	var items []struct{ Attr, Code uint32 }
	if err := json.Unmarshal(raw, &items); err != nil {
		return hmsStatus{alarm: "无法识别 HMS 报文"}
	}
	var status hmsStatus
	for _, item := range items {
		code := fmt.Sprintf("HMS %04X-%04X-%04X-%04X", item.Attr>>16, item.Attr&0xffff, item.Code>>16, item.Code&0xffff)
		switch item.Code >> 16 {
		case 3, 4:
			if item.Attr == 0x05000100 && item.Code == 0x00030005 {
				status.sdFault = true
			} else if status.notice == "" {
				status.notice = code
			}
		default:
			if status.alarm == "" {
				status.alarm = code
			}
		}
	}
	return status
}

func printErrorCode(raw json.RawMessage) string {
	value := strings.TrimSpace(strings.Trim(string(raw), `"`))
	if value == "" || value == "null" {
		return ""
	}
	base := 10
	if strings.HasPrefix(value, "0x") || strings.HasPrefix(value, "0X") {
		base, value = 16, value[2:]
	}
	n, err := strconv.ParseUint(value, base, 32)
	if err != nil {
		return "格式未知"
	}
	if n == 0 {
		return "0"
	}
	return fmt.Sprintf("%04X-%04X", n>>16, n&0xffff)
}

func (s printerSnapshot) storageError() bool {
	switch s.printError {
	case "0500-C010", "0500-4016", "0500-402F":
		return true
	}
	return false
}

func (s printerSnapshot) sdProblem() string {
	if s.storageError() {
		return "SD 卡读写异常（" + s.printError + "），请检查卡后刷新状态"
	}
	if s.hms.sdFault {
		return "SD 卡异常（HMS 0500-0100-0003-0005），请检查卡后刷新状态"
	}
	return ""
}

// A rejected submission is not proof that the other job is still running.
const jobConflict = "0500-4004"

func (s printerSnapshot) previousJobNotice() string {
	if s.printError == jobConflict && (s.State == "IDLE" || s.State == "FINISH") {
		return "曾因设备忙拒绝新任务"
	}
	if s.State == "IDLE" {
		switch s.printError {
		case "0300-400C", "0500-400E":
			return "上次打印已取消"
		case "0500-4002", "0500-400A", "0500-4014":
			return "上次打印文件被拒绝"
		}
	}
	return ""
}

func (s printerSnapshot) alarm() bool {
	if s.hms.alarm != "" {
		return true
	}
	// Storage errors only permit motion at IDLE.
	return s.printError != "" && s.printError != "0" && s.previousJobNotice() == "" &&
		!(s.State == "IDLE" && s.storageError())
}

func (s printerSnapshot) alarmText() string {
	if !s.alarm() || s.idle() {
		return ""
	}
	reason := s.hms.alarm
	if reason == "" && s.printError == jobConflict {
		return "打印机状态为 " + s.State + "，设备忙时不能接收新任务（" + jobConflict + "），请等待任务结束后刷新状态"
	}
	if s.printError != "" && s.printError != "0" {
		if reason != "" {
			reason += "；"
		}
		reason += "print_error=" + s.printError
	}
	return "设备告警：" + reason + "，请检查后刷新状态"
}

func (s printerSnapshot) fresh() bool {
	return s.Connected && !s.StateAt.IsZero() && time.Since(s.StateAt) <= printerStateMaxAge
}

type printerClient struct {
	mu        sync.Mutex
	snapshot  printerSnapshot
	onChange  func(printerSnapshot)
	client    mqtt.Client
	publish   func(context.Context, string, []byte) error
	connected func() bool
	serial    string

	sequence   uint64
	busy       bool
	motion     bool
	activeTask bool
	pending    chan commandResult
}

type commandResult struct{ err error }

func newPrinterClient(onChange func(printerSnapshot)) *printerClient {
	return &printerClient{onChange: onChange}
}

// unverifiedTLS encrypts traffic but does not authenticate the printer.
func unverifiedTLS() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}
}

func (p *printerClient) Connect(ctx context.Context, host, serial, accessCode string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if net.ParseIP(host) == nil || !serialPattern.MatchString(serial) {
		return errors.New("printer requires literal IP and alphanumeric serial")
	}

	p.Disconnect()
	p.mu.Lock()
	p.serial = serial
	p.mu.Unlock()

	id := fmt.Sprintf("xplotter-%d", time.Now().UnixNano())
	opts := mqtt.NewClientOptions().AddBroker("ssl://" + net.JoinHostPort(host, "8883"))
	opts.SetClientID(id).SetUsername("bblp").SetPassword(accessCode).SetTLSConfig(unverifiedTLS())
	opts.SetKeepAlive(5 * time.Second).SetAutoReconnect(false).SetConnectRetry(false)
	opts.SetConnectionLostHandler(func(_ mqtt.Client, err error) { p.disconnected(err) })
	c := mqtt.NewClient(opts)
	p.mu.Lock()
	p.client = c
	p.publish = func(ctx context.Context, topic string, payload []byte) error {
		return publishWait(ctx, c, topic, payload)
	}
	p.connected = c.IsConnected
	p.mu.Unlock()
	token := c.Connect()
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	select {
	case <-token.Done():
	case <-ctx.Done():
		c.Disconnect(0)
		return ctx.Err()
	case <-timer.C:
		c.Disconnect(0)
		p.setError(errors.New("printer connection timed out"))
		return errors.New("printer connection timed out")
	}
	if err := token.Error(); err != nil {
		p.setError(err)
		return err
	}
	sub := c.Subscribe("device/"+serial+"/report", 0, func(_ mqtt.Client, m mqtt.Message) { p.handleReport(m.Payload()) })
	timer.Reset(8 * time.Second)
	select {
	case <-sub.Done():
		if err := sub.Error(); err != nil {
			c.Disconnect(0)
			return fmt.Errorf("订阅打印机状态失败：%w", err)
		}
	case <-ctx.Done():
		c.Disconnect(0)
		return ctx.Err()
	case <-timer.C:
		c.Disconnect(0)
		return errors.New("订阅打印机状态超时")
	}
	p.setConnected()
	if err := p.RequestFreshState(ctx); err != nil {
		p.Disconnect()
		return fmt.Errorf("请求打印机状态失败：%w", err)
	}
	return nil
}

func (p *printerClient) Disconnect() {
	p.mu.Lock()
	c := p.client
	p.client = nil
	p.publish = nil
	p.connected = nil
	p.snapshot = printerSnapshot{reportNumber: p.snapshot.reportNumber}
	p.serial = ""
	p.motion = false
	p.activeTask = false
	p.failPendingLocked(errors.New("printer disconnected"))
	s := p.snapshot
	p.mu.Unlock()
	if c != nil && c.IsConnected() {
		c.Disconnect(0)
	}
	p.notify(s)
}

func (p *printerClient) confirmManualStop() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.snapshot.Connected || !p.snapshot.manualStop || p.busy || p.activeTask || p.motion {
		return false
	}
	// Permission alone never refreshes StateAt. Motion still requires pushall.
	p.snapshot.confirmed = true
	return true
}

func (p *printerClient) Snapshot() printerSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.snapshot
}

func (p *printerClient) SendGCode(ctx context.Context, gcode string) error {
	param, err := formatGCode(gcode)
	if err != nil {
		return err
	}
	return p.send(ctx, map[string]any{"command": "gcode_line", "param": param})
}

func (p *printerClient) sendDirectPacket(ctx context.Context, packet gcodePacket) error {
	// Give the trailing M400 its own sequence ID, independent of the motion ACK.
	if len(packet.lines) > 1 {
		if err := p.SendGCode(ctx, strings.Join(packet.lines[:len(packet.lines)-1], "\n")); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return p.SendGCode(ctx, "M400")
}

func formatGCode(gcode string) (string, error) {
	lines := strings.Split(strings.TrimRight(gcode, "\r\n"), "\n")
	var b strings.Builder
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		b.WriteString(line)
		b.WriteString(" \n")
	}
	if b.Len() == 0 || b.Len() > 800 {
		return "", errors.New("GCode message must contain 1–800 bytes")
	}
	return b.String(), nil
}

func (p *printerClient) SendPrintCommand(ctx context.Context, command string, fields map[string]any) error {
	if command == "" || command == "gcode_line" {
		return errors.New("invalid print command")
	}
	payload := make(map[string]any, len(fields)+1)
	for k, v := range fields {
		payload[k] = v
	}
	payload["command"] = command
	return p.send(ctx, payload)
}

func (p *printerClient) RequestFreshState(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	if p.busy {
		p.mu.Unlock()
		return errors.New("printer command already in flight")
	}
	publish, serial, connected := p.publish, p.serial, p.connected
	p.sequence++
	seq := fmt.Sprint(p.sequence)
	p.mu.Unlock()
	if publish == nil || connected == nil || !connected() {
		return errors.New("printer disconnected")
	}
	payload, err := json.Marshal(map[string]any{
		"pushing": map[string]any{
			"command": "pushall", "sequence_id": seq, "version": 1, "push_target": 1,
		},
	})
	if err != nil {
		return err
	}
	requestCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return publish(requestCtx, "device/"+serial+"/request", payload)
}

func (p *printerClient) refreshIdle(ctx context.Context) error {
	previous := p.Snapshot().reportNumber
	if err := p.RequestFreshState(ctx); err != nil {
		return err
	}
	return p.waitIdleSince(ctx, &previous)
}

func (p *printerClient) startFreshMotion(ctx context.Context) error {
	if err := p.refreshIdle(ctx); err != nil {
		return err
	}
	return p.StartMotion(ctx)
}

func (p *printerClient) WaitForFreshIdle(ctx context.Context) error {
	return p.waitIdleSince(ctx, nil)
}

func (p *printerClient) waitIdleSince(ctx context.Context, previous *uint64) error {
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		snapshot := p.Snapshot()
		if !snapshot.Connected {
			return errors.New("printer disconnected")
		}
		if snapshot.fresh() && (previous == nil || snapshot.reportNumber != *previous) {
			if snapshot.idle() {
				return nil
			}
			if msg := snapshot.alarmText(); msg != "" {
				return errors.New(msg)
			}
			if snapshot.State == "FAILED" {
				if snapshot.manualStop {
					return errors.New("上次任务显示 FAILED。若为手动中断，请在绘图仪面板确认打印头已停稳且机身无告警")
				}
				return fmt.Errorf("打印机状态 FAILED，无法确认安全停止（fail_reason=%s，print_error=%s），请在机身检查并清除告警", snapshot.failReason, snapshot.printError)
			}
			return fmt.Errorf("打印机任务状态为 %s，请等待任务结束", snapshot.State)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return errors.New("8 秒内未收到新的打印机状态，请检查连接后刷新状态")
		case <-ticker.C:
		}
	}
}

func (p *printerClient) StartMotion(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.snapshot.fresh() {
		return errors.New("打印机状态已过期或已断开，请刷新状态")
	}
	if msg := p.snapshot.alarmText(); msg != "" {
		return errors.New(msg)
	}
	if p.busy || p.motion || p.activeTask || !p.snapshot.idle() {
		return fmt.Errorf("设备操作尚未结束（%s）", p.snapshot.State)
	}
	p.motion = true
	return nil
}

func (p *printerClient) EndMotion() {
	p.mu.Lock()
	p.motion = false
	p.mu.Unlock()
}

func (p *printerClient) EndSDTask() {
	p.mu.Lock()
	p.activeTask = false
	p.mu.Unlock()
}

func (p *printerClient) send(ctx context.Context, fields map[string]any) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	command := fields["command"]
	p.mu.Lock()
	if p.busy {
		p.mu.Unlock()
		return errors.New("printer command already in flight")
	}
	// Check the lease under the same lock that reserves the command. Never
	// send a late stop to an idle printer, or inject G-code into an SD job.
	allowed := p.snapshot.fresh() && p.snapshot.idle() && !p.motion && !p.activeTask
	switch command {
	case "project_file":
		if msg := p.snapshot.sdProblem(); msg != "" {
			p.mu.Unlock()
			return errors.New(msg)
		}
	case "pause", "resume":
		allowed = p.activeTask
	case "stop":
		allowed = p.motion || p.activeTask
	case "gcode_line":
		allowed = allowed || p.motion
	}
	if !allowed || !p.snapshot.Connected {
		p.mu.Unlock()
		return errors.New("当前设备状态不允许此操作")
	}
	publish, connected, serial := p.publish, p.connected, p.serial
	if publish == nil || connected == nil || !connected() {
		p.mu.Unlock()
		return errors.New("printer disconnected")
	}
	p.busy = true
	starting := command == "project_file"
	if starting {
		p.activeTask = true
	}
	p.sequence++
	seq := fmt.Sprint(p.sequence)
	ack := make(chan commandResult, 1)
	p.pending = ack
	p.mu.Unlock()
	waitCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	attempted := false
	defer func() {
		p.mu.Lock()
		p.busy = false
		p.pending = nil
		if starting && err != nil {
			if !attempted || errors.Is(err, errCommandRejected) {
				p.activeTask = false
			} else {
				// A lost acknowledgement is not evidence that motion never began.
				err = fmt.Errorf("%w：%w", errSDStartUnknown, err)
			}
		}
		p.mu.Unlock()
	}()

	fields["sequence_id"] = seq
	payload, err := json.Marshal(map[string]any{"print": fields})
	if err != nil {
		return err
	}
	if err := waitCtx.Err(); err != nil {
		return err
	}
	attempted = true
	if err := publish(waitCtx, "device/"+serial+"/request", payload); err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return errors.New("printer command acknowledgement timed out")
		}
		return err
	}
	select {
	case result := <-ack:
		return result.err
	case <-waitCtx.Done():
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("printer command acknowledgement timed out")
	}
}

func (p *printerClient) handleReport(data []byte) {
	var report struct {
		Print struct {
			Command    string          `json:"command"`
			Msg        json.RawMessage `json:"msg"`
			State      string          `json:"gcode_state"`
			FailReason json.RawMessage `json:"fail_reason"`
			PrintError json.RawMessage `json:"print_error"`
			HMS        json.RawMessage `json:"hms"`
			SequenceID json.RawMessage `json:"sequence_id"`
			Result     json.RawMessage `json:"result"`
			Error      json.RawMessage `json:"error"`
			Reason     json.RawMessage `json:"reason"`
			Errno      json.RawMessage `json:"errno"`
		} `json:"print"`
	}
	if json.Unmarshal(data, &report) != nil {
		return
	}
	p.mu.Lock()
	changed := false
	// Status deltas can report an alarm without repeating gcode_state.
	// Do not refresh the state timestamp or report number for those deltas.
	// push_status msg=0 replaces the previous snapshot. Deltas omit
	// unchanged fields, so an absent field there cannot clear an alarm.
	full := report.Print.Command == "push_status" && report.Print.State != "" && strings.Trim(string(report.Print.Msg), `"`) == "0"
	if full || report.Print.HMS != nil && string(report.Print.HMS) != "null" {
		var hms hmsStatus
		if report.Print.HMS != nil {
			hms = parseHMS(report.Print.HMS)
		}
		changed = hms != p.snapshot.hms
		p.snapshot.hms = hms
	}
	code := printErrorCode(report.Print.PrintError)
	if full || code != "" {
		// A new conflict without gcode_state invalidates the cached idle
		// report. A subsequent motion must obtain a new status first.
		if code == jobConflict && code != p.snapshot.printError && report.Print.State == "" {
			p.snapshot.StateAt = time.Time{}
		}
		changed = changed || code != p.snapshot.printError
		p.snapshot.printError = code
	}
	if report.Print.State != "" {
		p.snapshot.State = strings.ToUpper(strings.TrimSpace(report.Print.State))
		p.snapshot.failReason = strings.Trim(string(report.Print.FailReason), `"`)
		// 0x0300400C means task cancelled. Require an explicit clear
		// alarm list in the same report; never treat generic FAILED as idle.
		clear := p.snapshot.State == "FAILED" && report.Print.HMS != nil && string(report.Print.HMS) != "null" &&
			p.snapshot.hms == (hmsStatus{}) && code != ""
		p.snapshot.cancelled = clear && p.snapshot.failReason == "50348044" &&
			(p.snapshot.printError == "0" || p.snapshot.printError == "0300-400C")
		p.snapshot.manualStop = clear && p.snapshot.failReason == "" && p.snapshot.printError == "0"
		if !p.snapshot.manualStop {
			p.snapshot.confirmed = false
		}
		p.snapshot.reportNumber++
		p.snapshot.StateAt = time.Now()
		changed = true
	}
	if report.Print.State == "" && (p.snapshot.cancelled || p.snapshot.manualStop) &&
		(changed ||
			report.Print.FailReason != nil && strings.Trim(string(report.Print.FailReason), `"`) != p.snapshot.failReason) {
		p.snapshot.cancelled, p.snapshot.manualStop, p.snapshot.confirmed = false, false, false
		changed = true
	}
	var ack *commandResult
	if p.pending != nil && len(report.Print.SequenceID) > 0 {
		var sequence string
		if json.Unmarshal(report.Print.SequenceID, &sequence) != nil {
			sequence = strings.Trim(string(report.Print.SequenceID), `"`)
		}
		if sequence == fmt.Sprint(p.sequence) {
			if presentFailure(report.Print.Error) || presentFailure(report.Print.Result) || presentFailure(report.Print.Errno) {
				err := errCommandRejected
				for _, detail := range []json.RawMessage{report.Print.Errno, report.Print.Error, report.Print.Reason} {
					if presentFailure(detail) {
						err = fmt.Errorf("%w：%.160s", err, strings.Trim(string(detail), `"`))
					}
				}
				ack = &commandResult{err: err}
			} else if result := string(report.Print.Result); result != "" && result != "null" && result != `""` {
				ack = &commandResult{}
			}
		}
	}
	s := p.snapshot
	ch := p.pending
	p.mu.Unlock()
	if changed {
		p.notify(s)
	}
	if ack != nil {
		select {
		case ch <- *ack:
		default:
		}
	}
}

func presentFailure(v json.RawMessage) bool {
	if len(v) == 0 || string(v) == "null" || string(v) == "false" || string(v) == `""` || string(v) == "0" {
		return false
	}
	var text string
	if json.Unmarshal(v, &text) == nil {
		switch strings.ToLower(strings.TrimSpace(text)) {
		case "", "0", "ok", "success", "succeeded":
			return false
		default:
			return true
		}
	}
	var code float64
	if json.Unmarshal(v, &code) == nil {
		return code != 0
	}
	return true
}

func publishWait(ctx context.Context, c mqtt.Client, topic string, payload []byte) error {
	t := c.Publish(topic, 0, false, payload)
	select {
	case <-t.Done():
		return t.Error()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *printerClient) setConnected() {
	p.mu.Lock()
	p.snapshot.Connected = true
	p.snapshot.LastError = ""
	s := p.snapshot
	p.mu.Unlock()
	p.notify(s)
}

func (p *printerClient) setError(err error) {
	p.mu.Lock()
	if err != nil {
		p.snapshot.LastError = err.Error()
	}
	s := p.snapshot
	p.mu.Unlock()
	p.notify(s)
}

func (p *printerClient) disconnected(err error) {
	p.mu.Lock()
	p.snapshot = printerSnapshot{reportNumber: p.snapshot.reportNumber}
	p.motion = false
	p.activeTask = false
	if err != nil {
		p.snapshot.LastError = err.Error()
	}
	p.failPendingLocked(errors.New("printer connection lost"))
	s := p.snapshot
	p.mu.Unlock()
	p.notify(s)
}

func (p *printerClient) failPendingLocked(err error) {
	if p.pending != nil {
		select {
		case p.pending <- commandResult{err: err}:
		default:
		}
	}
}

func (p *printerClient) notify(s printerSnapshot) {
	if p.onChange != nil {
		p.onChange(s)
	}
}
