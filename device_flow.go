package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"

	"github.com/egoist/mygo/ui"
)

type colorRun struct {
	jobs   []plotJob
	index  int
	direct bool
	name   string
	kind   penKind
}

// Device transitions and command admission run on the UI thread. Only the
// active worker owns a command; its completion drains a pending stop first.
type deviceFlow struct {
	colorRun                              *colorRun
	waitingForPen, penChangeConfirmed     *ui.Signal[bool]
	uploadProject                         func(context.Context, string, string, string, []byte, *tls.Config) error
	sdUploading                           *ui.Signal[bool]
	lastReport                            uint64
	sdAcknowledged, sdFinished, sdUnknown bool
	stopRequested, uncertain              *ui.Signal[bool]
	stopQueued, directIssued              bool
	sdBaseline                            printerSnapshot
	sdObserved                            bool
	outlineBounds                         *ui.Signal[[5]point]
}

func (a *appState) initDeviceFlow() {
	a.waitingForPen = ui.NewSignal(false)
	a.penChangeConfirmed = ui.NewSignal(false)
	a.sdUploading = ui.NewSignal(false)
	a.uploadProject = uploadProject
	a.stopRequested = ui.NewSignal(false)
	a.uncertain = ui.NewSignal(false)
	a.outlineBounds = ui.NewSignal([5]point{})
	ui.WatchFunc(a.preview.Get, func(preview, _ plotPreview) {
		bounds, _ := outlineRectangle(preview.Paths)
		a.outlineBounds.Set(bounds)
	}, nil)
	ui.Watch(a.clearBed.Get, func(clear, _ bool) {
		if clear {
			a.surfaceReady.Set(false)
			a.xyClear.Set(false)
		}
	})
	ui.Watch(a.surfaceReady.Get, func(ready, previous bool) {
		if ready {
			a.clearBed.Set(false)
		}
		if ready != previous {
			a.xyClear.Set(false)
			a.penHeightsConfirmed.Set(false)
		}
	})
	ui.Watch(a.pressureSettings, func(values, previous pressureProfile) {
		if values != previous {
			a.penHeightsConfirmed.Set(false)
		}
	})
	ui.Watch(func() [2]float64 { return [2]float64{a.penDownZ.Get(), a.penUpZ.Get()} },
		func(values, previous [2]float64) {
			if values != previous {
				a.penHeightsConfirmed.Set(false)
			}
		})
}

func (a *appState) forgetPosition() {
	a.homed.Set(false)
	a.awaitingHome.Set(false)
	a.clearBed.Set(false)
	a.surfaceReady.Set(false)
	a.xyClear.Set(false)
	a.penHeightsConfirmed.Set(false)
}

func (a *appState) applyPrinterSnapshot(snapshot printerSnapshot) {
	if snapshot.Connected && snapshot.reportNumber < a.lastReport {
		return
	}
	newReport := snapshot.reportNumber > a.lastReport
	a.lastReport = max(a.lastReport, snapshot.reportNumber)
	a.connected.Set(snapshot.Connected)
	previousState := a.deviceState.Peek()
	a.deviceState.Set(snapshot.State)
	a.needsStopConfirmation.Set(snapshot.Connected && snapshot.manualStop && !snapshot.confirmed)
	a.deviceError.Set(snapshot.LastError)
	if a.waitingForPen.Peek() && !snapshot.readyForPen() {
		a.cancelPenChange("设备状态已变化，已取消剩余颜色，请检查机身")
	}
	if !snapshot.Connected {
		a.colorRun = nil
		if a.sdUploading.Peek() {
			// The start command may already be in flight before its UI post.
			a.taskCancel()
			a.uncertain.Set(true)
			a.status.Set("设备已断开，启动状态未知，请检查机身")
		}
		a.forgetPosition()
		a.machineX.Set(0)
		a.machineY.Set(0)
		a.machineZ.Set(0)
		if a.sdActive.Peek() || a.directActive.Peek() || a.outlineActive.Peek() {
			a.uncertain.Set(true)
			a.status.Set("设备已断开，任务可能仍在继续，请检查机身")
			if a.taskCancel != nil {
				a.taskCancel()
			}
		}
		a.sdActive.Set(false)
		a.progress.Set("")
		a.stopRequested.Set(false)
		a.stopQueued = false
		return
	}
	if !a.sdActive.Peek() {
		if !snapshot.idle() && snapshot.State != "" && !a.busy.Peek() && a.homed.Peek() {
			a.forgetPosition()
			a.status.Set("设备不再空闲，已取消位置确认")
		}
		return
	}
	if !newReport || snapshot.reportNumber <= a.sdBaseline.reportNumber || a.sdUnknown && !a.stopRequested.Peek() {
		return
	}
	// A repeated FINISH or FAILED from the previous job is not proof that
	// the new job ran. An unchanged idle report is not a stop confirmation.
	switch snapshot.State {
	case "PREPARE", "RUNNING", "PAUSE":
		if (!a.sdObserved || previousState != snapshot.State) && !a.stopRequested.Peek() && !a.uncertain.Peek() {
			a.status.Set(a.colorStatus("SD 卡任务：" + snapshot.State))
		}
		a.sdObserved = true
		a.sdFinished = false
		return
	case "FINISH", "FAILED", "IDLE":
		if a.colorRun != nil && snapshot.State == "FINISH" && snapshot.readyForPen() && !a.stopRequested.Peek() {
			a.sdFinished = true
			a.completeSDColor()
			return
		}
		if !a.sdObserved && snapshot.idle() && (snapshot.State == "IDLE" || snapshot.State == a.sdBaseline.State && a.colorRun == nil) {
			return
		}
	default:
		return
	}
	stopping := a.stopRequested.Peek()
	a.colorRun = nil
	a.endSDTask()
	if snapshot.State == "FINISH" && snapshot.readyForPen() && !stopping && a.homed.Peek() {
		a.recordHomePosition()
		a.status.Set("SD 任务完成，预计已返回 X/Y 128、Z 90")
		return
	}
	a.forgetPosition()
	if !snapshot.idle() {
		a.status.Set("SD 任务失败，请检查机身告警和打印头位置")
	} else {
		a.status.Set("设备已报告任务结束，需重新确认位置")
	}
}

// Both callbacks enter here. Neither the command ACK nor a repeated
// FINISH from a previous file proves that this batch ran.
func (a *appState) completeSDColor() {
	if !a.sdFinished {
		return
	}
	if !a.sdObserved {
		a.status.Set(a.colorStatus("未确认本色完成，请检查机身"))
		return
	}
	if !a.sdAcknowledged || a.stopRequested.Peek() {
		return
	}
	a.endSDTask()
	if a.waitForPen() {
		return
	}
	a.recordHomePosition()
	a.status.Set("SD 任务完成，预计已返回 X/Y 128、Z 90")
}

func (a *appState) endSDTask() {
	a.printer.EndSDTask()
	a.sdActive.Set(false)
	a.progress.Set("")
	a.stopQueued = false
	a.stopRequested.Set(false)
	a.uncertain.Set(false)
}

func (a *appState) beginSDStart(before printerSnapshot) {
	a.sdBaseline = before
	a.lastReport = max(a.lastReport, before.reportNumber)
	a.sdObserved, a.sdAcknowledged, a.sdFinished, a.sdUnknown = false, false, false, false
	a.sdUploading.Set(false)
	a.sdActive.Set(true)
	a.status.Set(a.colorStatus("正在等待 SD 卡启动指令回执…"))
}

func (a *appState) finishSDStart(err error) {
	if !a.sdActive.Peek() {
		return // A terminal report or disconnect arrived before the acknowledgement.
	}
	if err == nil {
		a.sdAcknowledged = true
		if !a.stopRequested.Peek() && !a.sdObserved {
			a.status.Set(a.colorStatus("SD 启动指令已确认，等待设备报告进度"))
		}
		if a.colorRun != nil {
			a.completeSDColor()
		}
		return
	}
	a.sdUnknown = a.colorRun != nil && errors.Is(err, errSDStartUnknown)
	a.colorRun = nil
	if errors.Is(err, errSDStartUnknown) {
		a.forgetPosition()
		a.uncertain.Set(true)
		a.status.Set("SD 启动状态未知，禁止移动，请检查机身")
	} else {
		a.endSDTask()
		if errors.Is(err, context.Canceled) {
			a.status.Set("已取消上传，SD 任务未启动")
			return
		}
		a.status.Set("文件已上传，SD 任务未启动")
	}
	a.errorText.Set(err.Error())
}

func (a *appState) sdControlDisabled() bool {
	if a.busy.Get() || a.stopRequested.Get() || a.uncertain.Get() || a.waitingForPen.Get() {
		return true
	}
	if a.colorRun != nil {
		state := a.deviceState.Get()
		return !a.sdObserved || state != "PREPARE" && state != "RUNNING" && state != "PAUSE"
	}
	return false
}

func (a *appState) motionBlockedReason() string {
	if a.waitingForPen.Get() {
		return "正在等待换笔，请确认换笔或取消剩余颜色"
	}
	if !a.connected.Get() {
		return "请先连接打印机"
	}
	if a.uncertain.Get() {
		return "设备状态未知，请在机身确认停止并刷新状态"
	}
	if a.stopRequested.Get() {
		return "正在请求停止，请等待设备确认"
	}
	if a.sdActive.Get() {
		return "SD 任务运行中"
	}
	if a.busy.Get() {
		return "请等待当前操作结束"
	}
	state := a.deviceState.Get()
	if a.needsStopConfirmation.Get() {
		return "请先确认手动停止"
	}
	snapshot := a.printer.Snapshot()
	if !snapshot.Connected || state == "" {
		return "等待设备报告状态"
	}
	if !snapshot.idle() && (snapshot.fresh() || state != "RUNNING" && state != "PAUSE" && state != "PREPARE") {
		return "打印机未就绪：" + state
	}
	return ""
}

func (a *appState) pathsUnavailableReason() string {
	if a.adjustingContact() {
		return "单点试画请使用换纸调高面板"
	}
	if msg := a.calibrationBlocker(); msg != "" {
		return msg
	}
	if a.scanning != nil && a.scanning.Get() && a.calibrationMode.Get() == drawLadder && a.contacts.Get().Count > 0 && a.contacts.Get().Count < 5 {
		return "请完成五点试画或重置后使用手动范围"
	}
	if a.scanning != nil && a.scanning.Get() && a.calibrationMode.Get() == readLadder {
		return "录入中，请选择绘制图样或验证笔压"
	}
	if a.previewBusy.Get() {
		return "正在计算路径"
	}
	if reason := a.previewError.Get(); reason != "" {
		return reason
	}
	preview := a.preview.Get()
	if len(preview.Paths) == 0 {
		return "没有可绘制的路径，请导入图片或调整参数"
	}
	if preview.OutSegments > 0 && !a.clipApproved.Get() {
		return "存在越界路径，请先勾选允许裁切"
	}
	return ""
}

func (a *appState) plotUnavailableReason() string {
	if reason := a.pathsUnavailableReason(); reason != "" {
		return reason
	}
	preview := a.preview.Get()
	cfg := preview.Config
	cfg.PenUpZ = a.penUpZ.Get()
	if a.scanning == nil || !a.scanning.Get() {
		cfg.PenDownZ = a.penDownZ.Get()
		a.applyPressure(&cfg)
	}
	if err := validateDrawingHeights(cfg); err != nil {
		return err.Error()
	}
	if err := validatePathZ(cfg, preview.PathZ, len(preview.Paths)); err != nil {
		return err.Error()
	}
	return ""
}

func (a *appState) outlineUnavailableReason() string {
	if reason := a.drawingConfiguredReason(); reason != "" {
		return reason
	}
	if reason := a.pathsUnavailableReason(); reason != "" {
		return reason
	}
	if a.outlineBounds.Get() == ([5]point{}) {
		return "笔迹无法围成巡检边框"
	}
	if _, err := outlineClearance(a.machineZ.Get(), a.penUpZ.Get(), a.preview.Get().Config.BedSize); err != nil {
		return "巡检需要抬笔 Z 上方至少 10 mm 净空"
	}
	return ""
}

func (a *appState) refreshDevice() {
	if a.busy.Peek() || a.waitingForPen.Peek() || !a.connected.Peek() || a.needsStopConfirmation.Peek() {
		return
	}
	if a.sdActive.Peek() && a.colorRun != nil {
		if !a.uncertain.Peek() && !a.printer.Snapshot().idle() {
			return
		}
		// Manual review abandons the run before pushall can post a FINISH.
		a.colorRun = nil
		a.forgetPosition()
	}
	a.runAsync("正在复核设备状态…", func(ctx context.Context) error {
		if err := a.printer.refreshIdle(ctx); err != nil {
			a.ctx.Post(func() {
				if a.sdActive.Peek() {
					// A failed operator check permits another explicit stop, not a retry loop.
					a.stopRequested.Set(false)
				}
			})
			return err
		}
		a.ctx.Post(func() {
			if snapshot := a.printer.Snapshot(); snapshot.fresh() && snapshot.idle() {
				a.endSDTask()
				a.status.Set("已确认设备空闲，移动前仍将重新检查状态")
			} else {
				a.status.Set("设备状态已变化，请再次检查机身")
			}
		})
		return nil
	})
}

func (a *appState) stopPlot() {
	if a.waitingForPen.Peek() {
		a.cancelPenChange("已取消剩余颜色，需重新确认位置")
		return
	}
	if a.stopRequested.Peek() || !a.directActive.Peek() && !a.sdActive.Peek() && !a.sdUploading.Peek() {
		return
	}
	a.stopRequested.Set(true)
	a.status.Set("已登记停止请求，等待当前指令结束…")
	if a.directActive.Peek() {
		a.taskCancel()
		return
	}
	a.forgetPosition()
	a.stopQueued = true
	if a.sdUploading.Peek() || a.busy.Peek() && !a.sdAcknowledged && !a.sdObserved && !a.uncertain.Peek() {
		// If project_file already left the process, its completion keeps
		// the lease and dispatches the queued stop instead.
		a.taskCancel()
		return
	}
	if !a.busy.Peek() {
		a.sendStop(false)
	}
}

func (a *appState) sendStop(direct bool) {
	a.colorRun = nil
	a.stopQueued = false
	a.stopRequested.Set(true)
	a.forgetPosition()
	previousError := a.errorText.Peek()
	a.runAsync("正在发送停止请求…", func(ctx context.Context) error {
		err := a.printer.SendPrintCommand(ctx, "stop", nil)
		if direct {
			a.printer.EndMotion()
		}
		a.ctx.Post(func() {
			if !direct && !a.sdActive.Peek() {
				return
			}
			a.uncertain.Set(true)
			a.errorText.Set(previousError)
			if err != nil {
				a.stopRequested.Set(false)
				a.status.Set("停止未获确认，状态未知，请立即检查机身")
				a.errorText.Set(fmt.Sprintf("停止请求失败：%v", err))
			} else {
				a.status.Set("设备已接收停止指令，尚未确认停稳，请检查机身")
			}
		})
		return nil
	})
}

func (a *appState) finishDirect(err error) {
	a.directActive.Set(false)
	a.paused.Set(false)
	a.progress.Set("")
	a.gate = nil
	if !a.directIssued {
		if a.colorRun != nil && a.colorRun.index > 0 {
			a.forgetPosition()
		}
		a.colorRun = nil
		a.stopRequested.Set(false)
		if errors.Is(err, context.Canceled) {
			a.status.Set("已取消直绘，未发送运动指令")
		}
		return
	}
	a.directIssued = false
	if !a.connected.Peek() {
		a.colorRun = nil
		a.printer.EndMotion()
		a.uncertain.Set(true)
		a.status.Set("直绘连接中断，未确认停稳，请检查机身")
		return
	}
	if err != nil || a.stopRequested.Peek() {
		a.sendStop(true)
		return
	}
	a.printer.EndMotion()
	if a.waitForPen() {
		return
	}
	a.homed.Set(false)
	a.xyClear.Set(false)
	a.awaitingHome.Set(true)
	a.status.Set("直绘指令发送完毕，请在机身确认停稳并归位")
}
