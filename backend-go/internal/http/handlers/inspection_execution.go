package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/inspection"
	"github.com/your-org/inspect-system/backend-go/internal/settings"
	"github.com/your-org/inspect-system/backend-go/internal/snmpmib"
	"github.com/your-org/inspect-system/backend-go/internal/ws"
)

// inspectionDefaults 读取"通用配置-巡检配置"的全局默认（并发/超时/重试），
// Settings 服务未注入时回退内置默认。
func (h InspectionHandler) inspectionDefaults(ctx context.Context) settings.InspectionDefaults {
	if h.Settings == nil {
		return settings.InspectionDefaults{MaxConcurrent: 10, TimeoutSeconds: 30, RetryAttempts: 3}
	}
	return h.Settings.GetInspectionDefaults(ctx)
}

// executeInspectionsAsync 异步执行巡检任务。
// 多设备任务受"最大并发任务数"（inspection.max_concurrent_tasks）约束并发执行。
func (h InspectionHandler) executeInspectionsAsync(inspections []inspection.Inspection, templateID *int) {
	ctx := context.Background()

	// 获取模板检查项与模板适用的设备类型（执行入口据此兜底拦截类型不符的设备）
	var checkItems []map[string]interface{}
	var templateDeviceTypes []string
	if templateID != nil {
		template, err := h.Service.GetTemplate(ctx, *templateID)
		if err != nil {
			errMsg := "加载巡检模板失败"
			if errors.Is(err, gorm.ErrRecordNotFound) {
				errMsg = "巡检模板不存在"
			}
			tracker := NewBatchProgressTracker(len(inspections))
			for i, insp := range inspections {
				h.markInspectionExecutionFailed(ctx, h.newProgressReporter(insp, tracker, i), insp.ID, errMsg, 0, 0)
			}
			return
		}
		checkItems = decodeJSONMapSlice(template.CheckItems)
		templateDeviceTypes = inspection.TemplateDeviceTypes(template.DeviceTypes)
	}

	defaults := h.inspectionDefaults(ctx)
	limit := make(chan struct{}, defaults.MaxConcurrent)
	var wg sync.WaitGroup
	// tracker 维护每台设备最近一次上报的状态/进度，把单设备事件折算为批次事件
	tracker := NewBatchProgressTracker(len(inspections))
	for i, insp := range inspections {
		insp := insp
		report := h.newProgressReporter(insp, tracker, i)
		wg.Add(1)
		limit <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-limit }()
			h.executeInspection(ctx, insp, checkItems, templateDeviceTypes, defaults, report)
		}()
	}
	wg.Wait()
}

// inspectionProgressReporter 巡检进度广播函数：单设备状态/进度广播入口。
type inspectionProgressReporter func(status string, progress int, extra map[string]interface{})

// newProgressReporter 构建进度广播器。
// 批次执行时以 batch_id 作为广播 id（与执行历史列表返回的执行 id 一致），
// 并把单设备事件折算为批次事件（见 aggregateProgressEvents / BatchProgressTracker），
// 避免多设备并发广播同一 id 时进度来回跳变、完成 toast 每台各弹一次。
// 无批次（单设备巡检）时退化为原进度，按单设备数字 id 广播。
// 已知边界：升级重启瞬间仍在执行的历史批次（无 batch_id）按单设备数字 id 广播，
// 与列表的代表行 id（MIN(id)）可能不一致，进度推送短暂失配——新执行的批次不受影响。
func (h InspectionHandler) newProgressReporter(insp inspection.Inspection, tracker *BatchProgressTracker, index int) inspectionProgressReporter {
	batchID := strings.TrimSpace(insp.BatchID)
	return func(status string, progress int, extra map[string]interface{}) {
		if tracker != nil && batchID != "" {
			aggStatus, aggProgress := tracker.Update(index, status, progress)
			h.broadcastScanProgressRaw(batchID, aggStatus, aggProgress, extra)
			return
		}
		if batchID != "" {
			h.broadcastScanProgressRaw(batchID, status, progress, extra)
			return
		}
		h.broadcastScanProgress(insp.ID, status, progress, extra)
	}
}

// BatchProgressTracker 记录批内每台设备最近一次上报的状态/进度，
// 并发安全：每次 Update 后返回折算到批次级的 (状态, 进度)。
type BatchProgressTracker struct {
	mu         sync.Mutex
	statuses   []string
	progresses []int
}

// NewBatchProgressTracker 为 n 台设备创建批次进度折算器；n <= 0 时返回 nil（退化为原样广播）。
func NewBatchProgressTracker(n int) *BatchProgressTracker {
	if n <= 0 {
		return nil
	}
	return &BatchProgressTracker{
		statuses:   make([]string, n),
		progresses: make([]int, n),
	}
}

// Update 记录第 index 台设备的状态/进度，返回折算后的批次状态与进度。
// index 越界时原样透传（防御：执行入口与上报方批次数不一致）。
func (t *BatchProgressTracker) Update(index int, status string, progress int) (string, int) {
	if t == nil {
		return status, progress
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if index < 0 || index >= len(t.statuses) {
		return status, progress
	}
	if progress < 0 {
		progress = 0
	}
	if progress > 100 {
		progress = 100
	}
	t.statuses[index] = status
	t.progresses[index] = progress
	return aggregateProgressEvents(t.statuses, t.progresses)
}

// aggregateProgressEvents 把每台设备最近一次上报的状态/进度折算为批次级进度事件。
// 纯函数（不依赖 handler/DB/网络），便于表驱动测试。
//
// 评审 H1 口径：设备终态 ≠ 批次终态。只要还有设备未到终态，批次一律广播 running，
// 否则完成 toast 会每台各弹一次、进度随单台完成来回跳变；
// 最后一台落终态时才广播聚合终态（复用批次状态优先级 aggregateStatusFlags）。
// 进度 = Σ(终态记 100，未终态记自身进度) / N，未上报的设备按 0 计。
func aggregateProgressEvents(statuses []string, progresses []int) (string, int) {
	if len(statuses) == 0 {
		return inspection.StatusPending, 0
	}
	normalized := make([]string, len(statuses))
	sum := 0
	allTerminal := true
	for i, status := range statuses {
		s := strings.ToLower(strings.TrimSpace(status))
		normalized[i] = s
		progress := 0
		if i < len(progresses) {
			progress = progresses[i]
		}
		if progress < 0 {
			progress = 0
		}
		if progress > 100 {
			progress = 100
		}
		if resolveCompletedDevices(s) > 0 {
			sum += 100
		} else {
			allTerminal = false
			sum += progress
		}
	}
	if allTerminal {
		return aggregateStatusFlags(normalized), 100
	}
	return inspection.StatusRunning, int(math.Round(float64(sum) / float64(len(normalized))))
}

func (h InspectionHandler) broadcastScanProgress(inspectionID int, status string, progress int, extra map[string]interface{}) {
	if h.WS == nil || inspectionID <= 0 {
		return
	}
	h.broadcastScanProgressRaw(fmt.Sprintf("%d", inspectionID), status, progress, extra)
}

// broadcastScanProgressRaw 以字符串 id 广播巡检进度。
// 执行批次场景下 id 为 batch_id（UUID），与执行历史列表返回的执行 id 保持一致，
// 前端 WebSocket 进度匹配才不会落空。
func (h InspectionHandler) broadcastScanProgressRaw(id string, status string, progress int, extra map[string]interface{}) {
	if h.WS == nil || strings.TrimSpace(id) == "" {
		return
	}

	normalizedStatus := strings.ToLower(strings.TrimSpace(status))
	if normalizedStatus == "" {
		normalizedStatus = "unknown"
	}

	if progress < 0 {
		progress = 0
	}
	if progress > 100 {
		progress = 100
	}

	payload := map[string]interface{}{
		"id":        id,
		"status":    normalizedStatus,
		"progress":  progress,
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	}

	for key, value := range extra {
		if strings.TrimSpace(key) == "" {
			continue
		}
		payload[key] = value
	}

	_ = h.WS.SendToRoom("scan_progress", ws.Message{
		Type: ws.MessageScanProgress,
		Data: payload,
	})
}

func (h InspectionHandler) isInspectionCancelled(ctx context.Context, inspectionID int) bool {
	if h.Service == nil || inspectionID <= 0 {
		return false
	}

	item, err := h.Service.GetInspection(ctx, inspectionID)
	if err != nil {
		return false
	}

	return strings.EqualFold(item.Status, inspection.StatusCancelled) || strings.EqualFold(item.Status, inspection.StatusTimeout)
}

// filterEnabledCheckItems 返回模板中启用的检查项。
// 不再静默回退默认项：模板未配置/解析为空时返回空切片，由调用方将任务显式判失败，
// 避免"模板未真正生效却照跑一套默认检查"的假象。
func filterEnabledCheckItems(checkItems []map[string]interface{}) []map[string]interface{} {
	filtered := make([]map[string]interface{}, 0, len(checkItems))
	for _, item := range checkItems {
		if enabled, ok := item["enabled"].(bool); ok && !enabled {
			continue
		}
		filtered = append(filtered, item)
	}
	return filtered
}

// checkItemDeviceTypes 读取检查项声明的适用设备类型。
// 返回空切片表示未声明，即适用于全部设备——存量模板与用户自建模板都没有
// 这个字段，缺省必须是"适用"而不是"不适用"，否则升级后所有检查项全部停摆。
func checkItemDeviceTypes(item map[string]interface{}) []string {
	raw, ok := item["device_types"]
	if !ok || raw == nil {
		return nil
	}

	appendValue := func(out []string, value interface{}) []string {
		text, isString := value.(string)
		if !isString {
			return out
		}
		text = strings.ToLower(strings.TrimSpace(text))
		if text == "" {
			return out
		}
		return append(out, text)
	}

	switch list := raw.(type) {
	case []string:
		out := make([]string, 0, len(list))
		for _, v := range list {
			out = appendValue(out, v)
		}
		return out
	case []interface{}:
		// jsonb 反序列化后是 []interface{}，这是实际运行时最常见的形态
		out := make([]string, 0, len(list))
		for _, v := range list {
			out = appendValue(out, v)
		}
		return out
	}
	return nil
}

// buildNotApplicableResult 为「不适用于当前设备类型」的检查项生成一条结果。
//
// 不适用项不做任何采集，但仍要落一条记录：报告需要说清「这台设备没查 PoE 是
// 因为它不是交换机」，而不是让这一项凭空消失——凭空消失会让同一模板在不同
// 设备上的检查项数对不上，读者无从判断是漏查还是不适用。
func buildNotApplicableResult(inspectionID int, item map[string]interface{}, deviceType string) inspection.Result {
	now := time.Now().UTC()
	itemName := readString(item, "name")
	itemType := readString(item, "type")
	itemCategory := readString(item, "category")

	declared := checkItemDeviceTypes(item)
	scope := inspection.DeviceTypeLabels(declared)
	if scope == "" {
		scope = "特定设备类型"
	}
	shown := inspection.DeviceTypeLabel(deviceType)

	return inspection.Result{
		InspectionID:      inspectionID,
		CheckItemName:     itemName,
		CheckItemType:     itemType,
		CheckItemCategory: stringPtr(itemCategory),
		Status:            inspection.CheckStatusNotApplicable,
		ExpectedValue:     stringPtr(fmt.Sprintf("适用于 %s", scope)),
		Message:           stringPtr(fmt.Sprintf("该检查项适用于 %s，当前设备类型为 %s，未执行", scope, shown)),
		StartTime:         &now,
		EndTime:           &now,
		CreatedAt:         &now,
	}
}

// templateDeviceMismatchMessage 是执行入口的兜底守卫：模板声明了设备类型而设备不在其中时，
// 返回面向用户的原因。策略保存与任务创建时已校验过，这里拦的是之后才改了设备类型、
// 或绕过接口校验的存量数据。匹配口径见 inspection.DeviceTypeAllowed。
func templateDeviceMismatchMessage(templateTypes []string, deviceType string) (string, bool) {
	if inspection.DeviceTypeAllowed(templateTypes, deviceType) {
		return "", false
	}
	return fmt.Sprintf("设备类型「%s」与模板适用的设备类型（%s）不符，未执行巡检；请为该设备选择对应类型的模板",
		inspection.DeviceTypeLabel(deviceType), inspection.DeviceTypeLabels(templateTypes)), true
}

// splitCheckItemsByApplicability 按设备类型把启用的检查项分成可执行与不适用两组。
//
// 适用范围的主约束在模板层：模板只绑定一种设备类型，类型不符的设备整体不执行
// （见 templateDeviceMismatchMessage）。这里处理的是存量模板里检查项级的 device_types
// 声明——例如从旧「全面巡检」复制出的自建模板，BGP 只声明了路由器与防火墙。
//
// 两个刻意的宽松取向：
//   - 检查项未声明 device_types 时视为适用全部（向后兼容存量模板）
//   - 设备自身 device_type 缺失或无法识别时全部执行（自动发现尚未归类的设备，
//     漏查一项的代价远大于多跑一次采集，且采不到自然会 skip）
func splitCheckItemsByApplicability(
	checkItems []map[string]interface{},
	deviceType string,
) (applicable []map[string]interface{}, notApplicable []map[string]interface{}) {
	enabled := filterEnabledCheckItems(checkItems)
	normalizedDevice := strings.ToLower(strings.TrimSpace(deviceType))

	applicable = make([]map[string]interface{}, 0, len(enabled))
	notApplicable = make([]map[string]interface{}, 0)

	for _, item := range enabled {
		declared := checkItemDeviceTypes(item)
		if len(declared) == 0 || normalizedDevice == "" || !inspection.IsInspectableDeviceType(normalizedDevice) {
			applicable = append(applicable, item)
			continue
		}

		matched := false
		for _, dt := range declared {
			if dt == normalizedDevice {
				matched = true
				break
			}
		}
		if matched {
			applicable = append(applicable, item)
			continue
		}
		notApplicable = append(notApplicable, item)
	}
	return applicable, notApplicable
}

func (h InspectionHandler) markInspectionExecutionFailed(ctx context.Context, report inspectionProgressReporter, inspectionID int, errMsg string, completedChecks int, totalChecks int) {
	if h.Service == nil || inspectionID <= 0 {
		return
	}
	if strings.TrimSpace(errMsg) == "" {
		errMsg = "巡检执行失败"
	}

	if _, err := h.Service.UpdateInspectionStatus(ctx, inspectionID, inspection.StatusFailed, &errMsg); err != nil {
		if h.Logger != nil {
			h.Logger.Error("failed to update inspection status to failed", zap.Int("inspection_id", inspectionID), zap.Error(err))
		}
		return
	}

	progress := 0
	if totalChecks > 0 {
		progress = int(math.Round(float64(completedChecks) / float64(totalChecks) * 100))
	}
	extra := map[string]interface{}{
		"message":          errMsg,
		"completed_checks": completedChecks,
		"total_checks":     totalChecks,
	}
	if report != nil {
		report(inspection.StatusFailed, progress, extra)
		return
	}
	h.broadcastScanProgress(inspectionID, inspection.StatusFailed, progress, extra)
}

// executeInspection 执行单个巡检任务。
// 执行链路（探测/检查项）受任务级 Timeout（缺省为 inspection.default_timeout）约束；
// 状态与结果落库使用 baseCtx，保证执行超时后仍能写回 timeout 状态。
// templateDeviceTypes 是模板适用的设备类型，设备类型不符时整体不执行（兜底守卫）。
// report 为批次化进度广播器（见 newProgressReporter），由批量执行入口注入；可为 nil。
func (h InspectionHandler) executeInspection(baseCtx context.Context, insp inspection.Inspection, checkItems []map[string]interface{}, templateDeviceTypes []string, defaults settings.InspectionDefaults, report inspectionProgressReporter) {
	if report == nil {
		report = h.newProgressReporter(insp, nil, 0)
	}
	timeoutSeconds := defaults.TimeoutSeconds
	if insp.Timeout != nil && *insp.Timeout > 0 {
		timeoutSeconds = *insp.Timeout // 任务级配置优先于全局默认
	}
	execCtx, cancelExec := context.WithTimeout(baseCtx, time.Duration(timeoutSeconds)*time.Second)
	defer cancelExec()

	// 1. 更新状态为 running
	_, err := h.Service.UpdateInspectionStatus(baseCtx, insp.ID, inspection.StatusRunning, nil)
	if err != nil {
		if h.Logger != nil {
			h.Logger.Error("failed to update inspection status to running", zap.Int("inspection_id", insp.ID), zap.Error(err))
		}
		return
	}

	// 广播开始执行（进度 0%）
	report(inspection.StatusRunning, 0, nil)

	// 2. 获取设备信息
	// 必须用 GetDeviceRecord 取完整 Device（含 AfterFind 解密后的明文凭据）：
	// GetDeviceByID 返回对外脱敏的 DeviceResponse，其 SnmpCommunity 恒为 nil，
	// 会导致 SNMP 探测不可达、所有 SNMP 检查项判失败，使整个巡检任务失败。
	var device *devices.Device
	if h.DeviceService != nil {
		record, derr := h.DeviceService.GetDeviceRecord(baseCtx, insp.DeviceID)
		if derr != nil {
			errMsg := fmt.Sprintf("获取设备信息失败: %v", derr)
			h.Service.UpdateInspectionStatus(baseCtx, insp.ID, inspection.StatusFailed, &errMsg)
			report(inspection.StatusFailed, 0, map[string]interface{}{"message": errMsg})
			return
		}
		device = &record
		// 快照失败不阻断巡检：只影响设备日后被删除时报告能否还原设备身份。
		if serr := h.DeviceService.SnapshotDeviceForInspection(baseCtx, insp.ID); serr != nil && h.Logger != nil {
			h.Logger.Warn("保存巡检设备快照失败", zap.Int("inspection_id", insp.ID), zap.Error(serr))
		}
		// 交换机模板只巡检交换机：类型不符时不探测、不采集，直接以失败收尾并说明原因。
		if msg, mismatch := templateDeviceMismatchMessage(templateDeviceTypes, device.DeviceType); mismatch {
			h.markInspectionExecutionFailed(baseCtx, report, insp.ID, msg, 0, 0)
			return
		}
	}

	// 3. 执行探测检查；探测失败/不可达时按 inspection.retry_attempts 重试（网络抖动容错）
	var probeResult *devices.ProbeResult
	if h.ProbeService != nil && device != nil {
		for attempt := 0; attempt <= defaults.RetryAttempts; attempt++ {
			result, perr := h.ProbeService.ProbeDevice(
				execCtx,
				device.ID,
				device.IPAddress,
				device.SnmpCommunity,
				device.SnmpVersion,
				device.SnmpPort,
				nil,
				false,
			)
			if perr == nil {
				probeResult = &result
				if result.IcmpReachable || result.SnmpReachable {
					break
				}
			}
			if execCtx.Err() != nil {
				break
			}
		}
	}

	// 如果任务已被取消，直接结束
	if h.isInspectionCancelled(baseCtx, insp.ID) {
		report(inspection.StatusCancelled, 0, nil)
		return
	}

	// 4. 执行检查项并生成结果（实时保存 + 推送进度）
	// 按设备类型分流：BGP 只对路由器/防火墙有意义、PoE 只对交换机有意义，
	// 不适用项不做采集但仍落一条 not_applicable 记录，保证同一模板在不同设备上
	// 的检查项总数一致，读者不必猜是漏查还是不适用。
	// device 在部分调用路径上可能为 nil（设备记录缺失时仍会走到这里），
	// 取不到设备类型就按"不确定就都查"处理，与未知设备类型的口径一致。
	deviceType := ""
	if device != nil {
		deviceType = device.DeviceType
	}
	activeCheckItems, notApplicableItems := splitCheckItemsByApplicability(checkItems, deviceType)
	totalChecks := len(activeCheckItems) + len(notApplicableItems)
	if totalChecks == 0 {
		errMsg := "巡检模板无有效检查项，请检查所选模板的检查项配置"
		h.markInspectionExecutionFailed(baseCtx, report, insp.ID, errMsg, 0, 0)
		return
	}

	// 初始化总检查数，便于前端/接口计算进度
	if err := h.Service.UpdateInspectionStats(baseCtx, insp.ID, totalChecks, 0, 0, 0, 0); err != nil {
		errMsg := fmt.Sprintf("初始化巡检统计失败: %v", err)
		h.markInspectionExecutionFailed(baseCtx, report, insp.ID, errMsg, 0, totalChecks)
		return
	}

	// 5. 保存结果
	executedCount := 0
	passedCount := 0
	failedCount := 0
	warningCount := 0
	skippedCount := 0
	var executionErr error

	// 不适用项无需采集，先行落库并计入已完成，进度条不会因它们停顿。
	// 它们不计入 passed/failed/warning/skipped 任何一类——既不是通过也不是失败，
	// 更不是"该查没查成"，统计口径由报告层从明细还原。
	for _, item := range notApplicableItems {
		result := buildNotApplicableResult(insp.ID, item, deviceType)
		if err := h.Service.SaveInspectionResult(baseCtx, &result); err != nil {
			h.markInspectionExecutionFailed(baseCtx, report, insp.ID, fmt.Sprintf("保存巡检结果失败: %v", err), executedCount, totalChecks)
			return
		}
		executedCount++
	}
	notApplicableCount := executedCount

	results := h.executeCheckItems(execCtx, baseCtx, insp.ID, device, probeResult, activeCheckItems, defaults.RetryAttempts, func(result inspection.Result, completed int, _ int) error {
		// executeCheckItems 只统计自己那批的进度，加回先落库的不适用项才是整体进度。
		// 回调传入的 total 只是可执行项数，一律忽略、改用 totalChecks，
		// 否则进度会停在「可执行项数 / 总项数」而永远到不了 100%。
		executedCount = notApplicableCount + completed

		if err := h.Service.SaveInspectionResult(baseCtx, &result); err != nil {
			executionErr = fmt.Errorf("保存巡检结果失败: %w", err)
			return executionErr
		}

		switch normalizeCheckResultStatus(result.Status) {
		case "pass":
			passedCount++
		case "fail":
			failedCount++
		case "warning":
			warningCount++
		case "skip":
			skippedCount++
		}

		// 实时更新统计与进度
		if err := h.Service.UpdateInspectionStats(baseCtx, insp.ID, totalChecks, passedCount, failedCount, warningCount, skippedCount); err != nil {
			executionErr = fmt.Errorf("更新巡检统计失败: %w", err)
			return executionErr
		}

		progress := 0
		if totalChecks > 0 {
			progress = int(math.Round(float64(executedCount) / float64(totalChecks) * 100))
		}
		report(inspection.StatusRunning, progress, map[string]interface{}{
			"completed_checks": executedCount,
			"total_checks":     totalChecks,
		})
		return nil
	})

	if executionErr != nil {
		h.markInspectionExecutionFailed(baseCtx, report, insp.ID, executionErr.Error(), executedCount, totalChecks)
		return
	}

	// 执行超时：写回 timeout 状态（用 baseCtx，不受已超时的 execCtx 影响）
	if errors.Is(execCtx.Err(), context.DeadlineExceeded) && executedCount < totalChecks {
		errMsg := fmt.Sprintf("巡检执行超时（%d 秒），已完成 %d/%d 项检查", timeoutSeconds, executedCount, totalChecks)
		if _, err := h.Service.UpdateInspectionStatus(baseCtx, insp.ID, inspection.StatusTimeout, &errMsg); err != nil && h.Logger != nil {
			h.Logger.Error("failed to update inspection status to timeout", zap.Int("inspection_id", insp.ID), zap.Error(err))
		}
		progress := 0
		if totalChecks > 0 {
			progress = int(math.Round(float64(executedCount) / float64(totalChecks) * 100))
		}
		report(inspection.StatusTimeout, progress, map[string]interface{}{
			"message":          errMsg,
			"completed_checks": executedCount,
			"total_checks":     totalChecks,
		})
		return
	}

	// 若执行过程中被取消，保留取消状态，不再覆盖为 completed
	if h.isInspectionCancelled(baseCtx, insp.ID) {
		progress := 0
		if totalChecks > 0 {
			progress = int(math.Round(float64(executedCount) / float64(totalChecks) * 100))
		}
		report(inspection.StatusCancelled, progress, map[string]interface{}{
			"completed_checks": executedCount,
			"total_checks":     totalChecks,
		})
		return
	}

	// 6. 更新巡检统计并完成
	finalTotal := reconcileExecutedTotal(notApplicableCount, len(results))
	if err := h.Service.UpdateInspectionStats(baseCtx, insp.ID, finalTotal, passedCount, failedCount, warningCount, skippedCount); err != nil {
		errMsg := fmt.Sprintf("收口巡检统计失败: %v", err)
		h.markInspectionExecutionFailed(baseCtx, report, insp.ID, errMsg, executedCount, totalChecks)
		return
	}
	if _, err := h.Service.UpdateInspectionStatus(baseCtx, insp.ID, inspection.StatusCompleted, nil); err != nil {
		if h.Logger != nil {
			h.Logger.Error("failed to update inspection status to completed", zap.Int("inspection_id", insp.ID), zap.Error(err))
		}
		return
	}
	report(inspection.StatusCompleted, 100, map[string]interface{}{
		"completed_checks": finalTotal,
		"total_checks":     finalTotal,
	})
}

// reconcileExecutedTotal 返回收口时应写回 inspections.total_checks 的值。
//
// 必须把不适用项加回来：executeCheckItems 只返回**可执行那批**的结果，
// 而初始化时写入的总数是「可执行 + 不适用」。收口只写 len(results) 会把正确的
// 总数覆盖成偏小的值——库里 19 条结果、total_checks 却是 18，执行历史显示
// 「通过 11/18」。这行在不适用项引入之前是对的（那时 results 就是全部），
// 分流之后漏改，且它离分流点有一百多行，看不出关联。
//
// 保留「按实际结果数收口」而非直接写 totalChecks，是为了让执行过程中若真有
// 结果缺失时总数如实反映，不虚报没跑过的检查项。
func reconcileExecutedTotal(notApplicableCount, executedResultCount int) int {
	return notApplicableCount + executedResultCount
}

// isRetryableCheckFailure 判定检查结果是否为可重试的执行错误：
// 仅 ErrorMessage 非空的 fail 视为执行错误（连接失败/命令失败等），
// 业务判定失败（阈值超标、期望值不匹配）不重试。
func isRetryableCheckFailure(result inspection.Result) bool {
	return result.Status == "fail" && result.ErrorMessage != nil
}

// executeCheckItems 执行检查项。
// execCtx 约束真实执行（SSH/HTTP 等 I/O），超时/取消即停止后续检查；
// baseCtx 用于取消状态查询等落库读写。ssh/http 检查出现执行错误时按
// retryAttempts 重试（inspection.retry_attempts）。
func (h InspectionHandler) executeCheckItems(
	execCtx context.Context,
	baseCtx context.Context,
	inspectionID int,
	device *devices.Device,
	probeResult *devices.ProbeResult,
	checkItems []map[string]interface{},
	retryAttempts int,
	onResult func(result inspection.Result, completed int, total int) error,
) []inspection.Result {
	results := make([]inspection.Result, 0)
	total := len(checkItems)

	// 采集 SNMP 指标（如果设备支持 SNMP），对华为系缺失的系统指标执行单次 CLI 会话回退补全
	snmpMetrics := collectInspectionSNMPMetrics(execCtx, h.SNMPCollector, device, probeResult, h.Logger)
	snmpMetrics, cliSystemState := h.enrichHuaweiSystemMetricsViaCLI(execCtx, device, probeResult, snmpMetrics, checkItems)

	for _, item := range checkItems {
		if execCtx.Err() != nil {
			break
		}
		if h.isInspectionCancelled(baseCtx, inspectionID) {
			break
		}

		itemName := readString(item, "name")
		itemType := readString(item, "type")
		itemCategory := readString(item, "category")
		normalizedType := strings.ToLower(itemType)

		runOnce := func() inspection.Result {
			startTime := time.Now().UTC()
			result := inspection.Result{
				InspectionID:      inspectionID,
				CheckItemName:     itemName,
				CheckItemType:     itemType,
				CheckItemCategory: stringPtr(itemCategory),
				StartTime:         &startTime,
				CreatedAt:         &startTime,
			}

			// 根据检查类型执行检查
			switch normalizedType {
			case "icmp", "ping":
				h.executeICMPCheck(&result, probeResult)
			case "snmp":
				h.executeSNMPCheckWithContext(execCtx, &result, device, probeResult, snmpMetrics, item, cliSystemState)
			case "ssh":
				h.executeSSHCheck(execCtx, &result, device, item)
			case "http", "https":
				h.executeHTTPCheck(execCtx, &result, device, item)
			case "script":
				// 出于安全，不在服务器执行任意脚本；如需脚本检查请改用 SSH 命令检查。
				result.Status = "skip"
				result.Message = stringPtr("脚本类型检查出于安全暂不支持，请改用 SSH 命令检查")
			default:
				result.Status = "skip"
				result.Message = stringPtr(fmt.Sprintf("不支持的检查类型: %s", itemType))
			}

			endTime := time.Now().UTC()
			result.EndTime = &endTime
			execTime := int(endTime.Sub(startTime).Milliseconds())
			result.ExecutionTime = &execTime
			return result
		}

		result := runOnce()
		// 仅对 I/O 型检查（ssh/http）的执行错误重试；icmp/snmp 基于任务开始时的
		// 一次性探测数据，重跑不会产生新结果。
		if normalizedType == "ssh" || normalizedType == "http" || normalizedType == "https" {
			for attempt := 0; attempt < retryAttempts && isRetryableCheckFailure(result) && execCtx.Err() == nil; attempt++ {
				result = runOnce()
			}
		}

		results = append(results, result)
		if onResult != nil {
			if err := onResult(result, len(results), total); err != nil {
				if h.Logger != nil {
					h.Logger.Error("inspection check callback failed", zap.Int("inspection_id", inspectionID), zap.Error(err))
				}
				break
			}
		}
	}

	return results
}

func collectInspectionSNMPMetrics(
	ctx context.Context,
	collector SNMPMetricsCollector,
	device *devices.Device,
	probeResult *devices.ProbeResult,
	logger *zap.Logger,
) *devices.SNMPMetrics {
	if collector == nil || device == nil || probeResult == nil || !probeResult.SnmpReachable {
		return nil
	}

	metrics, err := collector.CollectMetrics(
		ctx,
		device.IPAddress,
		device.Vendor,
		device.SnmpCommunity,
		device.SnmpVersion,
		device.SnmpPort,
		device.Tags,
	)
	if err != nil {
		if logger != nil {
			logger.Warn("failed to collect SNMP metrics", zap.Error(err))
		}
		return nil
	}

	return metrics
}

// executeICMPCheck 执行 ICMP 检查
func (h InspectionHandler) executeICMPCheck(result *inspection.Result, probeResult *devices.ProbeResult) {
	result.ExpectedValue = stringPtr("ICMP 可达")
	if probeResult == nil {
		result.Status = "skip"
		result.Message = stringPtr("无法执行探测")
		return
	}

	if probeResult.IcmpReachable {
		result.Status = "pass"
		result.Message = stringPtr("设备ICMP可达")
		if probeResult.IcmpResponseTime != nil {
			responseTime := fmt.Sprintf("%.2fms", *probeResult.IcmpResponseTime)
			result.ActualValue = &responseTime
		}
	} else {
		result.Status = "fail"
		result.Message = stringPtr("设备ICMP不可达")
		if probeResult.IcmpError != nil {
			result.ErrorMessage = probeResult.IcmpError
		}
	}
}

type cliSystemFallbackState struct {
	attempted bool
	sources   map[string]string
}

func (h InspectionHandler) enrichHuaweiSystemMetricsViaCLI(
	ctx context.Context,
	device *devices.Device,
	probeResult *devices.ProbeResult,
	snmpMetrics *devices.SNMPMetrics,
	checkItems []map[string]interface{},
) (*devices.SNMPMetrics, cliSystemFallbackState) {
	if device == nil || probeResult == nil || !probeResult.SnmpReachable {
		return snmpMetrics, cliSystemFallbackState{}
	}
	needCPU, needMem, needTemp := missingHuaweiSystemMetricsForItems(snmpMetrics, checkItems)
	if !needCPU && !needMem && !needTemp {
		return snmpMetrics, cliSystemFallbackState{}
	}
	return h.runHuaweiSystemCLIFallback(ctx, device, snmpMetrics, needCPU, needMem, needTemp)
}

func missingHuaweiSystemMetricsForItems(metrics *devices.SNMPMetrics, checkItems []map[string]interface{}) (needCPU, needMem, needTemp bool) {
	hasCPU, hasMem, hasTemp := false, false, false
	for _, item := range checkItems {
		if strings.ToLower(strings.TrimSpace(readString(item, "type"))) != "snmp" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(readString(item, "metric"))) {
		case "cpu":
			hasCPU = true
		case "memory":
			hasMem = true
		case "temperature":
			hasTemp = true
		}
	}
	needCPU = hasCPU && (metrics == nil || metrics.CPUUsage == nil)
	needMem = hasMem && (metrics == nil || metrics.MemoryUsage == nil)
	needTemp = hasTemp && (metrics == nil || metrics.Temperature == nil)
	return needCPU, needMem, needTemp
}

func (h InspectionHandler) runHuaweiSystemCLIFallback(
	ctx context.Context,
	device *devices.Device,
	base *devices.SNMPMetrics,
	needCPU, needMem, needTemp bool,
) (*devices.SNMPMetrics, cliSystemFallbackState) {
	if ctx != nil && ctx.Err() != nil {
		return base, cliSystemFallbackState{}
	}
	state := cliSystemFallbackState{attempted: true}
	if device == nil || (!needCPU && !needMem && !needTemp) {
		return base, state
	}
	effectiveVendor := resolveEffectiveDeviceVendor(device, base)
	if !snmpmib.IsHuaweiFamilyVendor(effectiveVendor) {
		return base, state
	}
	target, ok := devices.BuildDeviceCLITarget(device)
	if !ok {
		return base, state
	}
	cliMetrics, err := devices.CollectSystemMetricsViaCLIWithRunner(
		ctx, target, effectiveVendor, needCPU, needMem, needTemp, h.HostKeys, h.CLIShellRunner, 10*time.Second,
	)
	if err != nil && h.Logger != nil {
		h.Logger.Warn("CLI fallback for Huawei system metrics failed", zap.Int("device_id", device.ID), zap.String("error", sanitizeCLIError(err, device)))
	}
	if cliMetrics == nil {
		return base, state
	}
	return mergeCLISystemMetrics(base, cliMetrics, needCPU, needMem, needTemp)
}

func mergeCLISystemMetrics(
	base *devices.SNMPMetrics,
	cli *devices.CLISystemMetrics,
	needCPU, needMem, needTemp bool,
) (*devices.SNMPMetrics, cliSystemFallbackState) {
	merged := &devices.SNMPMetrics{}
	if base != nil {
		*merged = *base
	}
	sources := make(map[string]string)
	if needCPU && cli.CPUUsage != nil {
		merged.CPUUsage = cli.CPUUsage
		sources["cpu"] = cli.Sources["cpu"]
	}
	if needMem && cli.MemoryUsage != nil {
		merged.MemoryUsage = cli.MemoryUsage
		merged.MemoryTotal = cli.MemoryTotal
		merged.MemoryUsed = cli.MemoryUsed
		sources["memory"] = cli.Sources["memory"]
	}
	if needTemp && cli.Temperature != nil {
		merged.Temperature = cli.Temperature
		sources["temperature"] = cli.Sources["temperature"]
	}
	return merged, cliSystemFallbackState{attempted: true, sources: sources}
}

func applyCLISystemSource(result *inspection.Result, cliCmd string) {
	if result == nil || cliCmd == "" {
		return
	}
	result.Details = addDetailsField(result.Details, "source", "cli_fallback")
	result.Details = addDetailsField(result.Details, "cli_command", cliCmd)
	if result.Message != nil {
		msg := *result.Message + fmt.Sprintf("（通过 CLI %s 回退采集）", cliCmd)
		result.Message = &msg
	}
}

func (h InspectionHandler) evaluateSystemMetricWithCLIFallback(
	ctx context.Context,
	result *inspection.Result,
	device *devices.Device,
	snmpMetrics *devices.SNMPMetrics,
	metric string,
	warningThreshold, criticalThreshold float64,
	cliState cliSystemFallbackState,
) {
	switch metric {
	case "cpu":
		if !cliState.attempted && (snmpMetrics == nil || snmpMetrics.CPUUsage == nil) {
			snmpMetrics, cliState = h.runHuaweiSystemCLIFallback(ctx, device, snmpMetrics, true, false, false)
		}
		h.checkCPUMetric(result, snmpMetrics, warningThreshold, criticalThreshold)
	case "memory":
		if !cliState.attempted && (snmpMetrics == nil || snmpMetrics.MemoryUsage == nil) {
			snmpMetrics, cliState = h.runHuaweiSystemCLIFallback(ctx, device, snmpMetrics, false, true, false)
		}
		h.checkMemoryMetric(result, snmpMetrics, warningThreshold, criticalThreshold)
	case "temperature":
		if !cliState.attempted && (snmpMetrics == nil || snmpMetrics.Temperature == nil) {
			snmpMetrics, cliState = h.runHuaweiSystemCLIFallback(ctx, device, snmpMetrics, false, false, true)
		}
		h.checkTemperatureMetric(result, device, snmpMetrics, warningThreshold, criticalThreshold)
	}
	applyCLISystemSource(result, cliState.sources[metric])
}

// executeSNMPCheck 执行 SNMP 检查（保留签名以兼容现有白盒单测）。
func (h InspectionHandler) executeSNMPCheck(result *inspection.Result, probeResult *devices.ProbeResult, snmpMetrics *devices.SNMPMetrics, checkItem map[string]interface{}) {
	h.executeSNMPCheckWithDevice(context.Background(), result, nil, probeResult, snmpMetrics, checkItem)
}

// executeSNMPCheckWithDevice 执行 SNMP 检查并在电源/系统指标 MIB 缺失时支持按设备凭据回退 CLI 采集。
func (h InspectionHandler) executeSNMPCheckWithDevice(
	ctx context.Context,
	result *inspection.Result,
	device *devices.Device,
	probeResult *devices.ProbeResult,
	snmpMetrics *devices.SNMPMetrics,
	checkItem map[string]interface{},
) {
	h.executeSNMPCheckWithContext(ctx, result, device, probeResult, snmpMetrics, checkItem, cliSystemFallbackState{})
}

func (h InspectionHandler) executeSNMPCheckWithContext(
	ctx context.Context,
	result *inspection.Result,
	device *devices.Device,
	probeResult *devices.ProbeResult,
	snmpMetrics *devices.SNMPMetrics,
	checkItem map[string]interface{},
	cliState cliSystemFallbackState,
) {
	// 顶层探测失败时尚未进入 metric 分支，参考标准先落"SNMP 响应正常"
	//（此时判定依据正是 SNMP 必须可达）；进入具体 metric 分支后由各
	// checkXxxMetric 覆盖为该指标的合理范围。
	result.ExpectedValue = stringPtr("SNMP 响应正常")
	if probeResult == nil {
		result.Status = "skip"
		result.Message = stringPtr("无法执行探测")
		return
	}

	if !probeResult.SnmpReachable {
		result.Status = "fail"
		result.Message = stringPtr("SNMP服务不可达")
		if probeResult.SnmpError != nil {
			result.ErrorMessage = probeResult.SnmpError
		}
		return
	}

	// 获取配置中的阈值（保留字段存在性，避免合法的 0 阈值被默认值覆盖导致下限型阈值反转）
	config, _ := checkItem["config"].(map[string]interface{})
	bounds := parseThresholdBounds(config)
	warningThreshold, criticalThreshold := bounds.warning, bounds.critical

	// 按检查项的 metric 字段分派到具体指标（稳定键，不再依赖中文名称关键词，改名不影响分派）。
	metric := strings.ToLower(strings.TrimSpace(readString(checkItem, "metric")))
	switch metric {
	case "cpu", "memory", "temperature":
		h.evaluateSystemMetricWithCLIFallback(ctx, result, device, snmpMetrics, metric, warningThreshold, criticalThreshold, cliState)
	case "uptime":
		h.checkUptimeMetric(result, snmpMetrics)
	case "interface", "interfaces":
		h.checkInterfaceMetric(result, snmpMetrics)
	case "interface_utilization":
		h.checkInterfaceUtilizationMetric(result, snmpMetrics, warningThreshold, criticalThreshold)
	case "interface_errors":
		h.checkInterfaceErrorsMetric(result, snmpMetrics, warningThreshold, criticalThreshold)
	case "interface_discards":
		h.checkInterfaceDiscardsMetric(result, snmpMetrics, warningThreshold, criticalThreshold)
	case "interface_admin_status":
		h.checkInterfaceAdminStatusMetric(result, snmpMetrics)
	case "interface_duplex":
		h.checkInterfaceDuplexMetric(result, snmpMetrics)
	case "fan_status":
		h.checkComponentStatusMetric(result, snmpMetrics, config, "fan", "风扇")
	case "power_status":
		h.checkPowerStatusMetric(ctx, result, device, snmpMetrics, config)
	case "board_status":
		h.checkComponentStatusMetric(result, snmpMetrics, config, "board", "单板")
	case "stack_status":
		h.checkStackStatusMetric(result, snmpMetrics)
	case "config_save_status":
		h.checkConfigSaveStatusMetric(result, snmpMetrics)
	case "vlan_status":
		h.checkVLANStatusMetric(result, snmpMetrics, bounds)
	case "flash_usage":
		h.checkFlashUsageMetric(result, snmpMetrics, bounds)
	case "poe":
		h.checkPoEMetric(result, snmpMetrics, bounds)
	case "optical_power":
		h.checkOpticalPowerMetric(result, snmpMetrics, config, bounds)
	case "bgp_peers":
		h.checkBGPPeersMetric(result, snmpMetrics)
	case "firmware_version":
		h.checkFirmwareVersionMetric(result, snmpMetrics)
	case "disk_usage":
		h.checkDiskUsageMetric(result, snmpMetrics, warningThreshold, criticalThreshold)
	case "lldp_neighbors":
		h.checkLLDPNeighborsMetric(result, snmpMetrics, config)
	case "stp_status":
		h.checkSTPStatusMetric(result, snmpMetrics, bounds)
	case "interface_broadcast":
		h.checkInterfaceBroadcastMetric(result, snmpMetrics, warningThreshold, criticalThreshold)
	case "bandwidth":
		h.checkBandwidthMetric(result, snmpMetrics)
	case "reachable", "system_info":
		// 仅校验 SNMP 可达性与系统信息；实际值为探测响应耗时（仅此分支适用该量纲）
		if probeResult.SnmpResponseTime != nil {
			responseTime := fmt.Sprintf("%.2fms", *probeResult.SnmpResponseTime)
			result.ActualValue = &responseTime
		}
		result.Status = "pass"
		result.Message = stringPtr("SNMP服务正常")
		if probeResult.SnmpSystemInfo != nil && *probeResult.SnmpSystemInfo != "" {
			sysInfo := *probeResult.SnmpSystemInfo
			if len(sysInfo) > 100 {
				sysInfo = sysInfo[:100] + "..."
			}
			msg := fmt.Sprintf("SNMP服务正常 - %s", sysInfo)
			result.Message = &msg
		}
	case "":
		// 旧版模板检查项缺少 metric：显式跳过，不得静默当连通性检查报"通过"
		result.Status = "skip"
		result.Message = stringPtr("检查项未配置采集指标(metric)，无法执行真实采集；请编辑模板重新保存，或改用内置巡检模板")
	default:
		result.Status = "skip"
		result.Message = stringPtr(fmt.Sprintf("未知的 SNMP 指标: %s", metric))
	}
}

// checkCPUMetric 检查 CPU 使用率
func (h InspectionHandler) checkCPUMetric(result *inspection.Result, metrics *devices.SNMPMetrics, warningThreshold, criticalThreshold float64) {
	// 先补齐默认阈值再写入参考标准：无论采集成败，结果里都带判定依据
	if warningThreshold == 0 {
		warningThreshold = 70
	}
	if criticalThreshold == 0 {
		criticalThreshold = 90
	}
	result.ExpectedValue = stringPtr(fmt.Sprintf("< %.0f%%（警告 ≥%.0f%%，故障 ≥%.0f%%）", warningThreshold, warningThreshold, criticalThreshold))
	result.Details = buildThresholdDetails("cpu", warningThreshold, criticalThreshold, "%")

	if metrics == nil || metrics.CPUUsage == nil {
		result.Status = "skip"
		result.Message = stringPtr("无法获取CPU使用率数据")
		return
	}

	cpuUsage := *metrics.CPUUsage
	actualValue := fmt.Sprintf("%.1f%%", cpuUsage)
	result.ActualValue = &actualValue

	if cpuUsage >= criticalThreshold {
		result.Status = "fail"
		msg := fmt.Sprintf("CPU使用率过高: %.1f%% (阈值: %.0f%%)", cpuUsage, criticalThreshold)
		result.Message = &msg
	} else if cpuUsage >= warningThreshold {
		result.Status = "warning"
		msg := fmt.Sprintf("CPU使用率较高: %.1f%% (警告阈值: %.0f%%)", cpuUsage, warningThreshold)
		result.Message = &msg
	} else {
		result.Status = "pass"
		msg := fmt.Sprintf("CPU使用率正常: %.1f%%", cpuUsage)
		result.Message = &msg
	}
}

// formatInspectionBytes 把字节数格式化为带合适单位（KB、MB、GB、TB）的紧凑字符串。
func formatInspectionBytes(bytes int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
		tb = 1024 * gb
	)
	switch {
	case bytes >= tb:
		return fmt.Sprintf("%.1f TB", float64(bytes)/float64(tb))
	case bytes >= gb:
		return fmt.Sprintf("%.1f GB", float64(bytes)/float64(gb))
	case bytes >= mb:
		return fmt.Sprintf("%.1f MB", float64(bytes)/float64(mb))
	case bytes >= kb:
		return fmt.Sprintf("%.1f KB", float64(bytes)/float64(kb))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

// checkMemoryMetric 检查内存使用率
func (h InspectionHandler) checkMemoryMetric(result *inspection.Result, metrics *devices.SNMPMetrics, warningThreshold, criticalThreshold float64) {
	if warningThreshold == 0 {
		warningThreshold = 80
	}
	if criticalThreshold == 0 {
		criticalThreshold = 95
	}
	result.ExpectedValue = stringPtr(fmt.Sprintf("< %.0f%%（警告 ≥%.0f%%，故障 ≥%.0f%%）", warningThreshold, warningThreshold, criticalThreshold))
	result.Details = buildThresholdDetails("memory", warningThreshold, criticalThreshold, "%")

	if metrics == nil || metrics.MemoryUsage == nil {
		result.Status = "skip"
		result.Message = stringPtr("无法获取内存使用率数据")
		return
	}

	memUsage := *metrics.MemoryUsage
	actualValue := fmt.Sprintf("%.1f%%", memUsage)
	if metrics.MemoryUsed != nil && metrics.MemoryTotal != nil && *metrics.MemoryTotal > 0 {
		actualValue = fmt.Sprintf("%.1f%% (%s / %s)", memUsage, formatInspectionBytes(*metrics.MemoryUsed), formatInspectionBytes(*metrics.MemoryTotal))
	}
	result.ActualValue = &actualValue

	if memUsage >= criticalThreshold {
		result.Status = "fail"
		msg := fmt.Sprintf("内存使用率过高: %.1f%% (阈值: %.0f%%)", memUsage, criticalThreshold)
		result.Message = &msg
	} else if memUsage >= warningThreshold {
		result.Status = "warning"
		msg := fmt.Sprintf("内存使用率较高: %.1f%% (警告阈值: %.0f%%)", memUsage, warningThreshold)
		result.Message = &msg
	} else {
		result.Status = "pass"
		msg := fmt.Sprintf("内存使用率正常: %.1f%%", memUsage)
		result.Message = &msg
	}
}

// checkUptimeMetric 检查系统运行时间。
// 运行时间过短通常意味着设备近期发生过（可能非计划的）重启，因此不再
// 无条件通过：不足 24 小时判警告，提示管理员确认重启原因。
func (h InspectionHandler) checkUptimeMetric(result *inspection.Result, metrics *devices.SNMPMetrics) {
	const uptimeWarningSeconds = 24 * 3600
	result.ExpectedValue = stringPtr("≥ 24 小时（过短提示近期重启）")

	if metrics == nil || metrics.Uptime == nil {
		result.Status = "skip"
		result.Message = stringPtr("无法获取系统运行时间数据")
		return
	}

	uptime := *metrics.Uptime
	// 格式化运行时间
	days := uptime / 86400
	hours := (uptime % 86400) / 3600
	minutes := (uptime % 3600) / 60

	var uptimeStr string
	if days > 0 {
		uptimeStr = fmt.Sprintf("%d天%d小时%d分钟", days, hours, minutes)
	} else if hours > 0 {
		uptimeStr = fmt.Sprintf("%d小时%d分钟", hours, minutes)
	} else {
		uptimeStr = fmt.Sprintf("%d分钟", minutes)
	}

	result.ActualValue = &uptimeStr
	if uptime < uptimeWarningSeconds {
		result.Status = "warning"
		msg := fmt.Sprintf("系统运行时间仅 %s，设备可能近期发生过重启，请确认是否为计划内操作", uptimeStr)
		result.Message = &msg
		return
	}
	result.Status = "pass"
	msg := fmt.Sprintf("系统运行时间: %s", uptimeStr)
	result.Message = &msg
}

// checkInterfaceMetric 检查接口状态。
// 优先采用 IfOperStatus（IsUp）统计真实 UP 接口数；旧采集数据或部分设备
// 缺失该字段时回退"有流量计数即视为活跃"的启发式。全部接口 DOWN/无流量
// 时判警告——设备虽可达，但业务口全停很可能是异常。
func (h InspectionHandler) checkInterfaceMetric(result *inspection.Result, metrics *devices.SNMPMetrics) {
	result.ExpectedValue = stringPtr("UP 接口数 ≥ 1")

	if metrics == nil || len(metrics.Interfaces) == 0 {
		result.Status = "skip"
		result.Message = stringPtr("无法获取接口状态数据")
		return
	}

	interfaces := filterInspectionInterfaces(metrics.Interfaces)
	if len(interfaces) == 0 {
		result.Status = "skip"
		result.Message = stringPtr("无法获取接口状态数据")
		return
	}

	totalInterfaces := len(interfaces)
	upInterfaces := 0
	upKnown := false
	activeByTraffic := 0
	for _, iface := range interfaces {
		if iface.IsUp != nil {
			upKnown = true
			if *iface.IsUp {
				upInterfaces++
			}
		}
		if iface.InOctets != nil || iface.OutOctets != nil {
			activeByTraffic++
		}
	}

	active := upInterfaces
	descriptor := "UP"
	if !upKnown {
		active = activeByTraffic
		descriptor = "活跃"
	}

	actualValue := fmt.Sprintf("%d/%d", active, totalInterfaces)
	result.ActualValue = &actualValue
	if active == 0 {
		result.Status = "warning"
		msg := fmt.Sprintf("所有接口均非 %s 状态 (共%d个)，请确认设备业务是否正常", descriptor, totalInterfaces)
		result.Message = &msg
		return
	}
	result.Status = "pass"
	msg := fmt.Sprintf("接口状态正常: %d个%s接口 (共%d个)", active, descriptor, totalInterfaces)
	result.Message = &msg
}

// checkTemperatureMetric 检查温度；对无内置温度传感器的华为入门级机型标记为 not_applicable。
func (h InspectionHandler) checkTemperatureMetric(result *inspection.Result, device *devices.Device, metrics *devices.SNMPMetrics, warningThreshold, criticalThreshold float64) {
	if warningThreshold == 0 {
		warningThreshold = 60
	}
	if criticalThreshold == 0 {
		criticalThreshold = 75
	}
	result.ExpectedValue = stringPtr(fmt.Sprintf("< %.0f°C（警告 ≥%.0f°C，故障 ≥%.0f°C）", warningThreshold, warningThreshold, criticalThreshold))
	result.Details = buildThresholdDetails("temperature", warningThreshold, criticalThreshold, "C")

	if metrics == nil || metrics.Temperature == nil {
		effectiveVendor := resolveEffectiveDeviceVendor(device, metrics)
		effectiveModel := resolveEffectiveDeviceModel(device, metrics)
		if devices.IsHuaweiNoTemperatureSensorModel(effectiveVendor, effectiveModel) {
			result.Status = "not_applicable"
			result.ActualValue = stringPtr("不适用（无温度传感器）")
			result.Message = stringPtr(fmt.Sprintf(
				"机型 %s 未内置温度传感器，不支持通过 SNMP 或 CLI 采集设备温度",
				effectiveModel,
			))
			result.Details = addDetailsField(result.Details, "reason", "no_temperature_sensor")
			result.Details = addDetailsField(result.Details, "model", effectiveModel)
			return
		}
		result.Status = "skip"
		result.Message = stringPtr("无法获取温度数据")
		return
	}

	temp := *metrics.Temperature
	actualValue := fmt.Sprintf("%.1f°C", temp)
	result.ActualValue = &actualValue

	if temp >= criticalThreshold {
		result.Status = "fail"
		msg := fmt.Sprintf("设备温度过高: %.1f°C (阈值: %.0f°C)", temp, criticalThreshold)
		result.Message = &msg
	} else if temp >= warningThreshold {
		result.Status = "warning"
		msg := fmt.Sprintf("设备温度较高: %.1f°C (警告阈值: %.0f°C)", temp, warningThreshold)
		result.Message = &msg
	} else {
		result.Status = "pass"
		msg := fmt.Sprintf("设备温度正常: %.1f°C", temp)
		result.Message = &msg
	}
}

// utilizationTopOffenderLimit 高负载接口明细的展示上限：
// 检查结果会进入 PDF 报告的定宽表格，过长会被截断，取前 3 个足以定位。
const utilizationTopOffenderLimit = 3

// interfaceUtilizationEntry 单个接口的利用率快照，取入/出方向中更高的一侧。
type interfaceUtilizationEntry struct {
	Name       string   `json:"name"`
	Alias      string   `json:"alias,omitempty"`
	Direction  string   `json:"direction"` // "入" 或 "出"
	Percent    float64  `json:"percent"`
	SpeedMbps  int64    `json:"speed_mbps"`
	InRateBps  *float64 `json:"in_rate_bps,omitempty"`
	OutRateBps *float64 `json:"out_rate_bps,omitempty"`
	IsUp       *bool    `json:"is_up,omitempty"`
}

// interfaceUtilizationSkipped 无法计算利用率的接口及其原因，
// 与已评估接口一并落库，避免"29 个接口只看到 2 行"造成的困惑。
type interfaceUtilizationSkipped struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// interfaceUtilizationSummary 全设备接口利用率汇总。
type interfaceUtilizationSummary struct {
	Total        int // 采集到的接口总数
	Evaluated    int // 具备容量与速率样本、可计算利用率的接口数
	Peak         interfaceUtilizationEntry
	OverWarning  int
	OverCritical int
	Entries      []interfaceUtilizationEntry // 全部已评估接口，按利用率降序
	Skipped      []interfaceUtilizationSkipped
	TopOffenders []interfaceUtilizationEntry // 达到警告阈值的接口，最多 utilizationTopOffenderLimit 个（供消息摘要）
}

// interfaceDisplayName 返回接口的可读名称。
// 采集端把 Name 固定写成 "if<索引>"，真实接口名（GigabitEthernet0/0/1 等）在 Description，
// 因此优先取 Description，否则结果里只会出现 "if3" 这类无从定位的编号。
func interfaceDisplayName(iface devices.InterfaceMetrics) string {
	if descr := strings.TrimSpace(iface.Description); descr != "" {
		return descr
	}
	return strings.TrimSpace(iface.Name)
}

// filterInspectionInterfaces 剔除巡检统计与报告中应忽略的非业务逻辑端口（NULL0、Console、InLoopBack 等）。
func filterInspectionInterfaces(interfaces []devices.InterfaceMetrics) []devices.InterfaceMetrics {
	if len(interfaces) == 0 {
		return interfaces
	}
	filtered := make([]devices.InterfaceMetrics, 0, len(interfaces))
	for _, iface := range interfaces {
		if !devices.IsIgnoredInspectionInterface(interfaceDisplayName(iface)) {
			filtered = append(filtered, iface)
		}
	}
	return filtered
}

// summarizeInterfaceUtilization 逐接口计算带宽利用率并汇总。
// 纯函数（不依赖 handler/DB/网络），便于表驱动测试。
//
// 接口被排除在评估之外的三种情形：
//  1. IsUp 明确为 false —— DOWN 口的利用率无意义，其状态由"接口状态"检查项负责；
//     IsUp 为 nil（旧采集数据未带 ifOperStatus）时不过滤，避免整机漏评估。
//  2. Speed 缺失或非正 —— 没有容量就没有分母。
//  3. InRate 与 OutRate 均缺失 —— 速率由两次 octets 采样差分得出，首轮采集尚无基线。
func summarizeInterfaceUtilization(interfaces []devices.InterfaceMetrics, warning, critical float64) interfaceUtilizationSummary {
	interfaces = filterInspectionInterfaces(interfaces)
	summary := interfaceUtilizationSummary{Total: len(interfaces)}
	entries := make([]interfaceUtilizationEntry, 0, len(interfaces))

	for _, iface := range interfaces {
		name := interfaceDisplayName(iface)
		if iface.IsUp != nil && !*iface.IsUp {
			summary.Skipped = append(summary.Skipped, interfaceUtilizationSkipped{Name: name, Reason: "接口未 UP"})
			continue
		}
		if iface.Speed == nil || *iface.Speed <= 0 {
			summary.Skipped = append(summary.Skipped, interfaceUtilizationSkipped{Name: name, Reason: "无接口容量（未上报速率）"})
			continue
		}
		if iface.InRate == nil && iface.OutRate == nil {
			summary.Skipped = append(summary.Skipped, interfaceUtilizationSkipped{Name: name, Reason: "无速率样本（尚未形成差分基线）"})
			continue
		}

		// Speed 单位为 Mbps，速率单位为 bps
		capacityBps := float64(*iface.Speed) * 1_000_000
		entry := interfaceUtilizationEntry{
			Name:       name,
			Alias:      trimmedPortDescription(iface),
			Percent:    -1,
			SpeedMbps:  *iface.Speed,
			InRateBps:  iface.InRate,
			OutRateBps: iface.OutRate,
			IsUp:       iface.IsUp,
		}
		for _, sample := range []struct {
			rate      *float64
			direction string
		}{{iface.InRate, "入"}, {iface.OutRate, "出"}} {
			if sample.rate == nil {
				continue
			}
			if util := *sample.rate / capacityBps * 100; util > entry.Percent {
				entry.Percent = util
				entry.Direction = sample.direction
			}
		}
		if entry.Percent < 0 {
			summary.Skipped = append(summary.Skipped, interfaceUtilizationSkipped{Name: name, Reason: "无速率样本（尚未形成差分基线）"})
			continue
		}

		summary.Evaluated++
		entries = append(entries, entry)
		if entry.Percent >= critical {
			summary.OverCritical++
		}
		if entry.Percent >= warning {
			summary.OverWarning++
		}
	}

	if len(entries) == 0 {
		return summary
	}

	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Percent > entries[j].Percent })
	summary.Entries = entries
	summary.Peak = entries[0]
	for _, entry := range entries {
		if entry.Percent < warning || len(summary.TopOffenders) >= utilizationTopOffenderLimit {
			break
		}
		summary.TopOffenders = append(summary.TopOffenders, entry)
	}

	return summary
}

// formatUtilizationOffenders 把高负载接口渲染成 "GE0/0/1 出 92.3%、GE0/0/2 入 78.1%" 形式。
func formatUtilizationOffenders(entries []interfaceUtilizationEntry, total int) string {
	parts := make([]string, 0, len(entries))
	for _, entry := range entries {
		parts = append(parts, fmt.Sprintf("%s %s %.1f%%", entry.Name, entry.Direction, entry.Percent))
	}
	text := strings.Join(parts, "、")
	if total > len(entries) {
		text += fmt.Sprintf(" 等 %d 个", total)
	}
	return text
}

// buildInterfaceUtilizationDetails 把接口利用率汇总序列化进 result.details。
// 已评估接口按利用率降序，未评估接口附原因，消费方（执行详情弹窗、PDF 报告）
// 可直接渲染成完整表格而无需二次计算。
func buildInterfaceUtilizationDetails(summary interfaceUtilizationSummary, warning, critical float64) datatypes.JSON {
	payload := map[string]interface{}{
		"kind":               "interface_utilization",
		"total":              summary.Total,
		"evaluated":          summary.Evaluated,
		"over_warning":       summary.OverWarning,
		"over_critical":      summary.OverCritical,
		"warning_threshold":  warning,
		"critical_threshold": critical,
		"interfaces":         summary.Entries,
		"skipped":            summary.Skipped,
	}
	if summary.Entries == nil {
		payload["interfaces"] = []interfaceUtilizationEntry{}
	}
	if summary.Skipped == nil {
		payload["skipped"] = []interfaceUtilizationSkipped{}
	}
	for key, value := range thresholdDetailsPayload("interface_utilization", warning, critical, "%") {
		payload[key] = value
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	return datatypes.JSON(encoded)
}

// thresholdDetailsPayload 生成阈值口径的 details 载荷片段，是所有带阈值检查项的公共部分。
//
// 报告需要说明「本次按什么口径判的」：同一指标在不同模板下阈值可能不同，
// 而 inspection_results 表没有阈值列，只能经 details 透传。
// 传入的必须是补齐默认后**实际生效**的值，写 0 会让报告出现「按 0/0 判定」。
func thresholdDetailsPayload(metric string, warning, critical float64, unit string) map[string]interface{} {
	return map[string]interface{}{
		"metric": metric,
		"threshold": map[string]interface{}{
			"warning":  warning,
			"critical": critical,
			"unit":     unit,
		},
	}
}

// buildThresholdDetails 把阈值口径单独写成一份 details，
// 用于没有逐项明细的检查项；有明细的检查项在自己的载荷里合并同样的字段。
func buildThresholdDetails(metric string, warning, critical float64, unit string) datatypes.JSON {
	payload := thresholdDetailsPayload(metric, warning, critical, unit)
	payload["kind"] = "threshold"

	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	return datatypes.JSON(encoded)
}

// 逐行明细的判定词表刻意复用检查结果的状态词（pass / warning / fail / skip），
// 而不是另造一套「正常 / 异常 / 未知」。PDF 的 localizeStatusWord 与前端的
// 状态标签已经能本地化这套词，复用等于零新增映射——每多一套词表，就要在
// PDF 与前端两处各维护一份，且一处漏改就会出现「行判定与整项状态自相矛盾」。
const (
	rowVerdictPass    = "pass"
	rowVerdictWarning = "warning"
	rowVerdictFail    = "fail"
	rowVerdictSkip    = "skip"
)

// rowVerdictRank 给逐行判定排序权重，最坏优先。
// 报告表格在超长时会截断，留下的必须是需要处理的那几行。
func rowVerdictRank(verdict string) int {
	switch verdict {
	case rowVerdictFail:
		return 0
	case rowVerdictWarning:
		return 1
	case rowVerdictSkip:
		return 2
	default:
		return 3
	}
}

// encodeDetailsPayload 把明细载荷编码成 details 列的值。
// 编码失败时返回 nil 而非半截 JSON——写坏的 details 会让报告端解析崩溃，
// 而 nil 只是退回纯文本展示。
func encodeDetailsPayload(payload map[string]interface{}) datatypes.JSON {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	return datatypes.JSON(encoded)
}

func marshalDetails(payload map[string]interface{}) datatypes.JSON {
	return encodeDetailsPayload(payload)
}

// ---------------------------------------------------------------------------
// 部件状态（风扇 / 电源）
// ---------------------------------------------------------------------------

// 部件状态码的默认映射。
//
// 这是整套检查里最需要谨慎的地方：MIB registry 只记录了 OID 与中文描述
// （「风扇状态」），取值含义无从查证，且华为与 H3C 的编码并不一致。默认值按
// 通用约定取 1=正常、2=异常，但**实际部署应按设备实测校准**，模板 config 的
//
// 关键约束：落在两个集合之外的状态码判 skip，绝不猜。猜成异常会误报；猜成正常
// 更糟——故障设备被报成健康，静默失效直到设备真的挂掉。
var (
	defaultComponentNormalStates   = []float64{1}
	defaultComponentAbnormalStates = []float64{2}
)

// componentStateCodes 从模板 config 读取状态码集合，未配置时返回默认值。
func componentStateCodes(config map[string]interface{}, key string, fallback []float64) []float64 {
	raw, ok := config[key]
	if !ok || raw == nil {
		return fallback
	}
	list, ok := raw.([]interface{})
	if !ok {
		return fallback
	}
	codes := make([]float64, 0, len(list))
	for _, item := range list {
		if value, ok := toFloatValue(item); ok {
			codes = append(codes, value)
		}
	}
	if len(codes) == 0 {
		return fallback
	}
	return codes
}

// toFloatValue 兼容 jsonb 反序列化出的多种数值形态。
func toFloatValue(raw interface{}) (float64, bool) {
	switch v := raw.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	}
	return 0, false
}

func containsFloat(list []float64, want float64) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// componentStatusEntry 是部件状态明细的一行。
// State 保留厂商原始状态码——报告要能展示「码 77」这个事实本身，
// 运维据此才能校准模板配置。
type componentStatusEntry struct {
	Index       string `json:"index"`
	Name        string `json:"name,omitempty"`
	Kind        string `json:"kind"`
	Verdict     string `json:"verdict"`
	State       *int64 `json:"state,omitempty"`
	StatusLabel string `json:"status_label,omitempty"`
}

// componentStatusSummary 单类部件（风扇或电源）的状态汇总。
type componentStatusSummary struct {
	Total           int
	Normal          int
	Warning         int
	Abnormal        int
	Unknown         int
	AbnormalIndexes []string
	WarningIndexes  []string
	UnknownCodes    []string
	Entries         []componentStatusEntry
}

// summarizeComponentStatus 按 kind 过滤并逐部件判定状态码。
//
// 必须按 kind 过滤：Components 是所有部件的混合清单，风扇与电源两个检查项
// 共用它。不过滤会让风扇明细里混进电源行，且计数与摘要对不上。
func summarizeComponentStatus(
	components []devices.ComponentStatusMetrics,
	kind string,
	normalStates, abnormalStates []float64,
	useStatusLevel bool,
) componentStatusSummary {
	summary := componentStatusSummary{
		AbnormalIndexes: make([]string, 0),
		WarningIndexes:  make([]string, 0),
		UnknownCodes:    make([]string, 0),
	}
	entries := make([]componentStatusEntry, 0, len(components))

	for _, component := range components {
		if component.Kind != kind {
			continue
		}
		if component.State == nil && (!useStatusLevel || component.StatusLevel == "") {
			continue
		}
		summary.Total++
		entry := componentStatusEntry{
			Index: component.Index, Name: strings.TrimSpace(component.Name),
			Kind: component.Kind, State: component.State, StatusLabel: strings.TrimSpace(component.StatusLabel),
		}

		if useStatusLevel && component.StatusLevel != "" && applyComponentStatusLevel(component, &entry, &summary) {
			entries = append(entries, entry)
			continue
		}

		state := float64(*component.State)
		switch {
		case containsFloat(normalStates, state):
			summary.Normal++
			entry.Verdict = rowVerdictPass
		case containsFloat(abnormalStates, state):
			summary.Abnormal++
			entry.Verdict = rowVerdictFail
			summary.AbnormalIndexes = append(summary.AbnormalIndexes, component.Index)
		default:
			summary.Unknown++
			entry.Verdict = rowVerdictSkip
			summary.UnknownCodes = append(summary.UnknownCodes, fmt.Sprintf("%s(码 %d)", component.Index, *component.State))
		}
		entries = append(entries, entry)
	}

	sort.SliceStable(entries, func(i, j int) bool {
		return rowVerdictRank(entries[i].Verdict) < rowVerdictRank(entries[j].Verdict)
	})
	summary.Entries = entries
	return summary
}

// buildComponentStatusDetails 生成部件状态的逐部件明细载荷。
//
// 载荷同时回显本次生效的状态码集合：只给「码 77，未知」运维无从下手，
// 连同「本次按正常={1}、异常={2} 判的」一起给出，才能据此校准模板配置。
func buildComponentStatusDetails(
	summary componentStatusSummary,
	kind, label string,
	normalStates, abnormalStates []float64,
) datatypes.JSON {
	payload := map[string]interface{}{
		"kind":            "component_status",
		"component_kind":  kind,
		"label":           label,
		"total":           summary.Total,
		"normal":          summary.Normal,
		"warning":         summary.Warning,
		"abnormal":        summary.Abnormal,
		"unknown":         summary.Unknown,
		"normal_states":   normalStates,
		"abnormal_states": abnormalStates,
		"components":      summary.Entries,
	}
	if summary.Entries == nil {
		payload["components"] = []componentStatusEntry{}
	}
	return encodeDetailsPayload(payload)
}

// checkComponentStatusMetric 是风扇、电源与单板检查的共同实现。
func (h InspectionHandler) checkComponentStatusMetric(
	result *inspection.Result,
	metrics *devices.SNMPMetrics,
	config map[string]interface{},
	kind, label string,
) {
	normalStates := componentStateCodes(config, "normal_states", defaultComponentNormalStates)
	abnormalStates := componentStateCodes(config, "abnormal_states", defaultComponentAbnormalStates)
	result.ExpectedValue = stringPtr(fmt.Sprintf("全部%s状态码应属于正常集合 %v", label, normalStates))

	if metrics == nil || len(metrics.Components) == 0 {
		result.Status = "skip"
		result.Message = stringPtr(fmt.Sprintf("设备未上报%s状态（该厂商或型号可能不支持对应 MIB）", label))
		return
	}

	useStatusLevel := !hasCustomComponentStateConfig(config)
	summary := summarizeComponentStatus(metrics.Components, kind, normalStates, abnormalStates, useStatusLevel)
	result.Details = buildComponentStatusDetails(summary, kind, label, normalStates, abnormalStates)

	total, normal, abnormal, unknown := summary.Total, summary.Normal, summary.Abnormal, summary.Unknown
	abnormalIndexes, unknownCodes := summary.AbnormalIndexes, summary.UnknownCodes

	if total == 0 {
		result.Status = "skip"
		result.Message = stringPtr(fmt.Sprintf("设备未上报%s状态（该厂商或型号可能不支持对应 MIB）", label))
		return
	}

	actual := fmt.Sprintf("共 %d 个%s：正常 %d，异常 %d，状态码未知 %d", total, label, normal, abnormal, unknown)
	if summary.Warning > 0 {
		actual = fmt.Sprintf("共 %d 个%s：正常 %d，告警 %d，异常 %d，状态码未知 %d", total, label, normal, summary.Warning, abnormal, unknown)
	}
	result.ActualValue = &actual

	if abnormal > 0 {
		result.Status = "fail"
		result.Message = stringPtr(fmt.Sprintf("%d 个%s处于异常状态（编号 %s），请现场确认并准备备件",
			abnormal, label, strings.Join(abnormalIndexes, "、")))
		return
	}

	// 全部落在未知码上时不作判定：状态码语义未经实测确认，猜正常等于把故障
	// 设备报成健康。显式判 skip 并给出原始码，让运维据此校准模板配置。
	if normal == 0 && summary.Warning == 0 && unknown > 0 {
		result.Status = "skip"
		result.Message = stringPtr(fmt.Sprintf(
			"%s状态码不在已知集合内，无法判定：%s；请按设备实际取值在模板中配置 normal_states / abnormal_states",
			label, strings.Join(unknownCodes, "、")))
		return
	}

	if summary.Warning > 0 || (kind == "power" && total >= 2 && normal < total) {
		result.Status = "warning"
		if kind == "power" {
			result.Message = stringPtr(fmt.Sprintf("电源冗余降级（共 %d 个电源，正常 %d 个），请检查备用/休眠电源及供电线路", total, normal))
			return
		}
		result.Message = stringPtr(fmt.Sprintf("%d 个%s存在告警状态（%s），请现场核查",
			summary.Warning, label, strings.Join(summary.WarningIndexes, "、")))
		return
	}

	result.Status = "pass"
	message := fmt.Sprintf("%d 个%s状态正常", normal, label)
	if unknown > 0 {
		message += fmt.Sprintf("；另有 %d 个状态码未知（%s），未参与判定",
			unknown, strings.Join(unknownCodes, "、"))
	}
	result.Message = stringPtr(message)
}

// checkPowerStatusMetric 先检查 SNMP 是否已采到已知状态的电源组件；
// 缺失或全 unknown 时按设备 CLI 凭据自动回退至只读 CLI（display power / display device）；
// 对明确为内置固定电源的华为系机型在无电源数据时标记为 not_applicable 并给出可操作指引。
func (h InspectionHandler) checkPowerStatusMetric(
	ctx context.Context,
	result *inspection.Result,
	device *devices.Device,
	snmpMetrics *devices.SNMPMetrics,
	config map[string]interface{},
) {
	if hasKnownPowerComponents(snmpMetrics, config) {
		h.checkComponentStatusMetric(result, snmpMetrics, config, "power", "电源")
		return
	}

	effectiveVendor := resolveEffectiveDeviceVendor(device, snmpMetrics)
	effectiveModel := resolveEffectiveDeviceModel(device, snmpMetrics)

	var (
		cliConfigured bool
		cliErr        error
	)
	if device != nil {
		if _, ok := devices.BuildDeviceCLITarget(device); ok {
			cliConfigured = true
			cliPowers, cliSource, err := devices.CollectPowerComponentsViaCLI(
				ctx, device, effectiveVendor, h.HostKeys, h.CLIShellRunner, 10*time.Second,
			)
			cliErr = err
			if len(cliPowers) > 0 && (!hasPowerComponents(snmpMetrics) || hasKnownPowerInSlice(cliPowers, config)) {
				mergedMetrics := replacePowerComponentsCopy(snmpMetrics, cliPowers)
				h.checkComponentStatusMetric(result, mergedMetrics, config, "power", "电源")
				if result.Message != nil && cliSource != "" {
					msg := *result.Message + fmt.Sprintf("（通过 CLI %s 回退采集）", cliSource)
					result.Message = &msg
				}
				if cliSource != "" {
					result.Details = addDetailsField(result.Details, "collection_source", "cli:"+cliSource)
				}
				return
			}
		}
	}

	h.checkComponentStatusMetric(result, snmpMetrics, config, "power", "电源")
	if !hasPowerComponents(snmpMetrics) && devices.IsHuaweiBuiltinFixedPowerModel(effectiveVendor, effectiveModel) {
		result.Status = "not_applicable"
		result.ActualValue = stringPtr("内置固定电源（无独立电源 SNMP MIB）")
		switch {
		case !cliConfigured:
			result.Message = stringPtr(fmt.Sprintf(
				"机型 %s 采用内置固定电源，华为 hwPwrStatusTable MIB 官方不支持采集内置电源状态；如需采集电源状态，请为设备配置 SSH/Telnet 凭据以自动回退 CLI（display power / display device）",
				effectiveModel,
			))
		case cliErr != nil:
			result.Message = stringPtr(fmt.Sprintf(
				"机型 %s 采用内置固定电源，华为 hwPwrStatusTable MIB 官方不支持采集内置电源状态；已尝试 CLI 回退采集失败：%s",
				effectiveModel, sanitizeCLIError(cliErr, device),
			))
		default:
			result.Message = stringPtr(fmt.Sprintf(
				"机型 %s 采用内置固定电源，华为 hwPwrStatusTable MIB 官方不支持采集内置电源状态；已尝试 CLI 回退采集但未解析到电源状态",
				effectiveModel,
			))
		}
		return
	}

	if cliConfigured && cliErr != nil && result.Message != nil {
		msg := *result.Message + fmt.Sprintf("；CLI 回退失败：%s", sanitizeCLIError(cliErr, device))
		result.Message = &msg
	}
}

func hasPowerComponents(metrics *devices.SNMPMetrics) bool {
	if metrics == nil {
		return false
	}
	for _, comp := range metrics.Components {
		if strings.ToLower(strings.TrimSpace(comp.Kind)) == "power" {
			return true
		}
	}
	return false
}

func hasKnownPowerComponents(metrics *devices.SNMPMetrics, config map[string]interface{}) bool {
	if metrics == nil {
		return false
	}
	return hasKnownPowerInSlice(metrics.Components, config)
}

func hasKnownPowerInSlice(items []devices.ComponentStatusMetrics, config map[string]interface{}) bool {
	useStatusLevel := !hasCustomComponentStateConfig(config)
	normalStates := componentStateCodes(config, "normal_states", defaultComponentNormalStates)
	abnormalStates := componentStateCodes(config, "abnormal_states", defaultComponentAbnormalStates)

	for _, comp := range items {
		if strings.ToLower(strings.TrimSpace(comp.Kind)) != "power" {
			continue
		}
		if useStatusLevel && strings.TrimSpace(comp.StatusLevel) != "" {
			if strings.ToLower(strings.TrimSpace(comp.StatusLevel)) != "unknown" {
				return true
			}
			continue
		}
		if comp.State == nil {
			continue
		}
		state := float64(*comp.State)
		if containsFloat(normalStates, state) || containsFloat(abnormalStates, state) {
			return true
		}
	}
	return false
}

func replacePowerComponentsCopy(base *devices.SNMPMetrics, cliPowers []devices.ComponentStatusMetrics) *devices.SNMPMetrics {
	merged := &devices.SNMPMetrics{}
	if base != nil {
		*merged = *base
	}
	components := make([]devices.ComponentStatusMetrics, 0, len(merged.Components)+len(cliPowers))
	for _, comp := range merged.Components {
		if strings.ToLower(strings.TrimSpace(comp.Kind)) == "power" {
			continue
		}
		components = append(components, comp)
	}
	components = append(components, cliPowers...)
	merged.Components = components
	return merged
}

func resolveEffectiveDeviceVendor(device *devices.Device, metrics *devices.SNMPMetrics) string {
	if metrics != nil && metrics.Diagnostics != nil {
		if v := strings.TrimSpace(metrics.Diagnostics.EffectiveVendor); v != "" {
			return v
		}
	}
	if device != nil {
		return strings.TrimSpace(device.Vendor)
	}
	return ""
}

func resolveEffectiveDeviceModel(device *devices.Device, metrics *devices.SNMPMetrics) string {
	if metrics != nil && metrics.Model != nil {
		if m := strings.TrimSpace(*metrics.Model); m != "" {
			return m
		}
	}
	if device != nil && device.Model != nil {
		return strings.TrimSpace(*device.Model)
	}
	return ""
}

func addDetailsField(raw datatypes.JSON, key string, value interface{}) datatypes.JSON {
	payload := make(map[string]interface{})
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &payload); err != nil {
			payload = make(map[string]interface{})
		}
	}
	payload[key] = value
	return encodeDetailsPayload(payload)
}

func sanitizeCLIError(err error, device *devices.Device) string {
	if err == nil {
		return ""
	}
	msg := strings.NewReplacer("\r", " ", "\n", " ").Replace(err.Error())
	if device != nil {
		secretsToMask := collectDeviceSecrets(device)
		for _, sec := range secretsToMask {
			msg = strings.ReplaceAll(msg, sec, "***")
		}
	}
	msg = strings.TrimSpace(msg)
	runes := []rune(msg)
	const maxLen = 120
	if len(runes) > maxLen {
		return string(runes[:maxLen-3]) + "..."
	}
	return msg
}

func collectDeviceSecrets(device *devices.Device) []string {
	candidates := make([]string, 0, 8)
	add := func(s string) {
		if len(s) >= 3 {
			candidates = append(candidates, s)
		}
	}
	if device.SshPassword != nil {
		add(*device.SshPassword)
	}
	if device.TelnetPassword != nil {
		add(*device.TelnetPassword)
	}
	if device.EnablePassword != nil {
		add(*device.EnablePassword)
	}
	if device.SnmpCommunity != nil {
		add(*device.SnmpCommunity)
	}
	privKey, passphrase := device.SSHKeyCredentials()
	add(passphrase)
	if privKey != "" {
		add(privKey)
		for _, line := range strings.Split(privKey, "\n") {
			trimmed := strings.TrimSpace(line)
			if len(trimmed) >= 6 {
				candidates = append(candidates, trimmed)
			}
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		return len(candidates[i]) > len(candidates[j])
	})
	return candidates
}

// ---------------------------------------------------------------------------
// PoE 供电
// ---------------------------------------------------------------------------

// buildPoEDetails 生成 PoE 供电明细载荷，按端口消耗功率降序排列。
func buildPoEDetails(ports []devices.PoEPortMetrics, remainingPower *float64, remainingUnit string, warning, critical float64) datatypes.JSON {
	sortedPorts := make([]devices.PoEPortMetrics, len(ports))
	copy(sortedPorts, ports)
	sort.SliceStable(sortedPorts, func(i, j int) bool {
		var pi, pj float64
		if sortedPorts[i].ConsumingPower != nil {
			pi = *sortedPorts[i].ConsumingPower
		}
		if sortedPorts[j].ConsumingPower != nil {
			pj = *sortedPorts[j].ConsumingPower
		}
		return pi > pj
	})
	totalConsuming := 0.0
	for _, p := range sortedPorts {
		if p.ConsumingPower != nil {
			totalConsuming += *p.ConsumingPower
		}
	}
	unit := remainingUnit
	if unit == "" {
		unit = "W"
	}
	payload := map[string]interface{}{
		"kind":                  "poe",
		"total_ports":           len(sortedPorts),
		"total_consuming_power": totalConsuming,
		"remaining_power":       remainingPower,
		"remaining_unit":        unit,
		"warning_threshold":     warning,
		"critical_threshold":    critical,
		"ports":                 sortedPorts,
	}
	if remainingPower != nil {
		for k, v := range thresholdDetailsPayload("poe", warning, critical, unit) {
			payload[k] = v
		}
	}
	return encodeDetailsPayload(payload)
}

// checkPoEMetric 检查 PoE 供电余量。
//
// 分厂商降级：H3C 上报 PSE 剩余保障功率，可直接判定「还能不能再接设备」；
// 华为只上报端口消耗功率、没有系统额定总功率，算不出使用率，此时退化为纯展示
// ——硬判会是无根据的猜测。定位与「带宽吞吐量」项相同。
func (h InspectionHandler) checkPoEMetric(result *inspection.Result, metrics *devices.SNMPMetrics, bounds thresholdBounds) {
	warning, critical := bounds.resolve(30, 10)
	result.ExpectedValue = stringPtr(fmt.Sprintf("PSE 剩余保障功率 > %gW（警告 <=%gW，故障 <=%gW）", warning, warning, critical))
	result.Details = buildThresholdDetails("poe", warning, critical, "W")

	if metrics == nil || (len(metrics.PoE.Ports) == 0 && metrics.PoE.RemainingPower == nil) {
		result.Status = "skip"
		result.Message = stringPtr("设备未上报 PoE 供电数据（非 PoE 设备或不支持对应 MIB）")
		return
	}

	result.Details = buildPoEDetails(metrics.PoE.Ports, metrics.PoE.RemainingPower, metrics.PoE.RemainingUnit, warning, critical)

	totalConsuming := 0.0
	for _, port := range metrics.PoE.Ports {
		if port.ConsumingPower != nil {
			totalConsuming += *port.ConsumingPower
		}
	}

	topPortSuffix := formatPoETopPortSuffix(metrics.PoE.Ports)
	if metrics.PoE.RemainingPower == nil {
		// 只有端口功率：纯展示
		result.ExpectedValue = stringPtr("仅采集展示（该设备未上报 PSE 剩余保障功率，无法计算供电余量）")
		actual := fmt.Sprintf("%d 个端口在供电，合计消耗 %.1fW", len(metrics.PoE.Ports), totalConsuming)
		result.ActualValue = &actual
		result.Status = "pass"
		result.Message = stringPtr(fmt.Sprintf(
			"已采集 %d 个 PoE 端口功率；该设备未上报剩余保障功率，无法判定供电余量，仅作展示%s", len(metrics.PoE.Ports), topPortSuffix))
		return
	}

	remaining := *metrics.PoE.RemainingPower
	unit := metrics.PoE.RemainingUnit
	if unit == "" {
		unit = "W"
	}
	actual := fmt.Sprintf("剩余保障功率 %.1f%s；%d 个端口在供电", remaining, unit, len(metrics.PoE.Ports))
	result.ActualValue = &actual

	switch {
	case remaining <= critical:
		result.Status = "fail"
		result.Message = stringPtr(fmt.Sprintf(
			"PoE 剩余保障功率仅 %.1f%s，已低于故障阈值 %g%s，新接入的 AP 或 IP 话机将无法上电%s",
			remaining, unit, critical, unit, topPortSuffix))
	case remaining <= warning:
		result.Status = "warning"
		result.Message = stringPtr(fmt.Sprintf(
			"PoE 剩余保障功率 %.1f%s，低于警告阈值 %g%s，扩容前请评估供电预算%s",
			remaining, unit, warning, unit, topPortSuffix))
	default:
		result.Status = "pass"
		result.Message = stringPtr(fmt.Sprintf("PoE 剩余保障功率 %.1f%s，供电余量充足%s", remaining, unit, topPortSuffix))
	}
}

// ---------------------------------------------------------------------------
// 光模块光功率
// ---------------------------------------------------------------------------

// opticalModuleEntry 是光模块明细的一行。
//
// 电压与偏置电流不是凑数：收光偏低有链路侧（光纤衰耗、接头脏污）与模块侧
// （激光器老化）两种成因，偏置电流升高而发光下降指向后者。这是「换模块」
// 还是「查光纤」的判断依据，只给一个收光值无从区分。
type opticalModuleEntry struct {
	Index           string   `json:"index"`
	Name            string   `json:"name,omitempty"`
	VendorSN        string   `json:"vendor_sn,omitempty"`
	Verdict         string   `json:"verdict"`
	RxPower         float64  `json:"rx_power"`
	RxPowerUnit     string   `json:"rx_power_unit"`
	TxPower         *float64 `json:"tx_power,omitempty"`
	TxPowerUnit     string   `json:"tx_power_unit,omitempty"`
	Temperature     *float64 `json:"temperature,omitempty"`
	TemperatureUnit string   `json:"temperature_unit,omitempty"`
	Voltage         *float64 `json:"voltage,omitempty"`
	VoltageUnit     string   `json:"voltage_unit,omitempty"`
	BiasCurrent     *float64 `json:"bias_current,omitempty"`
	BiasCurrentUnit string   `json:"bias_current_unit,omitempty"`
	VerdictReason   string   `json:"verdict_reason,omitempty"`
}

// opticalPowerSummary 光模块收光功率汇总。
type opticalPowerSummary struct {
	Total        int
	Evaluated    int
	OverWarning  int // 低于/高于阈值或高温告警（含故障）
	OverCritical int
	Worst        float64
	WorstName    string
	Entries      []opticalModuleEntry
	Skipped      []interfaceUtilizationSkipped
	Offenders    []string // 供消息摘要，已按最坏优先排序
}

// normalizeOpticalPowerDBm 将 uW 单位的光功率按华为/行业标准公式转换为 dBm。
// 公式：uW = (10^(dBm/10)) * 1000 => dBm = 10 * log10(uW / 1000)。
func normalizeOpticalPowerDBm(power float64, unit string) (float64, string, bool) {
	trimmed := strings.TrimSpace(unit)
	if strings.EqualFold(trimmed, "0.1uW") {
		power = power / 10.0
		trimmed = "uW"
	}
	if strings.EqualFold(trimmed, "uW") {
		if power <= 0 {
			return 0, "dBm", false
		}
		dbm := 10 * math.Log10(power/1000.0)
		dbm = math.Round(dbm*100) / 100
		return dbm, "dBm", true
	}
	if trimmed == "" {
		trimmed = "dBm"
	}
	return power, trimmed, true
}

// summarizeOpticalModules 逐模块判定收光功率、过载与温度。
func summarizeOpticalModules(modules []devices.OpticalTransceiverMetrics, th opticalEvalThresholds) opticalPowerSummary {
	summary := opticalPowerSummary{Total: len(modules)}
	entries := make([]opticalModuleEntry, 0, len(modules))

	for _, module := range modules {
		displayName := opticalDisplayName(module)
		if module.RxPower == nil {
			summary.Skipped = append(summary.Skipped, interfaceUtilizationSkipped{
				Name: displayName, Reason: "设备未上报收光功率（该模块不支持 DDM 或未插入光纤）",
			})
			continue
		}

		rx, unit, ok := normalizeOpticalPowerDBm(*module.RxPower, module.RxPowerUnit)
		if !ok {
			summary.Skipped = append(summary.Skipped, interfaceUtilizationSkipped{
				Name: displayName, Reason: "设备未上报有效收光功率（无光信号或不支持 DDM）",
			})
			continue
		}

		summary.Evaluated++
		if summary.Evaluated == 1 || rx < summary.Worst {
			summary.Worst = rx
			summary.WorstName = displayName
		}

		verdict, reason := evaluateOpticalModule(module, rx, th)
		if verdict == rowVerdictFail {
			summary.OverCritical++
			summary.OverWarning++
		} else if verdict == rowVerdictWarning {
			summary.OverWarning++
		}

		var txPtr *float64
		txUnit := ""
		if module.TxPower != nil {
			if txVal, normalizedTxUnit, txOK := normalizeOpticalPowerDBm(*module.TxPower, module.TxPowerUnit); txOK {
				txPtr = &txVal
				txUnit = normalizedTxUnit
			}
		}

		entries = append(entries, opticalModuleEntry{
			Index: module.Index, Name: strings.TrimSpace(module.Name), VendorSN: strings.TrimSpace(module.VendorSN),
			Verdict: verdict, VerdictReason: reason,
			RxPower: rx, RxPowerUnit: unit, TxPower: txPtr, TxPowerUnit: txUnit,
			Temperature: module.Temperature, TemperatureUnit: module.TemperatureUnit,
			Voltage: module.Voltage, VoltageUnit: module.VoltageUnit,
			BiasCurrent: module.BiasCurrent, BiasCurrentUnit: module.BiasCurrentUnit,
		})
	}

	sort.SliceStable(entries, func(i, j int) bool {
		if rowVerdictRank(entries[i].Verdict) != rowVerdictRank(entries[j].Verdict) {
			return rowVerdictRank(entries[i].Verdict) < rowVerdictRank(entries[j].Verdict)
		}
		return entries[i].RxPower < entries[j].RxPower
	})
	summary.Entries = entries

	offenders := make([]string, 0, summary.OverWarning)
	for _, entry := range entries {
		if entry.Verdict == rowVerdictPass {
			continue
		}
		label := entry.Index
		if entry.Name != "" {
			label = entry.Name
		}
		if entry.VerdictReason != "" {
			offenders = append(offenders, fmt.Sprintf("%s(%.1f%s, %s)", label, entry.RxPower, entry.RxPowerUnit, entry.VerdictReason))
		} else {
			offenders = append(offenders, fmt.Sprintf("%s(%.1f%s)", label, entry.RxPower, entry.RxPowerUnit))
		}
	}
	summary.Offenders = offenders
	return summary
}

// buildOpticalPowerDetails 生成光模块的逐模块明细载荷。
func buildOpticalPowerDetails(summary opticalPowerSummary, warning, critical float64) datatypes.JSON {
	payload := map[string]interface{}{
		"kind":               "optical_power",
		"total":              summary.Total,
		"evaluated":          summary.Evaluated,
		"over_warning":       summary.OverWarning,
		"over_critical":      summary.OverCritical,
		"warning_threshold":  warning,
		"critical_threshold": critical,
		"modules":            summary.Entries,
		"skipped":            summary.Skipped,
	}
	if summary.Entries == nil {
		payload["modules"] = []opticalModuleEntry{}
	}
	if summary.Skipped == nil {
		payload["skipped"] = []interfaceUtilizationSkipped{}
	}
	for key, value := range thresholdDetailsPayload("optical_power", warning, critical, "dBm") {
		payload[key] = value
	}
	return encodeDetailsPayload(payload)
}

// checkOpticalPowerMetric 检查光模块收发光功率及过载/高温诊断。
func (h InspectionHandler) checkOpticalPowerMetric(result *inspection.Result, metrics *devices.SNMPMetrics, config map[string]interface{}, bounds thresholdBounds) {
	// 默认区间取通用光模块的可接受下限；不同型号差异较大，模板可覆盖
	warning, critical := bounds.resolve(-25, -30)
	th := resolveOpticalThresholds(config, warning, critical)
	result.ExpectedValue = stringPtr(fmt.Sprintf("收光功率 (%gdBm ~ %gdBm]，温度 < %g°C（警告 <=%gdBm/≥%gdBm/≥%g°C，故障 <=%gdBm/≥%gdBm/≥%g°C）",
		warning, th.highWarn, th.tempWarn, warning, th.highWarn, th.tempWarn, critical, th.highCrit, th.tempCrit))
	result.Details = buildThresholdDetails("optical_power", warning, critical, "dBm")

	if metrics == nil || len(metrics.OpticalTransceivers) == 0 {
		result.Status = "skip"
		result.Message = stringPtr("设备未上报光模块诊断数据（纯电口设备或不支持 DDM）")
		return
	}

	summary := summarizeOpticalModules(metrics.OpticalTransceivers, th)
	result.Details = buildOpticalPowerDetails(summary, warning, critical)

	if summary.Evaluated == 0 {
		result.Status = "skip"
		result.Message = stringPtr(fmt.Sprintf("采集到 %d 个光模块，但均未上报收光功率", summary.Total))
		return
	}

	actual := fmt.Sprintf("已评估 %d 个光模块；最低收光 %.1fdBm（%s）；异常 %d 个",
		summary.Evaluated, summary.Worst, summary.WorstName, summary.OverWarning)
	result.ActualValue = &actual

	shown := summary.Offenders
	if len(shown) > utilizationTopOffenderLimit {
		shown = shown[:utilizationTopOffenderLimit]
	}

	switch {
	case summary.OverCritical > 0:
		result.Status = "fail"
		result.Message = stringPtr(fmt.Sprintf(
			"%d 个光模块光功率或温度达到故障阈值（<%gdBm / ≥%gdBm / ≥%g°C），请尽快排查：%s",
			summary.OverCritical, critical, th.highCrit, th.tempCrit, strings.Join(shown, "、")))
	case summary.OverWarning > 0:
		result.Status = "warning"
		result.Message = stringPtr(fmt.Sprintf(
			"%d 个光模块光功率或温度超过警告阈值，建议核查光纤衰耗、光衰器或模块散热：%s",
			summary.OverWarning, strings.Join(shown, "、")))
	default:
		result.Status = "pass"
		result.Message = stringPtr(fmt.Sprintf("已评估 %d 个光模块，收光功率与温度均在正常区间（最低收光 %.1fdBm）",
			summary.Evaluated, summary.Worst))
	}
}

// ---------------------------------------------------------------------------
// BGP 邻居
// ---------------------------------------------------------------------------

// bgpEstablishedState 是 BGP FSM 的 established 状态码（RFC 4271）。
const bgpEstablishedState = 6

// bgpFlappingThresholdSeconds 判定「近期震荡」的建立时长下限。
// 会话建立不足一小时，说明它在巡检窗口内刚重建过。
const bgpFlappingThresholdSeconds = 3600

// bgpPeerEntry 是 BGP 邻居明细的一行。
//
// LastError 是排障的起点：「hold timer expired」指向链路质量或设备负载，
// 「authentication failure」指向配置。这条信息只有 BGP MIB 有，
// 丢了就得登设备现查。
type bgpPeerEntry struct {
	Index              string `json:"index"`
	Verdict            string `json:"verdict"`
	State              *int   `json:"state,omitempty"`
	StateLabel         string `json:"state_label,omitempty"`
	EstablishedSeconds *int64 `json:"established_seconds,omitempty"`
	LastError          string `json:"last_error,omitempty"`
}

// bgpPeersSummary BGP 邻居汇总。
type bgpPeersSummary struct {
	Total       int
	Established int
	Down        []string
	Flapping    []string
	Entries     []bgpPeerEntry
}

// summarizeBGPPeers 逐邻居判定状态。
func summarizeBGPPeers(peers []devices.BGPNeighborMetrics) bgpPeersSummary {
	summary := bgpPeersSummary{
		Total:    len(peers),
		Down:     make([]string, 0),
		Flapping: make([]string, 0),
	}
	entries := make([]bgpPeerEntry, 0, len(peers))

	for _, peer := range peers {
		entry := bgpPeerEntry{
			Index: peer.Index, State: peer.State, StateLabel: strings.TrimSpace(peer.StateLabel),
			EstablishedSeconds: peer.EstablishedTime,
		}
		if peer.LastError != nil {
			entry.LastError = strings.TrimSpace(*peer.LastError)
		}

		switch {
		case peer.State == nil:
			// 未上报状态码的邻居不作判定，但要在明细里留一行：
			// total 计了它，清单里却没有会让读者以为报告漏了。
			entry.Verdict = rowVerdictSkip
		case *peer.State != bgpEstablishedState:
			entry.Verdict = rowVerdictFail
			label := entry.StateLabel
			if label == "" {
				label = fmt.Sprintf("状态码 %d", *peer.State)
			}
			summary.Down = append(summary.Down, fmt.Sprintf("%s(%s)", peer.Index, label))
		default:
			summary.Established++
			entry.Verdict = rowVerdictPass
			if peer.EstablishedTime != nil && *peer.EstablishedTime < bgpFlappingThresholdSeconds {
				entry.Verdict = rowVerdictWarning
				summary.Flapping = append(summary.Flapping, fmt.Sprintf("%s(%d 秒)", peer.Index, *peer.EstablishedTime))
			}
		}
		entries = append(entries, entry)
	}

	sort.SliceStable(entries, func(i, j int) bool {
		return rowVerdictRank(entries[i].Verdict) < rowVerdictRank(entries[j].Verdict)
	})
	summary.Entries = entries
	return summary
}

// buildBGPPeersDetails 生成 BGP 邻居的逐邻居明细载荷。
func buildBGPPeersDetails(summary bgpPeersSummary) datatypes.JSON {
	payload := map[string]interface{}{
		"kind":        "bgp_peers",
		"total":       summary.Total,
		"established": summary.Established,
		"down":        len(summary.Down),
		"flapping":    len(summary.Flapping),
		// 「建立时长 120 秒」本身不说明问题，得知道判定线在哪。
		// 报告要能写出「低于 3600 秒视为近期重建」，这个常量必须随载荷下发。
		"flapping_threshold_seconds": bgpFlappingThresholdSeconds,
		"peers":                      summary.Entries,
	}
	if summary.Entries == nil {
		payload["peers"] = []bgpPeerEntry{}
	}
	return encodeDetailsPayload(payload)
}

// checkBGPPeersMetric 检查 BGP 邻居状态。
//
// 两类问题都要抓：非 Established 的邻居直接造成路由黑洞；而 Established 但
// 建立时长很短的邻居说明会话在反复重建——后者更隐蔽，巡检那一刻看着正常，
// 实际一直在震荡。
func (h InspectionHandler) checkBGPPeersMetric(result *inspection.Result, metrics *devices.SNMPMetrics) {
	result.ExpectedValue = stringPtr("全部 BGP 邻居处于 Established 且会话稳定")

	if metrics == nil || len(metrics.BGPPeers) == 0 {
		result.Status = "skip"
		result.Message = stringPtr("设备未上报 BGP 邻居信息（未配置 BGP 或不支持对应 MIB）")
		return
	}

	summary := summarizeBGPPeers(metrics.BGPPeers)
	result.Details = buildBGPPeersDetails(summary)

	total := summary.Total
	down := summary.Down
	flapping := summary.Flapping

	actual := fmt.Sprintf("共 %d 个邻居；未建立 %d 个，近期重建 %d 个", total, len(down), len(flapping))
	result.ActualValue = &actual

	if len(down) > 0 {
		result.Status = "fail"
		result.Message = stringPtr(fmt.Sprintf(
			"%d 个 BGP 邻居未处于 Established，相关路由不可用：%s", len(down), strings.Join(down, "、")))
		return
	}
	if len(flapping) > 0 {
		result.Status = "warning"
		result.Message = stringPtr(fmt.Sprintf(
			"%d 个邻居建立时间不足 1 小时，会话可能在反复重建：%s", len(flapping), strings.Join(flapping, "、")))
		return
	}

	result.Status = "pass"
	result.Message = stringPtr(fmt.Sprintf("%d 个 BGP 邻居均处于 Established 且会话稳定", total))
}

// ---------------------------------------------------------------------------
// 固件版本
// ---------------------------------------------------------------------------

// checkFirmwareVersionMetric 采集设备型号、固件版本与补丁版本。
//
// 恒判 pass，只做展示不做判定：版本是否合规取决于厂商推荐版本列表与安全公告，
// 这些信息不在系统内，硬编码判定规则会很快过期。作用是让巡检报告自带版本清单，
// 便于事后比对。
func (h InspectionHandler) checkFirmwareVersionMetric(result *inspection.Result, metrics *devices.SNMPMetrics) {
	result.ExpectedValue = stringPtr("仅采集展示，不做合规判定")

	if metrics == nil || (metrics.Model == nil && metrics.FirmwareVersion == nil && metrics.PatchVersion == nil) {
		result.Status = "skip"
		result.Message = stringPtr("未采集到设备型号、固件版本与补丁版本")
		return
	}

	model := "未知"
	if metrics.Model != nil && strings.TrimSpace(*metrics.Model) != "" {
		model = strings.TrimSpace(*metrics.Model)
	}
	version := "未知"
	if metrics.FirmwareVersion != nil && strings.TrimSpace(*metrics.FirmwareVersion) != "" {
		version = strings.TrimSpace(*metrics.FirmwareVersion)
	}

	patch := ""
	if metrics.PatchVersion != nil && strings.TrimSpace(*metrics.PatchVersion) != "" {
		patch = strings.TrimSpace(*metrics.PatchVersion)
	} else if extracted := devices.ExtractPatchVersion("", version); extracted != "" {
		patch = extracted
	} else {
		patch = "无"
	}

	actual := fmt.Sprintf("%s / %s / 补丁: %s", model, version, patch)
	result.ActualValue = &actual
	result.Status = "pass"
	result.Message = stringPtr(fmt.Sprintf("型号 %s，软件版本 %s，补丁版本 %s；请对照厂商推荐版本与安全公告自行评估", model, version, patch))
	result.Details = marshalDetails(map[string]interface{}{"kind": "firmware_version", "model": model, "firmware_version": version, "patch_version": patch})
}

// checkLLDPNeighborsMetric 检查 LLDP 协议运行状态与拓扑连线。
func (h InspectionHandler) checkLLDPNeighborsMetric(result *inspection.Result, metrics *devices.SNMPMetrics, config map[string]interface{}) {
	result.ExpectedValue = stringPtr("LLDP 协议正常启用且拓扑连接正常")

	if metrics == nil || (!metrics.LLDPAvailable && metrics.LLDPStatus == "") {
		result.Status = "skip"
		result.Message = stringPtr("无法获取 LLDP 邻居数据")
		return
	}

	minNeighbors := 0
	if config != nil {
		if v, ok := config["min_neighbors"]; ok {
			switch n := v.(type) {
			case int:
				minNeighbors = n
			case int64:
				minNeighbors = int(n)
			case float64:
				minNeighbors = int(n)
			}
		}
	}

	entries := make([]map[string]interface{}, 0, len(metrics.Neighbors))
	for _, m := range metrics.Neighbors {
		localPort := m.LocalPortDesc
		if localPort == "" {
			localPort = m.LocalPortID
		}
		if localPort == "" && m.LocalPortNum > 0 {
			localPort = fmt.Sprintf("port%d", m.LocalPortNum)
		}
		remotePort := m.RemotePortDesc
		if remotePort == "" {
			remotePort = m.RemotePortID
		}
		entries = append(entries, map[string]interface{}{
			"local_port":        localPort,
			"remote_sys_name":   m.RemoteSysName,
			"remote_port":       remotePort,
			"remote_mgmt_ip":    m.RemoteMgmtIP,
			"remote_chassis_id": m.RemoteChassisID,
		})
	}

	payload := map[string]interface{}{
		"kind":      "lldp_neighbors",
		"status":    string(metrics.LLDPStatus),
		"total":     len(entries),
		"neighbors": entries,
	}
	result.Details = encodeDetailsPayload(payload)

	switch metrics.LLDPStatus {
	case devices.LLDPStatusDisabled:
		result.Status = "warning"
		actual := fmt.Sprintf("LLDP 未启用（0 个邻居）")
		result.ActualValue = &actual
		result.Message = stringPtr("设备全局未启用 LLDP 服务，无法发现链路拓扑")
	case devices.LLDPStatusMIBUnreachable:
		result.Status = "skip"
		actual := "LLDP-MIB 不可读"
		result.ActualValue = &actual
		result.Message = stringPtr("设备 SNMP 视图未放行 LLDP-MIB(1.0.8802) 或设备不支持")
	default:
		count := len(entries)
		actual := fmt.Sprintf("已发现 %d 个邻居", count)
		result.ActualValue = &actual
		if minNeighbors > 0 && count < minNeighbors {
			result.Status = "warning"
			result.Message = stringPtr(fmt.Sprintf("已发现 %d 个 LLDP 邻居，低于配置的最小邻居数 %d", count, minNeighbors))
		} else {
			result.Status = "pass"
			if count > 0 {
				result.Message = stringPtr(fmt.Sprintf("LLDP 运行正常，已发现 %d 个邻居", count))
			} else {
				result.Message = stringPtr("LLDP 运行正常，当前未发现邻居设备（接入终端端口未启用 LLDP 属正常）")
			}
		}
	}
}

// checkSTPStatusMetric 检查生成树（STP）运行状态与拓扑稳定性。
func (h InspectionHandler) checkSTPStatusMetric(result *inspection.Result, metrics *devices.SNMPMetrics, bounds thresholdBounds) {
	warningThreshold, criticalThreshold := bounds.resolve(3600, 300)
	result.ExpectedValue = stringPtr(fmt.Sprintf("距上次拓扑变更 > %.0f 秒（警告 <=%.0f秒，故障 <=%.0f秒）",
		warningThreshold, warningThreshold, criticalThreshold))
	result.Details = buildThresholdDetails("stp_status", warningThreshold, criticalThreshold, "s")

	if metrics == nil || (metrics.STP.ProtocolSpec == nil && metrics.STP.TimeSinceTopologyChange == nil && metrics.STP.TopChanges == nil) {
		result.Status = "skip"
		result.Message = stringPtr("设备未上报生成树(STP)数据（可能未启用生成树或不支持 BRIDGE-MIB）")
		return
	}

	result.Details = buildSTPStatusDetails(metrics.STP, warningThreshold, criticalThreshold)
	metaSummary := appendSTPMetadataSummary(metrics.STP)

	if metrics.STP.ProtocolSpec != nil && *metrics.STP.ProtocolSpec == 1 && (metrics.STP.TopChanges == nil || *metrics.STP.TopChanges == 0) {
		result.Status = "skip"
		actual := "协议未启用"
		result.ActualValue = &actual
		result.Message = stringPtr("设备生成树协议未启用（dot1dStpProtocolSpecification=none）")
		return
	}

	if metrics.STP.TopChanges != nil && *metrics.STP.TopChanges == 0 {
		actual := "累计变更 0 次" + metaSummary
		result.ActualValue = &actual
		result.Status = "pass"
		result.Message = stringPtr("生成树运行稳定，自上电以来未发生过拓扑变更（累计变更 0 次）" + metaSummary)
		return
	}

	if metrics.STP.TimeSinceTopologyChange == nil {
		if metrics.STP.TopChanges != nil {
			actual := fmt.Sprintf("累计变更 %d 次%s", *metrics.STP.TopChanges, metaSummary)
			result.ActualValue = &actual
			result.Status = "pass"
			result.Message = stringPtr(fmt.Sprintf("生成树运行中，累计变更 %d 次（未上报距上次变更时间）%s", *metrics.STP.TopChanges, metaSummary))
		} else {
			result.Status = "skip"
			result.Message = stringPtr("未上报生成树拓扑变更时间")
		}
		return
	}

	sec := *metrics.STP.TimeSinceTopologyChange
	durStr := formatSTPDuration(sec)
	topChangesStr := ""
	if metrics.STP.TopChanges != nil {
		topChangesStr = fmt.Sprintf("；累计变更 %d 次", *metrics.STP.TopChanges)
	}
	actual := fmt.Sprintf("距上次变更 %s（%d 秒）%s%s", durStr, sec, topChangesStr, metaSummary)
	result.ActualValue = &actual

	switch {
	case float64(sec) <= criticalThreshold:
		result.Status = "fail"
		result.Message = stringPtr(fmt.Sprintf("生成树近期发生拓扑震荡：距上次变更仅 %s（%d 秒，故障阈值 <=%.0f 秒）%s%s，可能存在二层链路频繁抖动或环路",
			durStr, sec, criticalThreshold, topChangesStr, metaSummary))
	case float64(sec) <= warningThreshold:
		result.Status = "warning"
		result.Message = stringPtr(fmt.Sprintf("生成树发生过拓扑变更：距上次变更 %s（%d 秒，警告阈值 <=%.0f 秒）%s%s，建议排查二层网络稳定性",
			durStr, sec, warningThreshold, topChangesStr, metaSummary))
	default:
		result.Status = "pass"
		result.Message = stringPtr(fmt.Sprintf("生成树拓扑稳定：距上次变更 %s（%d 秒，> %.0f 秒）%s%s",
			durStr, sec, warningThreshold, topChangesStr, metaSummary))
	}
}

// ---------------------------------------------------------------------------
// 接口健康类检查（错包 / 丢弃 / 管理状态 / 双工）
// ---------------------------------------------------------------------------

// interfaceRatioEntry 单个接口的计数器比率明细。
type interfaceRatioEntry struct {
	Name      string  `json:"name"`
	Alias     string  `json:"alias,omitempty"`
	Direction string  `json:"direction"`
	Percent   float64 `json:"percent"`
	Count     uint64  `json:"count"`
	Packets   uint64  `json:"packets"`
}

// interfaceRatioSummary 逐接口计数器比率统计，错包与丢弃共用。
type interfaceRatioSummary struct {
	Total        int
	Evaluated    int
	OverWarning  int
	OverCritical int
	Peak         interfaceRatioEntry
	Entries      []interfaceRatioEntry
	Skipped      []interfaceUtilizationSkipped
}

func interfaceSkipReason(iface devices.InterfaceMetrics, fallback string) string {
	if iface.IsUp != nil && !*iface.IsUp {
		return "接口未 UP"
	}
	return fallback
}

// summarizeInterfaceCounterRatio 逐接口计算「计数器 / (计数器 + 包数)」的累计比率。
//
// 用累计比率而非采样速率：巡检是周期性体检而非实时监控，「这个口自上电以来错了
// 千分之三」正是体检该给的结论；且累计比率不依赖上次采样基线，首轮就能出结果。
// 代价是历史一次性故障会长期留痕，因此 details 里同时给出原始计数与包数，
// 让读者能自行判断是陈年旧账还是正在恶化。
//
// pick 返回该接口入/出方向的计数器与包数，nil 表示该方向无数据。
func summarizeInterfaceCounterRatio(
	interfaces []devices.InterfaceMetrics,
	warning, critical float64,
	pick func(devices.InterfaceMetrics) (inCount, outCount, inPkts, outPkts *uint64),
) interfaceRatioSummary {
	interfaces = filterInspectionInterfaces(interfaces)
	summary := interfaceRatioSummary{Total: len(interfaces)}
	entries := make([]interfaceRatioEntry, 0, len(interfaces))

	for _, iface := range interfaces {
		name := strings.TrimSpace(iface.Description)
		if name == "" {
			name = strings.TrimSpace(iface.Name)
		}

		inCount, outCount, inPkts, outPkts := pick(iface)
		if inCount == nil && outCount == nil {
			summary.Skipped = append(summary.Skipped, interfaceUtilizationSkipped{Name: name, Reason: "设备未上报该计数器"})
			continue
		}

		alias := trimmedPortDescription(iface)
		best := interfaceRatioEntry{Name: name, Alias: alias, Percent: -1}
		evaluate := func(direction string, count, pkts *uint64) {
			if count == nil || pkts == nil {
				return
			}
			total := *count + *pkts
			if total == 0 {
				return
			}
			percent := float64(*count) / float64(total) * 100
			if percent > best.Percent {
				best = interfaceRatioEntry{
					Name: name, Alias: alias, Direction: direction, Percent: percent,
					Count: *count, Packets: *pkts,
				}
			}
		}
		evaluate("入", inCount, inPkts)
		evaluate("出", outCount, outPkts)

		if best.Percent < 0 {
			summary.Skipped = append(summary.Skipped, interfaceUtilizationSkipped{Name: name, Reason: interfaceSkipReason(iface, "无包计数样本，无法计算比率")})
			continue
		}

		summary.Evaluated++
		entries = append(entries, best)
		if best.Percent >= critical {
			summary.OverCritical++
			summary.OverWarning++
		} else if best.Percent >= warning {
			summary.OverWarning++
		}
		// 首个可评估接口即作为初始峰值：全部为 0% 时若只比较大小，峰值会停留在零值，
		// 实际值里输出「（ 方向）」这样没有接口名的空壳。
		if summary.Evaluated == 1 || best.Percent > summary.Peak.Percent {
			summary.Peak = best
		}
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].Percent > entries[j].Percent })
	summary.Entries = entries
	return summary
}

// buildInterfaceRatioDetails 生成错包/丢弃的逐接口明细载荷。
func buildInterfaceRatioDetails(kind string, summary interfaceRatioSummary, warning, critical float64) datatypes.JSON {
	payload := map[string]interface{}{
		"kind":               kind,
		"total":              summary.Total,
		"evaluated":          summary.Evaluated,
		"over_warning":       summary.OverWarning,
		"over_critical":      summary.OverCritical,
		"warning_threshold":  warning,
		"critical_threshold": critical,
		"interfaces":         summary.Entries,
		"skipped":            summary.Skipped,
	}
	if summary.Entries == nil {
		payload["interfaces"] = []interfaceRatioEntry{}
	}
	if summary.Skipped == nil {
		payload["skipped"] = []interfaceUtilizationSkipped{}
	}
	for key, value := range thresholdDetailsPayload(kind, warning, critical, "%") {
		payload[key] = value
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	return datatypes.JSON(encoded)
}

// checkInterfaceCounterRatio 是错包率与丢弃率检查的共同实现。
func (h InspectionHandler) checkInterfaceCounterRatio(
	result *inspection.Result,
	metrics *devices.SNMPMetrics,
	warningThreshold, criticalThreshold float64,
	kind, label string,
	defaultWarning, defaultCritical float64,
	pick func(devices.InterfaceMetrics) (inCount, outCount, inPkts, outPkts *uint64),
) {
	if warningThreshold == 0 {
		warningThreshold = defaultWarning
	}
	if criticalThreshold == 0 {
		criticalThreshold = defaultCritical
	}
	result.ExpectedValue = stringPtr(fmt.Sprintf("各接口%s < %g%%（警告 >=%g%%，故障 >=%g%%）",
		label, warningThreshold, warningThreshold, criticalThreshold))
	result.Details = buildThresholdDetails(kind, warningThreshold, criticalThreshold, "%")

	if metrics == nil || len(metrics.Interfaces) == 0 {
		result.Status = "skip"
		result.Message = stringPtr("无法获取接口数据")
		return
	}

	summary := summarizeInterfaceCounterRatio(metrics.Interfaces, warningThreshold, criticalThreshold, pick)
	result.Details = buildInterfaceRatioDetails(kind, summary, warningThreshold, criticalThreshold)

	// 一个接口都算不出比率时判 skip 而非 pass：假通过会让持续劣化的链路
	// 在报告里显示「正常」，等业务受影响才被发现。
	if summary.Evaluated == 0 {
		result.Status = "skip"
		result.Message = stringPtr(fmt.Sprintf(
			"采集到 %d 个接口，但均未上报%s计数器或缺少包计数样本，无法计算比率", summary.Total, label))
		return
	}

	// 峰值为 0 时两个方向都是 0，方向是随手取的，不写
	peakWhere := summary.Peak.Name
	if summary.Peak.Percent > 0 {
		peakWhere += " " + summary.Peak.Direction + "方向"
	}
	actual := fmt.Sprintf("峰值 %.4f%%（%s）；%d/%d 接口超阈值",
		summary.Peak.Percent, peakWhere, summary.OverWarning, summary.Evaluated)
	result.ActualValue = &actual

	switch {
	case summary.OverCritical > 0:
		result.Status = "fail"
		result.Message = stringPtr(fmt.Sprintf("%d 个接口%s达到故障阈值 %g%%，峰值 %s（%.4f%%）",
			summary.OverCritical, label, criticalThreshold, summary.Peak.Name, summary.Peak.Percent))
	case summary.OverWarning > 0:
		result.Status = "warning"
		result.Message = stringPtr(fmt.Sprintf("%d 个接口%s超过警告阈值 %g%%，峰值 %s（%.4f%%）",
			summary.OverWarning, label, warningThreshold, summary.Peak.Name, summary.Peak.Percent))
	default:
		result.Status = "pass"
		result.Message = stringPtr(fmt.Sprintf("已评估 %d/%d 个接口，%s均在阈值内（峰值 %.4f%%）",
			summary.Evaluated, summary.Total, label, summary.Peak.Percent))
	}
}

// checkInterfaceErrorsMetric 接口错包率。错包指向物理层劣化——光衰、跳线老化、
// 接头氧化、电磁干扰，是这类问题在 SNMP 上的唯一直接证据。
func (h InspectionHandler) checkInterfaceErrorsMetric(result *inspection.Result, metrics *devices.SNMPMetrics, warning, critical float64) {
	h.checkInterfaceCounterRatio(result, metrics, warning, critical, "interface_errors", "错包率", 0.01, 0.1,
		func(iface devices.InterfaceMetrics) (*uint64, *uint64, *uint64, *uint64) {
			return iface.InErrors, iface.OutErrors, sumPacketCounters(iface.InUcastPkts, iface.InNUcastPkts), sumPacketCounters(iface.OutUcastPkts, iface.OutNUcastPkts)
		})
}

// checkInterfaceDiscardsMetric 接口丢弃率。与错包是两类问题：丢弃指向缓冲区
// 溢出、QoS 队列丢弃或 ACL 拒绝，即拥塞与配置问题。一个口错包为零却大量丢弃，
// 说明线路是好的、该查的是队列与策略——合并成一个指标会让运维去换光模块。
func (h InspectionHandler) checkInterfaceDiscardsMetric(result *inspection.Result, metrics *devices.SNMPMetrics, warning, critical float64) {
	h.checkInterfaceCounterRatio(result, metrics, warning, critical, "interface_discards", "丢弃率", 0.1, 1,
		func(iface devices.InterfaceMetrics) (*uint64, *uint64, *uint64, *uint64) {
			return iface.InDiscards, iface.OutDiscards, sumPacketCounters(iface.InUcastPkts, iface.InNUcastPkts), sumPacketCounters(iface.OutUcastPkts, iface.OutNUcastPkts)
		})
}

const minBroadcastEvalPackets = 1000

// summarizeInterfaceBroadcast 逐接口计算非单播包（广播+组播）占比，带低流量保护。
func summarizeInterfaceBroadcast(
	interfaces []devices.InterfaceMetrics,
	warning, critical float64,
) interfaceRatioSummary {
	interfaces = filterInspectionInterfaces(interfaces)
	summary := interfaceRatioSummary{Total: len(interfaces)}
	entries := make([]interfaceRatioEntry, 0, len(interfaces))

	for _, iface := range interfaces {
		name := strings.TrimSpace(iface.Description)
		if name == "" {
			name = strings.TrimSpace(iface.Name)
		}

		inCount, outCount := iface.InNUcastPkts, iface.OutNUcastPkts
		inPkts, outPkts := iface.InUcastPkts, iface.OutUcastPkts

		if inCount == nil && outCount == nil {
			summary.Skipped = append(summary.Skipped, interfaceUtilizationSkipped{Name: name, Reason: "设备未上报该计数器"})
			continue
		}

		alias := trimmedPortDescription(iface)
		best := interfaceRatioEntry{Name: name, Alias: alias, Percent: -1}
		hasEnoughPackets := false

		evaluate := func(direction string, count, pkts *uint64) {
			if count == nil || pkts == nil {
				return
			}
			total := *count + *pkts
			if total < minBroadcastEvalPackets {
				return
			}
			hasEnoughPackets = true
			percent := float64(*count) / float64(total) * 100
			if percent > best.Percent {
				best = interfaceRatioEntry{
					Name: name, Alias: alias, Direction: direction, Percent: percent,
					Count: *count, Packets: *pkts,
				}
			}
		}
		evaluate("入", inCount, inPkts)
		evaluate("出", outCount, outPkts)

		if !hasEnoughPackets {
			summary.Skipped = append(summary.Skipped, interfaceUtilizationSkipped{Name: name, Reason: interfaceSkipReason(iface, "样本包数不足 1000，不计风暴比率")})
			continue
		}

		if best.Percent < 0 {
			summary.Skipped = append(summary.Skipped, interfaceUtilizationSkipped{Name: name, Reason: interfaceSkipReason(iface, "无包计数样本，无法计算比率")})
			continue
		}

		summary.Evaluated++
		entries = append(entries, best)
		if best.Percent >= critical {
			summary.OverCritical++
			summary.OverWarning++
		} else if best.Percent >= warning {
			summary.OverWarning++
		}
		if summary.Evaluated == 1 || best.Percent > summary.Peak.Percent {
			summary.Peak = best
		}
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].Percent > entries[j].Percent })
	summary.Entries = entries
	return summary
}

// checkInterfaceBroadcastMetric 检查接口非单播（广播/组播）包占比。
// 设定 minBroadcastEvalPackets=1000 门槛保护：包数不足 1000 的端口计入 skipped，避免低流量口假阳性。
func (h InspectionHandler) checkInterfaceBroadcastMetric(result *inspection.Result, metrics *devices.SNMPMetrics, warning, critical float64) {
	const (
		defaultWarning  = 15.0
		defaultCritical = 30.0
	)
	if warning == 0 {
		warning = defaultWarning
	}
	if critical == 0 {
		critical = defaultCritical
	}
	result.ExpectedValue = stringPtr(fmt.Sprintf("各接口非单播包率 < %g%%（警告 >=%g%%，故障 >=%g%%）",
		warning, warning, critical))
	result.Details = buildThresholdDetails("interface_broadcast", warning, critical, "%")

	if metrics == nil || len(metrics.Interfaces) == 0 {
		result.Status = "skip"
		result.Message = stringPtr("无法获取接口数据")
		return
	}

	summary := summarizeInterfaceBroadcast(metrics.Interfaces, warning, critical)
	result.Details = buildInterfaceRatioDetails("interface_broadcast", summary, warning, critical)

	if summary.Evaluated == 0 {
		result.Status = "skip"
		result.Message = stringPtr(fmt.Sprintf(
			"采集到 %d 个接口，但均未上报非单播计数器或包数样本不足 %d，无法计算比率", summary.Total, minBroadcastEvalPackets))
		return
	}

	peakWhere := summary.Peak.Name
	if summary.Peak.Percent > 0 {
		peakWhere += " " + summary.Peak.Direction + "方向"
	}
	actual := fmt.Sprintf("峰值 %.2f%%（%s）；%d/%d 接口超阈值",
		summary.Peak.Percent, peakWhere, summary.OverWarning, summary.Evaluated)
	result.ActualValue = &actual

	switch {
	case summary.OverCritical > 0:
		result.Status = "fail"
		result.Message = stringPtr(fmt.Sprintf("%d 个接口非单播包率达到故障阈值 %g%%，峰值 %s（%.2f%%），可能存在广播风暴或环路",
			summary.OverCritical, critical, summary.Peak.Name, summary.Peak.Percent))
	case summary.OverWarning > 0:
		result.Status = "warning"
		result.Message = stringPtr(fmt.Sprintf("%d 个接口非单播包率超过警告阈值 %g%%，峰值 %s（%.2f%%），建议排查二层流量",
			summary.OverWarning, warning, summary.Peak.Name, summary.Peak.Percent))
	default:
		result.Status = "pass"
		result.Message = stringPtr(fmt.Sprintf("已评估 %d/%d 个接口，非单播包率均在阈值内（峰值 %.2f%%）",
			summary.Evaluated, summary.Total, summary.Peak.Percent))
	}
}

// checkInterfaceAdminStatusMetric 接口管理状态与运行状态的一致性。
//
// admin up 但 oper down 才是真故障；admin down 是运维主动关闭，不该告警。
// 现有「接口状态」检查只看 oper，把人为 shutdown 的端口也报成警告——久而久之
// 运维学会忽略这类告警，真故障也一起被忽略。
func (h InspectionHandler) checkInterfaceAdminStatusMetric(result *inspection.Result, metrics *devices.SNMPMetrics) {
	result.ExpectedValue = stringPtr("曾承载流量的已启用接口应保持运行（空闲口与人为关闭不计异常）")

	if metrics == nil || len(metrics.Interfaces) == 0 {
		result.Status = "skip"
		result.Message = stringPtr("无法获取接口数据")
		return
	}

	evaluated, adminDown, idle := 0, 0, 0
	broken := make([]string, 0)
	entries := make([]interfaceStatusDetailEntry, 0)
	for _, iface := range metrics.Interfaces {
		name := interfaceDisplayName(iface)
		// 逻辑口（Vlanif、LoopBack、NULL、Eth-Trunk…）的运行状态取决于成员口，
		// 成员口自身已被评估，重复计入只会制造噪声。
		if iface.AdminUp == nil || devices.IsLogicalInterface(name) {
			continue
		}
		evaluated++
		if !*iface.AdminUp {
			adminDown++
			continue
		}
		if iface.IsUp == nil || *iface.IsUp {
			continue
		}
		// admin up 且 oper down：自开机以来有过流量的才是「原本在用、现已中断」的链路；
		// 从未有流量的是未接线的空闲口——接入交换机默认全部端口开启，按故障判会让
		// 每台接入交换机都过不了巡检。计数器断链后不清零，是可靠的在用证据。
		if interfaceHasTrafficHistory(iface) {
			broken = append(broken, name)
			entries = append(entries, interfaceStatusDetailEntry{
				Name: name, Alias: trimmedPortDescription(iface), SpeedMbps: iface.Speed,
				StatusLabel: "admin up / oper down", Verdict: rowVerdictFail,
				Reason: "曾承载流量，现运行状态为 DOWN（链路中断或对端异常）",
			})
		} else {
			idle++
		}
	}

	if evaluated == 0 {
		result.Status = "skip"
		result.Message = stringPtr("设备未上报物理接口的管理状态（ifAdminStatus），无法区分人为关闭与链路故障")
		return
	}

	result.Details = buildInterfaceStatusDetails("admin_status", evaluated, len(broken), &adminDown, &idle, entries)
	actual := fmt.Sprintf("已评估 %d 个接口；中断 %d 个，空闲 %d 个，人为关闭 %d 个", evaluated, len(broken), idle, adminDown)
	result.ActualValue = &actual

	if len(broken) > 0 {
		result.Status = "fail"
		shown := broken
		if len(shown) > utilizationTopOffenderLimit {
			shown = shown[:utilizationTopOffenderLimit]
		}
		result.Message = stringPtr(fmt.Sprintf(
			"%d 个接口曾承载流量、现已中断（链路故障或对端异常）：%s",
			len(broken), strings.Join(shown, "、")))
		return
	}

	result.Status = "pass"
	result.Message = stringPtr(fmt.Sprintf(
		"已启用且在用的接口均正常运行；另有 %d 个从未有流量的空闲口、%d 个人为关闭的接口，不计异常", idle, adminDown))
}

// interfaceHasTrafficHistory 判断接口自开机以来是否承载过流量：
// 收发字节数或单播包数任一大于 0 即是（部分设备只上报其中一类计数器）。
func interfaceHasTrafficHistory(iface devices.InterfaceMetrics) bool {
	for _, counter := range []*uint64{iface.InOctets, iface.OutOctets, iface.InUcastPkts, iface.OutUcastPkts} {
		if counter != nil && *counter > 0 {
			return true
		}
	}
	return false
}

// checkInterfaceDuplexMetric 接口双工模式。
//
// 与错包检查互补：错包说「有问题」，双工说「为什么」。千兆口协商成半双工会同时
// 引发大量错包与性能腰斩，两项一起告警时运维就知道该去核对两端速率双工配置。
func (h InspectionHandler) checkInterfaceDuplexMetric(result *inspection.Result, metrics *devices.SNMPMetrics) {
	result.ExpectedValue = stringPtr("速率 >=100Mbps 的在用接口应工作在全双工模式")

	if metrics == nil || len(metrics.Interfaces) == 0 {
		result.Status = "skip"
		result.Message = stringPtr("无法获取接口数据")
		return
	}

	evaluated := 0
	half := make([]string, 0)
	entries := make([]interfaceStatusDetailEntry, 0)
	for _, iface := range metrics.Interfaces {
		name := interfaceDisplayName(iface)
		if devices.IsIgnoredInspectionInterface(name) {
			continue
		}
		if iface.DuplexStatus == nil {
			continue
		}
		// 没链路时双工状态无意义，纳入只会产生噪声
		if iface.IsUp != nil && !*iface.IsUp {
			continue
		}
		// 低速端口半双工属正常工作模式，不告警
		if iface.Speed != nil && *iface.Speed < 100 {
			continue
		}
		evaluated++
		if *iface.DuplexStatus == 2 {
			half = append(half, name)
			entries = append(entries, interfaceStatusDetailEntry{
				Name: name, Alias: trimmedPortDescription(iface), SpeedMbps: iface.Speed,
				StatusLabel: "up", DuplexLabel: "半双工 (halfDuplex)", Verdict: rowVerdictWarning,
				Reason: "高速以太网口工作在半双工模式，易引发错包与性能下降",
			})
		}
	}

	if evaluated == 0 {
		result.Status = "skip"
		result.Message = stringPtr("设备未上报接口双工模式（dot3StatsDuplexStatus），或无符合条件的在用以太网口")
		return
	}

	result.Details = buildInterfaceStatusDetails("duplex", evaluated, len(half), nil, nil, entries)
	actual := fmt.Sprintf("已评估 %d 个接口；半双工 %d 个", evaluated, len(half))
	result.ActualValue = &actual

	if len(half) > 0 {
		result.Status = "warning"
		shown := half
		if len(shown) > utilizationTopOffenderLimit {
			shown = shown[:utilizationTopOffenderLimit]
		}
		result.Message = stringPtr(fmt.Sprintf(
			"%d 个高速接口工作在半双工模式，通常是两端速率/双工协商失败，会引发大量错包与性能下降：%s",
			len(half), strings.Join(shown, "、")))
		return
	}

	result.Status = "pass"
	result.Message = stringPtr(fmt.Sprintf("已评估 %d 个接口，均工作在全双工模式", evaluated))
}

// checkInterfaceUtilizationMetric 检查逐接口带宽利用率。
// 与"带宽吞吐量"分工：本项回答"哪些链路快满了"，带宽项只回答"总共跑了多少流量"。
// 无法计算时判 skip 而非 pass —— 假通过会在链路真拥塞时掩盖问题。
func (h InspectionHandler) checkInterfaceUtilizationMetric(result *inspection.Result, metrics *devices.SNMPMetrics, warningThreshold, criticalThreshold float64) {
	// 先补默认阈值再写参考标准：无论采集成败，结果里都带判定依据
	if warningThreshold == 0 {
		warningThreshold = 70
	}
	if criticalThreshold == 0 {
		criticalThreshold = 90
	}
	result.ExpectedValue = stringPtr(fmt.Sprintf("各接口利用率 < %.0f%%（警告 ≥%.0f%%，故障 ≥%.0f%%）",
		warningThreshold, warningThreshold, criticalThreshold))
	result.Details = buildThresholdDetails("interface_utilization", warningThreshold, criticalThreshold, "%")

	if metrics == nil || len(metrics.Interfaces) == 0 {
		result.Status = "skip"
		result.Message = stringPtr("无法获取接口数据")
		return
	}

	summary := summarizeInterfaceUtilization(metrics.Interfaces, warningThreshold, criticalThreshold)
	// 全量接口明细落 details（jsonb）：前端执行详情与 PDF 报告据此渲染完整表格，
	// ActualValue/Message 只承载摘要，避免长文本撑爆定宽表格。
	result.Details = buildInterfaceUtilizationDetails(summary, warningThreshold, criticalThreshold)

	if summary.Evaluated == 0 {
		result.Status = "skip"
		result.Message = stringPtr(fmt.Sprintf(
			"采集到 %d 个接口，但均缺少速率基线或接口容量，无法计算利用率（设备需被监控采集覆盖 ≥1 轮，且接口需上报 ifHighSpeed/ifSpeed）",
			summary.Total))
		return
	}

	actualValue := fmt.Sprintf("峰值 %.1f%%（%s %s）；%d/%d 接口超阈值",
		summary.Peak.Percent, summary.Peak.Name, summary.Peak.Direction, summary.OverWarning, summary.Evaluated)
	result.ActualValue = &actualValue

	switch {
	case summary.OverCritical > 0:
		result.Status = "fail"
		result.Message = stringPtr(fmt.Sprintf("%d 个接口利用率达到故障阈值 %.0f%%，链路可能拥塞：%s",
			summary.OverCritical, criticalThreshold, formatUtilizationOffenders(summary.TopOffenders, summary.OverWarning)))
	case summary.OverWarning > 0:
		result.Status = "warning"
		result.Message = stringPtr(fmt.Sprintf("%d 个接口利用率超过警告阈值 %.0f%%，请关注流量趋势：%s",
			summary.OverWarning, warningThreshold, formatUtilizationOffenders(summary.TopOffenders, summary.OverWarning)))
	default:
		result.Status = "pass"
		result.Message = stringPtr(fmt.Sprintf("接口利用率正常：已评估 %d/%d 个接口，峰值 %s %s %.1f%%",
			summary.Evaluated, summary.Total, summary.Peak.Name, summary.Peak.Direction, summary.Peak.Percent))
	}
}

// ---------------------------------------------------------------------------
// 磁盘使用率（服务器，HOST-RESOURCES-MIB hrStorageFixedDisk）
// ---------------------------------------------------------------------------

// pseudoMountTrees 连同自身在内都不参与判定的挂载点：snap 的 squashfs 只读镜像恒为 100%，
// /run、/dev、/sys、/proc 是 tmpfs/devtmpfs 等内存或内核文件系统，按「写满」判定毫无意义。
// /mnt/wsl、/mnt/wslg、/usr/lib/wsl 是 WSL 的运行时挂载（含 Docker Desktop 的只读 ISO 镜像），
// net-snmp 分不出文件系统类型，一律报成固定磁盘；真实服务器上不存在这些路径。
var pseudoMountTrees = []string{"/snap", "/run", "/dev", "/sys", "/proc", "/mnt/wsl", "/mnt/wslg", "/usr/lib/wsl"}

// containerMountRoots 只排除其下的子挂载：每个容器各有一个 overlay 挂载，数量随容器增减，
// 且与宿主分区重复计量；而独立挂载的 /var/lib/docker 本身是真实数据盘，必须参与判定。
var containerMountRoots = []string{"/var/lib/docker", "/var/lib/kubelet", "/var/lib/containers"}

// diskSkipReason 返回分区不参与判定的原因，参与判定时返回空串。
func diskSkipReason(disk devices.DiskMetrics) string {
	mount := strings.TrimSpace(disk.Mount)
	for _, tree := range pseudoMountTrees {
		if mount == tree || strings.HasPrefix(mount, tree+"/") {
			return "伪文件系统或只读镜像，不参与判定"
		}
	}
	for _, root := range containerMountRoots {
		if strings.HasPrefix(mount, root+"/") {
			return "容器运行时挂载，与宿主分区重复计量，不参与判定"
		}
	}
	if disk.TotalBytes <= 0 {
		return "容量为 0，无法计算使用率"
	}
	return ""
}

// diskUsageEntry 是单个分区的判定结果，JSON 字段即 details.disks[] 的契约。
type diskUsageEntry struct {
	Name       string  `json:"name"`
	TotalBytes int64   `json:"total_bytes"`
	UsedBytes  int64   `json:"used_bytes"`
	Percent    float64 `json:"percent"`
	Verdict    string  `json:"verdict"`
}

type diskUsageSummary struct {
	Total        int
	Evaluated    int
	OverWarning  int
	OverCritical int
	// Entries 按最坏优先排序：先按判定（fail→warning→pass），同判定按使用率降序
	Entries []diskUsageEntry
	Skipped []interfaceUtilizationSkipped
}

// summarizeDiskUsage 逐分区计算使用率并判定。纯函数，便于测试。
func summarizeDiskUsage(disks []devices.DiskMetrics, warning, critical float64) diskUsageSummary {
	summary := diskUsageSummary{
		Total:   len(disks),
		Entries: make([]diskUsageEntry, 0, len(disks)),
		Skipped: make([]interfaceUtilizationSkipped, 0),
	}
	for _, disk := range disks {
		if reason := diskSkipReason(disk); reason != "" {
			summary.Skipped = append(summary.Skipped, interfaceUtilizationSkipped{Name: disk.Mount, Reason: reason})
			continue
		}
		percent := float64(disk.UsedBytes) / float64(disk.TotalBytes) * 100
		verdict := rowVerdictPass
		switch {
		case percent >= critical:
			verdict = rowVerdictFail
			summary.OverCritical++
			summary.OverWarning++
		case percent >= warning:
			verdict = rowVerdictWarning
			summary.OverWarning++
		}
		summary.Evaluated++
		summary.Entries = append(summary.Entries, diskUsageEntry{
			Name: disk.Mount, TotalBytes: disk.TotalBytes, UsedBytes: disk.UsedBytes,
			Percent: percent, Verdict: verdict,
		})
	}

	sort.SliceStable(summary.Entries, func(i, j int) bool {
		left, right := summary.Entries[i], summary.Entries[j]
		if rowVerdictRank(left.Verdict) != rowVerdictRank(right.Verdict) {
			return rowVerdictRank(left.Verdict) < rowVerdictRank(right.Verdict)
		}
		return left.Percent > right.Percent
	})
	return summary
}

func buildDiskUsageDetails(summary diskUsageSummary, warning, critical float64) datatypes.JSON {
	payload := map[string]interface{}{
		"kind":               "disk_usage",
		"total":              summary.Total,
		"evaluated":          summary.Evaluated,
		"over_warning":       summary.OverWarning,
		"over_critical":      summary.OverCritical,
		"warning_threshold":  warning,
		"critical_threshold": critical,
		"disks":              summary.Entries,
		"skipped":            summary.Skipped,
	}
	for key, value := range thresholdDetailsPayload("disk_usage", warning, critical, "%") {
		payload[key] = value
	}
	return encodeDetailsPayload(payload)
}

// formatDiskOffenders 列出超阈值的分区（最多 utilizationTopOffenderLimit 个），其余汇总计数。
func formatDiskOffenders(entries []diskUsageEntry, overWarning int) string {
	parts := make([]string, 0, utilizationTopOffenderLimit)
	for _, entry := range entries {
		if entry.Verdict == rowVerdictPass || len(parts) >= utilizationTopOffenderLimit {
			break
		}
		parts = append(parts, fmt.Sprintf("%s %.1f%%", entry.Name, entry.Percent))
	}
	text := strings.Join(parts, "、")
	if overWarning > len(parts) {
		text += fmt.Sprintf(" 等 %d 个分区", overWarning)
	}
	return text
}

// checkDiskUsageMetric 逐分区检查磁盘使用率。没有可评估的分区时判 skip 而非 pass：
// 假通过会掩盖真的写满。逐分区明细落 details，ActualValue/Message 只放摘要。
func (h InspectionHandler) checkDiskUsageMetric(result *inspection.Result, metrics *devices.SNMPMetrics, warningThreshold, criticalThreshold float64) {
	if warningThreshold == 0 {
		warningThreshold = 80
	}
	if criticalThreshold == 0 {
		criticalThreshold = 90
	}
	result.ExpectedValue = stringPtr(fmt.Sprintf("各分区使用率 < %.0f%%（警告 ≥%.0f%%，故障 ≥%.0f%%）",
		warningThreshold, warningThreshold, criticalThreshold))

	if metrics == nil || len(metrics.Disks) == 0 {
		result.Status = "skip"
		result.Message = stringPtr("设备未上报磁盘分区（需开启 SNMP 并放行 HOST-RESOURCES-MIB 的 hrStorage 表）")
		return
	}

	summary := summarizeDiskUsage(metrics.Disks, warningThreshold, criticalThreshold)
	result.Details = buildDiskUsageDetails(summary, warningThreshold, criticalThreshold)

	if summary.Evaluated == 0 {
		result.Status = "skip"
		result.Message = stringPtr(fmt.Sprintf("采集到 %d 个分区，但均为伪文件系统、容器挂载或容量为 0，无可评估的磁盘", summary.Total))
		return
	}

	peak := summary.Entries[0]
	actualValue := fmt.Sprintf("峰值 %.1f%%（%s）；%d/%d 分区超阈值", peak.Percent, peak.Name, summary.OverWarning, summary.Evaluated)
	result.ActualValue = &actualValue

	switch {
	case summary.OverCritical > 0:
		result.Status = "fail"
		result.Message = stringPtr(fmt.Sprintf("%d 个分区使用率达到故障阈值 %.0f%%，请尽快清理或扩容：%s",
			summary.OverCritical, criticalThreshold, formatDiskOffenders(summary.Entries, summary.OverWarning)))
	case summary.OverWarning > 0:
		result.Status = "warning"
		result.Message = stringPtr(fmt.Sprintf("%d 个分区使用率超过警告阈值 %.0f%%，请关注增长趋势：%s",
			summary.OverWarning, warningThreshold, formatDiskOffenders(summary.Entries, summary.OverWarning)))
	default:
		result.Status = "pass"
		result.Message = stringPtr(fmt.Sprintf("磁盘使用率正常：已评估 %d/%d 个分区，峰值 %s %.1f%%",
			summary.Evaluated, summary.Total, peak.Name, peak.Percent))
	}
}

// checkBandwidthMetric 采集设备入/出方向总吞吐量。
// 利用率判定已移交 checkInterfaceUtilizationMetric，本项只做速率采集展示，不设阈值。
// 速率由两次 octets 采样差分得出，尚无基线时如实判 skip —— 此前恒 pass 会把
// "还没有基线"报成"0 bps 且通过"。
func (h InspectionHandler) checkBandwidthMetric(result *inspection.Result, metrics *devices.SNMPMetrics) {
	result.ExpectedValue = stringPtr("完成入/出方向流量速率采集")

	if metrics == nil || len(metrics.Interfaces) == 0 {
		result.Status = "skip"
		result.Message = stringPtr("无法获取带宽数据")
		return
	}

	// 采集端只在至少一个接口算出速率时才写总带宽：采到了接口却没有速率样本，说明还没有基线
	// （首轮、基线过期或计数器回绕），不是取数失败，提示要与上面分开
	hasRateSample := false
	for _, iface := range metrics.Interfaces {
		if iface.InRate != nil || iface.OutRate != nil {
			hasRateSample = true
			break
		}
	}
	if !hasRateSample {
		result.Status = "skip"
		result.Message = stringPtr("尚无流量速率基线（速率由两次采样差分得出，设备需被监控采集覆盖 ≥1 轮）")
		return
	}

	var inBw, outBw float64
	if metrics.BandwidthIn != nil {
		inBw = *metrics.BandwidthIn
	}
	if metrics.BandwidthOut != nil {
		outBw = *metrics.BandwidthOut
	}

	// 格式化带宽显示
	formatBandwidth := func(bps float64) string {
		if bps >= 1_000_000_000 {
			return fmt.Sprintf("%.2f Gbps", bps/1_000_000_000)
		} else if bps >= 1_000_000 {
			return fmt.Sprintf("%.2f Mbps", bps/1_000_000)
		} else if bps >= 1_000 {
			return fmt.Sprintf("%.2f Kbps", bps/1_000)
		}
		return fmt.Sprintf("%.0f bps", bps)
	}

	actualValue := fmt.Sprintf("入: %s, 出: %s", formatBandwidth(inBw), formatBandwidth(outBw))
	result.ActualValue = &actualValue
	result.Status = "pass"
	result.Message = stringPtr(fmt.Sprintf("带宽吞吐量采集成功 - 入站: %s, 出站: %s",
		formatBandwidth(inBw), formatBandwidth(outBw)))
}
