package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
	"gorm.io/gorm"

	"github.com/your-org/inspect-system/backend-go/internal/monitoring"
)

type MonitoringHandler struct {
	Writer               *monitoring.MetricsWriter
	DashboardWriter      monitoringDashboardWriter
	Alerts               AlertsService
	ReportOutputDir      string
	Auth                 PermissionService
	DownloadTokens       *ReportDownloadTokenStore
	DownloadTokenTTL     time.Duration
	DownloadTokenMaxUses int
}

type monitoringDashboardWriter interface {
	GetMonitoringStats(ctx context.Context, deviceIDs []int) (monitoring.MonitoringStats, error)
	GetDevicePerformanceHistory(ctx context.Context, start time.Time, end time.Time, deviceIDs []int, interval time.Duration) ([]monitoring.DevicePerformancePoint, error)
	GetTemperatureHistory(ctx context.Context, start time.Time, end time.Time, deviceIDs []int, interval time.Duration) ([]monitoring.TemperatureHistoryPoint, error)
	GetNetworkTrafficHistory(ctx context.Context, start time.Time, end time.Time, deviceIDs []int, interval time.Duration) ([]monitoring.NetworkTrafficPoint, error)
}

func (h MonitoringHandler) dashboardWriter() monitoringDashboardWriter {
	if h.DashboardWriter != nil {
		return h.DashboardWriter
	}
	if h.Writer != nil {
		return h.Writer
	}
	return nil
}

const (
	monitoringReadPermission    = "monitoring:read"
	monitoringControlPermission = "monitoring:control"
	monitoringExportPermission  = "monitoring:export"
)

func (h MonitoringHandler) Register(group *echo.Group) {
	group.GET("/monitoring/devices/:device_id/metrics", h.GetDeviceMetrics)
	group.GET("/monitoring/devices/:device_id/snmp-extensions", h.GetDeviceSNMPExtensions)
	group.GET("/monitoring/devices/:device_id/history", h.GetDeviceMetricsHistory)
	group.GET("/monitoring/devices/:device_id/interface-traffic", h.GetDeviceInterfaceTraffic)
	group.GET("/monitoring/devices/:device_id/status", h.GetDeviceStatus)
	group.GET("/monitoring/devices/:device_id/current", h.GetDeviceMetrics)
	group.GET("/monitoring/historical", h.GetMonitoringHistorical)
	group.GET("/monitoring/devices", h.ListMonitoringDevices)
	group.GET("/monitoring/devices/status", h.GetDevicesStatus)
	group.GET("/monitoring/devices/distribution", h.GetDeviceStatusDistribution)
	group.GET("/monitoring/stats", h.GetMonitoringStats)
	group.GET("/monitoring/stats/service", h.GetMonitoringServiceStats)
	group.GET("/monitoring/overview", h.GetMonitoringOverview)
	group.GET("/monitoring/status", h.GetSystemStatus)
	group.GET("/monitoring/reports/download/:filename", h.DownloadMonitoringReport)
	group.POST("/monitoring/devices/historical", h.GetBulkDeviceMetricsHistory)
	group.POST("/monitoring/devices/temperature", h.GetDeviceTemperatureHistory)
	group.POST("/monitoring/network/traffic/history", h.GetNetworkTrafficHistory)
	group.POST("/monitoring/reports/export", h.ExportMonitoringReport)
	group.POST("/monitoring/reports/download", h.DownloadMonitoringReportByToken)
	group.POST("/monitoring/reports/download/check", h.CheckMonitoringReportDownloadToken)

	// 监控中心 v2 聚合接口：将多接口拉取收敛为单次请求，返回分区状态与降级信息
	group.POST("/monitoring/dashboard/v2", h.GetMonitoringDashboardV2)
	group.GET("/monitoring/engine-health", h.GetEngineHealth)
	group.GET("/monitoring/hosts", h.ListMonitoringHosts)
	group.GET("/monitoring/hosts/:device_id/detail", h.GetMonitoringHostDetail)
	group.GET("/monitoring/switch-tables/devices", h.ListSwitchTableDevices)
	group.GET("/monitoring/devices/:device_id/switch-tables", h.GetDeviceSwitchTables)
	group.GET("/monitoring/wlan/controllers", h.ListWlanControllers)
	group.GET("/monitoring/devices/:device_id/wlan-aps", h.GetDeviceWlanAPs)
	group.GET("/monitoring/pins", h.ListMonitoringPins)
	group.POST("/monitoring/pins/:device_id", h.PinMonitoringDevice)
	group.DELETE("/monitoring/pins/:device_id", h.UnpinMonitoringDevice)
	group.POST("/monitoring/pins/batch", h.BatchPinMonitoringDevices)
	group.GET("/monitoring/topn", h.GetMonitoringTopN)
	group.GET("/monitoring/latest-data", h.GetMonitoringLatestData)
	group.POST("/monitoring/graphs/adhoc", h.GetMonitoringAdhocGraphs)
	group.GET("/monitoring/templates", h.ListMonitoringTemplates)
	group.POST("/monitoring/templates", h.CreateMonitoringTemplate)
	group.GET("/monitoring/templates/:id", h.GetMonitoringTemplate)
	group.PUT("/monitoring/templates/:id", h.UpdateMonitoringTemplate)
	group.DELETE("/monitoring/templates/:id", h.DeleteMonitoringTemplate)
	group.POST("/monitoring/templates/:id/clone", h.CloneMonitoringTemplate)
	group.PUT("/monitoring/templates/:id/bindings", h.UpdateMonitoringTemplateBindings)
	group.GET("/monitoring/templates/:id/items", h.ListMonitoringTemplateItems)
	group.POST("/monitoring/templates/:id/items", h.CreateMonitoringTemplateItem)
	group.PUT("/monitoring/templates/:id/items/:item_id", h.UpdateMonitoringTemplateItem)
	group.DELETE("/monitoring/templates/:id/items/:item_id", h.DeleteMonitoringTemplateItem)
	group.GET("/monitoring/templates/:id/lld-rules", h.ListMonitoringTemplateLLDRules)
	group.POST("/monitoring/templates/:id/lld-rules", h.CreateMonitoringTemplateLLDRule)
	group.PUT("/monitoring/templates/:id/lld-rules/:rule_id", h.UpdateMonitoringTemplateLLDRule)
	group.DELETE("/monitoring/templates/:id/lld-rules/:rule_id", h.DeleteMonitoringTemplateLLDRule)
	group.POST("/monitoring/templates/:id/lld-rules/preview", h.PreviewMonitoringTemplateLLDRule)
	group.POST("/monitoring/items/test", h.TestMonitoringItem)
	group.GET("/monitoring/maintenances", h.ListMonitoringMaintenances)
	group.GET("/monitoring/maintenances/active", h.GetActiveMonitoringMaintenances)
	group.GET("/monitoring/maintenances/:id", h.GetMonitoringMaintenance)
	group.POST("/monitoring/maintenances", h.CreateMonitoringMaintenance)
	group.PUT("/monitoring/maintenances/:id", h.UpdateMonitoringMaintenance)
	group.DELETE("/monitoring/maintenances/:id", h.DeleteMonitoringMaintenance)
	group.GET("/monitoring/triggers", h.ListMonitoringTriggers)
	group.POST("/monitoring/triggers", h.CreateMonitoringTrigger)
	group.PUT("/monitoring/triggers/:id", h.UpdateMonitoringTrigger)
	group.DELETE("/monitoring/triggers/:id", h.DeleteMonitoringTrigger)
	group.PATCH("/monitoring/triggers/:id/toggle", h.ToggleMonitoringTrigger)
	group.POST("/monitoring/devices/:device_id/start", h.StartDeviceMonitoring)
	group.POST("/monitoring/devices/:device_id/stop", h.StopDeviceMonitoring)
	group.POST("/monitoring/devices/:device_id/metrics", h.WriteDeviceMetrics)
	group.POST("/monitoring/system/metrics", h.WriteSystemMetrics)
}

func (h MonitoringHandler) GetDeviceMetrics(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	deviceID, err := strconv.Atoi(c.Param("device_id"))
	if err != nil || deviceID <= 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid device_id")
	}

	exists, err := h.Writer.DeviceExists(c.Request().Context(), deviceID)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query device")
	}
	if !exists {
		return echo.NewHTTPError(http.StatusNotFound, "设备不存在")
	}

	resp, err := h.Writer.GetDeviceMetrics(c.Request().Context(), deviceID)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query metrics")
	}

	return c.JSON(http.StatusOK, resp)
}

func (h MonitoringHandler) GetDeviceMetricsHistory(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	deviceID, err := strconv.Atoi(c.Param("device_id"))
	if err != nil || deviceID <= 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid device_id")
	}

	exists, err := h.Writer.DeviceExists(c.Request().Context(), deviceID)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query device")
	}
	if !exists {
		return echo.NewHTTPError(http.StatusNotFound, "设备不存在")
	}

	startTime, endTime, err := parseHistoryRange(c.QueryParam("start_time"), c.QueryParam("end_time"))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}

	metricNames := parseMetricNames(c.QueryParam("metric_names"))
	points, err := h.Writer.GetDeviceMetricsHistory(c.Request().Context(), deviceID, startTime, endTime, metricNames)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query metrics history")
	}

	resp := monitoring.MetricsHistoryResponse{
		DeviceID:    deviceID,
		StartTime:   startTime,
		EndTime:     endTime,
		DataPoints:  points,
		MetricNames: metricNames,
	}

	return c.JSON(http.StatusOK, resp)
}

func (h MonitoringHandler) WriteDeviceMetrics(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringControlPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	deviceID, err := strconv.Atoi(c.Param("device_id"))
	if err != nil || deviceID <= 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid device_id")
	}

	var req monitoring.DeviceMetricsRequest
	if err := c.Bind(&req); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid payload")
	}

	if req.DeviceID != 0 && req.DeviceID != deviceID {
		return echo.NewHTTPError(http.StatusBadRequest, "device_id mismatch")
	}
	req.DeviceID = deviceID

	result, err := h.Writer.WriteDeviceMetrics(c.Request().Context(), req)
	if err != nil {
		if err == monitoring.ErrNoMetrics {
			return echo.NewHTTPError(http.StatusBadRequest, "metrics payload is empty")
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to store metrics")
	}

	return c.JSON(http.StatusOK, map[string]interface{}{
		"success":                 true,
		"device_id":               deviceID,
		"device_metrics_count":    result.DeviceMetrics,
		"interface_metrics_count": result.InterfaceMetrics,
	})
}

func (h MonitoringHandler) WriteSystemMetrics(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringControlPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	var req monitoring.SystemMetricsRequest
	if err := c.Bind(&req); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid payload")
	}

	result, err := h.Writer.WriteSystemMetrics(c.Request().Context(), req)
	if err != nil {
		if err == monitoring.ErrNoMetrics {
			return echo.NewHTTPError(http.StatusBadRequest, "metrics payload is empty")
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to store metrics")
	}

	return c.JSON(http.StatusOK, map[string]interface{}{
		"success":              true,
		"host":                 req.Host,
		"system_metrics_count": result.SystemMetrics,
	})
}

func (h MonitoringHandler) GetDevicesStatus(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	result, err := h.Writer.GetDevicesStatus(c.Request().Context())
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query device status")
	}
	return c.JSON(http.StatusOK, result)
}

func (h MonitoringHandler) GetDeviceStatus(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	deviceID, err := strconv.Atoi(c.Param("device_id"))
	if err != nil || deviceID <= 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid device_id")
	}

	result, err := h.Writer.GetDeviceStatus(c.Request().Context(), deviceID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return echo.NewHTTPError(http.StatusNotFound, "设备不存在")
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query device status")
	}
	return c.JSON(http.StatusOK, result)
}

func (h MonitoringHandler) ListMonitoringDevices(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	result, err := h.Writer.ListMonitoringDevices(c.Request().Context())
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query devices")
	}
	return c.JSON(http.StatusOK, result)
}

func (h MonitoringHandler) GetDeviceStatusDistribution(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	result, err := h.Writer.GetDeviceStatusDistribution(c.Request().Context(), parseDeviceIDsQueryParam(c.QueryParam("device_ids")))
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query status distribution")
	}
	return c.JSON(http.StatusOK, result)
}

func (h MonitoringHandler) GetMonitoringStats(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	writer := h.dashboardWriter()
	if writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	result, err := writer.GetMonitoringStats(c.Request().Context(), parseDeviceIDsQueryParam(c.QueryParam("device_ids")))
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query monitoring stats")
	}

	// 口径收口：缺少 alerts:read 时，不应泄露 active_alerts。
	permissions, _ := c.Get(authContextPermissionsKey).([]string)
	if !hasPermission("alerts:read", permissions) {
		result.ActiveAlerts = 0
	}

	return c.JSON(http.StatusOK, result)
}

func (h MonitoringHandler) GetMonitoringServiceStats(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	stats, err := h.Writer.GetMonitoringServiceStats(c.Request().Context())
	if err != nil {
		msg := err.Error()
		stats.Error = &msg
	}

	return c.JSON(http.StatusOK, stats)
}

func (h MonitoringHandler) GetMonitoringOverview(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	result, err := h.Writer.GetMonitoringOverview(c.Request().Context())
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query monitoring overview")
	}
	return c.JSON(http.StatusOK, result)
}

func (h MonitoringHandler) GetSystemStatus(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	result, err := h.Writer.GetSystemStatusSnapshot(c.Request().Context())
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query system status")
	}
	return c.JSON(http.StatusOK, result)
}

func (h MonitoringHandler) GetBulkDeviceMetricsHistory(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	var req monitoring.BulkMetricsRequest
	if err := c.Bind(&req); err != nil && !errors.Is(err, io.EOF) {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid payload")
	}

	deviceIDs := make([]int, 0, len(req.DeviceIDs))
	for _, id := range req.DeviceIDs {
		if id > 0 {
			deviceIDs = append(deviceIDs, id)
		}
	}
	if len(deviceIDs) == 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "device_ids is required")
	}

	startTime, endTime, err := resolveTimeRange(req.StartTime, req.EndTime, 24*time.Hour)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}

	metricNames := req.Metrics
	if len(metricNames) == 0 {
		metricNames = []string{"cpu_usage", "memory_usage", "bandwidth_utilization"}
	}
	metricNames = normalizeMetricList(metricNames)

	points, err := h.Writer.GetBulkMetricsHistory(c.Request().Context(), deviceIDs, startTime, endTime, metricNames)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query metrics history")
	}

	return c.JSON(http.StatusOK, points)
}

func (h MonitoringHandler) GetDeviceTemperatureHistory(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	var req monitoring.TimeRangeRequest
	if err := c.Bind(&req); err != nil && !errors.Is(err, io.EOF) {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid payload")
	}

	startTime, endTime, err := resolveTimeRange(req.StartTime, req.EndTime, 24*time.Hour)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}

	result, err := h.Writer.GetTemperatureHistory(c.Request().Context(), startTime, endTime, sanitizeDeviceIDs(req.DeviceIDs), monitoring.AutoBucket)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query temperature history")
	}

	return c.JSON(http.StatusOK, result)
}

func (h MonitoringHandler) GetNetworkTrafficHistory(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	var req monitoring.TimeRangeRequest
	if err := c.Bind(&req); err != nil && !errors.Is(err, io.EOF) {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid payload")
	}

	startTime, endTime, err := resolveTimeRange(req.StartTime, req.EndTime, 24*time.Hour)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}

	result, err := h.Writer.GetNetworkTrafficHistory(c.Request().Context(), startTime, endTime, sanitizeDeviceIDs(req.DeviceIDs), monitoring.AutoBucket)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query network traffic history")
	}

	return c.JSON(http.StatusOK, result)
}

func (h MonitoringHandler) ExportMonitoringReport(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringExportPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}
	if strings.TrimSpace(h.ReportOutputDir) == "" {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "report output not configured")
	}

	var req monitoring.MonitoringReportExportRequest
	if err := c.Bind(&req); err != nil && !errors.Is(err, io.EOF) {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid payload")
	}
	if strings.TrimSpace(req.Format) == "" {
		req.Format = "pdf"
	}
	if strings.TrimSpace(req.TimeRange) == "" {
		req.TimeRange = "24h"
	}

	// 权限对齐：缺少 alerts:read 时不允许导出告警分区，避免“页面隐藏但导出可见”的越权风险。
	permissions, _ := c.Get(authContextPermissionsKey).([]string)
	if !hasPermission("alerts:read", permissions) {
		if len(req.Sections) == 0 {
			req.Sections = []string{"stats", "charts"}
		} else {
			filtered := make([]string, 0, len(req.Sections))
			requestedAlerts := false
			for _, section := range req.Sections {
				key := strings.ToLower(strings.TrimSpace(section))
				if key == "alerts" {
					requestedAlerts = true
					continue
				}
				filtered = append(filtered, section)
			}

			if requestedAlerts {
				if len(filtered) == 0 {
					return echo.NewHTTPError(http.StatusForbidden, "Permission denied: alerts:read")
				}
				req.Sections = filtered
			}
		}
	}

	result, err := h.Writer.ExportMonitoringReport(c.Request().Context(), req, h.ReportOutputDir)
	if err != nil {
		if errors.Is(err, monitoring.ErrInvalidReportFormat) || errors.Is(err, monitoring.ErrInvalidReportTimeRange) {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to export monitoring report")
	}

	downloadToken := ""
	downloadFormURL := ""
	downloadTokenExpiresAt := ""
	downloadTokenMaxUses := 0
	if h.DownloadTokens != nil {
		ttl := h.DownloadTokenTTL
		if ttl <= 0 {
			ttl = 5 * time.Minute
		}
		maxUses := h.DownloadTokenMaxUses
		if maxUses <= 0 {
			maxUses = 3
		}

		token, expiresAt, err := h.DownloadTokens.Issue(c.Request().Context(), result.FileName, ttl, maxUses)
		if err == nil && strings.TrimSpace(token) != "" {
			downloadToken = token
			downloadFormURL = "/api/v1/monitoring/reports/download"
			downloadTokenExpiresAt = expiresAt.UTC().Format(time.RFC3339Nano)
			downloadTokenMaxUses = maxUses
		}
	}

	return c.JSON(http.StatusOK, map[string]interface{}{
		"format":                    result.Format,
		"time_range":                result.TimeRange,
		"sections":                  result.Sections,
		"generated_at":              result.GeneratedAt.Format(time.RFC3339Nano),
		"download_url":              fmt.Sprintf("/api/v1/monitoring/reports/download/%s", result.FileName),
		"download_token":            downloadToken,
		"download_form_url":         downloadFormURL,
		"download_token_expires_at": downloadTokenExpiresAt,
		"download_token_max_uses":   downloadTokenMaxUses,
		"status":                    "completed",
	})
}

type monitoringDashboardV2Request struct {
	// 时间范围：例如 1h / 12h / 24h / 3d / 7d，默认 24h
	TimeRange string `json:"time_range"`
	// 设备筛选：为空表示全部设备
	DeviceIDs []int `json:"device_ids"`
	// 分组筛选：可选，递归包含子分组下设备
	GroupID *int `json:"group_id,omitempty"`
	// 对比昨日同期：为 true 时返回 24h 前对齐基线序列
	CompareYesterday bool `json:"compare_yesterday,omitempty"`
}

type monitoringSectionStatus struct {
	Ok                  bool    `json:"ok"`
	Message             *string `json:"message,omitempty"`
	LimitedByPermission bool    `json:"limitedByPermission,omitempty"`
	RequiredPermission  string  `json:"requiredPermission,omitempty"`
}

type monitoringDashboardV2Envelope struct {
	Data              monitoringDashboardV2Data          `json:"data"`
	Sections          map[string]monitoringSectionStatus `json:"sections"`
	HasPartialFailure bool                               `json:"hasPartialFailure"`
	FailedSections    []string                           `json:"failedSections"`
	LastUpdate        string                             `json:"lastUpdate"`
	GeneratedAt       string                             `json:"generatedAt"`
}

type monitoringDashboardV2Data struct {
	// systemPerformance 是前端分区 id（类型/分区键/回退逻辑均绑定），指「系统性能趋势」分区
	// 而非聚合方式；数据已按设备区分，勿为对齐元素类型而改动此键名
	SystemPerformance          []monitoring.DevicePerformancePoint       `json:"systemPerformance"`
	TemperatureHistory         []monitoring.TemperatureHistoryPoint      `json:"temperatureHistory"`
	NetworkTrafficHistory      []monitoring.NetworkTrafficPoint          `json:"networkTrafficHistory"`
	StatsV2                    []monitoringV2StatCardData                `json:"statsV2"`
	LastUpdate                 string                                    `json:"lastUpdate"`
	Thresholds                 *monitoring.ThresholdSummary              `json:"thresholds,omitempty"`
	HealthDistribution         *monitoring.HealthDistributionBuckets     `json:"healthDistribution,omitempty"`
	GroupSummaries             []monitoring.GroupSummaryItem             `json:"groupSummaries,omitempty"`
	AggregateTrends            []monitoring.AggregateTrendPoint          `json:"aggregateTrends,omitempty"`
	YesterdayBaseline          []monitoring.DevicePerformancePoint       `json:"yesterdayBaseline,omitempty"`
	Annotations                []monitoring.DashboardAnnotation          `json:"annotations,omitempty"`
	NotificationChannelSummary []monitoring.NotificationChannelReadiness `json:"notificationChannelSummary,omitempty"`
	ActiveProblems             []monitoring.ActiveProblemItem            `json:"activeProblems,omitempty"`
}

type monitoringV2StatCardData struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Value string `json:"value"`
}

func (h MonitoringHandler) GetMonitoringDashboardV2(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	writer := h.dashboardWriter()
	if writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	var req monitoringDashboardV2Request
	if err := c.Bind(&req); err != nil && !errors.Is(err, io.EOF) {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid payload")
	}

	timeRange := strings.TrimSpace(req.TimeRange)
	if timeRange == "" {
		timeRange = "24h"
	}

	deviceIDs := sanitizeDeviceIDs(req.DeviceIDs)
	if req.GroupID != nil && *req.GroupID > 0 && h.Writer != nil {
		if resolvedIDs, resolveErr := h.Writer.ResolveGroupDeviceIDs(c.Request().Context(), *req.GroupID, deviceIDs); resolveErr == nil {
			deviceIDs = resolvedIDs
		}
	}

	startTime, endTime := resolveTimeRangeFromString(timeRange, 24*time.Hour)
	// 监控中心页所有档位统一 5 分钟采样：与前端档位（1h~14d）解耦、与采集节奏对齐，
	// 使各档位点位密度一致且每桶正好一次采集；报告导出/流量分析等长时段路径不经此处，仍按范围分档。
	sampleInterval := monitoring.DashboardSampleInterval
	generatedAt := time.Now().UTC()
	generatedAtRFC3339 := generatedAt.Format(time.RFC3339Nano)

	// 读取权限列表（requirePermission 已写入 context 缓存）
	permissions, _ := c.Get(authContextPermissionsKey).([]string)
	canReadAlerts := hasPermission("alerts:read", permissions)

	type result[T any] struct {
		value T
		err   error
	}

	var (
		statsResult          result[monitoring.MonitoringStats]
		systemPerfResult     result[[]monitoring.DevicePerformancePoint]
		tempResult           result[[]monitoring.TemperatureHistoryPoint]
		networkTrafficResult result[[]monitoring.NetworkTrafficPoint]
	)

	wg := sync.WaitGroup{}

	wg.Add(1)
	go func() {
		defer wg.Done()
		value, err := writer.GetMonitoringStats(c.Request().Context(), deviceIDs)
		statsResult = result[monitoring.MonitoringStats]{value: value, err: err}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		points, err := writer.GetDevicePerformanceHistory(c.Request().Context(), startTime, endTime, deviceIDs, sampleInterval)
		if err != nil {
			systemPerfResult = result[[]monitoring.DevicePerformancePoint]{value: []monitoring.DevicePerformancePoint{}, err: err}
			return
		}
		systemPerfResult = result[[]monitoring.DevicePerformancePoint]{value: points, err: nil}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		value, err := writer.GetTemperatureHistory(c.Request().Context(), startTime, endTime, deviceIDs, sampleInterval)
		tempResult = result[[]monitoring.TemperatureHistoryPoint]{value: value, err: err}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		value, err := writer.GetNetworkTrafficHistory(c.Request().Context(), startTime, endTime, deviceIDs, sampleInterval)
		networkTrafficResult = result[[]monitoring.NetworkTrafficPoint]{value: value, err: err}
	}()

	wg.Wait()

	// 口径收口：缺少 alerts:read 时，不应泄露 active_alerts。
	if !canReadAlerts && statsResult.err == nil {
		stats := statsResult.value
		stats.ActiveAlerts = 0
		statsResult.value = stats
	}

	sections := map[string]monitoringSectionStatus{
		"stats":             buildSectionStatus(statsResult.err, "统计指标加载失败"),
		"systemPerformance": buildSectionStatus(systemPerfResult.err, "系统性能数据加载失败"),
		"temperature":       buildSectionStatus(tempResult.err, "温度数据加载失败"),
		"networkTraffic":    buildSectionStatus(networkTrafficResult.err, "网络流量数据加载失败"),
	}

	orderedKeys := []string{"stats", "systemPerformance", "temperature", "networkTraffic"}
	failedSections := make([]string, 0)
	effectiveSectionCount := 0
	for _, key := range orderedKeys {
		status, ok := sections[key]
		if !ok {
			continue
		}
		if status.LimitedByPermission {
			continue
		}
		effectiveSectionCount++
		if !status.Ok {
			failedSections = append(failedSections, key)
		}
	}

	// “全分区失败”判定：排除 LimitedByPermission 分区，否则会误把“权限受限但可访问分区全失败”当作 200。
	if effectiveSectionCount > 0 && len(failedSections) == effectiveSectionCount {
		return echo.NewHTTPError(http.StatusInternalServerError, "监控数据加载失败")
	}

	statsV2 := []monitoringV2StatCardData{}
	if sections["stats"].Ok {
		statsV2 = buildStatsV2(statsResult.value)
	}

	data := monitoringDashboardV2Data{
		SystemPerformance: systemPerfResult.value,
		TemperatureHistory: func() []monitoring.TemperatureHistoryPoint {
			if sections["temperature"].Ok {
				return tempResult.value
			}
			return []monitoring.TemperatureHistoryPoint{}
		}(),
		NetworkTrafficHistory: func() []monitoring.NetworkTrafficPoint {
			if sections["networkTraffic"].Ok {
				return networkTrafficResult.value
			}
			return []monitoring.NetworkTrafficPoint{}
		}(),
		StatsV2: statsV2,
		// 兼容字段：仍保留 lastUpdate，但语义应为“最新数据时间”（不是请求生成时间）。
		LastUpdate: generatedAtRFC3339,
	}

	// 语义修正：lastUpdate 应尽量反映“最新数据时间”，用于前端做数据新鲜度提示。
	// 规则：优先取各时序分区（性能/温度/流量）中最新的数据点时间；若均无数据，则回退为生成时间。
	resolvedLastUpdate := resolveMonitoringDashboardLastUpdate(generatedAt, data.SystemPerformance, data.TemperatureHistory, data.NetworkTrafficHistory)
	data.LastUpdate = resolvedLastUpdate

	// 增量扩展字段（100% 向后兼容；Writer 为 nil 时优雅降级为纯内存聚合）
	enrichmentWriter := h.Writer
	if enrichmentWriter == nil {
		enrichmentWriter = monitoring.NewMetricsWriter(nil, nil, nil)
	}
	enrichment := enrichmentWriter.BuildDashboardV2Enrichment(
		c.Request().Context(),
		startTime,
		endTime,
		deviceIDs,
		sampleInterval,
		data.SystemPerformance,
		req.CompareYesterday,
		canReadAlerts,
	)
	data.Thresholds = &enrichment.Thresholds
	data.HealthDistribution = &enrichment.HealthDistribution
	data.GroupSummaries = enrichment.GroupSummaries
	data.AggregateTrends = enrichment.AggregateTrends
	if req.CompareYesterday {
		data.YesterdayBaseline = enrichment.YesterdayBaseline
	}
	data.Annotations = enrichment.Annotations
	data.NotificationChannelSummary = enrichment.NotificationChannelSummary
	data.ActiveProblems = enrichment.ActiveProblems

	return c.JSON(http.StatusOK, monitoringDashboardV2Envelope{
		Data:              data,
		Sections:          sections,
		HasPartialFailure: len(failedSections) > 0,
		FailedSections:    failedSections,
		LastUpdate:        resolvedLastUpdate,
		GeneratedAt:       generatedAtRFC3339,
	})
}

func resolveMonitoringDashboardLastUpdate(
	fallback time.Time,
	systemPerformance []monitoring.DevicePerformancePoint,
	temperature []monitoring.TemperatureHistoryPoint,
	networkTraffic []monitoring.NetworkTrafficPoint,
) string {
	candidates := make([]string, 0, 3)

	if len(systemPerformance) > 0 {
		candidates = append(candidates, systemPerformance[len(systemPerformance)-1].Timestamp)
	}
	if len(temperature) > 0 {
		candidates = append(candidates, temperature[len(temperature)-1].Timestamp)
	}
	if len(networkTraffic) > 0 {
		candidates = append(candidates, networkTraffic[len(networkTraffic)-1].Timestamp)
	}

	latest := time.Time{}
	for _, raw := range candidates {
		t, ok := parseRFC3339Timestamp(raw)
		if !ok {
			continue
		}
		if latest.IsZero() || t.After(latest) {
			latest = t
		}
	}
	if latest.IsZero() {
		latest = fallback
	}
	return latest.UTC().Format(time.RFC3339Nano)
}

func parseRFC3339Timestamp(raw string) (time.Time, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func buildSectionStatus(err error, fallback string) monitoringSectionStatus {
	if err == nil {
		return monitoringSectionStatus{Ok: true}
	}
	msg := strings.TrimSpace(err.Error())
	if msg == "" {
		msg = fallback
	}
	return monitoringSectionStatus{Ok: false, Message: &msg}
}

func resolveTimeRangeFromString(timeRange string, fallback time.Duration) (time.Time, time.Time) {
	end := time.Now().UTC()
	if start, customEnd, matched, err := monitoring.ParseCustomDateRange(timeRange, end); matched {
		if err == nil {
			return start, customEnd
		}
		return end.Add(-fallback), end
	}

	trimmed := strings.ToLower(strings.TrimSpace(timeRange))
	if trimmed == "" {
		return end.Add(-fallback), end
	}

	// 支持格式：{数字}{h|d|w}，例如 24h / 7d / 4w
	valuePart := trimmed[:len(trimmed)-1]
	unit := trimmed[len(trimmed)-1]
	value, err := strconv.Atoi(valuePart)
	if err != nil || value <= 0 {
		return end.Add(-fallback), end
	}

	switch unit {
	case 'h':
		return end.Add(-time.Duration(value) * time.Hour), end
	case 'd':
		return end.Add(-time.Duration(value) * 24 * time.Hour), end
	case 'w':
		return end.Add(-time.Duration(value) * 7 * 24 * time.Hour), end
	default:
		return end.Add(-fallback), end
	}
}

func buildStatsV2(stats monitoring.MonitoringStats) []monitoringV2StatCardData {
	avgCPU := safeFloat(stats.AvgCPU)
	avgMemory := safeFloat(stats.AvgMemory)
	peakOutbound := safeFloat(stats.PeakOutbound)
	peakInbound := safeFloat(stats.PeakInbound)

	// CPU/内存口径为"最近一轮采集"（多设备时为各设备最新采集值的平均）；
	// 上/下行为 24 小时分向峰值（bps），与总览页共用同一查询口径。
	return []monitoringV2StatCardData{
		{ID: "total_devices", Title: "总设备", Value: strconv.Itoa(stats.TotalDevices)},
		{ID: "active_alerts", Title: "活跃告警", Value: strconv.Itoa(stats.ActiveAlerts)},
		{ID: "avg_cpu", Title: "CPU使用率", Value: fmt.Sprintf("%.1f%%", avgCPU)},
		{ID: "avg_memory", Title: "内存使用率", Value: fmt.Sprintf("%.1f%%", avgMemory)},
		{ID: "peak_outbound", Title: "上行流量", Value: formatBandwidthValue(peakOutbound)},
		{ID: "peak_inbound", Title: "下行流量", Value: formatBandwidthValue(peakInbound)},
	}
}

// sanitizeDeviceIDs 归一化设备筛选参数：去非正数、去重、保序、上限 200。
func sanitizeDeviceIDs(raw []int) []int {
	if len(raw) == 0 {
		return nil
	}
	const maxDeviceFilter = 200
	seen := make(map[int]struct{}, len(raw))
	out := make([]int, 0, len(raw))
	for _, id := range raw {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
		if len(out) >= maxDeviceFilter {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// parseDeviceIDsQueryParam 解析逗号分隔的 device_ids 查询参数（GET 端点用）。
func parseDeviceIDsQueryParam(raw string) []int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	parts := strings.Split(trimmed, ",")
	ids := make([]int, 0, len(parts))
	for _, part := range parts {
		value, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil {
			continue
		}
		ids = append(ids, value)
	}
	return sanitizeDeviceIDs(ids)
}

func safeFloat(value float64) float64 {
	if value < 0 {
		return 0
	}
	return value
}

func formatBandwidthValue(bps float64) string {
	if bps <= 0 {
		return "0 bps"
	}

	units := []string{"bps", "Kbps", "Mbps", "Gbps", "Tbps"}
	k := 1000.0
	value := bps
	unitIndex := 0
	for unitIndex < len(units)-1 && value >= k {
		value = value / k
		unitIndex++
	}

	switch {
	case value >= 100:
		return fmt.Sprintf("%.0f %s", value, units[unitIndex])
	case value >= 10:
		return fmt.Sprintf("%.1f %s", value, units[unitIndex])
	default:
		return fmt.Sprintf("%.2f %s", value, units[unitIndex])
	}
}

func (h MonitoringHandler) DownloadMonitoringReport(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringExportPermission); err != nil {
		return err
	}
	if strings.TrimSpace(h.ReportOutputDir) == "" {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "report output not configured")
	}

	rawName := strings.TrimSpace(c.Param("filename"))
	safeName := filepath.Base(rawName)
	if rawName == "" || safeName == "." || safeName != rawName {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid filename")
	}

	filePath := filepath.Join(h.ReportOutputDir, safeName)
	if _, err := os.Stat(filePath); err != nil {
		if os.IsNotExist(err) {
			return echo.NewHTTPError(http.StatusNotFound, "report not found")
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to access report")
	}

	ext := strings.ToLower(filepath.Ext(safeName))
	disposition := "attachment"
	if ext == ".pdf" {
		disposition = "inline"
	}
	c.Response().Header().Set(echo.HeaderContentType, reportContentType(ext))
	c.Response().Header().Set(echo.HeaderContentDisposition, fmt.Sprintf("%s; filename=\"%s\"", disposition, safeName))

	return c.File(filePath)
}

type downloadReportByTokenRequest struct {
	Token         string `json:"token"`
	DownloadToken string `json:"download_token"`
}

func (h MonitoringHandler) DownloadMonitoringReportByToken(c echo.Context) error {
	if h.DownloadTokens == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "report download token not configured")
	}
	if strings.TrimSpace(h.ReportOutputDir) == "" {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "report output not configured")
	}

	token := strings.TrimSpace(c.FormValue("token"))
	if token == "" {
		token = strings.TrimSpace(c.FormValue("download_token"))
	}
	if token == "" {
		var req downloadReportByTokenRequest
		if err := c.Bind(&req); err == nil {
			token = strings.TrimSpace(req.Token)
			if token == "" {
				token = strings.TrimSpace(req.DownloadToken)
			}
		}
	}
	if token == "" {
		return echo.NewHTTPError(http.StatusBadRequest, "token is required")
	}

	filename, ok, err := h.DownloadTokens.Consume(c.Request().Context(), token)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to verify download token")
	}
	if !ok {
		return echo.NewHTTPError(http.StatusNotFound, "download token expired")
	}

	rawName := strings.TrimSpace(filename)
	safeName := filepath.Base(rawName)
	if rawName == "" || safeName == "." || safeName != rawName {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid filename")
	}

	filePath := filepath.Join(h.ReportOutputDir, safeName)
	if _, err := os.Stat(filePath); err != nil {
		if os.IsNotExist(err) {
			return echo.NewHTTPError(http.StatusNotFound, "report not found")
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to access report")
	}

	c.Response().Header().Set(echo.HeaderCacheControl, "no-store")
	return c.Attachment(filePath, safeName)
}

type checkReportDownloadTokenResponse struct {
	Valid         bool   `json:"valid"`
	Message       string `json:"message,omitempty"`
	Filename      string `json:"filename,omitempty"`
	ExpiresAt     string `json:"expires_at,omitempty"`
	RemainingUses int    `json:"remaining_uses,omitempty"`
}

func (h MonitoringHandler) CheckMonitoringReportDownloadToken(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringExportPermission); err != nil {
		return err
	}
	if h.DownloadTokens == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "report download token not configured")
	}
	if strings.TrimSpace(h.ReportOutputDir) == "" {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "report output not configured")
	}

	token := strings.TrimSpace(c.FormValue("token"))
	if token == "" {
		token = strings.TrimSpace(c.FormValue("download_token"))
	}
	if token == "" {
		var req downloadReportByTokenRequest
		if err := c.Bind(&req); err == nil {
			token = strings.TrimSpace(req.Token)
			if token == "" {
				token = strings.TrimSpace(req.DownloadToken)
			}
		}
	}
	if token == "" {
		return echo.NewHTTPError(http.StatusBadRequest, "token is required")
	}

	info, ok, err := h.DownloadTokens.Inspect(c.Request().Context(), token)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to verify download token")
	}
	if !ok {
		c.Response().Header().Set(echo.HeaderCacheControl, "no-store")
		return c.JSON(http.StatusOK, checkReportDownloadTokenResponse{
			Valid:   false,
			Message: "下载票据已过期或已使用，请重新导出",
		})
	}

	rawName := strings.TrimSpace(info.Filename)
	safeName := filepath.Base(rawName)
	if rawName == "" || safeName == "." || safeName != rawName {
		c.Response().Header().Set(echo.HeaderCacheControl, "no-store")
		return c.JSON(http.StatusOK, checkReportDownloadTokenResponse{
			Valid:   false,
			Message: "票据对应的文件名非法",
		})
	}

	filePath := filepath.Join(h.ReportOutputDir, safeName)
	if _, err := os.Stat(filePath); err != nil {
		if os.IsNotExist(err) {
			c.Response().Header().Set(echo.HeaderCacheControl, "no-store")
			return c.JSON(http.StatusOK, checkReportDownloadTokenResponse{
				Valid:   false,
				Message: "报告文件不存在或已过期，请重新导出",
			})
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to access report")
	}

	c.Response().Header().Set(echo.HeaderCacheControl, "no-store")
	return c.JSON(http.StatusOK, checkReportDownloadTokenResponse{
		Valid:         true,
		Filename:      safeName,
		ExpiresAt:     info.ExpiresAt.UTC().Format(time.RFC3339Nano),
		RemainingUses: info.RemainingUses,
	})
}

// StartDeviceMonitoring / StopDeviceMonitoring 是设备级「告警开关」：只写 is_monitored，
// 告警评估器（阈值告警与离线告警）据此跳过该设备；采集任务只看 is_active，静默期间照常探测与采集。
// 路由沿用历史的 start/stop 命名以保持 API 兼容。
func (h MonitoringHandler) StartDeviceMonitoring(c echo.Context) error {
	return h.updateDeviceMonitoring(c, true)
}

func (h MonitoringHandler) StopDeviceMonitoring(c echo.Context) error {
	return h.updateDeviceMonitoring(c, false)
}

func (h MonitoringHandler) updateDeviceMonitoring(c echo.Context, enabled bool) error {
	if _, err := requirePermission(c, h.Auth, monitoringControlPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	deviceID, err := strconv.Atoi(c.Param("device_id"))
	if err != nil || deviceID <= 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid device_id")
	}

	var req monitoring.MonitoringToggleRequest
	if err := c.Bind(&req); err != nil && !errors.Is(err, io.EOF) {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid payload")
	}
	if req.DeviceID != 0 && req.DeviceID != deviceID {
		return echo.NewHTTPError(http.StatusBadRequest, "device_id mismatch")
	}

	if err := h.Writer.SetDeviceMonitoring(c.Request().Context(), deviceID, enabled); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return echo.NewHTTPError(http.StatusNotFound, "设备不存在")
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to update device monitoring")
	}

	message := "已开启该设备的告警"
	if !enabled {
		message = "已静默该设备的告警（采集不受影响）"
	}
	return c.JSON(http.StatusOK, map[string]interface{}{
		"success":   true,
		"device_id": deviceID,
		"enabled":   enabled,
		"message":   message,
	})
}

func (h MonitoringHandler) GetMonitoringHistorical(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	deviceID, err := strconv.Atoi(c.QueryParam("device_id"))
	if err != nil || deviceID <= 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid device_id")
	}

	exists, err := h.Writer.DeviceExists(c.Request().Context(), deviceID)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query device")
	}
	if !exists {
		return echo.NewHTTPError(http.StatusNotFound, "设备不存在")
	}

	startTime, endTime, err := parseHistoryRange(c.QueryParam("start_time"), c.QueryParam("end_time"))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}

	metricNames := parseMetricNames(c.QueryParam("metric_names"))
	points, err := h.Writer.GetDeviceMetricsHistory(c.Request().Context(), deviceID, startTime, endTime, metricNames)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query metrics history")
	}

	resp := monitoring.MetricsHistoryResponse{
		DeviceID:    deviceID,
		StartTime:   startTime,
		EndTime:     endTime,
		DataPoints:  points,
		MetricNames: metricNames,
	}

	return c.JSON(http.StatusOK, resp)
}

func parseHistoryRange(startRaw string, endRaw string) (time.Time, time.Time, error) {
	endTime := time.Now().UTC()
	if parsed, err := parseTimeValuePtr(endRaw); err != nil {
		return time.Time{}, time.Time{}, err
	} else if parsed != nil {
		endTime = parsed.UTC()
	}

	startTime := endTime.Add(-24 * time.Hour)
	if parsed, err := parseTimeValuePtr(startRaw); err != nil {
		return time.Time{}, time.Time{}, err
	} else if parsed != nil {
		startTime = parsed.UTC()
	}

	if startTime.After(endTime) {
		return time.Time{}, time.Time{}, fmt.Errorf("start_time must be before end_time")
	}

	return startTime, endTime, nil
}

func parseMetricNames(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}

	parts := strings.Split(raw, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		result = append(result, trimmed)
	}
	return result
}

func parseTimeValuePtr(raw string) (*time.Time, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil, nil
	}

	layouts := []string{time.RFC3339Nano, time.RFC3339}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, value); err == nil {
			return &parsed, nil
		}
	}

	return nil, fmt.Errorf("invalid time format: %s", raw)
}

func resolveTimeRange(start *monitoring.FlexibleTime, end *monitoring.FlexibleTime, fallback time.Duration) (time.Time, time.Time, error) {
	endTime := time.Now().UTC()
	if end != nil && !end.IsZero() {
		endTime = end.Time.UTC()
	}

	startTime := endTime.Add(-fallback)
	if start != nil && !start.IsZero() {
		startTime = start.Time.UTC()
	}

	if startTime.After(endTime) {
		return time.Time{}, time.Time{}, fmt.Errorf("start_time must be before end_time")
	}

	return startTime, endTime, nil
}

func normalizeMetricList(metrics []string) []string {
	if len(metrics) == 0 {
		return metrics
	}

	result := make([]string, 0, len(metrics))
	for _, metric := range metrics {
		normalized := monitoring.NormalizeMetricName(metric)
		if normalized == "" {
			continue
		}
		result = append(result, normalized)
	}
	return result
}

func reportContentType(ext string) string {
	switch strings.ToLower(ext) {
	case ".pdf":
		return "application/pdf"
	case ".csv":
		return "text/csv; charset=utf-8"
	case ".xls":
		return "application/vnd.ms-excel"
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	default:
		return "application/octet-stream"
	}
}
