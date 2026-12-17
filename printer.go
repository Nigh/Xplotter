package main

import (
	"context"

	"crypto/tls"

	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

const printerStateMaxAge = 15 * time.Second

var serialPattern = regexp.MustCompile(`^[A-Za-z0-9]+$`)

type printerSnapshot struct {
	reportNumber           uint64
	Connected              bool
	State                  string
	StateAt                time.Time
	LastError              string
	cancelled              bool
	manualStop, confirmed  bool
	failReason, printError string
}

func (s printerSnapshot) idle() bool {
	return s.State == "IDLE" || s.State == "FINISH" || s.State == "FAILED" && (s.cancelled || s.manualStop && s.confirmed)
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
	opts.SetOnConnectHandler(func(c mqtt.Client) {
		filter := "device/" + serial + "/report"
		t := c.Subscribe(filter, 0, func(_ mqtt.Client, m mqtt.Message) { p.handleReport(m.Payload()) })
		if !t.WaitTimeout(8*time.Second) || t.Error() != nil {
			err := t.Error()
			if err == nil {
				err = errors.New("subscription timed out")
			}
			p.setError(fmt.Errorf("subscribe printer reports: %w", err))
			c.Disconnect(0)
			return
		}
		p.setConnected()
		if err := p.publishRaw(c, "device/"+serial+"/request", map[string]any{"pushing": map[string]any{"command": "pushall", "sequence_id": p.nextSequence(), "version": 1, "push_target": 1}}); err != nil {
			p.setError(err)
		}
	})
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
	return nil
}

func (p *printerClient) Disconnect() {
	p.mu.Lock()
	c := p.client
	p.client = nil
	p.publish = nil
	p.connected = nil
	p.snapshot.Connected = false
	p.snapshot.State = ""
	p.snapshot.manualStop, p.snapshot.confirmed, p.snapshot.cancelled = false, false, false
	p.snapshot.StateAt = time.Time{}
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
	return p.send(ctx, "print", map[string]any{"command": "gcode_line", "param": param}, true)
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
	allowActive := false
	if command == "pause" || command == "resume" || command == "stop" {
		p.mu.Lock()
		allowActive = p.motion || p.activeTask
		p.mu.Unlock()
	}

	payload := make(map[string]any, len(fields)+1)
	for k, v := range fields {
		payload[k] = v
	}
	payload["command"] = command
	return p.send(ctx, "print", payload, allowActive)
}

func (p *printerClient) RequestFreshState(ctx context.Context) error {
	p.mu.Lock()
	publish, serial, connected := p.publish, p.serial, p.connected
	p.mu.Unlock()
	if publish == nil || connected == nil || !connected() {
		return errors.New("printer disconnected")
	}
	payload, err := json.Marshal(map[string]any{
		"pushing": map[string]any{
			"command": "pushall", "sequence_id": p.nextSequence(), "version": 1, "push_target": 1,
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
			if snapshot.State == "FAILED" {
				if snapshot.manualStop {
					return errors.New("上次任务显示 FAILED。若为手动中断，请在设备面板确认打印头已停稳且机身无告警")
				}
				return fmt.Errorf("打印机状态 FAILED，无法确认安全停止（fail_reason=%s，print_error=%s），请在机身检查并清除告警", snapshot.failReason, snapshot.printError)
			}
			return fmt.Errorf("打印机未空闲（%s）", snapshot.State)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return errors.New("printer state is not freshly idle")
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
	if p.busy || p.motion || p.activeTask || !p.snapshot.fresh() || !p.snapshot.idle() {
		return errors.New("printer state is not freshly idle")
	}
	p.motion = true
	return nil
}

func (p *printerClient) EndMotion() {
	p.mu.Lock()
	p.motion = false
	p.mu.Unlock()
}
func (p *printerClient) BeginSDTask() {
	p.mu.Lock()
	p.activeTask = true
	p.mu.Unlock()
}

func (p *printerClient) EndSDTask() {
	p.mu.Lock()
	p.activeTask = false
	p.mu.Unlock()
}

func (p *printerClient) send(ctx context.Context, topic string, fields map[string]any, allowMotion bool) error {
	p.mu.Lock()
	freshIdle := p.snapshot.fresh() && p.snapshot.idle()
	activeTask := p.motion || p.activeTask
	if !freshIdle && !(allowMotion && activeTask && p.snapshot.Connected) {
		p.mu.Unlock()
		return errors.New("printer state is not freshly idle")
	}
	if p.busy {
		p.mu.Unlock()
		return errors.New("printer command already in flight")
	}
	if !allowMotion && activeTask {
		p.mu.Unlock()
		return errors.New("printer motion is active")
	}
	publish, connected, serial := p.publish, p.connected, p.serial
	if publish == nil || connected == nil || !connected() {
		p.mu.Unlock()
		return errors.New("printer disconnected")
	}
	p.busy = true
	p.sequence++
	seq := fmt.Sprint(p.sequence)
	ack := make(chan commandResult, 1)
	p.pending = ack
	p.mu.Unlock()
	waitCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	defer func() {
		p.mu.Lock()
		p.busy = false
		p.pending = nil
		p.mu.Unlock()
	}()

	fields["sequence_id"] = seq
	payload, err := json.Marshal(map[string]any{topic: fields})
	if err != nil {
		return err
	}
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
			State      string          `json:"gcode_state"`
			FailReason json.RawMessage `json:"fail_reason"`
			PrintError json.RawMessage `json:"print_error"`
			HMS        json.RawMessage `json:"hms"`
			SequenceID json.RawMessage `json:"sequence_id"`
			Result     json.RawMessage `json:"result"`
			Error      json.RawMessage `json:"error"`
		} `json:"print"`
	}
	if json.Unmarshal(data, &report) != nil {
		return
	}
	p.mu.Lock()
	changed := false
	if report.Print.State != "" {
		p.snapshot.State = strings.ToUpper(strings.TrimSpace(report.Print.State))
		p.snapshot.failReason = strings.Trim(string(report.Print.FailReason), `"`)
		p.snapshot.printError = strings.Trim(string(report.Print.PrintError), `"`)
		// 0x0300400C means task cancelled. Require an explicit clear
		// alarm list in the same report; never treat generic FAILED as idle.
		clear := p.snapshot.State == "FAILED" && strings.Join(strings.Fields(string(report.Print.HMS)), "") == "[]"
		p.snapshot.cancelled = clear && p.snapshot.failReason == "50348044" &&
			(p.snapshot.printError == "0" || p.snapshot.printError == "50348044")
		p.snapshot.manualStop = clear && p.snapshot.failReason == "" && p.snapshot.printError == "0"
		if !p.snapshot.manualStop {
			p.snapshot.confirmed = false
		}
		p.snapshot.reportNumber++
		p.snapshot.StateAt = time.Now()
		changed = true
	}
	if report.Print.State == "" && (p.snapshot.cancelled || p.snapshot.manualStop) &&
		(report.Print.HMS != nil && strings.Join(strings.Fields(string(report.Print.HMS)), "") != "[]" ||
			report.Print.PrintError != nil && strings.Trim(string(report.Print.PrintError), `"`) != p.snapshot.printError ||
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
			if presentFailure(report.Print.Error) || presentFailure(report.Print.Result) {
				ack = &commandResult{err: errors.New("printer rejected command")}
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

func (p *printerClient) nextSequence() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sequence++
	return fmt.Sprint(p.sequence)
}

func (p *printerClient) publishRaw(c mqtt.Client, topic string, body any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return publishWait(context.Background(), c, topic, payload)
}

func publishWait(ctx context.Context, c mqtt.Client, topic string, payload []byte) error {
	t := c.Publish(topic, 0, false, payload)
	done := make(chan struct{})
	go func() { t.Wait(); close(done) }()
	select {
	case <-done:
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
	p.snapshot.Connected = false
	p.snapshot.State = ""
	p.snapshot.manualStop, p.snapshot.confirmed, p.snapshot.cancelled = false, false, false
	p.snapshot.StateAt = time.Time{}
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
