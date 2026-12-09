package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/your-org/inspect-system/backend-go/internal/monitoring"
)

// ListSwitchTableDevices 返回可用于 ARP/MAC 地址表查询的交换机（或全量设备）列表。
func (h MonitoringHandler) ListSwitchTableDevices(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	groupID, err := parseOptionalPositiveGroupID(c.QueryParam("group_id"))
	if err != nil {
		return err
	}
	includeAll := parseBoolQuery(c.QueryParam("include_all"))

	items, err := h.Writer.ListSwitchTableDevices(c.Request().Context(), groupID, includeAll)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to list switch devices")
	}
	return c.JSON(http.StatusOK, map[string]any{"success": true, "data": items})
}

// GetDeviceSwitchTables 实时查询（或命中缓存）指定交换机的 ARP 与 MAC 地址表。
func (h MonitoringHandler) GetDeviceSwitchTables(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	deviceID, err := strconv.Atoi(strings.TrimSpace(c.Param("device_id")))
	if err != nil || deviceID <= 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid device_id")
	}
	forceRefresh := parseBoolQuery(c.QueryParam("refresh"))

	resp, err := h.Writer.QuerySwitchAddressTables(c.Request().Context(), deviceID, forceRefresh)
	if err != nil {
		if errors.Is(err, monitoring.ErrDeviceNotFound) {
			return echo.NewHTTPError(http.StatusNotFound, "设备不存在")
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query switch address tables")
	}
	return c.JSON(http.StatusOK, map[string]any{"success": true, "data": resp})
}

// ListWlanControllers 返回无线控制器（AC）候选列表（include_all=true 时含全部设备以兼容随板 AC）。
func (h MonitoringHandler) ListWlanControllers(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	groupID, err := parseOptionalPositiveGroupID(c.QueryParam("group_id"))
	if err != nil {
		return err
	}
	includeAll := parseBoolQuery(c.QueryParam("include_all"))

	items, err := h.Writer.ListWlanControllers(c.Request().Context(), groupID, includeAll)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to list wlan controllers")
	}
	return c.JSON(http.StatusOK, map[string]any{"success": true, "data": items})
}

// GetDeviceWlanAPs 实时查询（或命中缓存）无线控制器纳管 FIT AP 与射频详情。
func (h MonitoringHandler) GetDeviceWlanAPs(c echo.Context) error {
	if _, err := requirePermission(c, h.Auth, monitoringReadPermission); err != nil {
		return err
	}
	if h.Writer == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "metrics writer not configured")
	}

	deviceID, err := strconv.Atoi(strings.TrimSpace(c.Param("device_id")))
	if err != nil || deviceID <= 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid device_id")
	}
	forceRefresh := parseBoolQuery(c.QueryParam("refresh"))

	resp, err := h.Writer.QueryWlanControllerAPs(c.Request().Context(), deviceID, forceRefresh)
	if err != nil {
		if errors.Is(err, monitoring.ErrDeviceNotFound) {
			return echo.NewHTTPError(http.StatusNotFound, "设备不存在")
		}
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query wlan controller aps")
	}
	return c.JSON(http.StatusOK, map[string]any{"success": true, "data": resp})
}

func parseOptionalPositiveGroupID(raw string) (*int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	gid, err := strconv.Atoi(trimmed)
	if err != nil || gid <= 0 {
		return nil, echo.NewHTTPError(http.StatusBadRequest, "invalid group_id")
	}
	return &gid, nil
}
