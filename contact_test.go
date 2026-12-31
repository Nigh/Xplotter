package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func checkProbePacket(t *testing.T, code string, m levelMap, start point, z, up float64) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(code), "\n")
	if len(code) > 800 || len(lines) != 16 || strings.TrimSpace(lines[0]) != "G90" || strings.TrimSpace(lines[1]) != fmt.Sprintf("G1 Z%.3f F120", z) || strings.TrimSpace(lines[14]) != fmt.Sprintf("G0 Z%.3f F1200", up) || lines[15] != "M400" {
		t.Fatalf("unexpected packet: %q", code)
	}
	p := start
	for i, line := range lines[2:14] {
		fields := strings.Fields(line)
		if len(fields) != 3 && i != 0 || i == 0 && (len(fields) != 4 || fields[3] != "F4800") || fields[0] != "G1" {
			t.Fatalf("bad modal move %q", line)
		}
		v, err := strconv.ParseFloat(fields[1][1:], 64)
		if err != nil {
			t.Fatal(err)
		}
		prev := p
		switch fields[1][0] {
		case 'X':
			p.x = v
		case 'Y':
			p.y = v
		default:
			t.Fatal(line)
		}
		wantZ := z + (m.height(p) - m.height(start))
		if math.Abs(math.Hypot(p.x-prev.x, p.y-prev.y)-5.0/3) > .001 || fields[2] != fmt.Sprintf("Z%.3f", wantZ) {
			t.Fatalf("move %d from %v to %v: %s, want Z%.3f", i, prev, p, line, wantZ)
		}
		switch i {
		case 2:
			if p != (point{start.x + 5, start.y}) {
				t.Fatal(p)
			}
		case 5:
			if p != (point{start.x + 5, start.y + 5}) {
				t.Fatal(p)
			}
		case 8:
			if p != (point{start.x, start.y + 5}) {
				t.Fatal(p)
			}
		case 11:
			if p != start {
				t.Fatal("not closed", p)
			}
		}
	}
}

func TestPressureLabTrialAtAnyDrawingHeight(t *testing.T) {
	const trial = "下降一级并试画正方形"
	const confirm = "确认试画接触 Z"
	for _, tc := range []struct{ start, want float64 }{
		{90, 89.975}, {35.75, 35.725}, {4, 3.975}, {1.525, 1.5}, {.01, 0}, {0, 0},
	} {
		t.Run(fmt.Sprint(tc.start), func(t *testing.T) {
			var code string
			a, tt, click := contactTester(t, nil, func(packet string) error { code = packet; return nil })
			click("画笔管理")
			click("试画与扫描")
			click("确认已归零（不移动）")
			click("画纸已固定且画笔已安装")
			a.drawFeed.Set(4800)
			a.machineZ.Set(tc.start)
			tt.Frame()
			if _, ok := tt.AccessByRole(ui.RoleButton, confirm); ok {
				t.Fatal("contact offered before first square")
			}
			if b, ok := tt.AccessByRole(ui.RoleButton, trial); !ok || b.Disabled {
				t.Fatal("trial requires an unnecessary jog", a.contactProblem())
			}
			click(trial)
			checkProbePacket(t, code, levelMap{}, point{128, 128}, tc.want, tc.want+.5)
			if a.contactZ.Peek() != tc.want || a.machineZ.Peek() != tc.want+.5 {
				t.Fatal("lost square height after automatic lift", a.contactZ.Peek(), a.machineZ.Peek())
			}
			click("Z+ 远离纸面")
			if !tt.HasText(fmt.Sprintf("最近试画 Z %.3f mm", tc.want)) {
				t.Fatal("manual jog lost the square")
			}
			code = ""
			click(confirm)
			if a.labContact.Peek() != tc.want || code != "" {
				t.Fatalf("wrong contact or unexpected motion: %.3f %s", a.labContact.Peek(), code)
			}
		})
	}
}

func TestPressureLabJogBelowTravelLift(t *testing.T) {
	var packets []string
	a, tt, click := contactTester(t, nil, func(code string) error {
		packets = append(packets, strings.Join(strings.Fields(code), " "))
		return nil
	})
	click("画笔管理")
	click("试画与扫描")
	click("确认已归零（不移动）")
	click("画纸已固定且画笔已安装")
	a.machineZ.Set(4)
	a.jogStep.Set("1")
	tt.Frame()
	for _, want := range []float64{3, 2, 1} {
		click("Z− 靠近纸面")
		if a.machineZ.Peek() != want || a.errorText.Peek() != "" || packets[len(packets)-1] != fmt.Sprintf("G90 G1 Z%.3f F120 M400", want) {
			t.Fatal("manual approach blocked or too fast", packets, a.errorText.Peek())
		}
	}
	a.machineZ.Set(.1)
	tt.Frame()
	click("Z− 靠近纸面")
	if len(packets) != 3 || !strings.Contains(a.errorText.Peek(), "超出行程") {
		t.Fatal("negative target not rejected", packets, a.errorText.Peek())
	}
	a.jogStep.Set("0.1")
	tt.Frame()
	click("Z− 靠近纸面")
	if a.machineZ.Peek() != 0 || len(packets) != 4 {
		t.Fatal("could not reach Z 0", packets)
	}
	click("Z− 靠近纸面")
	if len(packets) != 4 || !strings.Contains(a.errorText.Peek(), "已到 Z 0") {
		t.Fatal("negative Z not rejected", packets, a.errorText.Peek())
	}
	a.machineZ.Set(12)
	a.jogStep.Set("10")
	tt.Frame()
	click("Z− 靠近纸面")
	if len(packets) != 4 || !strings.Contains(a.errorText.Peek(), "改用") {
		t.Fatal("large jump into contact area allowed", packets, a.errorText.Peek())
	}
}

func TestPressureLabRepeatedTrialAndJog(t *testing.T) {
	var code string
	a, tt, click := contactTester(t, nil, func(packet string) error { code = packet; return nil })
	click("画笔管理")
	click("试画与扫描")
	click("确认已归零（不移动）")
	click("画纸已固定且画笔已安装")
	a.machineX.Set(127)
	a.machineZ.Set(4)
	tt.Frame()
	if a.contactProblem() == "" {
		t.Fatal("trial allowed away from start")
	}
	click("抬笔并定位到试画起点")
	click("下降一级并试画正方形")
	click("下降一级并试画正方形")
	if a.contactZ.Peek() != 4.45 || a.machineZ.Peek() != 4.95 {
		t.Fatal("second descent started from automatic lift", code)
	}
	a.jogStep.Set("1")
	click("Z+ 远离纸面")
	click("下降一级并试画正方形")
	if a.contactZ.Peek() != 5.925 {
		t.Fatal("trial ignored manual jog", code)
	}
	a.machineX.Set(130)
	tt.Frame()
	a.confirmLabContact()
	if a.labContact.Peek() >= 0 {
		t.Fatal("confirmed a square away from the trial point")
	}
	a.machineX.Set(128)
	a.labX.Set(140)
	tt.Frame()
	a.confirmLabContact()
	if a.labContact.Peek() >= 0 || tt.HasText("确认试画接触 Z") {
		t.Fatal("different point reused square")
	}
}

func TestContactManualJogKeepsLastSquare(t *testing.T) {
	var packets int
	a, tt, click := contactTester(t, nil, func(string) error { packets++; return nil })
	click("换纸调高")
	click("确认已归零（不移动）")
	click("画纸已固定且画笔已安装")
	a.machineZ.Set(1.525)
	a.jogStep.Set("1")
	tt.Frame()
	click("下降一级并试画正方形")
	click("Z+ 远离纸面")
	if !a.canConfirmProbe() || a.contactZ.Peek() != 1.5 || a.contactTarget() != 2.975 {
		t.Fatal("jog must only change the next descent", a.contactZ.Peek(), a.contactTarget())
	}
	click("下降一级并试画正方形")
	click("Z− 靠近纸面")
	click("确认接触并应用")
	if a.centerContactZ.Peek() != 2.975 || packets != 4 {
		t.Fatal("confirmation did not use the latest successful square", a.centerContactZ.Peek(), packets)
	}
}

func TestContactRowChangeRequiresNewSquare(t *testing.T) {
	d := newColorDevice(t)
	for _, field := range []*ui.Signal[float64]{d.probeX, d.probeY, d.probeGap} {
		d.reviewContact()
		d.tt.Frame()
		field.Set(field.Peek() + 1)
		d.tt.Frame()
		d.backToDrawing()
		d.tt.Frame()
		if d.drawingUnavailableReason() == "" || d.packets.Len() != 0 {
			t.Fatal("changed row reused a confirmed square or sent motion")
		}
		d.acceptFirst(t)
	}
}

func TestContactSingleProbe(t *testing.T) {
	m := contactTestMap()
	base := 1.2
	saved := savedCalibration{Level: m, DepthKind: brush, Depths: depthSelection{Count: 2, Ticks: [4]int{20, 5}}, CenterContactZ: &base}
	var packets []string
	fail := false
	a, tt, click := contactTester(t, &saved, func(code string) error {
		packets = append(packets, code)
		if fail {
			return errors.New("lost connection")
		}
		return nil
	})
	click("换纸调高")
	a.moveContact(false)
	if a.busy.Get() || a.contactReady() == "" {
		t.Fatal("unhomed positioning")
	}
	click("确认已归零（不移动）")
	click("画纸已固定且画笔已安装")
	p := point{176, 128}
	a.probeX.Set(p.x)
	a.machineX.Set(175)
	a.machineZ.Set(1.8)
	a.liftOffset.Set(.3)
	a.drawFeed.Set(4800)
	five := contactSeries{Count: 5, Z: [5]float64{1.1, 1.2, 1.3, 1.4, 1.5}}
	a.contacts.Set(five)
	tt.Frame()
	a.moveContact(true)
	if a.busy.Get() || a.contactProblem() == "" {
		t.Fatal("drawing away from corner")
	}
	click("抬笔并定位到试画起点")
	if len(packets) != 1 || strings.Join(strings.Fields(packets[0]), " ") != "G90 G0 Z2.100 F1200 G0 X176.000 Y128.000 F3000 M400" || a.contactProblem() != "" {
		t.Fatal("positioning", packets)
	}
	a.machineZ.Set(2.45)
	a.jogStep.Set("1")
	tt.Frame()
	click("Z− 靠近纸面")
	if len(packets) != 2 || strings.Join(strings.Fields(packets[1]), " ") != "G90 G1 Z1.450 F120 M400" {
		t.Fatal("1 mm approach must use slow feed", packets, a.errorText.Peek())
	}
	if a.machineZ.Get() != 1.45 || !tt.HasText("下一次试画 Z 1.425 mm") {
		t.Fatal("approach", a.machineZ.Get(), a.contactProblem())
	}
	a.xyClear.Set(true)
	a.penHeightsConfirmed.Set(true)
	for i, z := range []float64{1.425, 1.400} {
		packets = nil
		click("下降一级并试画正方形")
		up := []float64{1.804, 1.779}[i]
		if len(packets) != 1 || a.contactZ.Get() != z || a.machineZ.Get() != up || !a.atContactStart() || a.centerContactZ.Get() != base || a.penHeightsConfirmed.Get() || a.xyClear.Get() {
			t.Fatalf("trial %d: %d packets, Z %g %s", i, len(packets), a.contactZ.Get(), a.errorText.Get())
		}
		checkProbePacket(t, packets[0], m, p, z, up)
		if i == 0 {
			a.probeStep.Set(.05)
			if a.contactTarget() != 1.375 {
				t.Fatal("step change reused lift")
			}
			a.probeStep.Set(.025)
		}
	}
	trial, hasTrial := tt.AccessByRole(ui.RoleButton, "下降一级并试画正方形")
	confirm, hasConfirm := tt.AccessByRole(ui.RoleButton, "确认接触并应用")
	if !hasTrial || !hasConfirm || confirm.Bounds.Y <= trial.Bounds.Y {
		t.Fatal("probe confirmation must follow the square trial")
	}
	if !tt.HasText("推算中心接触 Z 1.350 mm") || !tt.HasText("应用后最重档 Z 1.250 mm") {
		t.Fatal("missing probe result", tt.Texts())
	}
	click("确认接触并应用")
	if len(packets) != 1 || math.Abs(a.centerContactZ.Get()-1.35) > 1e-10 || math.Abs(a.penDownZ.Get()-1.25) > 1e-10 || a.contacts.Get() != five || a.contactZ.Get() >= 0 || a.level.Get() != m {
		t.Fatal("wrong contact application", a.centerContactZ.Get(), a.penDownZ.Get(), a.contacts.Get())
	}
	got, err := loadCalibration()
	if err != nil || got.CenterContactZ == nil || *got.CenterContactZ != a.centerContactZ.Get() || got.Level != m {
		t.Fatal("lost confirmation", got, err)
	}
	base = a.centerContactZ.Get()
	a.contactZ.Set(1.3)
	tt.Frame()
	click("取消试画")
	a.confirmProbe()
	if a.contactZ.Get() >= 0 || a.centerContactZ.Get() != base {
		t.Fatal("confirmed canceled probe")
	}
	a.contactZ.Set(1.3)
	a.probeX.Set(177)
	tt.Frame()
	a.confirmProbe()
	if a.contactZ.Get() >= 0 || a.centerContactZ.Get() != base {
		t.Fatal("confirmed moved probe")
	}
	a.probeX.Set(176)
	a.machineZ.Set(1.45)
	tt.Frame()
	a.busy.Set(true)
	a.moveContact(true)
	a.busy.Set(false)
	if len(packets) != 1 || a.contactZ.Get() >= 0 {
		t.Fatal("busy probe")
	}
	a.moveContact(true)
	a.probeX.Set(177)
	tt.Frame()
	a.probeX.Set(176)
	drainDeviceTask(t, a, tt)
	if len(packets) != 2 || a.contactZ.Get() >= 0 {
		t.Fatal("stale callback resurrected probe")
	}
	a.machineZ.Set(1.45)
	fail = true
	tt.Frame()
	click("下降一级并试画正方形")
	if len(packets) != 3 || a.homed.Get() || !a.uncertain.Get() || a.contactZ.Get() >= 0 {
		t.Fatal("failed probe retained position or retried")
	}
}

func TestPenContactReview(t *testing.T) {
	m := contactTestMap()
	base := 1.2
	saved := savedCalibration{
		Level: m, CenterContactZ: &base, DepthKind: gel,
		Depths:      depthSelection{Count: 1, Ticks: [4]int{20}},
		OtherDepths: depthSelection{Count: 2, Ticks: [4]int{20, 5}},
	}
	var packets []string
	a, tt, click := contactTester(t, &saved, func(code string) error {
		packets = append(packets, code)
		return nil
	})
	a.penHeightsConfirmed.Set(true)
	a.switchPen(brush)
	tt.Frame()
	if a.penKind.Peek() != brush || a.penHeightsConfirmed.Peek() || a.level.Peek() != m || a.appliedDepths.Peek() != saved.OtherDepths {
		t.Fatal("switch lost shared map, selected wrong pressure or retained confirmation")
	}
	// Skip review, then open it explicitly. Neither operation may move the head.
	click("图像处理")
	click("画纸管理")
	click("换纸调高")
	click("确认已归零（不移动）")
	click("画纸已固定且画笔已安装")
	a.probeX.Set(176)
	a.machineX.Set(176)
	a.machineZ.Set(1.425)
	tt.Frame()
	if len(packets) != 0 || a.centerContactZ.Peek() != base || a.contactProblem() != "" {
		t.Fatalf("unexpected motion or blocked trial: %v %s", packets, a.contactProblem())
	}
	click("下降一级并试画正方形")
	click("取消试画")
	if a.centerContactZ.Peek() != base || a.contactZ.Peek() >= 0 || len(packets) != 1 {
		t.Fatal("canceled review changed contact or moved head")
	}
	a.machineZ.Set(1.425)
	tt.Frame()
	click("下降一级并试画正方形")
	if a.contactZ.Peek() != 1.4 || math.Abs(a.probeBase()-1.35) > 1e-9 {
		t.Fatalf("trial %.3f center %.3f", a.contactZ.Peek(), a.probeBase())
	}
	a.penHeightsConfirmed.Set(true)
	click("确认接触并应用")
	if len(packets) != 2 || a.penHeightsConfirmed.Peek() || math.Abs(a.penDownZ.Peek()-1.25) > 1e-9 || math.Abs(a.extraZ[0].Peek()-1.325) > 1e-9 {
		t.Fatalf("review changed motion or derived wrong levels: %+v", a.settingsSnapshot())
	}
	a.switchPen(gel)
	tt.Frame()
	if a.penKind.Peek() != gel || a.appliedDepths.Peek() != saved.Depths || math.Abs(a.penDownZ.Peek()-1.25) > 1e-9 || len(packets) != 2 {
		t.Fatal("shared contact or gel depth lost across switch")
	}
}

func TestContactEstimatedProbe(t *testing.T) {
	m := levelMap{X: 5, Y: 5, W: 246, H: 246}
	for i := range m.Counts {
		m.Counts[i] = 5 + 2*(i%5)
	}
	base, ok := inferredPenDownZ(m, 2.1)
	if !ok {
		t.Fatal("invalid estimate")
	}
	saved := savedCalibration{Level: m, Depths: depthSelection{Count: 1}, CenterContactZ: &base, Estimated: true, RelativeOnly: true}
	var packets int
	a, tt, click := contactTester(t, &saved, func(string) error { packets++; return nil })
	click("换纸调高")
	if a.contactDraft.Get() != base || !tt.HasText("落笔 Z 由旧抬笔高度估算") {
		t.Fatal("rounded or unlabeled estimate", a.contactDraft.Get())
	}
	click("确认已归零（不移动）")
	click("画纸已固定且画笔已安装")
	a.drawFeed.Set(4800)
	a.machineZ.Set(1.525)
	a.probeX.Set(129)
	tt.Frame()
	a.jog("Z", -.1)
	if a.busy.Get() {
		t.Fatal("fine approach below limit away from probe")
	}
	a.machineX.Set(129)
	tt.Frame()
	click("下降一级并试画正方形")
	if !a.estimatedContact.Get() || a.contactZ.Get() != 1.5 {
		t.Fatal("trial changed estimate", a.errorText.Get())
	}
	click("确认接触并应用")
	want := 1.5 - m.correction(point{129, 128})
	if a.centerContactZ.Get() != want || a.estimatedContact.Get() || !a.relativeOnly.Get() || packets != 1 || tt.HasText("落笔 Z 由旧抬笔高度估算") {
		t.Fatal("confirmed probe lost precision or kept estimate", a.centerContactZ.Get())
	}
	a.liftOffset.Set(.1)
	tt.Frame()
	click("应用中心接触 Z")
	if a.centerContactZ.Get() != want || a.penUpZ.Get() != liftAbove(want+m.peakCorrection(), .1) || packets != 1 {
		t.Fatal("reapplying displayed value lost precision or clearance")
	}
	a.contactZ.Set(.01)
	if a.canConfirmProbe() {
		t.Fatal("unsafe extrapolated base accepted")
	}
	a.contactZ.Set(1.5)
	click("图像处理")
	click("画纸管理")
	if a.contactZ.Get() >= 0 || a.canConfirmProbe() {
		t.Fatal("probe survived page change")
	}
}

func TestContactProbeSafety(t *testing.T) {
	m := contactTestMap()
	b, _ := plotBounds(defaultPlotConfig())
	box, _ := probeRectangle(point{176, 128}, b)
	for _, tc := range []struct{ z, up, feed float64 }{
		{1.4, 1.5, 1200}, {1.4, 2, 59}, {1.4, 2, maxDrawFeed + 1}, {1.4, 2, math.NaN()}, {math.NaN(), 2, 1200}, {1.4, math.Inf(1), 1200}, {-.001, 2, 1200}, {90, 91, 1200},
	} {
		if code, _, err := probeGCode(m, box, tc.z, tc.up, tc.feed); err == nil || code != "" {
			t.Fatalf("unsafe probe %+v", tc)
		}
	}
	code, mm, err := probeGCode(m, box, 1.4, 2.1, 60)
	if err != nil || mm <= 20 || mm > 20.001 || code == "" {
		t.Fatal("XYZ length", mm, err)
	}
	box, _ = probeRectangle(point{251, 251}, b)
	if code, _, err := probeGCode(m, box, 0, 2.1, 60); err == nil || code != "" {
		t.Fatal("negative endpoint accepted")
	}
	for i := range m.Counts {
		m.Counts[i] = 9
	}
	if code, _, err := probeGCode(m, box, 1.000500000001, 1.100499999999, 1200); err == nil || code != "" {
		t.Fatal("rounded commands leave only 0.099 mm clearance")
	}
	saved := savedCalibration{Level: m, RelativeOnly: true}
	var packets []string
	a, tt, click := contactTester(t, &saved, func(code string) error { packets = append(packets, code); return nil })
	click("换纸调高")
	if btn, ok := tt.AccessByRole(ui.RoleButton, "应用中心接触 Z"); !ok || !btn.Disabled {
		t.Fatal("unset draft treated as zero")
	}
	click("确认已归零（不移动）")
	click("画纸已固定且画笔已安装")
	a.liftOffset.Set(.1)
	a.drawFeed.Set(4800)
	a.machineZ.Set(5)
	a.jog("Z", -1)
	drainDeviceTask(t, a, tt)
	if len(packets) != 1 || a.machineZ.Get() != 4 {
		t.Fatal("coarse approach to lift blocked")
	}
	a.jog("Z", -1)
	drainDeviceTask(t, a, tt)
	if len(packets) != 2 || a.machineZ.Get() != 3 || !strings.Contains(packets[1], "G1 Z3.000 F120 ") {
		t.Fatal("1 mm approach below travel lift", packets)
	}
	a.machineZ.Set(12)
	a.jog("Z", -10)
	if a.busy.Get() || !strings.Contains(a.errorText.Get(), "1 mm") {
		t.Fatal("10 mm jump crossed travel lift")
	}
	a.machineZ.Set(.075)
	a.jog("Z", -.05)
	drainDeviceTask(t, a, tt)
	if a.machineZ.Get() != .025 {
		t.Fatal("fine approach blocked")
	}
	a.jog("Z", -.05)
	if a.busy.Get() {
		t.Fatal("negative jog accepted")
	}
	a.probeStep.Set(.004)
	a.moveContact(true)
	if a.busy.Get() {
		t.Fatal("step too small")
	}
	a.probeStep.Set(.1)
	if a.contactProblem() == "" {
		t.Fatal("negative target accepted")
	}
	a.probeStep.Set(.025)
	tt.Frame()
	click("下降一级并试画正方形")
	if a.contactZ.Get() != 0 || a.machineZ.Get() != .1 || a.contactProblem() == "" || !a.canConfirmProbe() {
		t.Fatal("zero result not confirmable", a.errorText.Get())
	}
	a.moveContact(true)
	click("确认接触并应用")
	if a.centerContactZ.Get() != 0 || a.appliedDepths.Get() != (depthSelection{Count: 1}) || a.depths.Get() != a.appliedDepths.Get() || len(packets) != 4 || !a.relativeOnly.Get() {
		t.Fatal("failed relative recovery", a.centerContactZ.Get(), a.appliedDepths.Get(), len(packets))
	}
	a.contactZ.Set(.1)
	a.applyPrinterSnapshot(printerSnapshot{})
	tt.Frame()
	a.moveContact(false)
	if a.canConfirmProbe() || a.contactZ.Get() >= 0 || a.busy.Get() {
		t.Fatal("disconnected probe")
	}
}

func TestContactProbeRectangle(t *testing.T) {
	b, _ := plotBounds(defaultPlotConfig())
	for _, tc := range []struct{ p, opposite point }{
		{point{5, 5}, point{10, 10}}, {point{251, 5}, point{246, 10}},
		{point{5, 251}, point{10, 246}}, {point{251, 251}, point{246, 246}},
		{point{246, 246}, point{251, 251}}, {point{247, 100}, point{242, 105}},
	} {
		p, q := tc.p, tc.opposite
		box, err := probeRectangle(p, b)
		if err != nil || box != ([5]point{p, {q.x, p.y}, q, {p.x, q.y}, p}) {
			t.Fatalf("at %v: %v %v", p, box, err)
		}
	}
	for _, bounds := range []rect{{5, 5, 9, 10}, {5, 5, 10, 9}, {6, 5, 251, 251}} {
		if _, err := probeRectangle(point{5, 5}, bounds); err == nil {
			t.Fatalf("clipped rectangle in %v", bounds)
		}
	}
}

func contactTester(t *testing.T, saved *savedCalibration, publish func(string) error) (*appState, *ui.Tester, func(string)) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	if saved != nil {
		if err := saveCalibration(*saved); err != nil {
			t.Fatal(err)
		}
	}
	var a *appState
	tt := ui.NewTester(func() {
		a = newAppState(ui.Current())
		a.printer = newPrinterClient(nil)
		a.printer.snapshot = printerSnapshot{Connected: true, State: "IDLE", StateAt: time.Now()}
		a.printer.connected = func() bool { return true }
		a.applyPrinterSnapshot(a.printer.snapshot)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
			settingsPanel(a)
			devicePanel(a)
		})
	}, 720, 2400)
	t.Cleanup(tt.Close)
	t.Cleanup(a.closeLife)
	a.printer.publish = func(_ context.Context, _ string, body []byte) error {
		var msg struct{ Print map[string]string }
		if err := json.Unmarshal(body, &msg); err != nil {
			return err
		}
		if msg.Print == nil {
			a.printer.handleReport([]byte(`{"print":{"gcode_state":"IDLE"}}`))
			return nil
		}
		if err := publish(msg.Print["param"]); err != nil {
			return err
		}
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
	click("画纸管理")
	return a, tt, click
}

func TestContactRectangle(t *testing.T) {
	var commands []string
	fail := false
	a, tt, click := contactTester(t, nil, func(code string) error {
		if fail {
			return errors.New("lost connection")
		}
		commands = append(commands, strings.Join(strings.Fields(code), " "))
		return nil
	})
	if a.contactReady() == "" {
		t.Fatal("unhomed move enabled")
	}
	click("确认已归零（不移动）")
	click("画纸已固定且画笔已安装")
	a.machineZ.Set(1.2)
	a.drawFeed.Set(4800)
	a.levelBox.Set(levelMap{X: 110, Y: 100, W: 67.99, H: 70})
	tt.Frame()
	a.moveContact(false)
	if a.busy.Peek() || !tt.HasText("加宽至至少 68 mm") {
		t.Fatal("narrow frame did not block overlapping trials")
	}
	a.levelBox.Set(levelMap{X: 110, Y: 100, W: 68, H: 70})
	tt.Frame()
	if a.contactReady() != "" || a.contactProblem() == "" {
		t.Fatal("draw enabled away from start")
	}
	var confirmed contactSeries
	for i, p := range []point{{119, 160.5}, {164, 160.5}, {164, 104.5}, {119, 104.5}, {149, 132.5}} {
		if got := contactCorner(a.levelFrame(), i); got != p {
			t.Fatalf("point %d: got %v, want %v", i, got, p)
		}
		click("抬笔并定位到试画起点")
		want := fmt.Sprintf("G90 G0 Z4.000 F1200 G0 X%.3f Y%.3f F3000 M400", p.x, p.y)
		if len(commands) != 1 || commands[0] != want || a.contactProblem() == "" {
			t.Fatalf("unsafe approach %v %s", commands, a.errorText.Peek())
		}
		commands = nil
		if i == 0 {
			a.jogStep.Set("1")
			click("Z− 靠近纸面")
			if len(commands) != 1 || commands[0] != "G90 G1 Z3.000 F120 M400" {
				t.Fatal("five-point approach", commands)
			}
			commands = nil
			a.machineZ.Set(1.8)
			a.jogStep.Set("0.1")
			for range 6 {
				click("Z− 靠近纸面")
			}
			if len(commands) != 6 || a.machineZ.Peek() != 1.2 {
				t.Fatalf("fine approach: %v, Z %v", commands, a.machineZ.Peek())
			}
			commands = nil
		} else {
			a.machineZ.Set(1.2 + float64(i)*.025)
			tt.Frame()
		}
		trials := 1
		if i == 0 {
			trials = 2
		}
		for trial := range trials {
			click("下降 0.1 mm 并试画正方形")
			z := float64(1100+i*25-trial*100) / 1000
			want = fmt.Sprintf("G90 G1 Z%.3f F120 G1 X%.3f F2500 G1 Y%.3f G1 X%.3f G1 Y%.3f G0 Z%.3f F1200 M400", z, p.x+5, p.y+5, p.x, p.y, z+.5)
			if len(commands) != 1 || commands[0] != want || math.Abs(a.machineZ.Peek()-z-.5) > 1e-9 || a.contactZ.Peek() != z {
				t.Fatalf("point %d trial %d: %v %v %s", i, trial, commands, a.contactZ.Peek(), a.errorText.Peek())
			}
			commands = nil
			confirmed.Z[i] = z
		}
		click("确认正方形完整")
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
	a.machineX.Set(119)
	a.machineY.Set(160.5)
	a.contactZ.Set(.05)
	tt.Frame()
	if a.contactProblem() == "" {
		t.Fatal("negative Z accepted")
	}
	a.contacts.Set(contactSeries{Count: 1, Z: [5]float64{1}})
	a.levelBox.Set(levelMap{X: 109, Y: 100, W: 68, H: 70})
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
