package monitoring_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gosnmp/gosnmp"
	"go.uber.org/zap"

	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/monitoring"
)

func mockSwitchDeviceRow(mock sqlmock.Sqlmock, id int, name, ip, vendor, community string) {
	cols := []string{
		"id", "name", "ip_address", "vendor", "model",
		"device_type", "detected_device_type", "status", "group_id",
		"is_active", "snmp_version", "snmp_community", "snmp_port",
	}
	mock.ExpectQuery(`(?is)SELECT .* FROM "devices" WHERE id = \$1.*`).
		WillReturnRows(sqlmock.NewRows(cols).AddRow(
			id, name, ip, vendor, "S5736-S48T4XC",
			"switch", "switch", "online", nil,
			true, "2c", community, 161,
		))
}

func TestListSwitchTableDevices_FiltersSwitchesAndSupportsIncludeAll(t *testing.T) {
	db, mock, cleanup := newMonitoringGormDBWithSQLMock(t)
	defer cleanup()

	writer := monitoring.NewMetricsWriter(db, nil, zap.NewNop())

	cols := []string{
		"id", "name", "ip_address", "vendor", "model",
		"device_type", "detected_device_type", "status", "group_id",
	}
	mock.ExpectQuery(`(?is)SELECT id, name, ip_address.*FROM "devices" WHERE is_active = \$1`).
		WithArgs(true).
		WillReturnRows(sqlmock.NewRows(cols).
			AddRow(1, "Core-SW-01", "10.0.0.1", "huawei", "S6730", "switch", "switch", "online", nil).
			AddRow(2, "AC-01", "10.0.0.2", "huawei", "AC6805", "ap", "ap", "online", nil).
			AddRow(3, "Access-SW-02", "10.0.0.3", "huawei", "S5735", "router", "switch", "offline", nil))

	switches, err := writer.ListSwitchTableDevices(context.Background(), nil, false)
	if err != nil {
		t.Fatalf("ListSwitchTableDevices(includeAll=false) err = %v", err)
	}
	if len(switches) != 2 {
		t.Fatalf("len(switches) = %d, want 2: %+v", len(switches), switches)
	}
	if switches[0].Name != "Core-SW-01" || !switches[0].IsSwitch {
		t.Fatalf("switches[0] = %+v, want Core-SW-01 online first", switches[0])
	}

	mock.ExpectQuery(`(?is)SELECT id, name, ip_address.*FROM "devices" WHERE is_active = \$1`).
		WithArgs(true).
		WillReturnRows(sqlmock.NewRows(cols).
			AddRow(1, "Core-SW-01", "10.0.0.1", "huawei", "S6730", "switch", "switch", "online", nil).
			AddRow(2, "AC-01", "10.0.0.2", "huawei", "AC6805", "ap", "ap", "online", nil))

	all, err := writer.ListSwitchTableDevices(context.Background(), nil, true)
	if err != nil {
		t.Fatalf("ListSwitchTableDevices(includeAll=true) err = %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("len(all) = %d, want 2", len(all))
	}
}

func TestQuerySwitchAddressTables_CorrelatesARPMACAndCaches(t *testing.T) {
	db, mock, cleanup := newMonitoringGormDBWithSQLMock(t)
	defer cleanup()

	writer := monitoring.NewMetricsWriter(db, nil, zap.NewNop())
	var walkCalls atomic.Int32

	writer.SetSNMPTableWalkFn(func(ctx context.Context, creds devices.SNMPTargetCredentials, oids []string) (map[string][]gosnmp.SnmpPDU, error) {
		walkCalls.Add(1)
		return map[string][]gosnmp.SnmpPDU{
			"1.3.6.1.2.1.31.1.1.1.1": {
				{Name: ".1.3.6.1.2.1.31.1.1.1.1.10", Type: gosnmp.OctetString, Value: []byte("Vlanif10")},
				{Name: ".1.3.6.1.2.1.31.1.1.1.1.24", Type: gosnmp.OctetString, Value: []byte("GigabitEthernet0/0/24")},
			},
			"1.3.6.1.2.1.17.1.4.1.2": {
				{Name: ".1.3.6.1.2.1.17.1.4.1.2.5", Type: gosnmp.Integer, Value: 24},
			},
			"1.3.6.1.2.1.4.22.1.2": {
				{Name: ".1.3.6.1.2.1.4.22.1.2.10.10.0.10.55", Type: gosnmp.OctetString, Value: []byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55}},
			},
			"1.3.6.1.2.1.4.22.1.4": {
				{Name: ".1.3.6.1.2.1.4.22.1.4.10.10.0.10.55", Type: gosnmp.Integer, Value: 3},
			},
			"1.3.6.1.2.1.17.7.1.2.2.1.2": {
				{Name: ".1.3.6.1.2.1.17.7.1.2.2.1.2.10.0.17.34.51.68.85", Type: gosnmp.Integer, Value: 5},
			},
			"1.3.6.1.2.1.17.7.1.2.2.1.3": {
				{Name: ".1.3.6.1.2.1.17.7.1.2.2.1.3.10.0.17.34.51.68.85", Type: gosnmp.Integer, Value: 3},
			},
		}, nil
	})

	mockSwitchDeviceRow(mock, 11, "Core-SW-11", "10.0.0.11", "huawei", "public")
	resp, err := writer.QuerySwitchAddressTables(context.Background(), 11, false)
	if err != nil {
		t.Fatalf("QuerySwitchAddressTables err = %v", err)
	}
	if resp.Cached || walkCalls.Load() != 1 {
		t.Fatalf("expected live walk on first call, cached=%v calls=%d", resp.Cached, walkCalls.Load())
	}
	if resp.Summary.ARPTotal != 1 || resp.Summary.MACTotal != 1 || resp.Summary.MatchedCount != 1 {
		t.Fatalf("unexpected summary: %+v", resp.Summary)
	}
	if resp.ARPEntries[0].MACAddress != "00:11:22:33:44:55" || resp.ARPEntries[0].PhysicalPort != "GigabitEthernet0/0/24" || resp.ARPEntries[0].VLANID != 10 {
		t.Fatalf("unexpected ARP entry: %+v", resp.ARPEntries[0])
	}
	if len(resp.MACEntries[0].IPAddresses) != 1 || resp.MACEntries[0].IPAddresses[0] != "10.0.10.55" {
		t.Fatalf("unexpected MAC entry IPs: %+v", resp.MACEntries[0])
	}

	// 第二次不带 refresh 应命中缓存，不触发新的 walk
	mockSwitchDeviceRow(mock, 11, "Core-SW-11", "10.0.0.11", "huawei", "public")
	cachedResp, err := writer.QuerySwitchAddressTables(context.Background(), 11, false)
	if err != nil {
		t.Fatalf("cached QuerySwitchAddressTables err = %v", err)
	}
	if !cachedResp.Cached || walkCalls.Load() != 1 {
		t.Fatalf("expected cache hit, cached=%v calls=%d", cachedResp.Cached, walkCalls.Load())
	}

	// forceRefresh=true 应触发新的 walk
	mockSwitchDeviceRow(mock, 11, "Core-SW-11", "10.0.0.11", "huawei", "public")
	refreshed, err := writer.QuerySwitchAddressTables(context.Background(), 11, true)
	if err != nil {
		t.Fatalf("refresh QuerySwitchAddressTables err = %v", err)
	}
	if refreshed.Cached || walkCalls.Load() != 2 {
		t.Fatalf("expected fresh walk on forceRefresh=true, cached=%v calls=%d", refreshed.Cached, walkCalls.Load())
	}
}

func TestQuerySwitchAddressTables_FallbackAndSecuritySanitization(t *testing.T) {
	db, mock, cleanup := newMonitoringGormDBWithSQLMock(t)
	defer cleanup()

	writer := monitoring.NewMetricsWriter(db, nil, zap.NewNop())

	// 1. 回退 IP-MIB ipNetToPhysical 与 BRIDGE-MIB dot1dTpFdb
	writer.SetSNMPTableWalkFn(func(ctx context.Context, creds devices.SNMPTargetCredentials, oids []string) (map[string][]gosnmp.SnmpPDU, error) {
		res := make(map[string][]gosnmp.SnmpPDU)
		for _, oid := range oids {
			switch oid {
			case "1.3.6.1.2.1.31.1.1.1.1":
				res[oid] = []gosnmp.SnmpPDU{{Name: ".1.3.6.1.2.1.31.1.1.1.1.7", Type: gosnmp.OctetString, Value: []byte("GE0/0/7")}}
			case "1.3.6.1.2.1.17.1.4.1.2":
				res[oid] = []gosnmp.SnmpPDU{{Name: ".1.3.6.1.2.1.17.1.4.1.2.7", Type: gosnmp.Integer, Value: 7}}
			case "1.3.6.1.2.1.4.35.1.4":
				res[oid] = []gosnmp.SnmpPDU{{Name: ".1.3.6.1.2.1.4.35.1.4.7.1.4.192.168.1.9", Type: gosnmp.OctetString, Value: []byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF}}}
			case "1.3.6.1.2.1.4.35.1.6":
				res[oid] = []gosnmp.SnmpPDU{{Name: ".1.3.6.1.2.1.4.35.1.6.7.1.4.192.168.1.9", Type: gosnmp.Integer, Value: 4}}
			case "1.3.6.1.2.1.17.4.3.1.2":
				res[oid] = []gosnmp.SnmpPDU{{Name: ".1.3.6.1.2.1.17.4.3.1.2.170.187.204.221.238.255", Type: gosnmp.Integer, Value: 7}}
			case "1.3.6.1.2.1.17.4.3.1.3":
				res[oid] = []gosnmp.SnmpPDU{{Name: ".1.3.6.1.2.1.17.4.3.1.3.170.187.204.221.238.255", Type: gosnmp.Integer, Value: 5}}
			}
		}
		return res, nil
	})
	mockSwitchDeviceRow(mock, 12, "Fallback-SW", "10.0.0.12", "huawei", "public")
	resp, err := writer.QuerySwitchAddressTables(context.Background(), 12, false)
	if err != nil {
		t.Fatalf("fallback err = %v", err)
	}
	if len(resp.ARPEntries) != 1 || resp.ARPEntries[0].IPAddress != "192.168.1.9" || resp.ARPEntries[0].EntryType != "static" {
		t.Fatalf("fallback ARP = %+v", resp.ARPEntries)
	}
	if len(resp.MACEntries) != 1 || resp.MACEntries[0].PortName != "GE0/0/7" || resp.MACEntries[0].Status != "mgmt" {
		t.Fatalf("fallback MAC = %+v", resp.MACEntries)
	}

	// 2. 认证错误不得泄露团体字，SSRF 127.0.0.1 必须被默认采集器拦截
	writer.SetSNMPTableWalkFn(func(ctx context.Context, creds devices.SNMPTargetCredentials, oids []string) (map[string][]gosnmp.SnmpPDU, error) {
		return nil, fmt.Errorf("SNMP authentication failed with community %s", creds.Community)
	})
	mockSwitchDeviceRow(mock, 13, "Secret-SW", "10.0.0.13", "huawei", "SuperSecretCommunity99")
	errResp, err := writer.QuerySwitchAddressTables(context.Background(), 13, true)
	if err != nil {
		t.Fatalf("expected sanitized response error instead of raw err, got %v", err)
	}
	if errResp.ErrorCode != "auth_failed" || strings.Contains(errResp.ErrorMessage, "SuperSecretCommunity99") {
		t.Fatalf("secret leaked or wrong code: code=%q msg=%q", errResp.ErrorCode, errResp.ErrorMessage)
	}

	// 恢复默认采集器验证 SSRF 拦截（回环/链路本地/IPv6回环/域名）
	writer.SetSNMPTableWalkFn(nil)
	for i, target := range []string{"127.0.0.1", "169.254.169.254", "::1", "evil.internal"} {
		mockSwitchDeviceRow(mock, 14+i, "SSRF-SW", target, "huawei", "public")
		ssrfResp, err := writer.QuerySwitchAddressTables(context.Background(), 14+i, true)
		if err != nil {
			t.Fatalf("unexpected err for %s: %v", target, err)
		}
		if ssrfResp.ErrorCode != "forbidden_target" {
			t.Fatalf("expected forbidden_target for %s, got %q (%q)", target, ssrfResp.ErrorCode, ssrfResp.ErrorMessage)
		}
	}

	// 验证超过 10,000 行自动截断标记 Truncated=true，且 panic 后不会造成 singleflight 死锁
	writer.SetSNMPTableWalkFn(func(ctx context.Context, creds devices.SNMPTargetCredentials, oids []string) (map[string][]gosnmp.SnmpPDU, error) {
		if creds.Target == "10.0.0.98" {
			panic("simulated walk panic")
		}
		for _, o := range oids {
			if o == "1.3.6.1.2.1.4.22.1.2" {
				huge := make([]gosnmp.SnmpPDU, 10001)
				for idx := range huge {
					huge[idx] = gosnmp.SnmpPDU{
						Name:  fmt.Sprintf(".1.3.6.1.2.1.4.22.1.2.1.10.1.%d.%d", idx/250, idx%250),
						Type:  gosnmp.OctetString,
						Value: []byte{0x00, 0x11, 0x22, 0x33, byte(idx >> 8), byte(idx)},
					}
				}
				return map[string][]gosnmp.SnmpPDU{"1.3.6.1.2.1.4.22.1.2": huge}, nil
			}
		}
		return map[string][]gosnmp.SnmpPDU{}, nil
	})
	mockSwitchDeviceRow(mock, 29, "Huge-SW", "10.0.0.29", "huawei", "public")
	hugeResp, err := writer.QuerySwitchAddressTables(context.Background(), 29, true)
	if err != nil {
		t.Fatalf("huge walk err = %v", err)
	}
	if !hugeResp.Truncated || len(hugeResp.ARPEntries) > 10000 {
		t.Fatalf("expected Truncated=true and <=10000 rows, got truncated=%v len=%d", hugeResp.Truncated, len(hugeResp.ARPEntries))
	}

	mockSwitchDeviceRow(mock, 30, "Panic-SW", "10.0.0.98", "huawei", "public")
	if _, err := writer.QuerySwitchAddressTables(context.Background(), 30, true); err == nil {
		t.Fatal("expected panic recovery error on first call")
	}
	mockSwitchDeviceRow(mock, 30, "Panic-SW", "10.0.0.98", "huawei", "public")
	if _, err := writer.QuerySwitchAddressTables(context.Background(), 30, true); err == nil {
		t.Fatal("expected non-deadlocked error on second call after panic")
	}
}
