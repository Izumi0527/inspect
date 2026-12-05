package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/robfig/cron/v3"
	"github.com/shirou/gopsutil/v3/disk"
	"go.uber.org/zap"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/your-org/inspect-system/backend-go/internal/alerts"
	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/logs"
	"github.com/your-org/inspect-system/backend-go/internal/monitoring"
	"github.com/your-org/inspect-system/backend-go/internal/reports"
	"github.com/your-org/inspect-system/backend-go/internal/settings"
	"github.com/your-org/inspect-system/backend-go/internal/snmpmib"
)

const (
	defaultCheckInterval = 60 * time.Second
	defaultMaxConcurrent = 10
	// defaultLogPollingInterval 设备日志轮询的默认最小间隔（logs.polling.interval_minutes 未配置时）。
	defaultLogPollingInterval = 15 * time.Minute
	// trapPushEvidenceWindow 判定"设备已在推送 Trap"的回看窗口：窗口内收到过该设备的 snmp_trap 记录，
	// 本轮就不再登录设备读 trapbuffer；设备停止推送后最多一个窗口即恢复轮询。
	trapPushEvidenceWindow = 24 * time.Hour
)

// alarmLogRequests 返回一轮告警日志采集的请求列表：设备已在推送 Trap 时省去 trap 类型
// （内容已由推送送达），alarm 是活动告警的状态快照，推送不能替代，照常采集。
func alarmLogRequests(trapsPushed bool) []logs.LogRequest {
	requests := make([]logs.LogRequest, 0, 2)
	if !trapsPushed {
		requests = append(requests, logs.LogRequest{LogType: "trap", MaxEntries: 200})
	}
	return append(requests, logs.LogRequest{LogType: "alarm", MaxEntries: 100})
}

type Service struct {
	db              *gorm.DB
	logger          *zap.Logger
	deviceService   *devices.Service
	probeService    *devices.ProbeService
	scanner         *devices.Scanner
	snmpCollector   *devices.SNMPCollector
	metricsWriter   *monitoring.MetricsWriter
	settingsService *settings.Service
	reportService   *reports.Service
	alertEvaluator  *alerts.Evaluator
	trapAlertBridge *alerts.TrapAlertBridge
	logsService     *logs.Service
	reportOutputDir string
	redis           *redis.Client
	checkInterval   time.Duration
	maxConcurrent   int
	parser          cron.Parser
	limit           chan struct{}

	mu        sync.Mutex
	running   bool
	cancel    context.CancelFunc
	done      chan struct{}
	startedAt time.Time

	// lastLogPollAt 上次设备日志轮询时刻（进程内），配合 logs.polling.interval_minutes 限频；
	// 重启后归零即立刻轮询一次，可接受。
	logPollMu     sync.Mutex
	lastLogPollAt time.Time

	engineHealth *monitoring.EngineHealthTracker
}

// logPollingIntervalFrom 解析配置表中的轮询间隔（分钟），形态可能是 int / int64 / float64 / 字符串；
// 缺失、非数字或超出 1-1440 分钟时回落默认值。
func logPollingIntervalFrom(value interface{}) time.Duration {
	minutes := 0
	switch v := value.(type) {
	case int:
		minutes = v
	case int64:
		minutes = int(v)
	case float64:
		minutes = int(v)
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return defaultLogPollingInterval
		}
		minutes = parsed
	default:
		return defaultLogPollingInterval
	}
	if minutes < 1 || minutes > 1440 {
		return defaultLogPollingInterval
	}
	return time.Duration(minutes) * time.Minute
}

// logPollDue 判断距上次轮询是否已满间隔；从未轮询过则立即轮询。
func logPollDue(last time.Time, now time.Time, interval time.Duration) bool {
	return last.IsZero() || now.Sub(last) >= interval
}

// claimLogPoll 在满足间隔时占用本轮日志轮询并返回 true，否则返回 false（本轮跳过）。
func (s *Service) claimLogPoll(ctx context.Context, now time.Time) bool {
	interval := defaultLogPollingInterval
	if s.settingsService != nil {
		if item, err := s.settingsService.GetSetting(ctx, "logs.polling.interval_minutes"); err == nil && item != nil {
			interval = logPollingIntervalFrom(item.Value)
		}
	}
	s.logPollMu.Lock()
	defer s.logPollMu.Unlock()
	if !logPollDue(s.lastLogPollAt, now, interval) {
		return false
	}
	s.lastLogPollAt = now
	return true
}

type CreateTaskInput struct {
	Name           string
	TaskType       string
	CronExpression string
	Enabled        bool
	Config         map[string]interface{}
}

type Stats struct {
	IsRunning       bool
	CheckInterval   int
	TotalTasks      int
	EnabledTasks    int
	RunningTasks    int
	TotalExecutions int
	Uptime          string
}

func NewService(
	db *gorm.DB,
	logger *zap.Logger,
	deviceService *devices.Service,
	probeService *devices.ProbeService,
	scanner *devices.Scanner,
	snmpCollector *devices.SNMPCollector,
	metricsWriter *monitoring.MetricsWriter,
	redis *redis.Client,
	settingsService *settings.Service,
	reportService *reports.Service,
	reportOutputDir string,
	alertEvaluator *alerts.Evaluator,
	trapAlertBridge *alerts.TrapAlertBridge,
	logsService *logs.Service,
) *Service {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	return &Service{
		db:              db,
		logger:          logger,
		deviceService:   deviceService,
		probeService:    probeService,
		scanner:         scanner,
		snmpCollector:   snmpCollector,
		metricsWriter:   metricsWriter,
		settingsService: settingsService,
		reportService:   reportService,
		alertEvaluator:  alertEvaluator,
		trapAlertBridge: trapAlertBridge,
		logsService:     logsService,
		reportOutputDir: strings.TrimSpace(reportOutputDir),
		redis:           redis,
		checkInterval:   defaultCheckInterval,
		maxConcurrent:   defaultMaxConcurrent,
		parser:          parser,
		limit:           make(chan struct{}, defaultMaxConcurrent),
		engineHealth:    monitoring.NewEngineHealthTracker(),
	}
}

func (s *Service) Start() error {
	if s == nil || s.db == nil {
		return fmt.Errorf("database not initialized")
	}

	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()

	if err := s.ensureDefaultTasks(context.Background()); err != nil {
		return err
	}

	// 重置上次进程异常退出遗留的 running 任务：processDueTasks 的 status<>running
	// 条件会永久跳过僵死任务，导致连通性探测/告警评估等调度静默停摆。
	if err := s.recoverStaleRunningTasks(context.Background()); err != nil && s.logger != nil {
		s.logger.Warn("恢复僵死 running 任务失败", zap.Error(err))
	}

	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.running = true
	s.cancel = cancel
	s.done = make(chan struct{})
	s.startedAt = time.Now().UTC()
	s.mu.Unlock()

	go s.run(ctx)
	return nil
}

// recoverStaleRunningTasks 将上次进程中断遗留的 running 任务重置为 pending，
// 避免 processDueTasks（status<>running）永久跳过它们导致调度僵死停摆；
// 同时把这些任务中断时正在进行的执行记录收尾为 failed：它们等不到 finishTask
// （进程崩溃，或停机时 ctx 已取消导致写库失败），否则执行历史里会永远挂着「执行中」。
func (s *Service) recoverStaleRunningTasks(ctx context.Context) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("database not initialized")
	}
	now := time.Now().UTC()
	result := s.db.WithContext(ctx).
		Model(&ScheduledTask{}).
		Where("status = ?", string(TaskStatusRunning)).
		Updates(map[string]interface{}{
			"status":     string(TaskStatusPending),
			"updated_at": now,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 0 && s.logger != nil {
		s.logger.Info("已恢复僵死 running 任务", zap.Int64("count", result.RowsAffected))
	}

	executions := s.db.WithContext(ctx).
		Model(&TaskExecution{}).
		Where("status = ?", string(TaskStatusRunning)).
		Updates(map[string]interface{}{
			"status":        string(TaskStatusFailed),
			"finished_at":   now,
			"error_message": "服务重启前未执行完毕，执行已中断",
		})
	if executions.Error != nil {
		return executions.Error
	}
	if executions.RowsAffected > 0 && s.logger != nil {
		s.logger.Info("已收尾中断的 running 执行记录", zap.Int64("count", executions.RowsAffected))
	}
	return nil
}

func (s *Service) Stop(ctx context.Context) error {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return nil
	}
	cancel := s.cancel
	done := s.done
	s.running = false
	s.cancel = nil
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (s *Service) GetStats(ctx context.Context) (Stats, error) {
	if s == nil || s.db == nil {
		return Stats{}, fmt.Errorf("database not initialized")
	}

	var totalTasks int64
	var enabledTasks int64
	var runningTasks int64
	var totalExecutions int64

	if err := s.db.WithContext(ctx).Model(&ScheduledTask{}).Count(&totalTasks).Error; err != nil {
		return Stats{}, err
	}
	if err := s.db.WithContext(ctx).Model(&ScheduledTask{}).Where("enabled = ?", true).Count(&enabledTasks).Error; err != nil {
		return Stats{}, err
	}
	if err := s.db.WithContext(ctx).Model(&ScheduledTask{}).Where("status = ?", string(TaskStatusRunning)).Count(&runningTasks).Error; err != nil {
		return Stats{}, err
	}
	if err := s.db.WithContext(ctx).Model(&TaskExecution{}).Count(&totalExecutions).Error; err != nil {
		return Stats{}, err
	}

	s.mu.Lock()
	isRunning := s.running
	s.mu.Unlock()

	return Stats{
		IsRunning:       isRunning,
		CheckInterval:   int(s.checkInterval.Seconds()),
		TotalTasks:      int(totalTasks),
		EnabledTasks:    int(enabledTasks),
		RunningTasks:    int(runningTasks),
		TotalExecutions: int(totalExecutions),
		Uptime:          time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func (s *Service) ListTasks(ctx context.Context) ([]ScheduledTask, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("database not initialized")
	}

	var tasks []ScheduledTask
	if err := s.db.WithContext(ctx).Order("created_at desc").Find(&tasks).Error; err != nil {
		return nil, err
	}
	return tasks, nil
}

func (s *Service) GetTask(ctx context.Context, taskID string) (ScheduledTask, error) {
	var task ScheduledTask
	if s == nil || s.db == nil {
		return task, fmt.Errorf("database not initialized")
	}
	if strings.TrimSpace(taskID) == "" {
		return task, gorm.ErrRecordNotFound
	}

	if err := s.db.WithContext(ctx).Where("id = ?", taskID).Take(&task).Error; err != nil {
		return task, err
	}
	return task, nil
}

func (s *Service) CreateTask(ctx context.Context, input CreateTaskInput) (ScheduledTask, error) {
	var task ScheduledTask
	if s == nil || s.db == nil {
		return task, fmt.Errorf("database not initialized")
	}

	name := strings.TrimSpace(input.Name)
	if name == "" {
		return task, fmt.Errorf("name is required")
	}
	taskType := strings.TrimSpace(input.TaskType)
	if !isValidTaskType(taskType) {
		return task, fmt.Errorf("invalid task_type")
	}
	if !isExecutableTaskType(taskType) {
		return task, fmt.Errorf("任务类型暂不支持")
	}
	cronExpr := strings.TrimSpace(input.CronExpression)
	if cronExpr == "" {
		return task, fmt.Errorf("cron_expression is required")
	}
	nextRun, err := s.nextRun(cronExpr, time.Now().UTC())
	if err != nil {
		return task, fmt.Errorf("invalid cron_expression")
	}

	configJSON := datatypes.JSON([]byte("{}"))
	if input.Config != nil {
		if payload, err := json.Marshal(input.Config); err == nil {
			configJSON = datatypes.JSON(payload)
		}
	}

	now := time.Now().UTC()
	task = ScheduledTask{
		ID:             uuid.NewString(),
		Name:           name,
		TaskType:       taskType,
		CronExpression: cronExpr,
		Enabled:        input.Enabled,
		Status:         string(TaskStatusPending),
		Progress:       0,
		LastRun:        nil,
		NextRun:        &nextRun,
		RunCount:       0,
		SuccessCount:   0,
		FailureCount:   0,
		ErrorMessage:   nil,
		Config:         configJSON,
		CreatedAt:      &now,
		UpdatedAt:      &now,
	}

	if err := s.db.WithContext(ctx).Create(&task).Error; err != nil {
		return task, err
	}
	return task, nil
}

func (s *Service) DeleteTask(ctx context.Context, taskID string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("database not initialized")
	}
	if strings.TrimSpace(taskID) == "" {
		return gorm.ErrRecordNotFound
	}

	result := s.db.WithContext(ctx).Where("id = ?", taskID).Delete(&ScheduledTask{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func (s *Service) SetTaskEnabled(ctx context.Context, taskID string, enabled bool) (ScheduledTask, error) {
	task, err := s.GetTask(ctx, taskID)
	if err != nil {
		return task, err
	}

	updates := map[string]interface{}{
		"enabled":    enabled,
		"updated_at": time.Now().UTC(),
	}
	if enabled {
		if nextRun, err := s.nextRun(task.CronExpression, time.Now().UTC()); err == nil {
			updates["next_run"] = nextRun
		}
	}

	if err := s.db.WithContext(ctx).Model(&ScheduledTask{}).Where("id = ?", taskID).Updates(updates).Error; err != nil {
		return task, err
	}
	return s.GetTask(ctx, taskID)
}

func (s *Service) run(ctx context.Context) {
	ticker := time.NewTicker(s.checkInterval)
	defer ticker.Stop()
	defer close(s.done)

	s.processDueTasks(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.processDueTasks(ctx)
		}
	}
}

func (s *Service) processDueTasks(ctx context.Context) {
	if s == nil || s.db == nil {
		return
	}

	now := time.Now().UTC()
	var tasks []ScheduledTask
	if err := s.db.WithContext(ctx).
		Where("enabled = ? AND (next_run IS NULL OR next_run <= ?) AND status <> ?", true, now, string(TaskStatusRunning)).
		Find(&tasks).Error; err != nil {
		if s.logger != nil {
			s.logger.Warn("query due tasks failed", zap.Error(err))
		}
		return
	}

	for _, task := range tasks {
		task := task
		s.limit <- struct{}{}
		go func() {
			defer func() { <-s.limit }()
			s.executeTask(ctx, task)
		}()
	}
}

func (s *Service) executeTask(ctx context.Context, task ScheduledTask) {
	startedAt := time.Now().UTC()
	update := map[string]interface{}{
		"status":     string(TaskStatusRunning),
		"progress":   0,
		"last_run":   startedAt,
		"run_count":  gorm.Expr("run_count + 1"),
		"updated_at": startedAt,
	}

	result := s.db.WithContext(ctx).
		Model(&ScheduledTask{}).
		Where("id = ? AND enabled = ? AND status <> ?", task.ID, true, string(TaskStatusRunning)).
		Updates(update)
	if result.Error != nil {
		if s.logger != nil {
			s.logger.Warn("start task failed", zap.Error(result.Error), zap.String("task_id", task.ID))
		}
		return
	}
	if result.RowsAffected == 0 {
		return
	}

	execution := TaskExecution{
		ID:        uuid.NewString(),
		TaskID:    task.ID,
		StartedAt: startedAt,
		Status:    string(TaskStatusRunning),
		Duration:  0,
	}
	if err := s.db.WithContext(ctx).Create(&execution).Error; err != nil && s.logger != nil {
		s.logger.Warn("create task execution failed", zap.Error(err), zap.String("task_id", task.ID))
	}

	var taskResult map[string]interface{}
	var taskErr error
	defer func() {
		if rec := recover(); rec != nil {
			taskErr = fmt.Errorf("task panic")
			if s.logger != nil {
				s.logger.Error("task panic", zap.Any("recover", rec), zap.String("task_id", task.ID))
			}
		}

		s.finishTask(ctx, task, execution, startedAt, taskResult, taskErr)
	}()

	taskResult, taskErr = s.runTask(ctx, task)
}

func (s *Service) finishTask(
	ctx context.Context,
	task ScheduledTask,
	execution TaskExecution,
	startedAt time.Time,
	taskResult map[string]interface{},
	taskErr error,
) {
	finishedAt := time.Now().UTC()
	duration := finishedAt.Sub(startedAt).Seconds()
	status := TaskStatusCompleted
	progress := 100.0
	var errMsg *string

	if taskErr != nil {
		status = TaskStatusFailed
		progress = 0
		msg := taskErr.Error()
		errMsg = &msg
	}

	resultJSON := datatypes.JSON(nil)
	if taskResult != nil {
		if payload, err := json.Marshal(taskResult); err == nil {
			resultJSON = datatypes.JSON(payload)
		}
	}

	execUpdates := map[string]interface{}{
		"finished_at":   finishedAt,
		"status":        string(status),
		"duration":      duration,
		"result":        resultJSON,
		"error_message": errMsg,
	}
	_ = s.db.WithContext(ctx).Model(&TaskExecution{}).Where("id = ?", execution.ID).Updates(execUpdates).Error

	nextRun, err := s.nextRun(task.CronExpression, startedAt)
	var nextRunPtr *time.Time
	if err == nil {
		nextRunPtr = &nextRun
	}

	taskUpdates := map[string]interface{}{
		"status":        string(status),
		"progress":      progress,
		"next_run":      nextRunPtr,
		"updated_at":    finishedAt,
		"error_message": errMsg,
	}
	if status == TaskStatusCompleted {
		taskUpdates["success_count"] = gorm.Expr("success_count + 1")
		taskUpdates["error_message"] = nil
	} else {
		taskUpdates["failure_count"] = gorm.Expr("failure_count + 1")
	}

	_ = s.db.WithContext(ctx).Model(&ScheduledTask{}).Where("id = ?", task.ID).Updates(taskUpdates).Error
}

func (s *Service) runTask(ctx context.Context, task ScheduledTask) (map[string]interface{}, error) {
	switch strings.TrimSpace(task.TaskType) {
	case string(TaskTypeDeviceInspection):
		return s.executeDeviceInspection(ctx, task)
	case string(TaskTypeNetworkScan):
		return s.executeNetworkScan(ctx, task)
	case string(TaskTypeSystemHealth):
		return s.executeSystemHealthCheck(ctx, task)
	case string(TaskTypeDeviceBackup):
		return s.executeDeviceBackup(ctx, task)
	case string(TaskTypeDataCleanup):
		return s.executeDataCleanup(ctx, task)
	case string(TaskTypeReportGeneration):
		return s.executeReportGeneration(ctx, task)
	default:
		return nil, fmt.Errorf("unknown task type")
	}
}

func (s *Service) executeDeviceInspection(ctx context.Context, task ScheduledTask) (map[string]interface{}, error) {
	if s.deviceService == nil || s.probeService == nil {
		return nil, fmt.Errorf("device service not configured")
	}

	config := s.decodeConfig(task.Config)
	checkConnectivity := readBool(config, "check_connectivity", true)
	collectMetrics := readBool(config, "collect_metrics", true)

	if !checkConnectivity && !collectMetrics {
		return map[string]interface{}{
			"total_devices":     0,
			"inspected_count":   0,
			"online_count":      0,
			"offline_count":     0,
			"success_rate":      0.0,
			"metrics_collected": 0,
		}, nil
	}

	devicesList, err := s.deviceService.ListActiveDevices(ctx)
	if err != nil {
		return nil, err
	}

	total := len(devicesList)
	roundStart := time.Now().UTC()
	tracker := s.resolveEngineHealthTracker()
	tracker.RecordRoundStart(roundStart, total)

	if total == 0 {
		tracker.RecordRoundFinish(time.Now().UTC(), 0, 0, 0, 0, nil)
		return map[string]interface{}{
			"total_devices":     0,
			"inspected_count":   0,
			"online_count":      0,
			"offline_count":     0,
			"success_rate":      0.0,
			"metrics_collected": 0,
		}, nil
	}

	stateStore := newCollectionStateStore(s.loadCollectionStates(ctx, collectDeviceIDs(devicesList)))
	eligibleDevices, backoffSkipped, backoffProbeResults := s.partitionDevicesByBackoff(ctx, devicesList, stateStore, roundStart)
	eligibleDevices, pauseMaintSkipped := s.filterPauseCollectionDevices(ctx, eligibleDevices, roundStart)
	if len(pauseMaintSkipped) > 0 && s.logger != nil {
		s.logger.Info("skip connectivity probe and collection for devices in pause_collection maintenance",
			zap.Ints("maintenance_paused_ids", pauseMaintSkipped))
	}
	backoffSkippedSet := make(map[int]bool, len(backoffSkipped))
	for _, d := range backoffSkipped {
		backoffSkippedSet[d.ID] = true
	}

	targets := make([]devices.ProbeTarget, 0, len(eligibleDevices))
	for _, item := range eligibleDevices {
		targets = append(targets, devices.ProbeTarget{
			ID:            item.ID,
			IPAddress:     item.IPAddress,
			SnmpCommunity: item.SnmpCommunity,
			SnmpVersion:   item.SnmpVersion,
			SnmpPort:      item.SnmpPort,
			Tags:          item.Tags,
		})
	}

	onlineCount := 0
	offlineCount := 0
	inspectedCount := 0
	metricsCollected := 0
	failedDevices := len(backoffSkipped)

	// Step 1: Connectivity check
	// probeResults 供后续步骤复用：探测与指标采集、日志轮询面对同一批设备并使用同一份 SNMP 配置与超时，
	// 本轮已确认无应答的设备不必再逐个请求等超时。未做探测时为 nil，后续步骤维持原有行为。
	var probeResults map[int]devices.ProbeResult
	if checkConnectivity {
		probeResults = make(map[int]devices.ProbeResult, total)
		if len(targets) > 0 {
			for id, res := range s.probeService.BatchProbeDevices(ctx, targets, s.currentMaxConcurrent(ctx)) {
				probeResults[id] = res
			}
		}
		for id, res := range backoffProbeResults {
			probeResults[id] = res
		}
		for _, result := range probeResults {
			inspectedCount++
			if result.IcmpReachable {
				onlineCount++
			} else {
				offlineCount++
			}
			status, icmpStatus, snmpStatus := buildProbeStatuses(result)
			_ = s.deviceService.UpdateDeviceProbeStatus(
				ctx,
				result.DeviceID,
				status,
				icmpStatus,
				snmpStatus,
				result.IcmpResponseTime,
				conditionalLastSeen(result),
				&result.ProbedAt,
			)
			s.writeProbeMetricsBestEffort(ctx, result)
			if !backoffSkippedSet[result.DeviceID] && snmpProbeFailed(result) {
				s.recordCollectionFailure(ctx, stateStore, result.DeviceID, probeErrorFromResult(result), "snmp_probe", 0, time.Now().UTC())
				failedDevices++
			}
		}
	}

	// Step 2: Collect detailed SNMP metrics (temperature, bandwidth, etc.)
	// 本轮探测 SNMP 无应答或仍在退避熔断期的设备跳过：采集器对它的十几个采集阶段会逐个等满超时，
	// 拖住整轮采集、第 3 步告警评估和下一轮。
	metricsSkipped := len(backoffSkipped) + len(pauseMaintSkipped)
	if collectMetrics && s.snmpCollector != nil && s.metricsWriter != nil {
		collectList, skipped := snmpCollectionTargets(eligibleDevices, probeResults)
		collectList, maintSkipped := s.filterPauseCollectionDevices(ctx, collectList, time.Now().UTC())
		allMaintSkipped := append(append([]int(nil), pauseMaintSkipped...), maintSkipped...)
		metricsSkipped += len(skipped) + len(maintSkipped)
		if (metricsSkipped > 0 || len(allMaintSkipped) > 0) && s.logger != nil {
			s.logger.Info("skip SNMP metrics collection for devices in backoff, failed SNMP probe, or pause_collection maintenance",
				zap.Ints("probe_failed_ids", skipped),
				zap.Ints("maintenance_paused_ids", allMaintSkipped),
				zap.Int("backoff_skipped_count", len(backoffSkipped)))
		}
		var collectFailed int
		metricsCollected, collectFailed = s.collectDeviceMetricsWithStates(ctx, collectList, task.ID, len(collectList), stateStore)
		failedDevices += collectFailed
		s.collectCustomTemplateItems(ctx, collectList, time.Now().UTC())
	} else if checkConnectivity && !collectMetrics {
		for _, result := range probeResults {
			if !backoffSkippedSet[result.DeviceID] && result.IcmpReachable && result.SnmpReachable {
				s.recordCollectionSuccess(ctx, stateStore, result.DeviceID, 0, time.Now().UTC())
			}
		}
	}

	roundFinishedAt := time.Now().UTC()
	backoffSummaries := buildBackoffSummaries(devicesList, stateStore.snapshotMap(), roundFinishedAt)
	tracker.RecordRoundFinish(
		roundFinishedAt,
		roundFinishedAt.Sub(roundStart).Milliseconds(),
		total,
		metricsCollected,
		failedDevices,
		backoffSummaries,
	)

	// Step 3: Evaluate alert rules against collected metrics
	alertsCreated := 0
	alertsResolved := 0
	if s.alertEvaluator != nil {
		created, resolved, evalErr := s.alertEvaluator.EvaluateAll(ctx)
		if evalErr != nil {
			if s.logger != nil {
				s.logger.Warn("alert evaluation failed", zap.Error(evalErr))
			}
		} else {
			alertsCreated = created
			alertsResolved = resolved
		}
	}

	// Step 4: Collect alarm logs (trapbuffer + alarm active) and convert to alerts.
	// 采集路径由 logs.Service 决定：有 SNMP 凭据先走 nlmLogTable / hwAlarmActiveTable，
	// 失败或无数据再回退 SSH；此前只处理「有 SSH 用户名+密码」的设备，密钥认证与仅 SNMP 的设备被整台跳过。
	// 两类日志在同一轮内共用一次 SSH 会话：每次登录都会在设备上留下登录日志并被下一轮采回；
	// 同理按 logs.polling.interval_minutes 限频，指标采集仍按任务 cron 走。
	trapAlertsCreated := 0
	if s.logsService != nil && s.trapAlertBridge != nil && s.claimLogPoll(ctx, time.Now()) {
		for _, device := range devicesList {
			// 本轮 ICMP 与 SNMP 都无应答的设备不主动轮询：否则先等两次 SNMP walk 超时、再回退 SSH 等握手失败
			// （实测约 4 分钟）。告警转换照常执行：设备掉线前推送的 trap 只在 10 分钟窗口内可转，跳过就补不回来。
			if unreachableInRound(probeResults, device.ID) {
				if s.logger != nil {
					s.logger.Debug("skip alarm log polling for device unreachable in this round", zap.Int("device_id", device.ID))
				}
				trapAlertsCreated += s.convertLogsToAlerts(ctx, device.ID, device.IPAddress)
				continue
			}
			trapsPushed, evidenceErr := s.logsService.HasPushedTrapsSince(ctx, device.ID, time.Now().Add(-trapPushEvidenceWindow))
			if evidenceErr != nil && s.logger != nil {
				s.logger.Debug("trap push evidence lookup failed", zap.Int("device_id", device.ID), zap.Error(evidenceErr))
			}
			if trapsPushed && s.logger != nil {
				s.logger.Debug("device pushes traps, skip trapbuffer polling", zap.Int("device_id", device.ID))
			}
			results := s.logsService.CollectDeviceLogGroup(ctx, device.ID, alarmLogRequests(trapsPushed))
			for logType, result := range results {
				if result.Err != nil {
					if s.logger != nil {
						s.logger.Debug(logType+" log collection failed",
							zap.Int("device_id", device.ID), zap.Error(result.Err))
					}
				} else if result.Count > 0 {
					if s.logger != nil {
						s.logger.Info(logType+" logs collected",
							zap.Int("device_id", device.ID), zap.Int("count", result.Count))
					}
				}
			}

			// 将采集到的 warning/critical 日志转换为告警
			created := s.convertLogsToAlerts(ctx, device.ID, device.IPAddress)
			trapAlertsCreated += created
		}
	}

	successRate := 0.0
	if total > 0 {
		successRate = float64(onlineCount) / float64(total) * 100
	}

	s.updateTaskProgress(ctx, task.ID, 100)

	return map[string]interface{}{
		"total_devices":       total,
		"inspected_count":     inspectedCount,
		"online_count":        onlineCount,
		"offline_count":       offlineCount,
		"success_rate":        successRate,
		"metrics_collected":   metricsCollected,
		"metrics_skipped":     metricsSkipped,
		"alerts_created":      alertsCreated + trapAlertsCreated,
		"alerts_resolved":     alertsResolved,
		"trap_alerts_created": trapAlertsCreated,
	}, nil
}

// filterPauseCollectionDevices 过滤处于 pause_collection 模式计划维护期的设备，绝不修改 devices.is_monitored 永久标志。
func (s *Service) filterPauseCollectionDevices(ctx context.Context, list []devices.Device, now time.Time) ([]devices.Device, []int) {
	if s == nil || s.metricsWriter == nil || len(list) == 0 {
		return list, nil
	}
	maintMap, err := s.metricsWriter.GetActiveMaintenanceMapForDevices(ctx, now)
	if err != nil || len(maintMap) == 0 {
		return list, nil
	}
	kept := make([]devices.Device, 0, len(list))
	pausedIDs := make([]int, 0)
	for _, d := range list {
		if am, ok := maintMap[d.ID]; ok && am.Mode == monitoring.MaintenanceModePauseCollection {
			pausedIDs = append(pausedIDs, d.ID)
			continue
		}
		kept = append(kept, d)
	}
	return kept, pausedIDs
}

// currentMaxConcurrent 返回批量设备操作（探测/采集/备份）的并发上限。
// 动态读取"通用配置-最大并发任务数"（inspection.max_concurrent_tasks），
// 配置缺失/非法时回退内置默认，改配置无需重启即生效。
func (s *Service) currentMaxConcurrent(ctx context.Context) int {
	if s.settingsService == nil {
		return s.maxConcurrent
	}
	return s.settingsService.GetInspectionDefaults(ctx).MaxConcurrent
}

// collectDeviceMetrics collects detailed SNMP metrics from all devices
func (s *Service) collectDeviceMetrics(ctx context.Context, devicesList []devices.Device, taskID string, total int) int {
	collected, _ := s.collectDeviceMetricsWithStates(ctx, devicesList, taskID, total, nil)
	return collected
}

func (s *Service) collectDeviceMetricsWithStates(
	ctx context.Context,
	devicesList []devices.Device,
	taskID string,
	total int,
	stateStore *collectionStateStore,
) (int, int) {
	if s.snmpCollector == nil || s.metricsWriter == nil {
		return 0, 0
	}

	collected := 0
	failed := 0
	limit := make(chan struct{}, s.currentMaxConcurrent(ctx))
	var wg sync.WaitGroup
	var mu sync.Mutex

	for idx, device := range devicesList {
		device := device
		idx := idx

		wg.Add(1)
		limit <- struct{}{}

		go func() {
			defer wg.Done()
			defer func() { <-limit }()

			// 凭据不全的设备跳过（请求只会逐个等满超时）。按版本判定：v3 的凭据在 tags 里、没有 community，
			// 此前按「community 为空」跳过，v3 设备因此从未被定时采集。
			if devices.SNMPCredentialError(device.SnmpCommunity, device.SnmpVersion, device.SnmpPort, device.Tags) != "" {
				return
			}

			collectStart := time.Now()
			// Collect metrics via SNMP
			metrics, err := s.snmpCollector.CollectMetrics(
				ctx,
				device.IPAddress,
				device.Vendor,
				device.SnmpCommunity,
				device.SnmpVersion,
				device.SnmpPort,
				device.Tags,
			)
			durationMS := int(time.Since(collectStart).Milliseconds())
			if err != nil {
				if s.logger != nil {
					s.logger.Debug("SNMP metrics collection failed",
						zap.Int("device_id", device.ID),
						zap.String("ip", device.IPAddress),
						zap.Error(err))
				}
				if stateStore != nil {
					s.recordCollectionFailure(ctx, stateStore, device.ID, err, "snmp_collect", durationMS, time.Now().UTC())
				}
				mu.Lock()
				failed++
				mu.Unlock()
				return
			}

			writeReq := monitoring.BuildSNMPDeviceMetricsRequest(device.ID, metrics)

			if s.logger != nil {
				s.logger.Debug("writing device metrics",
					zap.Int("device_id", device.ID),
					zap.Int("metrics_count", len(writeReq.Metrics)),
					zap.Int("interfaces_count", len(writeReq.Interfaces)))
			}

			result, err := s.metricsWriter.WriteDeviceMetrics(ctx, writeReq)
			if err != nil {
				if err == monitoring.ErrNoMetrics {
					if s.logger != nil {
						s.logger.Warn("no metrics to write",
							zap.Int("device_id", device.ID),
							zap.Int("metrics_count", len(writeReq.Metrics)),
							zap.Int("interfaces_count", len(writeReq.Interfaces)))
					}
				} else {
					if s.logger != nil {
						s.logger.Warn("failed to write device metrics",
							zap.Int("device_id", device.ID),
							zap.Error(err))
					}
					if stateStore != nil {
						s.recordCollectionFailure(ctx, stateStore, device.ID, err, "metrics_write", durationMS, time.Now().UTC())
					}
					mu.Lock()
					failed++
					mu.Unlock()
				}
				return
			}

			if stateStore != nil {
				s.recordCollectionSuccess(ctx, stateStore, device.ID, durationMS, time.Now().UTC())
			}

			mu.Lock()
			collected++
			mu.Unlock()

			if s.logger != nil {
				s.logger.Debug("device metrics written successfully",
					zap.Int("device_id", device.ID),
					zap.Int("device_metrics", result.DeviceMetrics),
					zap.Int("interface_metrics", result.InterfaceMetrics),
					zap.Bool("has_cpu", metrics.CPUUsage != nil),
					zap.Bool("has_memory", metrics.MemoryUsage != nil),
					zap.Bool("has_temp", metrics.Temperature != nil),
					zap.Int("interfaces", len(metrics.Interfaces)))
			}
		}()

		// Update progress
		if total > 0 {
			progress := float64(idx+1)/float64(total)*50 + 50 // 50-100% for metrics collection
			s.updateTaskProgress(ctx, taskID, progress)
		}
	}

	wg.Wait()
	return collected, failed
}

const customTemplateItemWorkerLimit = 8

// collectCustomTemplateItems 按设备生效的监控方案调度自定义采集项（SNMP OID / ICMP / TCP / HTTP），
// 采用有界信号量 worker pool 限流，并同步执行接口 LLD 过滤落库标记。
func (s *Service) collectCustomTemplateItems(ctx context.Context, devicesList []devices.Device, now time.Time) {
	if s == nil || s.db == nil || s.metricsWriter == nil || len(devicesList) == 0 {
		return
	}

	collector := monitoring.NewCustomCollector(s.probeService)
	limit := make(chan struct{}, customTemplateItemWorkerLimit)
	var wg sync.WaitGroup

	for _, device := range devicesList {
		device := device
		wg.Add(1)
		limit <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-limit }()

			cfg, err := s.metricsWriter.ResolveEffectiveTemplateConfig(ctx, device.ID)
			if err != nil || cfg == nil {
				return
			}

			if len(cfg.LLDRules) > 0 {
				if lldErr := monitoring.ApplyLLDInterfaceFilter(ctx, s.db, device.ID, cfg.LLDRules, now); lldErr != nil && s.logger != nil {
					s.logger.Debug("apply LLD interface filter failed", zap.Int("device_id", device.ID), zap.Error(lldErr))
				}
			}

			if len(cfg.Items) == 0 {
				return
			}

			var latestRows []monitoring.DeviceLatestMetric
			_ = s.db.WithContext(ctx).
				Where("device_id = ? AND interface_name = ''", device.ID).
				Find(&latestRows).Error
			latestByMetric := make(map[string]monitoring.DeviceLatestMetric, len(latestRows))
			for _, row := range latestRows {
				latestByMetric[row.MetricName] = row
			}

			points := make([]monitoring.DeviceLatestMetric, 0)
			for _, item := range cfg.Items {
				var lastAt *time.Time
				var prev *monitoring.PrevSample
				if existing, ok := latestByMetric[item.ItemKey]; ok {
					t := existing.CollectedAt
					lastAt = &t
					if existing.MetricValue != nil {
						prev = &monitoring.PrevSample{
							Value:       *existing.MetricValue,
							CollectedAt: existing.CollectedAt,
							CurrentAt:   now,
						}
					}
				}
				if !monitoring.CustomItemDue(item, lastAt, now) {
					continue
				}

				res, colErr := collector.CollectItem(ctx, device, item, prev)
				if colErr != nil {
					continue
				}
				unit := item.Unit
				var unitPtr *string
				if unit != "" {
					unitPtr = &unit
				}
				rawText := truncateRunes(res.DisplayText, 512)
				var rawPtr *string
				if rawText != "" {
					rawPtr = &rawText
				}
				appTag := item.ApplicationTag
				if appTag == "" {
					appTag = "custom"
				}
				points = append(points, monitoring.DeviceLatestMetric{
					DeviceID:       device.ID,
					MetricName:     item.ItemKey,
					InterfaceName:  "",
					ItemKey:        item.ItemKey,
					ApplicationTag: appTag,
					MetricValue:    res.NumericVal,
					RawText:        rawPtr,
					MetricUnit:     unitPtr,
					CollectedAt:    now,
					UpdatedAt:      now,
				})
			}

			if len(points) > 0 {
				if upErr := s.metricsWriter.UpsertLatestMetrics(ctx, points); upErr != nil && s.logger != nil {
					s.logger.Debug("upsert custom item latest metrics failed", zap.Int("device_id", device.ID), zap.Error(upErr))
				}
			}
		}()
	}

	wg.Wait()
}

// truncateRunes 按 UTF-8 rune 边界将文本安全截断到 maxRunes 以内，
// 防止 64KB HTTP 响应体直接落库触发 PostgreSQL varchar(512) 长度溢出回滚。
func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || len(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

// convertLogsToAlerts queries recent warning/critical logs for a device and creates alerts
func (s *Service) convertLogsToAlerts(ctx context.Context, deviceID int, ipAddress string) int {
	if s.trapAlertBridge == nil || s.db == nil {
		return 0
	}

	type logRow struct {
		Level    string `gorm:"column:level"`
		Facility string `gorm:"column:facility"`
		Message  string `gorm:"column:message"`
		Source   string `gorm:"column:source"`
	}

	var recentLogs []logRow
	err := s.db.WithContext(ctx).
		Table("device_logs").
		Select("level, facility, message, source").
		Where("device_id = ? AND level IN ? AND collected_at >= NOW() - INTERVAL '10 minutes'",
			deviceID, []string{"critical", "error", "warning"}).
		Order("collected_at DESC").
		Limit(50).
		Find(&recentLogs).Error
	if err != nil || len(recentLogs) == 0 {
		return 0
	}

	created := 0
	for _, log := range recentLogs {
		trapOID, facility := alertIdentityFromLog(log.Message, log.Facility)
		alertErr := s.trapAlertBridge.CreateTrapAlert(
			ctx, deviceID, log.Level, facility, log.Message, trapOID, ipAddress,
		)
		if alertErr == nil {
			created++
		}
	}

	return created
}

// logMessageOIDPattern 匹配消息中的告警 OID：至少 6 段数字，避免把 IP 地址当成 OID。
var logMessageOIDPattern = regexp.MustCompile(`\b\d+(?:\.\d+){5,}\b`)

// alertIdentityFromLog 从告警日志正文提取 Trap OID 作为告警去重与标题标识，并在知识库收录该 OID 时
// 以知识库设施覆盖日志设施——日志入库时 hardware/configuration 已被折成 system，
// 只有按 OID 反查才能让硬件告警分到 hardware 分类。
func alertIdentityFromLog(message string, facility string) (string, string) {
	oid := logMessageOIDPattern.FindString(message)
	if oid == "" {
		return "", facility
	}
	if catalog, err := snmpmib.DefaultAlarmCatalog(); err == nil {
		if def, ok := catalog.LookupTrap(oid); ok && def.Facility != "" {
			return oid, def.Facility
		}
	}
	return oid, facility
}

func (s *Service) executeNetworkScan(ctx context.Context, task ScheduledTask) (map[string]interface{}, error) {
	if s.scanner == nil {
		return nil, fmt.Errorf("scanner not configured")
	}

	config := s.decodeConfig(task.Config)
	networks := readStringSlice(config, "networks")
	if len(networks) == 0 {
		if value, ok := config["target_network"].(string); ok && strings.TrimSpace(value) != "" {
			networks = []string{strings.TrimSpace(value)}
		}
	}
	if len(networks) == 0 {
		return nil, fmt.Errorf("networks is required")
	}

	scanType := readString(config, "scan_type", "ping")
	portScan := readBool(config, "port_scan", false)
	snmpScan := readBool(config, "snmp_scan", false)
	deepScan := readBool(config, "deep_scan", false)

	scanIDs := make([]string, 0, len(networks))
	for idx, network := range networks {
		req := devices.NetworkScanRequest{
			TargetNetwork: network,
			ScanType:      scanType,
			PortScan:      portScan,
			SnmpScan:      snmpScan,
			DeepScan:      deepScan,
		}
		scanID, err := s.scanner.StartScan(ctx, req, nil)
		if err != nil {
			return nil, err
		}
		scanIDs = append(scanIDs, scanID)
		progress := float64(idx+1) / float64(len(networks)) * 100
		s.updateTaskProgress(ctx, task.ID, progress)
	}

	return map[string]interface{}{
		"scan_count": len(scanIDs),
		"scan_ids":   scanIDs,
		"networks":   networks,
		"scan_type":  scanType,
	}, nil
}

func (s *Service) executeSystemHealthCheck(ctx context.Context, task ScheduledTask) (map[string]interface{}, error) {
	config := s.decodeConfig(task.Config)
	healthStatus := map[string]interface{}{}

	if readBool(config, "check_database", true) {
		var marker int
		if err := s.db.WithContext(ctx).Raw("SELECT 1").Scan(&marker).Error; err != nil {
			healthStatus["database"] = fmt.Sprintf("error: %s", err.Error())
		} else {
			healthStatus["database"] = "healthy"
		}
	}

	if readBool(config, "check_redis", true) {
		if s.redis == nil {
			healthStatus["redis"] = "not_configured"
		} else if err := s.redis.Ping(ctx).Err(); err != nil {
			healthStatus["redis"] = fmt.Sprintf("error: %s", err.Error())
		} else {
			healthStatus["redis"] = "healthy"
		}
	}

	if readBoolWithFallback(config, true, "check_disk_space", "checkDiskSpace") {
		path := defaultDiskPath()
		usage, err := disk.Usage(path)
		if err != nil {
			healthStatus["disk_space"] = fmt.Sprintf("error: %s", err.Error())
		} else {
			freeGB := float64(usage.Free) / 1024 / 1024 / 1024
			status := "healthy"
			if freeGB <= 10 {
				status = "low"
			}
			healthStatus["disk_space"] = map[string]interface{}{
				"free_gb": roundFloat(freeGB, 2),
				"status":  status,
			}
		}
	}

	unhealthy := make([]string, 0)
	for key, value := range healthStatus {
		if isUnhealthyValue(value) {
			unhealthy = append(unhealthy, key)
		}
	}

	overall := "healthy"
	if len(unhealthy) > 0 {
		overall = "warning"
	}

	s.updateTaskProgress(ctx, task.ID, 100)

	return map[string]interface{}{
		"health_status":        healthStatus,
		"overall_status":       overall,
		"unhealthy_components": unhealthy,
	}, nil
}

func (s *Service) executeDeviceBackup(ctx context.Context, task ScheduledTask) (map[string]interface{}, error) {
	if s.deviceService == nil {
		return nil, fmt.Errorf("device service not configured")
	}
	if s.settingsService == nil {
		return nil, fmt.Errorf("settings service not configured")
	}

	config := s.decodeConfig(task.Config)
	backupCfg, _ := s.settingsService.GetBackupConfig(ctx)

	backupPath := readStringWithFallback(config, "", "backup_path", "backupPath")
	retentionDays := readIntWithFallback(config, 0, "retention_days", "retentionDays")
	if strings.TrimSpace(backupPath) == "" {
		backupPath = backupCfg.BackupPath
	}
	if retentionDays == 0 {
		retentionDays = backupCfg.RetentionDays
	}
	if strings.TrimSpace(backupPath) == "" {
		backupPath = filepath.ToSlash(filepath.Clean("data/backups"))
	}
	if retentionDays < 0 {
		retentionDays = 0
	}

	timeoutSeconds := readIntWithFallback(config, 60, "timeout_seconds", "timeoutSeconds")
	if timeoutSeconds <= 0 {
		timeoutSeconds = 60
	}
	timeout := time.Duration(timeoutSeconds) * time.Second

	deviceIDs := readIntSliceWithFallback(config, "device_ids", "deviceIds")
	var devicesList []devices.Device
	var err error
	if len(deviceIDs) > 0 {
		devicesList, err = s.deviceService.GetDevicesByIDs(ctx, deviceIDs)
	} else {
		devicesList, err = s.deviceService.ListActiveDevices(ctx)
	}
	if err != nil {
		return nil, err
	}

	targets := make([]deviceBackupTarget, 0, len(devicesList))
	for _, device := range devicesList {
		if strings.TrimSpace(device.IPAddress) == "" {
			continue
		}

		protocol := "ssh"
		if device.CliProtocol != nil && strings.TrimSpace(*device.CliProtocol) != "" {
			protocol = strings.ToLower(strings.TrimSpace(*device.CliProtocol))
		}

		if protocol == "telnet" {
			// Telnet 设备需要用户名和密码
			if device.TelnetUsername == nil || strings.TrimSpace(*device.TelnetUsername) == "" {
				continue
			}
			if device.TelnetPassword == nil || strings.TrimSpace(*device.TelnetPassword) == "" {
				continue
			}
			port := 23
			if device.TelnetPort != nil && *device.TelnetPort > 0 {
				port = *device.TelnetPort
			}
			enablePwd := ""
			if device.EnablePassword != nil {
				enablePwd = *device.EnablePassword
			}
			targets = append(targets, deviceBackupTarget{
				ID:             device.ID,
				Name:           device.Name,
				IPAddress:      device.IPAddress,
				Vendor:         device.Vendor,
				DeviceType:     device.DeviceType,
				CliProtocol:    "telnet",
				TelnetUsername: *device.TelnetUsername,
				TelnetPassword: *device.TelnetPassword,
				TelnetPort:     port,
				EnablePassword: enablePwd,
			})
		} else {
			// SSH 设备（默认）：密码与私钥任一配置即可发起认证（密钥认证设备允许密码为空）
			if device.SshUsername == nil || strings.TrimSpace(*device.SshUsername) == "" {
				continue
			}
			sshPassword := ""
			if device.SshPassword != nil {
				sshPassword = *device.SshPassword
			}
			privateKey, keyPassphrase := device.SSHKeyCredentials()
			if strings.TrimSpace(sshPassword) == "" && strings.TrimSpace(privateKey) == "" {
				continue
			}
			port := 22
			if device.SshPort != nil && *device.SshPort > 0 {
				port = *device.SshPort
			}
			targets = append(targets, deviceBackupTarget{
				ID:               device.ID,
				Name:             device.Name,
				IPAddress:        device.IPAddress,
				Vendor:           device.Vendor,
				DeviceType:       device.DeviceType,
				CliProtocol:      "ssh",
				SshUsername:      *device.SshUsername,
				SshPassword:      sshPassword,
				SshPrivateKey:    privateKey,
				SshKeyPassphrase: keyPassphrase,
				SshPort:          port,
			})
		}
	}

	backupRoot := filepath.Join(backupPath, "device_configs")
	backupDir := filepath.Join(backupRoot, time.Now().UTC().Format("20060102_150405"))
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return nil, err
	}

	if len(targets) == 0 {
		s.updateTaskProgress(ctx, task.ID, 100)
		return map[string]interface{}{
			"total_devices":     len(devicesList),
			"eligible_devices":  0,
			"backed_up_devices": 0,
			"failed_devices":    0,
			"backup_location":   backupDir,
			"backup_size_mb":    0,
			"manifest_path":     "",
			"retention_days":    retentionDays,
		}, nil
	}

	items, stats, err := s.performDeviceBackups(ctx, task.ID, targets, backupDir, timeout)
	if err != nil {
		return nil, err
	}

	manifest := deviceBackupManifest{
		GeneratedAt:     time.Now().UTC().Format(time.RFC3339),
		RetentionDays:   retentionDays,
		TotalDevices:    len(devicesList),
		EligibleDevices: len(targets),
		BackedUpDevices: stats.Success,
		FailedDevices:   stats.Failed,
		BackupDir:       backupDir,
		Items:           items,
	}
	manifestPath, manifestErr := writeDeviceBackupManifest(backupDir, manifest)
	if manifestErr != nil && s.logger != nil {
		s.logger.Warn("write device backup manifest failed", zap.Error(manifestErr))
	}

	purged := 0
	if retentionDays > 0 {
		if deleted, cleanupErr := cleanupOldDeviceBackups(backupRoot, retentionDays); cleanupErr == nil {
			purged = deleted
		} else if s.logger != nil {
			s.logger.Warn("cleanup old device backups failed", zap.Error(cleanupErr))
		}
	}

	failedItems := extractFailedDeviceBackups(items)
	backupSizeMB := roundFloat(float64(stats.TotalSize)/(1024*1024), 2)

	s.updateTaskProgress(ctx, task.ID, 100)

	return map[string]interface{}{
		"total_devices":     len(devicesList),
		"eligible_devices":  len(targets),
		"backed_up_devices": stats.Success,
		"failed_devices":    stats.Failed,
		"backup_location":   backupDir,
		"backup_size_mb":    backupSizeMB,
		"backup_size_bytes": stats.TotalSize,
		"manifest_path":     manifestPath,
		"retention_days":    retentionDays,
		"purged_folders":    purged,
		"failed_items":      failedItems,
	}, nil
}

func (s *Service) executeDataCleanup(ctx context.Context, task ScheduledTask) (map[string]interface{}, error) {
	config := s.decodeConfig(task.Config)
	retentionDays := readIntWithFallback(config, 90, "retention_days", "retentionDays")
	if retentionDays <= 0 {
		retentionDays = 90
	}

	cleanupLogs := readBoolWithFallback(config, true, "cleanup_logs", "cleanupLogs", "cleanup_audit_logs")
	cleanupMetrics := readBoolWithFallback(config, true, "cleanup_old_metrics", "cleanupOldMetrics", "cleanup_metrics")

	results := map[string]interface{}{}
	now := time.Now().UTC()
	metricsCutoff := now.AddDate(0, 0, -retentionDays)

	logRetentionDays := retentionDays
	logAutoCleanupEnabled := true
	if s.settingsService != nil {
		if item, err := s.settingsService.GetSetting(ctx, "logs.retention_days"); err == nil && item != nil {
			switch v := item.Value.(type) {
			case int:
				logRetentionDays = v
			case int64:
				logRetentionDays = int(v)
			case float64:
				logRetentionDays = int(v)
			case string:
				if parsed, convErr := strconv.Atoi(strings.TrimSpace(v)); convErr == nil {
					logRetentionDays = parsed
				}
			}
		}
		if item, err := s.settingsService.GetSetting(ctx, "logs.auto_cleanup_enabled"); err == nil && item != nil {
			if v, ok := item.Value.(bool); ok {
				logAutoCleanupEnabled = v
			}
		}
	}
	if logRetentionDays <= 0 {
		logRetentionDays = retentionDays
	}
	if logRetentionDays <= 0 {
		logRetentionDays = 90
	}
	if logRetentionDays > 3650 {
		logRetentionDays = 3650
	}
	logCutoff := now.AddDate(0, 0, -logRetentionDays)

	if cleanupLogs && logAutoCleanupEnabled {
		if s.settingsService == nil {
			return nil, fmt.Errorf("settings service not configured")
		}
		deleted, err := s.settingsService.CleanupAuditLogs(ctx, logCutoff)
		if err != nil {
			return nil, err
		}
		results["audit_logs_deleted"] = deleted

		deviceLogsDeleted, err := s.cleanupDeviceLogs(ctx, logCutoff)
		if err != nil {
			return nil, err
		}
		results["device_logs_deleted"] = deviceLogsDeleted
	}

	if cleanupMetrics {
		tableResults, err := s.cleanupMetricsTables(ctx, metricsCutoff)
		if err != nil {
			return nil, err
		}
		for key, value := range tableResults {
			results[key] = value
		}
	}

	s.updateTaskProgress(ctx, task.ID, 100)

	return map[string]interface{}{
		"retention_days":            retentionDays,
		"logs_retention_days":       logRetentionDays,
		"logs_auto_cleanup_enabled": logAutoCleanupEnabled,
		"cleanup_results":           results,
	}, nil
}

func (s *Service) executeReportGeneration(ctx context.Context, task ScheduledTask) (map[string]interface{}, error) {
	if s.reportService == nil {
		return nil, fmt.Errorf("report service not configured")
	}
	if strings.TrimSpace(s.reportOutputDir) == "" {
		return nil, fmt.Errorf("report output not configured")
	}

	config := s.decodeConfig(task.Config)
	scheduleIDs := readIntSliceWithFallback(config, "schedule_ids", "scheduleIds")

	query := s.reportService.DB().WithContext(ctx).Model(&reports.ReportSchedule{})
	if len(scheduleIDs) > 0 {
		query = query.Where("id IN ?", scheduleIDs)
	} else {
		query = query.Where("is_active = ?", true)
	}

	var schedules []reports.ReportSchedule
	if err := query.Find(&schedules).Error; err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	due := make([]reports.ReportSchedule, 0, len(schedules))

	for _, schedule := range schedules {
		if !schedule.IsActive {
			continue
		}

		if schedule.NextRun == nil {
			from := now
			if schedule.LastRun != nil && !schedule.LastRun.IsZero() {
				from = *schedule.LastRun
			}
			next, err := nextScheduleRun(schedule.CronExpression, from)
			if err != nil {
				continue
			}
			if next.After(now) {
				_ = s.reportService.DB().WithContext(ctx).
					Model(&reports.ReportSchedule{}).
					Where("id = ?", schedule.ID).
					Updates(map[string]interface{}{
						"next_run":   next,
						"updated_at": now,
					}).Error
				continue
			}
		} else if schedule.NextRun.After(now) {
			continue
		}

		due = append(due, schedule)
	}

	results := make([]map[string]interface{}, 0, len(due))
	failedCount := 0

	for idx, schedule := range due {
		item, err := s.generateReportForSchedule(ctx, schedule)
		if err != nil {
			failedCount++
			item["error"] = err.Error()
		}
		results = append(results, item)

		progress := float64(idx+1) / float64(len(due)) * 100
		s.updateTaskProgress(ctx, task.ID, progress)
	}

	if len(due) == 0 {
		s.updateTaskProgress(ctx, task.ID, 100)
	}

	return map[string]interface{}{
		"total_schedules":   len(schedules),
		"due_schedules":     len(due),
		"generated_count":   len(due) - failedCount,
		"failed_count":      failedCount,
		"generated_reports": results,
	}, nil
}

func (s *Service) updateTaskProgress(ctx context.Context, taskID string, progress float64) {
	if s == nil || s.db == nil {
		return
	}
	if progress < 0 {
		progress = 0
	}
	if progress > 100 {
		progress = 100
	}
	_ = s.db.WithContext(ctx).
		Model(&ScheduledTask{}).
		Where("id = ?", taskID).
		Updates(map[string]interface{}{
			"progress":   progress,
			"updated_at": time.Now().UTC(),
		}).Error
}

func (s *Service) nextRun(expression string, from time.Time) (time.Time, error) {
	if s == nil {
		return time.Time{}, fmt.Errorf("scheduler service not configured")
	}
	schedule, err := s.parser.Parse(expression)
	if err != nil {
		return time.Time{}, err
	}
	return schedule.Next(from), nil
}

// 采集任务的身份与节奏常量。
//
// 历史背景：Python→Go 迁移时把采集节奏写进了任务 ID（metrics_collection_5min），而任务的 cron
// 与名称迁移时都是 3 分钟，三者从第一天起就不一致；ID 又是主键、被 task_executions.task_id
// 软引用，改一次节奏就要迁移主键。现在 ID 只表达身份、不含节奏，节奏统一由
// MetricsCollectionInterval 派生（cron 与显示名都从它生成）；页面采样间隔
// （monitoring.DashboardSampleInterval）必须与它相等，由跨包守卫测试把关。
const (
	// MetricsCollectionTaskID 采集任务的稳定 ID（不含节奏，改节奏无需迁移主键）
	MetricsCollectionTaskID = "metrics_collection"
	// metricsCollectionTaskLegacyID 迁移前的历史 ID，仅在 migrateMetricsCollectionTaskID 中使用
	metricsCollectionTaskLegacyID = "metrics_collection_5min"
	// MetricsCollectionInterval 指标采集节奏：任务 cron、任务显示名、监控页采样间隔都对齐它
	MetricsCollectionInterval = 5 * time.Minute
)

// migrateMetricsCollectionTaskID 把历史遗留的采集任务 ID 改成不含节奏的稳定 ID。
//
// 幂等：旧 ID 不存在（已迁移或全新库）时直接返回，不做任何写入；
// 旧新 ID 同时存在时不做改名（会撞主键）并告警，保留现场由人工确认，避免静默改动采集节奏。
// 改名必须同时同步 task_executions.task_id（软引用，无外键），否则历史执行记录成为孤儿，
// 所以两步放在一个事务里。
//
// 返回是否真的发生了迁移。
func migrateMetricsCollectionTaskID(ctx context.Context, db *gorm.DB, logger *zap.Logger) (bool, error) {
	if db == nil {
		return false, fmt.Errorf("database not initialized")
	}

	var legacyCount int64
	if err := db.WithContext(ctx).Model(&ScheduledTask{}).
		Where("id = ?", metricsCollectionTaskLegacyID).
		Count(&legacyCount).Error; err != nil {
		return false, err
	}
	if legacyCount == 0 {
		return false, nil
	}

	var currentCount int64
	if err := db.WithContext(ctx).Model(&ScheduledTask{}).
		Where("id = ?", MetricsCollectionTaskID).
		Count(&currentCount).Error; err != nil {
		return false, err
	}
	if currentCount > 0 {
		if logger != nil {
			logger.Warn("采集任务新旧 ID 同时存在，跳过改名，请人工确认后删除多余任务",
				zap.String("legacy_id", metricsCollectionTaskLegacyID),
				zap.String("current_id", MetricsCollectionTaskID))
		}
		return false, nil
	}

	now := time.Now().UTC()
	if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(
			"UPDATE scheduled_tasks SET id = ?, updated_at = ? WHERE id = ?",
			MetricsCollectionTaskID, now, metricsCollectionTaskLegacyID,
		).Error; err != nil {
			return err
		}
		return tx.Exec(
			"UPDATE task_executions SET task_id = ? WHERE task_id = ?",
			MetricsCollectionTaskID, metricsCollectionTaskLegacyID,
		).Error
	}); err != nil {
		return false, err
	}

	if logger != nil {
		logger.Info("采集任务 ID 已迁移",
			zap.String("from", metricsCollectionTaskLegacyID),
			zap.String("to", MetricsCollectionTaskID))
	}
	return true, nil
}

type defaultTaskSeed struct {
	ID             string
	Name           string
	TaskType       TaskType
	CronExpression string
	Enabled        bool
	Config         map[string]interface{}
}

func (s *Service) ensureDefaultTasks(ctx context.Context) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("database not initialized")
	}

	// 历史 ID 迁移必须早于下面的 seed 匹配：seed 用 id 或 name 命中存量任务，
	// 若旧 ID 还留着，新 ID 与名称两个键都不命中，会再建一条采集任务（双份采集）。
	if _, err := migrateMetricsCollectionTaskID(ctx, s.db, s.logger); err != nil && s.logger != nil {
		s.logger.Warn("采集任务 ID 迁移失败，本轮沿用旧 ID（下次启动重试）", zap.Error(err))
	}

	seeds := []defaultTaskSeed{
		{
			ID:             "daily_device_inspection",
			Name:           "每日设备巡检",
			TaskType:       TaskTypeDeviceInspection,
			CronExpression: "0 2 * * *",
			Enabled:        true,
			Config: map[string]interface{}{
				"check_connectivity": true,
				"collect_metrics":    true,
				"generate_report":    true,
			},
		},
		{
			ID:             MetricsCollectionTaskID,
			Name:           fmt.Sprintf("设备指标采集(%d分钟)", int(MetricsCollectionInterval.Minutes())),
			TaskType:       TaskTypeDeviceInspection,
			CronExpression: fmt.Sprintf("*/%d * * * *", int(MetricsCollectionInterval.Minutes())),
			Enabled:        true,
			Config: map[string]interface{}{
				"check_connectivity": true,
				"collect_metrics":    true,
				"generate_report":    false,
			},
		},
		{
			ID:             "hourly_network_scan",
			Name:           "每小时网络扫描",
			TaskType:       TaskTypeNetworkScan,
			CronExpression: "0 * * * *",
			Enabled:        false,
			Config: map[string]interface{}{
				"networks":  []string{"192.168.1.0/24"},
				"scan_type": "ping",
			},
		},
		{
			ID:             "weekly_system_health",
			Name:           "每周系统健康检查",
			TaskType:       TaskTypeSystemHealth,
			CronExpression: "0 6 * * 0",
			Enabled:        true,
			Config: map[string]interface{}{
				"check_database":   true,
				"check_redis":      true,
				"check_disk_space": true,
			},
		},
		{
			ID:             "monthly_data_cleanup",
			Name:           "每月数据清理",
			TaskType:       TaskTypeDataCleanup,
			CronExpression: "0 1 1 * *",
			Enabled:        true,
			Config: map[string]interface{}{
				"cleanup_logs":        true,
				"cleanup_old_metrics": true,
				"retention_days":      90,
			},
		},
	}

	ids := make([]string, 0, len(seeds))
	names := make([]string, 0, len(seeds))
	for _, seed := range seeds {
		ids = append(ids, seed.ID)
		names = append(names, seed.Name)
	}

	existing := make([]ScheduledTask, 0)
	if err := s.db.WithContext(ctx).
		Where("id IN ? OR name IN ?", ids, names).
		Find(&existing).Error; err != nil {
		return err
	}

	existingIDs := make(map[string]struct{}, len(existing))
	existingNames := make(map[string]struct{}, len(existing))
	for _, item := range existing {
		existingIDs[item.ID] = struct{}{}
		if strings.TrimSpace(item.Name) != "" {
			existingNames[item.Name] = struct{}{}
		}
	}

	now := time.Now().UTC()
	for _, seed := range seeds {
		if _, ok := existingIDs[seed.ID]; ok {
			// 特殊处理：采集任务的 cron 与名称由 MetricsCollectionInterval 派生，存量库每次启动都要同步
			if seed.ID == MetricsCollectionTaskID {
				if err := s.updateMetricsCollectionTask(ctx, seed, now); err != nil {
					if s.logger != nil {
						s.logger.Warn("update metrics collection task failed", zap.Error(err))
					}
				}
			}
			if seed.ID == "hourly_network_scan" {
				if err := s.disableNetworkScanTask(ctx, now); err != nil {
					return err
				}
			}
			continue
		}
		if _, ok := existingNames[seed.Name]; ok {
			if seed.ID == "hourly_network_scan" {
				if err := s.disableNetworkScanTask(ctx, now); err != nil {
					return err
				}
			}
			continue
		}
		if seed.ID == MetricsCollectionTaskID {
			// 旧 ID 行还在说明上面的迁移没有完成（失败已记 Warn）：旧任务本轮照旧运行，下次启动重试迁移。
			// 旧行名称带着当时的节奏，节奏改过后按新名称匹配不到它；此时新建会变成双份采集，
			// 而且下次启动迁移会因新旧 ID 并存拒绝改名，双任务就永久保留下来。
			var legacyCount int64
			if err := s.db.WithContext(ctx).Model(&ScheduledTask{}).
				Where("id = ?", metricsCollectionTaskLegacyID).
				Count(&legacyCount).Error; err != nil {
				return err
			}
			if legacyCount > 0 {
				continue
			}
		}

		config := seed.Config
		if config == nil {
			config = map[string]interface{}{}
		}
		configJSON, err := encodeJSON(config)
		if err != nil {
			configJSON = datatypes.JSON([]byte("{}"))
		}

		nextRun, err := s.nextRun(seed.CronExpression, now)
		if err != nil {
			nextRun = now.Add(time.Hour)
		}

		task := ScheduledTask{
			ID:             seed.ID,
			Name:           seed.Name,
			TaskType:       string(seed.TaskType),
			CronExpression: seed.CronExpression,
			Enabled:        seed.Enabled,
			Status:         string(TaskStatusPending),
			Progress:       0,
			LastRun:        nil,
			NextRun:        &nextRun,
			RunCount:       0,
			SuccessCount:   0,
			FailureCount:   0,
			ErrorMessage:   nil,
			Config:         configJSON,
			CreatedAt:      &now,
			UpdatedAt:      &now,
		}

		if err := s.db.WithContext(ctx).Create(&task).Error; err != nil {
			return err
		}
	}

	return nil
}

func (s *Service) disableNetworkScanTask(ctx context.Context, now time.Time) error {
	updates := map[string]interface{}{
		"enabled":    false,
		"updated_at": now,
	}
	return s.db.WithContext(ctx).
		Model(&ScheduledTask{}).
		Where("id = ? OR name = ?", "hourly_network_scan", "每小时网络扫描").
		Updates(updates).Error
}

func (s *Service) updateMetricsCollectionTask(ctx context.Context, seed defaultTaskSeed, now time.Time) error {
	// 更新指标采集任务的 cron 表达式和名称
	nextRun, err := s.nextRun(seed.CronExpression, now)
	if err != nil {
		nextRun = now.Add(MetricsCollectionInterval)
	}

	// 同步 config（如 check_connectivity 开关）；原实现只更 cron/name，
	// 导致已存在任务的 config 永不更新——离线/恢复探测无法对存量库生效。
	configJSON, encErr := encodeJSON(seed.Config)
	if encErr != nil {
		configJSON = datatypes.JSON([]byte("{}"))
	}
	updates := map[string]interface{}{
		"name":            seed.Name,
		"cron_expression": seed.CronExpression,
		"config":          configJSON,
		"next_run":        nextRun,
		"updated_at":      now,
	}

	return s.db.WithContext(ctx).
		Model(&ScheduledTask{}).
		Where("id = ?", seed.ID).
		Updates(updates).Error
}

func (s *Service) decodeConfig(raw datatypes.JSON) map[string]interface{} {
	if len(raw) == 0 {
		return map[string]interface{}{}
	}
	var cfg map[string]interface{}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return map[string]interface{}{}
	}
	return cfg
}

func isValidTaskType(taskType string) bool {
	switch strings.TrimSpace(taskType) {
	case string(TaskTypeDeviceInspection),
		string(TaskTypeNetworkScan),
		string(TaskTypeDeviceBackup),
		string(TaskTypeSystemHealth),
		string(TaskTypeDataCleanup),
		string(TaskTypeReportGeneration):
		return true
	default:
		return false
	}
}

func isExecutableTaskType(taskType string) bool {
	switch strings.TrimSpace(taskType) {
	case string(TaskTypeDeviceInspection),
		string(TaskTypeNetworkScan),
		string(TaskTypeSystemHealth),
		string(TaskTypeDeviceBackup),
		string(TaskTypeDataCleanup),
		string(TaskTypeReportGeneration):
		return true
	default:
		return false
	}
}

func readBool(config map[string]interface{}, key string, fallback bool) bool {
	value, ok := config[key]
	if !ok {
		return fallback
	}
	if flag, ok := value.(bool); ok {
		return flag
	}
	return fallback
}

func readString(config map[string]interface{}, key string, fallback string) string {
	value, ok := config[key]
	if !ok {
		return fallback
	}
	if text, ok := value.(string); ok && strings.TrimSpace(text) != "" {
		return strings.TrimSpace(text)
	}
	return fallback
}

func readStringSlice(config map[string]interface{}, key string) []string {
	value, ok := config[key]
	if !ok {
		return []string{}
	}
	rawList, ok := value.([]interface{})
	if !ok {
		return []string{}
	}
	result := make([]string, 0, len(rawList))
	for _, item := range rawList {
		if text, ok := item.(string); ok {
			text = strings.TrimSpace(text)
			if text != "" {
				result = append(result, text)
			}
		}
	}
	return result
}

func readBoolWithFallback(config map[string]interface{}, fallback bool, keys ...string) bool {
	for _, key := range keys {
		value, ok := config[key]
		if !ok {
			continue
		}
		if flag, ok := value.(bool); ok {
			return flag
		}
		if text, ok := value.(string); ok {
			if parsed, err := strconv.ParseBool(strings.TrimSpace(text)); err == nil {
				return parsed
			}
		}
		if number, ok := value.(float64); ok {
			return number != 0
		}
		if number, ok := value.(int); ok {
			return number != 0
		}
		if number, ok := value.(int64); ok {
			return number != 0
		}
	}
	return fallback
}

func readStringWithFallback(config map[string]interface{}, fallback string, keys ...string) string {
	for _, key := range keys {
		value, ok := config[key]
		if !ok {
			continue
		}
		if text, ok := value.(string); ok && strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text)
		}
	}
	return fallback
}

func readIntWithFallback(config map[string]interface{}, fallback int, keys ...string) int {
	for _, key := range keys {
		value, ok := config[key]
		if !ok {
			continue
		}
		switch v := value.(type) {
		case int:
			return v
		case int64:
			return int(v)
		case float64:
			return int(v)
		case string:
			if parsed, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				return parsed
			}
		}
	}
	return fallback
}

func readIntSliceWithFallback(config map[string]interface{}, keys ...string) []int {
	for _, key := range keys {
		value, ok := config[key]
		if !ok {
			continue
		}
		rawList, ok := value.([]interface{})
		if !ok {
			continue
		}
		result := make([]int, 0, len(rawList))
		for _, item := range rawList {
			switch v := item.(type) {
			case float64:
				result = append(result, int(v))
			case int:
				result = append(result, v)
			case int64:
				result = append(result, int(v))
			case string:
				if parsed, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
					result = append(result, parsed)
				}
			}
		}
		if len(result) > 0 {
			return result
		}
	}
	return []int{}
}

func roundFloat(value float64, precision int) float64 {
	if precision < 0 {
		return value
	}
	pow := math.Pow(10, float64(precision))
	return math.Round(value*pow) / pow
}

func nextScheduleRun(expression string, from time.Time) (time.Time, error) {
	parts := strings.Fields(expression)
	if len(parts) == 6 {
		parser := cron.NewParser(cron.Second | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
		schedule, err := parser.Parse(expression)
		if err != nil {
			return time.Time{}, err
		}
		return schedule.Next(from), nil
	}
	if len(parts) == 5 {
		parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
		schedule, err := parser.Parse(expression)
		if err != nil {
			return time.Time{}, err
		}
		return schedule.Next(from), nil
	}
	return time.Time{}, fmt.Errorf("invalid cron expression")
}

func (s *Service) generateReportForSchedule(ctx context.Context, schedule reports.ReportSchedule) (map[string]interface{}, error) {
	if s.reportService == nil {
		return nil, fmt.Errorf("report service not configured")
	}

	template, err := s.reportService.GetTemplate(ctx, schedule.TemplateID)
	if err != nil {
		_ = s.updateScheduleRun(ctx, schedule.ID, schedule.CronExpression, time.Now().UTC(), false)
		return map[string]interface{}{
			"schedule_id": schedule.ID,
			"status":      "failed",
		}, err
	}

	params := decodeJSONMap(schedule.DeviceFilters)
	for key, value := range decodeJSONMap(schedule.DataRange) {
		params[key] = value
	}
	if len(params) == 0 {
		params = map[string]interface{}{}
	}

	start, end := resolveReportDateRange(params)
	formats := decodeJSONStringSlice(schedule.OutputFormats)
	if len(formats) == 0 {
		formats = []string{"pdf"}
	}
	normalizedFormats := normalizeFormats(formats)

	filtersJSON, err := encodeJSON(params)
	if err != nil {
		_ = s.updateScheduleRun(ctx, schedule.ID, schedule.CronExpression, time.Now().UTC(), false)
		return map[string]interface{}{
			"schedule_id": schedule.ID,
			"status":      "failed",
		}, err
	}
	formatsJSON, err := encodeJSON(normalizedFormats)
	if err != nil {
		_ = s.updateScheduleRun(ctx, schedule.ID, schedule.CronExpression, time.Now().UTC(), false)
		return map[string]interface{}{
			"schedule_id": schedule.ID,
			"status":      "failed",
		}, err
	}

	var report reports.Report
	startedAt := time.Now().UTC()

	pendingReport, err := s.loadPendingReport(ctx, schedule.ID)
	if err != nil {
		_ = s.updateScheduleRun(ctx, schedule.ID, schedule.CronExpression, startedAt, false)
		return map[string]interface{}{
			"schedule_id": schedule.ID,
			"status":      "failed",
		}, err
	}

	if pendingReport != nil {
		updates := map[string]interface{}{
			"title":          schedule.Name,
			"description":    schedule.Description,
			"report_type":    template.ReportType,
			"start_date":     start,
			"end_date":       end,
			"device_filters": filtersJSON,
			"status":         "generating",
			"file_formats":   formatsJSON,
			"file_paths":     datatypes.JSON([]byte("{}")),
			"file_sizes":     datatypes.JSON([]byte("{}")),
			"error_message":  nil,
			"error_details":  datatypes.JSON([]byte("{}")),
			"updated_at":     time.Now().UTC(),
		}
		if pendingReport.TemplateID == nil || *pendingReport.TemplateID != template.ID {
			updates["template_id"] = template.ID
		}
		if schedule.CreatedBy != nil && strings.TrimSpace(*schedule.CreatedBy) != "" {
			updates["generated_by"] = schedule.CreatedBy
		}
		updated, updateErr := s.reportService.UpdateReport(ctx, pendingReport.ID, updates)
		if updateErr != nil {
			_ = s.updateScheduleRun(ctx, schedule.ID, schedule.CronExpression, startedAt, false)
			return map[string]interface{}{
				"schedule_id": schedule.ID,
				"status":      "failed",
			}, updateErr
		}
		report = updated
	} else {
		report = reports.Report{
			TemplateID:    &template.ID,
			ScheduleID:    &schedule.ID,
			Title:         schedule.Name,
			Description:   schedule.Description,
			ReportType:    template.ReportType,
			StartDate:     start,
			EndDate:       end,
			DeviceFilters: filtersJSON,
			Status:        "generating",
			FileFormats:   formatsJSON,
			FilePaths:     datatypes.JSON([]byte("{}")),
			FileSizes:     datatypes.JSON([]byte("{}")),
		}
		if schedule.CreatedBy != nil && strings.TrimSpace(*schedule.CreatedBy) != "" {
			report.GeneratedBy = schedule.CreatedBy
		}

		if err := s.reportService.CreateReport(ctx, &report); err != nil {
			_ = s.updateScheduleRun(ctx, schedule.ID, schedule.CronExpression, startedAt, false)
			return map[string]interface{}{
				"schedule_id": schedule.ID,
				"status":      "failed",
			}, err
		}
	}

	filePaths := map[string]string{}
	fileSizes := map[string]int64{}

	for _, format := range normalizedFormats {
		path, genErr := reports.GenerateReportFile(ctx, s.reportService.DB(), s.reportOutputDir, report, format)
		if genErr != nil {
			_, _ = s.reportService.UpdateReport(ctx, report.ID, map[string]interface{}{
				"status":        "failed",
				"error_message": genErr.Error(),
			})
			_ = s.updateScheduleRun(ctx, schedule.ID, schedule.CronExpression, startedAt, false)
			_ = s.ensurePendingReport(ctx, schedule, template, params, start, end, formatsJSON)
			return map[string]interface{}{
				"schedule_id": schedule.ID,
				"report_id":   report.ID,
				"status":      "failed",
			}, genErr
		}

		filePaths[format] = path
		if info, statErr := os.Stat(path); statErr == nil {
			fileSizes[format] = info.Size()
		}
	}

	pathsJSON, _ := encodeJSON(filePaths)
	sizesJSON, _ := encodeJSON(fileSizes)

	updates := map[string]interface{}{
		"status":       "completed",
		"generated_at": time.Now().UTC(),
		"file_paths":   pathsJSON,
		"file_sizes":   sizesJSON,
	}
	if _, updateErr := s.reportService.UpdateReport(ctx, report.ID, updates); updateErr != nil {
		_ = s.updateScheduleRun(ctx, schedule.ID, schedule.CronExpression, startedAt, false)
		_ = s.ensurePendingReport(ctx, schedule, template, params, start, end, formatsJSON)
		return map[string]interface{}{
			"schedule_id": schedule.ID,
			"report_id":   report.ID,
			"status":      "failed",
		}, updateErr
	}

	_ = s.updateScheduleRun(ctx, schedule.ID, schedule.CronExpression, startedAt, true)
	_ = s.ensurePendingReport(ctx, schedule, template, params, start, end, formatsJSON)

	return map[string]interface{}{
		"schedule_id": schedule.ID,
		"report_id":   report.ID,
		"status":      "completed",
		"formats":     normalizedFormats,
		"file_paths":  filePaths,
		"file_sizes":  fileSizes,
	}, nil
}

func (s *Service) updateScheduleRun(ctx context.Context, scheduleID int, cronExpression string, startedAt time.Time, success bool) error {
	now := time.Now().UTC()
	nextRun, err := nextScheduleRun(strings.TrimSpace(cronExpression), now)
	if err != nil {
		nextRun = time.Time{}
	}

	updates := map[string]interface{}{
		"last_run":   startedAt,
		"updated_at": now,
		"total_runs": gorm.Expr("total_runs + 1"),
	}
	if !nextRun.IsZero() {
		updates["next_run"] = nextRun
	}

	if success {
		updates["successful_runs"] = gorm.Expr("successful_runs + 1")
	} else {
		updates["failed_runs"] = gorm.Expr("failed_runs + 1")
	}

	return s.reportService.DB().WithContext(ctx).
		Model(&reports.ReportSchedule{}).
		Where("id = ?", scheduleID).
		Updates(updates).Error
}

func decodeJSONMap(raw datatypes.JSON) map[string]interface{} {
	if len(raw) == 0 {
		return map[string]interface{}{}
	}
	var result map[string]interface{}
	if err := json.Unmarshal(raw, &result); err != nil {
		return map[string]interface{}{}
	}
	if result == nil {
		return map[string]interface{}{}
	}
	return result
}

func decodeJSONStringSlice(raw datatypes.JSON) []string {
	if len(raw) == 0 {
		return []string{}
	}
	var result []string
	if err := json.Unmarshal(raw, &result); err != nil {
		return []string{}
	}
	return result
}

func encodeJSON(value interface{}) (datatypes.JSON, error) {
	if value == nil {
		return datatypes.JSON([]byte("null")), nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return datatypes.JSON(raw), nil
}

func resolveReportDateRange(params map[string]interface{}) (time.Time, time.Time) {
	if params != nil {
		if value, ok := params["dateRange"].(map[string]interface{}); ok {
			start, end := parseRange(value)
			if !start.IsZero() && !end.IsZero() {
				return start, end
			}
		}
		if value, ok := params["date_range"].(map[string]interface{}); ok {
			start, end := parseRange(value)
			if !start.IsZero() && !end.IsZero() {
				return start, end
			}
		}
	}
	now := time.Now().UTC()
	return now.Add(-24 * time.Hour), now
}

func parseRange(value map[string]interface{}) (time.Time, time.Time) {
	startStr := fmt.Sprint(value["startDate"])
	if startStr == "" {
		startStr = fmt.Sprint(value["start_date"])
	}
	endStr := fmt.Sprint(value["endDate"])
	if endStr == "" {
		endStr = fmt.Sprint(value["end_date"])
	}
	start, _ := parseTimeOptional(startStr)
	end, _ := parseTimeOptional(endStr)
	if start != nil && end != nil {
		return *start, *end
	}
	return time.Time{}, time.Time{}
}

func parseTimeOptional(value string) (*time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return &parsed, nil
	}
	if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return &parsed, nil
	}
	if parsed, err := time.Parse("2006-01-02 15:04:05", value); err == nil {
		return &parsed, nil
	}
	if parsed, err := time.Parse("2006-01-02", value); err == nil {
		return &parsed, nil
	}
	return nil, fmt.Errorf("invalid time format")
}

func normalizeFormats(formats []string) []string {
	result := make([]string, 0, len(formats))
	seen := map[string]struct{}{}
	for _, format := range formats {
		normalized := normalizeReportFormat(format)
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		result = append(result, normalized)
	}
	if len(result) == 0 {
		return []string{"pdf"}
	}
	return result
}

func normalizeReportFormat(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "pdf", "excel", "word", "html":
		return strings.ToLower(strings.TrimSpace(value))
	case "xlsx":
		return "excel"
	case "docx":
		return "word"
	default:
		return "pdf"
	}
}

func isUnhealthyValue(value interface{}) bool {
	if text, ok := value.(string); ok {
		lower := strings.ToLower(text)
		if strings.Contains(lower, "error") || strings.Contains(lower, "disconnected") {
			return true
		}
		if strings.Contains(lower, "not_configured") {
			return true
		}
	}
	return false
}

func buildProbeStatuses(result devices.ProbeResult) (string, string, string) {
	status := "offline"
	icmpStatus := "offline"
	if result.IcmpReachable {
		status = "online"
		icmpStatus = "online"
	}

	snmpStatus := "failed"
	if result.SnmpReachable {
		snmpStatus = "success"
	} else if result.SnmpError != nil && strings.Contains(strings.ToLower(*result.SnmpError), "not configured") {
		snmpStatus = "not_configured"
	}

	return status, icmpStatus, snmpStatus
}

func conditionalLastSeen(result devices.ProbeResult) *time.Time {
	if result.IcmpReachable {
		t := result.ProbedAt
		return &t
	}
	return nil
}

// snmpCollectionTargets 依据本轮探测结果筛出仍需做 SNMP 指标采集的设备，并返回因 SNMP 探测失败而跳过的设备 ID。
// 探测与采集使用同一份 SNMP 配置与超时（见 devices.probeSNMP 注释），探测无应答时采集只会逐个阶段等超时。
// probes 为 nil（本轮未做探测）或缺少某台设备的结果时，该设备照常采集；未配置 SNMP 的设备不算探测失败，
// 原样交给采集循环，由凭据检查跳过（不发请求）。
func snmpCollectionTargets(list []devices.Device, probes map[int]devices.ProbeResult) ([]devices.Device, []int) {
	if probes == nil {
		return list, nil
	}
	targets := make([]devices.Device, 0, len(list))
	skipped := make([]int, 0)
	for _, device := range list {
		if result, ok := probes[device.ID]; ok && snmpProbeFailed(result) {
			skipped = append(skipped, device.ID)
			continue
		}
		targets = append(targets, device)
	}
	return targets, skipped
}

// snmpProbeFailed 报告本轮 SNMP 探测确实发出了请求却没有拿到应答；凭据不全（未配置 SNMP）不算失败。
func snmpProbeFailed(result devices.ProbeResult) bool {
	_, _, snmpStatus := buildProbeStatuses(result)
	return snmpStatus == "failed"
}

// unreachableInRound 报告设备在本轮探测中 ICMP 与 SNMP 都无应答，且 SNMP 确实发出了请求。
// 未配置 SNMP 的设备探测必然「失败」，它可能只靠 SSH 取日志，不能据此判为不可达。
func unreachableInRound(probes map[int]devices.ProbeResult, deviceID int) bool {
	result, ok := probes[deviceID]
	return ok && !result.IcmpReachable && snmpProbeFailed(result)
}

func defaultDiskPath() string {
	if runtime.GOOS == "windows" {
		drive := strings.TrimSpace(os.Getenv("SystemDrive"))
		if drive == "" {
			drive = "C:"
		}
		return drive + "\\"
	}
	return "/"
}
