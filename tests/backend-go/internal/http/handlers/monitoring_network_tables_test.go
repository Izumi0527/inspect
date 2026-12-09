package handlers_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/labstack/echo/v4"
	"go.uber.org/zap"

	"github.com/your-org/inspect-system/backend-go/internal/http/handlers"
	"github.com/your-org/inspect-system/backend-go/internal/monitoring"
)

func TestMonitoringNetworkTablesHandlers_RBACAndValidation(t *testing.T) {
	readDeniedAuth, deniedToken := newAuthServiceWithPermissions(t, []string{"monitoring:control"})
	readAuth, readToken := newAuthServiceWithPermissions(t, []string{"monitoring:read"})

	hDenied := handlers.MonitoringHandler{Auth: readDeniedAuth}
	for _, tc := range []struct {
		name string
		call func() error
	}{
		{"ListSwitchTableDevices", func() error {
			return hDenied.ListSwitchTableDevices(newEchoContext(http.MethodGet, "/api/v1/monitoring/switch-tables/devices", deniedToken))
		}},
		{"GetDeviceSwitchTables", func() error {
			c := newEchoContext(http.MethodGet, "/api/v1/monitoring/devices/1/switch-tables", deniedToken)
			c.SetParamNames("device_id")
			c.SetParamValues("1")
			return hDenied.GetDeviceSwitchTables(c)
		}},
		{"ListWlanControllers", func() error {
			return hDenied.ListWlanControllers(newEchoContext(http.MethodGet, "/api/v1/monitoring/wlan/controllers", deniedToken))
		}},
		{"GetDeviceWlanAPs", func() error {
			c := newEchoContext(http.MethodGet, "/api/v1/monitoring/devices/1/wlan-aps", deniedToken)
			c.SetParamNames("device_id")
			c.SetParamValues("1")
			return hDenied.GetDeviceWlanAPs(c)
		}},
	} {
		t.Run(tc.name+"_403", func(t *testing.T) {
			assertHTTPErrorCode(t, tc.call(), http.StatusForbidden)
		})
	}

	db, mock, cleanup := newMonitoringHandlerGormDBWithSQLMock(t)
	defer cleanup()
	writer := monitoring.NewMetricsWriter(db, nil, zap.NewNop())
	h := handlers.MonitoringHandler{Writer: writer, Auth: readAuth}

	// 非法 group_id / device_id
	cBadGroup := newEchoContext(http.MethodGet, "/api/v1/monitoring/switch-tables/devices?group_id=abc", readToken)
	assertHTTPErrorCode(t, h.ListSwitchTableDevices(cBadGroup), http.StatusBadRequest)

	cBadDev := newEchoContext(http.MethodGet, "/api/v1/monitoring/devices/0/wlan-aps", readToken)
	cBadDev.SetParamNames("device_id")
	cBadDev.SetParamValues("0")
	assertHTTPErrorCode(t, h.GetDeviceWlanAPs(cBadDev), http.StatusBadRequest)

	// 设备不存在 -> 404
	mock.ExpectQuery(`(?is)SELECT .* FROM "devices" WHERE id = \$1.*`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	cMissing := newEchoContext(http.MethodGet, "/api/v1/monitoring/devices/999/switch-tables", readToken)
	cMissing.SetParamNames("device_id")
	cMissing.SetParamValues("999")
	assertHTTPErrorCode(t, h.GetDeviceSwitchTables(cMissing), http.StatusNotFound)
}

func TestMonitoringNetworkTablesHandlers_SuccessPayloads(t *testing.T) {
	db, mock, cleanup := newMonitoringHandlerGormDBWithSQLMock(t)
	defer cleanup()

	authService, token := newAuthServiceWithPermissions(t, []string{"monitoring:read"})
	writer := monitoring.NewMetricsWriter(db, nil, zap.NewNop())
	h := handlers.MonitoringHandler{Writer: writer, Auth: authService}
	e := echo.New()

	// 1. ListSwitchTableDevices
	cols := []string{
		"id", "name", "ip_address", "vendor", "model",
		"device_type", "detected_device_type", "status", "group_id",
	}
	mock.ExpectQuery(`(?is)SELECT id, name, ip_address.*FROM "devices" WHERE is_active = \$1`).
		WithArgs(true).
		WillReturnRows(sqlmock.NewRows(cols).
			AddRow(1, "Core-SW-01", "10.0.0.1", "huawei", "S6730", "switch", "switch", "online", nil))

	req1 := httptest.NewRequest(http.MethodGet, "/api/v1/monitoring/switch-tables/devices", nil)
	req1.Header.Set(echo.HeaderAuthorization, "Bearer "+token)
	rec1 := httptest.NewRecorder()
	if err := h.ListSwitchTableDevices(e.NewContext(req1, rec1)); err != nil {
		t.Fatalf("ListSwitchTableDevices err = %v", err)
	}
	if rec1.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec1.Code)
	}
	var res1 struct {
		Success bool                                  `json:"success"`
		Data    []monitoring.SwitchTableDeviceSummary `json:"data"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &res1); err != nil || !res1.Success || len(res1.Data) != 1 {
		t.Fatalf("unexpected res1: %+v err=%v", res1, err)
	}

	// 2. ListWlanControllers
	ctrlCols := []string{
		"id", "name", "ip_address", "vendor", "model",
		"device_type", "detected_device_type", "description", "status", "group_id",
	}
	mock.ExpectQuery(`(?is)SELECT id, name, ip_address.*FROM "devices" WHERE is_active = \$1`).
		WithArgs(true).
		WillReturnRows(sqlmock.NewRows(ctrlCols).
			AddRow(2, "Campus-AC", "10.0.0.2", "huawei", "AC6805", "ap", "ap", "", "online", nil))

	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/monitoring/wlan/controllers", nil)
	req2.Header.Set(echo.HeaderAuthorization, "Bearer "+token)
	rec2 := httptest.NewRecorder()
	if err := h.ListWlanControllers(e.NewContext(req2, rec2)); err != nil {
		t.Fatalf("ListWlanControllers err = %v", err)
	}
	if rec2.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec2.Code)
	}
	var res2 struct {
		Success bool                               `json:"success"`
		Data    []monitoring.WlanControllerSummary `json:"data"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &res2); err != nil || !res2.Success || len(res2.Data) != 1 {
		t.Fatalf("unexpected res2: %+v err=%v", res2, err)
	}
}
