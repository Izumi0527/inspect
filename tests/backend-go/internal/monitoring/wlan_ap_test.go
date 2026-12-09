package monitoring_test

import (
	"context"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gosnmp/gosnmp"
	"go.uber.org/zap"

	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/monitoring"
)

func mockWlanControllerRow(mock sqlmock.Sqlmock, id int, name, ip, vendor, model string) {
	cols := []string{
		"id", "name", "ip_address", "vendor", "model",
		"device_type", "detected_device_type", "description", "status",
		"group_id", "is_active", "snmp_version", "snmp_community", "snmp_port",
	}
	mock.ExpectQuery(`(?is)SELECT .* FROM "devices" WHERE id = \$1.*`).
		WillReturnRows(sqlmock.NewRows(cols).AddRow(
			id, name, ip, vendor, model,
			"ap", "ap", "WLAN Controller", "online",
			nil, true, "2c", "public", 161,
		))
}

func TestListWlanControllers_RecognizesACAndSupportsIncludeAll(t *testing.T) {
	db, mock, cleanup := newMonitoringGormDBWithSQLMock(t)
	defer cleanup()

	writer := monitoring.NewMetricsWriter(db, nil, zap.NewNop())

	cols := []string{
		"id", "name", "ip_address", "vendor", "model",
		"device_type", "detected_device_type", "description", "status", "group_id",
	}
	mock.ExpectQuery(`(?is)SELECT id, name, ip_address.*FROM "devices" WHERE is_active = \$1`).
		WithArgs(true).
		WillReturnRows(sqlmock.NewRows(cols).
			AddRow(1, "Core-SW-01", "10.1.0.1", "huawei", "S6730", "switch", "switch", "core", "online", nil).
			AddRow(2, "Campus-AC6805", "10.1.0.2", "huawei", "AC6805", "switch", "switch", "WLAN AC", "online", nil).
			AddRow(3, "Branch-AC", "10.1.0.3", "huawei", "AirEngine 9700-M", "ap", "ap", "", "offline", nil))

	ctrls, err := writer.ListWlanControllers(context.Background(), nil, false)
	if err != nil {
		t.Fatalf("ListWlanControllers err = %v", err)
	}
	if len(ctrls) != 2 || ctrls[0].Name != "Campus-AC6805" || !ctrls[0].IsRecommendedAC {
		t.Fatalf("unexpected controllers: %+v", ctrls)
	}

	mock.ExpectQuery(`(?is)SELECT id, name, ip_address.*FROM "devices" WHERE is_active = \$1`).
		WithArgs(true).
		WillReturnRows(sqlmock.NewRows(cols).
			AddRow(1, "Core-SW-01", "10.1.0.1", "huawei", "S6730", "switch", "switch", "core", "online", nil).
			AddRow(2, "Campus-AC6805", "10.1.0.2", "huawei", "AC6805", "switch", "switch", "WLAN AC", "online", nil))

	all, err := writer.ListWlanControllers(context.Background(), nil, true)
	if err != nil {
		t.Fatalf("ListWlanControllers(includeAll=true) err = %v", err)
	}
	if len(all) != 2 || !all[0].IsRecommendedAC || all[1].IsRecommendedAC {
		t.Fatalf("expected recommended AC sorted first: %+v", all)
	}
}

func TestQueryWlanControllerAPs_ParsesAPsRadiosAndFutureMatrixPrefix(t *testing.T) {
	db, mock, cleanup := newMonitoringGormDBWithSQLMock(t)
	defer cleanup()

	writer := monitoring.NewMetricsWriter(db, nil, zap.NewNop())

	// AP1: 00:E0:FC:01:02:03 -> 0.224.252.1.2.3 (normal online + 2 radios)
	// AP2: 00:E0:FC:04:05:06 -> 0.224.252.4.5.6 (fault offline)
	writer.SetSNMPTableWalkFn(func(ctx context.Context, creds devices.SNMPTargetCredentials, oids []string) (map[string][]gosnmp.SnmpPDU, error) {
		return map[string][]gosnmp.SnmpPDU{
			"1.3.6.1.4.1.2011.6.139.13.3.3.1.1": {
				{Name: ".1.3.6.1.4.1.2011.6.139.13.3.3.1.1.0.224.252.1.2.3", Type: gosnmp.OctetString, Value: []byte{0x00, 0xE0, 0xFC, 0x01, 0x02, 0x03}},
				{Name: ".1.3.6.1.4.1.2011.6.139.13.3.3.1.1.0.224.252.4.5.6", Type: gosnmp.OctetString, Value: []byte{0x00, 0xE0, 0xFC, 0x04, 0x05, 0x06}},
			},
			"1.3.6.1.4.1.2011.6.139.13.3.3.1.4": {
				{Name: ".1.3.6.1.4.1.2011.6.139.13.3.3.1.4.0.224.252.1.2.3", Type: gosnmp.OctetString, Value: []byte("Office-3F-AP01")},
				{Name: ".1.3.6.1.4.1.2011.6.139.13.3.3.1.4.0.224.252.4.5.6", Type: gosnmp.OctetString, Value: []byte("Lobby-1F-AP02")},
			},
			"1.3.6.1.4.1.2011.6.139.13.3.3.1.3": {
				{Name: ".1.3.6.1.4.1.2011.6.139.13.3.3.1.3.0.224.252.1.2.3", Type: gosnmp.OctetString, Value: []byte("AirEngine6760-X1")},
			},
			"1.3.6.1.4.1.2011.6.139.13.3.3.1.5": {
				{Name: ".1.3.6.1.4.1.2011.6.139.13.3.3.1.5.0.224.252.1.2.3", Type: gosnmp.OctetString, Value: []byte("office-group")},
			},
			"1.3.6.1.4.1.2011.6.139.13.3.3.1.6": {
				{Name: ".1.3.6.1.4.1.2011.6.139.13.3.3.1.6.0.224.252.1.2.3", Type: gosnmp.Integer, Value: 8},
				{Name: ".1.3.6.1.4.1.2011.6.139.13.3.3.1.6.0.224.252.4.5.6", Type: gosnmp.Integer, Value: 4},
			},
			"1.3.6.1.4.1.2011.6.139.13.3.3.1.13": {
				{Name: ".1.3.6.1.4.1.2011.6.139.13.3.3.1.13.0.224.252.1.2.3", Type: gosnmp.IPAddress, Value: "172.16.10.21"},
			},
			"1.3.6.1.4.1.2011.6.139.13.3.3.1.40": {
				{Name: ".1.3.6.1.4.1.2011.6.139.13.3.3.1.40.0.224.252.1.2.3", Type: gosnmp.Integer, Value: 42},
			},
			"1.3.6.1.4.1.2011.6.139.13.3.3.1.41": {
				{Name: ".1.3.6.1.4.1.2011.6.139.13.3.3.1.41.0.224.252.1.2.3", Type: gosnmp.Integer, Value: 18},
			},
			"1.3.6.1.4.1.2011.6.139.13.3.3.1.43": {
				{Name: ".1.3.6.1.4.1.2011.6.139.13.3.3.1.43.0.224.252.1.2.3", Type: gosnmp.Integer, Value: 46},
				{Name: ".1.3.6.1.4.1.2011.6.139.13.3.3.1.43.0.224.252.4.5.6", Type: gosnmp.Integer, Value: 255}, // 哨兵值过滤
			},
			"1.3.6.1.4.1.2011.6.139.13.3.3.1.44": {
				{Name: ".1.3.6.1.4.1.2011.6.139.13.3.3.1.44.0.224.252.1.2.3", Type: gosnmp.Integer, Value: 27},
			},
			"1.3.6.1.4.1.2011.6.139.16.1.2.1.5": {
				{Name: ".1.3.6.1.4.1.2011.6.139.16.1.2.1.5.0.224.252.1.2.3.0", Type: gosnmp.Integer, Value: 1},
				{Name: ".1.3.6.1.4.1.2011.6.139.16.1.2.1.5.0.224.252.1.2.3.1", Type: gosnmp.Integer, Value: 2},
			},
			"1.3.6.1.4.1.2011.6.139.16.1.2.1.6": {
				{Name: ".1.3.6.1.4.1.2011.6.139.16.1.2.1.6.0.224.252.1.2.3.0", Type: gosnmp.Integer, Value: 1},
				{Name: ".1.3.6.1.4.1.2011.6.139.16.1.2.1.6.0.224.252.1.2.3.1", Type: gosnmp.Integer, Value: 1},
			},
			"1.3.6.1.4.1.2011.6.139.16.1.2.1.7": {
				{Name: ".1.3.6.1.4.1.2011.6.139.16.1.2.1.7.0.224.252.1.2.3.0", Type: gosnmp.Gauge32, Value: 6},
				{Name: ".1.3.6.1.4.1.2011.6.139.16.1.2.1.7.0.224.252.1.2.3.1", Type: gosnmp.Gauge32, Value: 149},
			},
			"1.3.6.1.4.1.2011.6.139.16.1.2.1.10": {
				{Name: ".1.3.6.1.4.1.2011.6.139.16.1.2.1.10.0.224.252.1.2.3.1", Type: gosnmp.Integer, Value: 4},
			},
			"1.3.6.1.4.1.2011.6.139.16.1.2.1.25": {
				{Name: ".1.3.6.1.4.1.2011.6.139.16.1.2.1.25.0.224.252.1.2.3.1", Type: gosnmp.Gauge32, Value: 35},
				{Name: ".1.3.6.1.4.1.2011.6.139.16.1.2.1.25.0.224.252.1.2.3.0", Type: gosnmp.Gauge32, Value: 255}, // 哨兵值过滤
			},
			"1.3.6.1.4.1.2011.6.139.16.1.2.1.40": {
				{Name: ".1.3.6.1.4.1.2011.6.139.16.1.2.1.40.0.224.252.1.2.3.0", Type: gosnmp.Gauge32, Value: 8},
				{Name: ".1.3.6.1.4.1.2011.6.139.16.1.2.1.40.0.224.252.1.2.3.1", Type: gosnmp.Gauge32, Value: 19},
			},
		}, nil
	})

	mockWlanControllerRow(mock, 21, "Campus-AC6805", "10.1.0.21", "huawei", "AC6805")
	resp, err := writer.QueryWlanControllerAPs(context.Background(), 21, false)
	if err != nil {
		t.Fatalf("QueryWlanControllerAPs err = %v", err)
	}
	if resp.Summary.TotalAPs != 2 || resp.Summary.OnlineAPs != 1 || resp.Summary.FaultAPs != 1 || resp.Summary.TotalClients != 27 || resp.Summary.ActiveRadios != 2 {
		t.Fatalf("unexpected summary: %+v", resp.Summary)
	}
	// 故障离线 AP 排第一位
	if resp.APs[0].Name != "Lobby-1F-AP02" || resp.APs[0].StatusCategory != "fault" || resp.APs[0].Temperature != nil {
		t.Fatalf("expected fault AP first with nil sentinel temp: %+v", resp.APs[0])
	}
	onlineAP := resp.APs[1]
	if onlineAP.Name != "Office-3F-AP01" || len(onlineAP.Radios) != 2 || onlineAP.Radios[1].Bandwidth != "80MHz" || onlineAP.Radios[0].ChannelUtilization != nil {
		t.Fatalf("unexpected online AP / radios: %+v", onlineAP)
	}

	// FutureMatrix 厂商应使用 56813 企业前缀遍历并正常还原
	var saw56813 bool
	writer.SetSNMPTableWalkFn(func(ctx context.Context, creds devices.SNMPTargetCredentials, oids []string) (map[string][]gosnmp.SnmpPDU, error) {
		for _, oid := range oids {
			if strings.HasPrefix(oid, "1.3.6.1.4.1.56813.") {
				saw56813 = true
			}
		}
		return map[string][]gosnmp.SnmpPDU{
			"1.3.6.1.4.1.56813.6.139.13.3.3.1.4": {
				{Name: ".1.3.6.1.4.1.56813.6.139.13.3.3.1.4.0.224.252.9.9.9", Type: gosnmp.OctetString, Value: []byte("FM-AP-01")},
			},
			"1.3.6.1.4.1.56813.6.139.13.3.3.1.6": {
				{Name: ".1.3.6.1.4.1.56813.6.139.13.3.3.1.6.0.224.252.9.9.9", Type: gosnmp.Integer, Value: 8},
			},
		}, nil
	})
	mockWlanControllerRow(mock, 22, "FM-AC", "10.1.0.22", "futurematrix", "S600-AC")
	fmResp, err := writer.QueryWlanControllerAPs(context.Background(), 22, false)
	if err != nil {
		t.Fatalf("FM QueryWlanControllerAPs err = %v", err)
	}
	if !saw56813 || len(fmResp.APs) != 1 || fmResp.APs[0].Name != "FM-AP-01" {
		t.Fatalf("expected 56813 FM AP walk, saw56813=%v aps=%+v", saw56813, fmResp.APs)
	}
}
