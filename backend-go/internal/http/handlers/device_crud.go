package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v4"
	"gorm.io/gorm"

	"github.com/your-org/inspect-system/backend-go/internal/devices"
)

func (h DevicesHandler) GetDevices(c echo.Context) error {
	if h.Service == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "device service not configured")
	}
	if _, err := requirePermission(c, h.Auth, "devices:read"); err != nil {
		return err
	}

	page, pageSize := parsePageParams(c)
	deviceType := strings.TrimSpace(c.QueryParam("device_type"))
	status := strings.TrimSpace(c.QueryParam("status"))
	search := strings.TrimSpace(c.QueryParam("search"))
	groupID := parseOptionalInt(c.QueryParam("group_id"))

	result, total, err := h.Service.GetDevices(
		c.Request().Context(),
		page,
		pageSize,
		deviceType,
		status,
		groupID,
		search,
		nil,
		true,
	)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query devices")
	}
	return c.JSON(http.StatusOK, map[string]interface{}{
		"devices":   result,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

func (h DevicesHandler) SearchDevices(c echo.Context) error {
	if h.Service == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "device service not configured")
	}
	if _, err := requirePermission(c, h.Auth, "devices:read"); err != nil {
		return err
	}

	query := strings.TrimSpace(c.QueryParam("q"))
	limit := parseIntDefault(c.QueryParam("limit"), 10)
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}

	if query == "" {
		return c.JSON(http.StatusOK, map[string]interface{}{
			"devices":   []interface{}{},
			"total":     0,
			"page":      1,
			"page_size": limit,
		})
	}

	result, total, err := h.Service.GetDevices(
		c.Request().Context(),
		1,
		limit,
		"",
		"",
		nil,
		query,
		nil,
		true,
	)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to search devices")
	}

	return c.JSON(http.StatusOK, map[string]interface{}{
		"devices":   result,
		"total":     total,
		"page":      1,
		"page_size": limit,
	})
}

func (h DevicesHandler) CreateDevice(c echo.Context) error {
	if h.Service == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "device service not configured")
	}
	user, err := requirePermission(c, h.Auth, "devices:create")
	if err != nil {
		return err
	}

	var req devices.DeviceCreateRequest
	if err := c.Bind(&req); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid payload")
	}

	createdBy := ""
	if user != nil {
		createdBy = user.ID
	}

	device, err := h.Service.CreateDevice(c.Request().Context(), req, createdBy)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}
	return c.JSON(http.StatusOK, device)
}

func (h DevicesHandler) GetDevice(c echo.Context) error {
	if h.Service == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "device service not configured")
	}
	if _, err := requirePermission(c, h.Auth, "devices:read"); err != nil {
		return err
	}

	deviceID, err := strconv.Atoi(c.Param("device_id"))
	if err != nil || deviceID <= 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid device_id")
	}

	device, err := h.Service.GetDeviceByID(c.Request().Context(), deviceID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return echo.NewHTTPError(http.StatusNotFound, "device not found")
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query device")
	}

	return c.JSON(http.StatusOK, device)
}

func (h DevicesHandler) UpdateDevice(c echo.Context) error {
	if h.Service == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "device service not configured")
	}
	if _, err := requirePermission(c, h.Auth, "devices:update"); err != nil {
		return err
	}

	deviceID, err := strconv.Atoi(c.Param("device_id"))
	if err != nil || deviceID <= 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid device_id")
	}

	payload := map[string]interface{}{}
	if err := c.Bind(&payload); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid payload")
	}
	updates := buildDeviceUpdates(payload)
	if len(updates) == 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "no updates provided")
	}

	device, err := h.Service.UpdateDevice(c.Request().Context(), deviceID, updates)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return echo.NewHTTPError(http.StatusNotFound, "device not found")
		}
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}
	return c.JSON(http.StatusOK, device)
}

func (h DevicesHandler) DeleteDevice(c echo.Context) error {
	if h.Service == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "device service not configured")
	}
	if _, err := requirePermission(c, h.Auth, "devices:delete"); err != nil {
		return err
	}

	deviceID, err := strconv.Atoi(c.Param("device_id"))
	if err != nil || deviceID <= 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid device_id")
	}

	if err := h.Service.DeleteDevice(c.Request().Context(), deviceID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return echo.NewHTTPError(http.StatusNotFound, "device not found")
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to delete device")
	}
	return c.JSON(http.StatusOK, map[string]interface{}{
		"message": "device deleted",
	})
}

func (h DevicesHandler) GetDeviceGroups(c echo.Context) error {
	if h.Service == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "device service not configured")
	}
	if _, err := requirePermission(c, h.Auth, "devices:read"); err != nil {
		return err
	}

	// 独立权限门控：缺少 alerts:read 时隐藏真实告警计数并标注受限状态。
	permissions, _ := c.Get(authContextPermissionsKey).([]string)
	canReadAlerts := hasPermission("alerts:read", permissions)

	groups, err := h.Service.ListGroupTreeWithStats(c.Request().Context(), canReadAlerts)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query groups")
	}
	return c.JSON(http.StatusOK, groups)
}

func (h DevicesHandler) GetDeviceStatistics(c echo.Context) error {
	if h.Service == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "device service not configured")
	}
	if _, err := requirePermission(c, h.Auth, "devices:read"); err != nil {
		return err
	}

	stats, err := h.Service.GetDeviceStatistics(c.Request().Context())
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query statistics")
	}
	return c.JSON(http.StatusOK, stats)
}

// GetDeviceInspectionCount 返回所选设备（ids=1,2,3）的巡检记录总数。删除确认框据此告知：
// 这些记录与报告会保留删除时的设备信息，但设备本身不可恢复。只需 devices:read，
// 能删设备的用户一定能看到这条提示。
func (h DevicesHandler) GetDeviceInspectionCount(c echo.Context) error {
	if h.Service == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "device service not configured")
	}
	if _, err := requirePermission(c, h.Auth, "devices:read"); err != nil {
		return err
	}

	count, err := h.Service.CountInspections(c.Request().Context(), parseIntList(splitCommaList(c.QueryParam("ids"))))
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to count inspections")
	}
	return c.JSON(http.StatusOK, map[string]int64{"count": count})
}

// GetDeviceSSHHostKey 返回设备已记录的全部 SSH 主机密钥指纹（TOFU 首次信任时由
// 各 SSH 连接点写入，按算法各一条）。尚未记录时 records 为空数组——
// 设备存在与有无记录是两回事。
func (h DevicesHandler) GetDeviceSSHHostKey(c echo.Context) error {
	if h.Service == nil || h.HostKeys == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "device service not configured")
	}
	if _, err := requirePermission(c, h.Auth, "devices:read"); err != nil {
		return err
	}

	deviceID, err := strconv.Atoi(c.Param("device_id"))
	if err != nil || deviceID <= 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid device_id")
	}
	if _, err := h.Service.GetDeviceRecord(c.Request().Context(), deviceID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return echo.NewHTTPError(http.StatusNotFound, "device not found")
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query device")
	}

	records, err := h.HostKeys.Get(c.Request().Context(), deviceID)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query ssh host key")
	}
	items := make([]map[string]interface{}, 0, len(records))
	for _, record := range records {
		items = append(items, map[string]interface{}{
			"fingerprint": record.Fingerprint,
			"algorithm":   record.Algorithm,
			"created_at":  record.CreatedAt,
			"updated_at":  record.UpdatedAt,
		})
	}
	return c.JSON(http.StatusOK, map[string]interface{}{
		"device_id": deviceID,
		"records":   items,
	})
}

// ResetDeviceSSHHostKey 删除设备已记录的 SSH 主机密钥指纹（幂等），
// 仅在确认设备密钥合法变更（如设备重置/更换）后使用：
// 删除后下一次 SSH 连接将重新记录设备出示的密钥（重新走首次信任）。
func (h DevicesHandler) ResetDeviceSSHHostKey(c echo.Context) error {
	if h.Service == nil || h.HostKeys == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "device service not configured")
	}
	if _, err := requirePermission(c, h.Auth, "devices:update"); err != nil {
		return err
	}

	deviceID, err := strconv.Atoi(c.Param("device_id"))
	if err != nil || deviceID <= 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid device_id")
	}
	if _, err := h.Service.GetDeviceRecord(c.Request().Context(), deviceID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return echo.NewHTTPError(http.StatusNotFound, "device not found")
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query device")
	}

	deleted, err := h.HostKeys.Delete(c.Request().Context(), deviceID)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to reset ssh host key")
	}
	return c.JSON(http.StatusOK, map[string]interface{}{
		"device_id": deviceID,
		"deleted":   deleted,
	})
}

func buildDeviceUpdates(payload map[string]interface{}) map[string]interface{} {
	updates := map[string]interface{}{}

	for _, key := range []string{"name", "ip_address", "device_type", "vendor", "model", "location", "description", "status"} {
		if value, ok := payload[key]; ok {
			if value == nil {
				updates[key] = nil
				continue
			}
			if text, ok := value.(string); ok {
				updates[key] = strings.TrimSpace(text)
			}
		}
	}

	if value, ok := payload["topology_role"]; ok {
		if text, ok := value.(string); ok {
			updates["topology_role"] = strings.TrimSpace(text)
		} else {
			// 原样保留 nil 或非字符串值，交由 Service.UpdateDevice 明确报错而非静默丢弃
			updates["topology_role"] = value
		}
	}

	if value, ok := payload["group_id"]; ok {
		if value == nil {
			updates["group_id"] = nil
		} else if num, ok := value.(float64); ok {
			updates["group_id"] = int(num)
		}
	}

	if value, ok := payload["is_active"]; ok {
		if flag, ok := value.(bool); ok {
			updates["is_active"] = flag
		}
	}

	// 普通配置字段：传 null/空串即按原样写入（允许清空，例如切换 CLI 协议时清除用户名）。
	for _, key := range []string{"snmp_version", "ssh_username", "cli_protocol", "telnet_username"} {
		if value, ok := payload[key]; ok {
			if value == nil {
				updates[key] = nil
				continue
			}
			if text, ok := value.(string); ok {
				updates[key] = strings.TrimSpace(text)
			}
		}
	}

	// 敏感凭据字段：留空（缺省 / null / 空串）一律视为"保持原值"，仅在传入非空值时才更新。
	// 原因：详情/列表响应对这些字段脱敏后，前端编辑表单无法回填明文；若按空值写入会把
	// 数据库里已存的 SNMP community / 各类密码误抹，进而导致 SNMP 采集与 CLI 登录失败。
	for _, key := range []string{"snmp_community", "ssh_password", "telnet_password", "enable_password"} {
		value, ok := payload[key]
		if !ok {
			continue
		}
		text, ok := value.(string)
		if !ok {
			continue
		}
		if trimmed := strings.TrimSpace(text); trimmed != "" {
			updates[key] = trimmed
		}
	}

	if value, ok := payload["ssh_port"]; ok {
		if value == nil {
			updates["ssh_port"] = nil
		} else if num, ok := value.(float64); ok {
			updates["ssh_port"] = int(num)
		}
	}

	if value, ok := payload["snmp_port"]; ok {
		if value == nil {
			updates["snmp_port"] = nil
		} else if num, ok := value.(float64); ok {
			updates["snmp_port"] = int(num)
		}
	}

	if value, ok := payload["telnet_port"]; ok {
		if value == nil {
			updates["telnet_port"] = nil
		} else if num, ok := value.(float64); ok {
			updates["telnet_port"] = int(num)
		}
	}

	if value, ok := payload["tags"]; ok {
		updates["tags"] = value
	}

	return updates
}
