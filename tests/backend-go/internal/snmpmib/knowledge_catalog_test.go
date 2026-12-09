package snmpmib_test

import (
	"testing"

	"github.com/your-org/inspect-system/backend-go/internal/snmpmib"
)

func TestDefaultHuaweiKnowledgeCatalog_StatsAndCounts(t *testing.T) {
	catalog, err := snmpmib.DefaultHuaweiKnowledgeCatalog()
	if err != nil {
		t.Fatalf("DefaultHuaweiKnowledgeCatalog() error = %v", err)
	}
	stats := catalog.Stats()
	if stats.MIBModules < 200 || stats.MIBNodes < 20000 {
		t.Fatalf("MIB stats = %+v, want modules>=200 nodes>=20000", stats)
	}
	if stats.AlarmCount < 2400 || stats.AlarmVariants < 200 {
		t.Fatalf("Alarm stats = %+v, want alarm_count>=2400 variants>=200", stats)
	}
	if stats.LogModules < 200 || stats.LogCount < 2300 {
		t.Fatalf("Log stats = %+v, want log_modules>=200 log_count>=2300", stats)
	}
	if stats.ModelSeries < 40 {
		t.Fatalf("ModelSeries = %d, want >= 40", stats.ModelSeries)
	}
}

func TestHuaweiKnowledgeCatalog_LookupAlarmAndVariants(t *testing.T) {
	catalog, err := snmpmib.DefaultHuaweiKnowledgeCatalog()
	if err != nil {
		t.Fatalf("DefaultHuaweiKnowledgeCatalog() error = %v", err)
	}

	// 非 2011 标准 LLDP 告警
	lldp, ok := catalog.LookupAlarm("1.0.8802.1.1.2.0.0.1")
	if !ok || lldp.AlarmName != "lldpRemTablesChange" || lldp.Meaning == "" {
		t.Fatalf("LookupAlarm(LLDP) = (%+v, %v)", lldp, ok)
	}

	// 同 OID 多变体 hwOpticalInvalid 按 eventID 区分
	v1, ok := catalog.LookupAlarm(".1.3.6.1.4.1.2011.5.25.219.2.4.5", "136193")
	if !ok || v1.AlarmName != "hwOpticalInvalid" || v1.SubID != "136193" || len(v1.Variants) < 2 {
		t.Fatalf("hwOpticalInvalid variant 136193 = (%+v, %v)", v1, ok)
	}
	v2, ok := catalog.LookupAlarm("1.3.6.1.4.1.2011.5.25.219.2.4.5", "136203")
	if !ok || v2.SubID != "136203" || v2.Meaning == v1.Meaning {
		t.Fatalf("hwOpticalInvalid variant 136203 = (%+v, %v), want distinct meaning from %q", v2, ok, v1.Meaning)
	}

	// AC/FIT AP 无线告警与 S1720 MCAST/范围 SubID 告警
	wadp, ok := catalog.LookupAlarm("1.3.6.1.4.1.2011.5.25.227.2.1.104")
	if !ok || wadp.Module != "WADP" || wadp.AlarmName != "hwCapwapNoFragmentAlarm" || wadp.Meaning == "" || len(wadp.Procedures) == 0 {
		t.Fatalf("LookupAlarm(WADP hwCapwapNoFragmentAlarm) = (%+v, %v)", wadp, ok)
	}
	mcast, ok := catalog.LookupAlarm("1.3.6.1.4.1.2011.5.25.227.2.1.8")
	if !ok || mcast.Module != "MCAST" || mcast.AlarmName != "hwBoardL2mcResLack" || mcast.Meaning == "" || len(mcast.Causes) == 0 || len(mcast.Procedures) == 0 {
		t.Fatalf("LookupAlarm(MCAST hwBoardL2mcResLack) = (%+v, %v)", mcast, ok)
	}
	cardRange, ok := catalog.LookupAlarm("1.3.6.1.4.1.2011.5.25.219.2.3.5", "135453")
	if !ok || cardRange.SubID != "135450-135458" || cardRange.Meaning == "" {
		t.Fatalf("LookupAlarm(hwCardInvalid range 135453) = (%+v, %v)", cardRange, ok)
	}
	optRange, ok := catalog.LookupAlarm("1.3.6.1.4.1.2011.5.25.129.2.17.1", "67695")
	if !ok || optRange.SubID != "67694-67697" || optRange.Meaning == "" {
		t.Fatalf("LookupAlarm(hwOpticalPowerAbnormal range 67695) = (%+v, %v)", optRange, ok)
	}
	// 范围 SubID 上下界与非法/溢出 eventID 不应误匹配到范围变体
	for _, tc := range []struct {
		eventID string
		wantHit bool
	}{
		{"135450", true},
		{"135458", true},
		{"135449", false},
		{"135459", false},
		{"-1", false},
		{"135453abc", false},
		{"99999999999999999999999", false},
	} {
		got, ok := catalog.LookupAlarm("1.3.6.1.4.1.2011.5.25.219.2.3.5", tc.eventID)
		if !ok {
			t.Fatalf("LookupAlarm(hwCardInvalid, %q) unexpected miss", tc.eventID)
		}
		isRange := got.SubID == "135450-135458"
		if isRange != tc.wantHit {
			t.Fatalf("LookupAlarm(hwCardInvalid, %q) matched range=%v, want %v (sub_id=%q)", tc.eventID, isRange, tc.wantHit, got.SubID)
		}
	}
}

func TestHuaweiKnowledgeCatalog_LookupLogAndMessage(t *testing.T) {
	catalog, err := snmpmib.DefaultHuaweiKnowledgeCatalog()
	if err != nil {
		t.Fatalf("DefaultHuaweiKnowledgeCatalog() error = %v", err)
	}

	cpuLog, ok := catalog.LookupLog("voscpu", "cpu_usage_high")
	if !ok || cpuLog.Module != "VOSCPU" || cpuLog.Mnemonic != "CPU_USAGE_HIGH" || cpuLog.Meaning == "" {
		t.Fatalf("LookupLog(VOSCPU/CPU_USAGE_HIGH) = (%+v, %v)", cpuLog, ok)
	}
	if _, ok := catalog.LookupLog("RUMNG", "RU_INTF_ERR"); !ok {
		t.Fatal("LookupLog(RUMNG/RU_INTF_ERR) not found")
	}
	if _, ok := catalog.LookupLog("RUUP", "RUFWMISMATCH"); !ok {
		t.Fatal("LookupLog(RUUP/RUFWMISMATCH) not found")
	}

	msgLog, ok := catalog.LookupLogFromMessage("2026-11-22 10:00:00+08:00 HUAWEI %%01VOSCPU/4/CPU_USAGE_HIGH(l)[1]:CPU usage exceeded threshold.")
	if !ok || msgLog.Mnemonic != "CPU_USAGE_HIGH" {
		t.Fatalf("LookupLogFromMessage = (%+v, %v)", msgLog, ok)
	}

	// AC/FIT AP 与 S1720 新增日志模块
	for _, tc := range []struct {
		mod  string
		mnem string
	}{
		{"WSRV", "STA_EVENT_ASSOCIATED"},
		{"AV", "VIRUS"},
		{"IPS", "DETECT"},
		{"WCWP", "DTLS_PSK_SET_FAIL"},
		{"ENVMON", "FAN_IS_INVALID"},
	} {
		entry, ok := catalog.LookupLog(tc.mod, tc.mnem)
		if !ok || entry.Meaning == "" {
			t.Fatalf("LookupLog(%s/%s) = (%+v, %v)", tc.mod, tc.mnem, entry, ok)
		}
	}
}

func TestHuaweiKnowledgeCatalog_LookupMIBAndContext(t *testing.T) {
	catalog, err := snmpmib.DefaultHuaweiKnowledgeCatalog()
	if err != nil {
		t.Fatalf("DefaultHuaweiKnowledgeCatalog() error = %v", err)
	}

	node, suffix, ok := catalog.LookupMIB(".1.3.6.1.4.1.2011.5.25.31.1.1.3.1.4.101")
	if !ok || node.Name != "hwEntityOpticalVendorSn" || suffix != "101" {
		t.Fatalf("LookupMIB(vendorSn.101) = (%+v, %q, %v)", node, suffix, ok)
	}

	res, ok := catalog.LookupByContext("", "", "", "OID: 1.3.6.1.4.1.2011.5.25.219.2.4.5 EventID=136203", "")
	if !ok || !res.Matched || res.Kind != "alarm" || res.Alarm == nil || res.Alarm.SubID != "136203" {
		t.Fatalf("LookupByContext(alarm message) = (%+v, %v)", res, ok)
	}

	resLog, ok := catalog.LookupByContext("", "", "", "%%01RUMNG/4/RU_INTF_ERR(l):Port error", "")
	if !ok || !resLog.Matched || resLog.Kind != "log" || resLog.Log == nil || resLog.Log.Module != "RUMNG" {
		t.Fatalf("LookupByContext(log message) = (%+v, %v)", resLog, ok)
	}

	resMIB, ok := catalog.LookupByContext("1.3.6.1.4.1.2011.5.25.31.1.1.2.1.13.1", "", "", "", "")
	if !ok || !resMIB.Matched || resMIB.Kind != "mib" || resMIB.MIB == nil || resMIB.MIB.Name != "hwEntityModel" || resMIB.InstanceSuffix != "1" {
		t.Fatalf("LookupByContext(mib) = (%+v, %v)", resMIB, ok)
	}

	// AC/FIT AP MIB 节点错列表头纠偏验证（Portal/WLAN 节点不被误判为 Trap 或写入状态词）
	portalIP, _, ok := catalog.LookupMIB("1.3.6.1.4.1.2011.5.4.1.35")
	if !ok || portalIP.Name != "hwPortalTunnelIp" || portalIP.Access != "read-write" || portalIP.DataType == "NOTIFICATION-TYPE" {
		t.Fatalf("LookupMIB(hwPortalTunnelIp) = (%+v, %v)", portalIP, ok)
	}
	portalPort, _, ok := catalog.LookupMIB("1.3.6.1.4.1.2011.5.4.1.9")
	if !ok || portalPort.Name != "hwWebAuthServerListeningPort" || portalPort.Access != "read-write" || portalPort.ImplSpec == "current" {
		t.Fatalf("LookupMIB(hwWebAuthServerListeningPort) = (%+v, %v)", portalPort, ok)
	}
	wlanAP, _, ok := catalog.LookupMIB("1.3.6.1.4.1.2011.6.139.13.1.1.1")
	if !ok || wlanAP.MIB != "HUAWEI-WLAN-AP-MIB" || wlanAP.Name != "hwApFaultTrap" {
		t.Fatalf("LookupMIB(hwApFaultTrap) = (%+v, %v)", wlanAP, ok)
	}
}

func TestHuaweiKnowledgeCatalog_VariantsDeepClone(t *testing.T) {
	catalog, err := snmpmib.DefaultHuaweiKnowledgeCatalog()
	if err != nil {
		t.Fatalf("DefaultHuaweiKnowledgeCatalog() error = %v", err)
	}

	entry, ok := catalog.LookupAlarm("1.3.6.1.4.1.2011.5.25.219.2.4.5", "136193")
	if !ok || len(entry.Variants) == 0 || len(entry.Variants[0].Causes) == 0 {
		t.Fatalf("expected hwOpticalInvalid variants with causes, got %+v (ok=%v)", entry, ok)
	}
	origCause := entry.Variants[0].Causes[0]
	entry.Variants[0].Causes[0] = "MUTATED_CAUSE"
	if len(entry.Variants[0].Procedures) > 0 {
		entry.Variants[0].Procedures[0] = "MUTATED_PROCEDURE"
	}
	if len(entry.Variants[0].Parameters) > 0 {
		entry.Variants[0].Parameters[0].Meaning = "MUTATED_PARAM"
	}

	fresh, ok := catalog.LookupAlarm("1.3.6.1.4.1.2011.5.25.219.2.4.5", "136193")
	if !ok || fresh.Variants[0].Causes[0] != origCause {
		t.Fatalf("cached variant slice was mutated: got %q, want %q", fresh.Variants[0].Causes[0], origCause)
	}
}
