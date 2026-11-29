package reports_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	_ "unsafe"

	"github.com/your-org/inspect-system/backend-go/internal/reports"
	_ "github.com/your-org/inspect-system/backend-go/internal/reports/pdfkit"
)

// 本文件锁定 PDF 报告端对四类结构化明细的解析与渲染。
//
// PDF 走 buildInspectionReportDataFromDB 直接查库路径（snake_case 列名），
// 与 handlers 的 buildCheckResults（camelCase）互相独立——改一处不会惠及另一处。
// 解析函数是这条链路上唯一可纯函数测试的环节，因此契约全部锁在这里；
// 渲染层因 CJK 子集嵌入抽不出文本，只能断言结构完整性。

//go:linkname parseInterfaceUtilizationDetails github.com/your-org/inspect-system/backend-go/internal/reports.parseInterfaceUtilizationDetails
func parseInterfaceUtilizationDetails(raw *string) *reports.InterfaceUtilizationReport

//go:linkname parseInterfaceRatioDetails github.com/your-org/inspect-system/backend-go/internal/reports.parseInterfaceRatioDetails
func parseInterfaceRatioDetails(raw *string) *reports.InterfaceRatioReport

//go:linkname parseOpticalPowerDetails github.com/your-org/inspect-system/backend-go/internal/reports.parseOpticalPowerDetails
func parseOpticalPowerDetails(raw *string) *reports.OpticalPowerReport

//go:linkname parseBGPPeersDetails github.com/your-org/inspect-system/backend-go/internal/reports.parseBGPPeersDetails
func parseBGPPeersDetails(raw *string) *reports.BGPPeersReport

//go:linkname parseComponentStatusDetails github.com/your-org/inspect-system/backend-go/internal/reports.parseComponentStatusDetails
func parseComponentStatusDetails(raw *string) *reports.ComponentStatusReport

//go:linkname parseLLDPNeighborsDetails github.com/your-org/inspect-system/backend-go/internal/reports.parseLLDPNeighborsDetails
func parseLLDPNeighborsDetails(raw *string) *reports.LLDPNeighborsReport

//go:linkname parsePoEDetails github.com/your-org/inspect-system/backend-go/internal/reports.parsePoEDetails
func parsePoEDetails(raw *string) *reports.PoEReport

//go:linkname parseFirmwareVersionDetails github.com/your-org/inspect-system/backend-go/internal/reports.parseFirmwareVersionDetails
func parseFirmwareVersionDetails(raw *string) *reports.FirmwareVersionReport

//go:linkname parseStackStatusDetails github.com/your-org/inspect-system/backend-go/internal/reports.parseStackStatusDetails
func parseStackStatusDetails(raw *string) *reports.StackStatusReport

//go:linkname parseInterfaceStatusDetailDetails github.com/your-org/inspect-system/backend-go/internal/reports.parseInterfaceStatusDetailDetails
func parseInterfaceStatusDetailDetails(raw *string) *reports.InterfaceStatusDetailReport

//go:linkname parseFlashUsageDetails github.com/your-org/inspect-system/backend-go/internal/reports.parseFlashUsageDetails
func parseFlashUsageDetails(raw *string) *reports.FlashUsageReport

//go:linkname resolveDevicePatchVersion github.com/your-org/inspect-system/backend-go/internal/reports.resolveDevicePatchVersion
func resolveDevicePatchVersion(device reports.InspectionDeviceData) string

//go:linkname writeInspectionPDF github.com/your-org/inspect-system/backend-go/internal/reports.writeInspectionPDF
func writeInspectionPDF(path string, data reports.InspectionReportData) error

//go:linkname bodyCellTextIndent github.com/your-org/inspect-system/backend-go/internal/reports/pdfkit.gridBodyCellTextIndent
func bodyCellTextIndent(accents [][3]int, rowIndex, colIndex int) float64

//go:linkname summarizeInterfaceSkippedForPDF github.com/your-org/inspect-system/backend-go/internal/reports.summarizeInterfaceSkippedForPDF
func summarizeInterfaceSkippedForPDF(hasEvaluatedTable bool, skipped []reports.InterfaceUtilizationSkippedReport) ([]reports.InterfaceUtilizationSkippedReport, string)

//go:linkname componentStatusPDFSummaryTitle github.com/your-org/inspect-system/backend-go/internal/reports.componentStatusPDFSummaryTitle
func componentStatusPDFSummaryTitle(checkItemName string, detail *reports.ComponentStatusReport) string

func rawJSON(s string) *string { return &s }

// ---------------------------------------------------------------------------
// 接口错包 / 丢弃率
// ---------------------------------------------------------------------------

const interfaceRatioPayload = `{
	"kind": "interface_errors",
	"total": 3, "evaluated": 2, "over_warning": 1, "over_critical": 1,
	"warning_threshold": 0.01, "critical_threshold": 0.1,
	"interfaces": [
		{"name": "GigabitEthernet0/0/1", "direction": "入", "percent": 1.2, "count": 1200, "packets": 98800},
		{"name": "GigabitEthernet0/0/2", "direction": "出", "percent": 0.0, "count": 0, "packets": 100000}
	],
	"skipped": [{"name": "Vlanif1", "reason": "设备未上报该计数器"}],
	"metric": "interface_errors",
	"threshold": {"warning": 0.01, "critical": 0.1, "unit": "%"}
}`

// TestParseInterfaceRatio_ReadsEntriesAndThresholds 错包明细须完整解析出逐接口行与生效阈值。
//
// 错包率的原始值（错包数与包数）必须一起带出：累计比率会被历史一次性故障长期
// 拉高，报告只给「1.2%」无法判断是持续劣化还是三年前的一次抖动。
func TestParseInterfaceRatio_ReadsEntriesAndThresholds(t *testing.T) {
	report := parseInterfaceRatioDetails(rawJSON(interfaceRatioPayload))
	if report == nil {
		t.Fatal("合法的 interface_errors 载荷应解析成功，实际返回 nil")
	}

	if report.Kind != "interface_errors" {
		t.Errorf("Kind = %q，want interface_errors", report.Kind)
	}
	if report.Total != 3 || report.Evaluated != 2 {
		t.Errorf("Total/Evaluated = %d/%d，want 3/2", report.Total, report.Evaluated)
	}
	if report.WarningThreshold != 0.01 || report.CriticalThreshold != 0.1 {
		t.Errorf("阈值 = %v/%v，want 0.01/0.1", report.WarningThreshold, report.CriticalThreshold)
	}

	if len(report.Interfaces) != 2 {
		t.Fatalf("接口行数 = %d，want 2", len(report.Interfaces))
	}
	first := report.Interfaces[0]
	if first.Name != "GigabitEthernet0/0/1" || first.Direction != "入" {
		t.Errorf("首行 = %q/%q，want GigabitEthernet0/0/1/入", first.Name, first.Direction)
	}
	if first.Count != 1200 || first.Packets != 98800 {
		t.Errorf("首行原始计数 = %d/%d，want 1200/98800", first.Count, first.Packets)
	}

	if len(report.Skipped) != 1 || report.Skipped[0].Reason == "" {
		t.Errorf("未评估接口应带原因，实际 %v", report.Skipped)
	}
}

// TestParseInterfaceRatio_AcceptsDiscardsKind 丢弃率与错包率共用载荷结构。
func TestParseInterfaceRatio_AcceptsDiscardsKind(t *testing.T) {
	payload := strings.Replace(interfaceRatioPayload, "interface_errors", "interface_discards", -1)
	if report := parseInterfaceRatioDetails(rawJSON(payload)); report == nil {
		t.Fatal("interface_discards 应复用同一解析器，实际返回 nil")
	}
}

// TestParseInterfaceRatio_AcceptsBroadcastKind 广播/非单播率共用同一载荷结构。
func TestParseInterfaceRatio_AcceptsBroadcastKind(t *testing.T) {
	payload := strings.Replace(interfaceRatioPayload, "interface_errors", "interface_broadcast", -1)
	report := parseInterfaceRatioDetails(rawJSON(payload))
	if report == nil {
		t.Fatal("interface_broadcast 应复用同一解析器，实际返回 nil")
	}
	if report.Kind != "interface_broadcast" {
		t.Fatalf("Kind = %q, want interface_broadcast", report.Kind)
	}
	if len(report.Interfaces) != 2 {
		t.Fatalf("Interfaces count = %d, want 2", len(report.Interfaces))
	}
}

// TestParseInterfaceRatio_RejectsOtherKinds 不得把别的 kind 误认成错包明细。
//
// 五种载荷共用 details 列，kind 是唯一的区分依据。解析器若不校验 kind，
// 接口利用率的载荷会被当成错包渲染出一张字段全空的表。
func TestParseInterfaceRatio_RejectsOtherKinds(t *testing.T) {
	payload := strings.Replace(interfaceRatioPayload, "interface_errors", "interface_utilization", -1)
	if report := parseInterfaceRatioDetails(rawJSON(payload)); report != nil {
		t.Errorf("interface_utilization 不应被当成错包明细，实际解析出 %v", report)
	}
}

// ---------------------------------------------------------------------------
// 光模块
// ---------------------------------------------------------------------------

const opticalPowerPayload = `{
	"kind": "optical_power",
	"total": 2, "evaluated": 1, "over_warning": 1, "over_critical": 0,
	"warning_threshold": -25, "critical_threshold": -30,
	"modules": [
		{"index": "GigabitEthernet0/0/1", "verdict": "warning",
		 "rx_power": -26.4, "rx_power_unit": "dBm",
		 "tx_power": -3.1, "tx_power_unit": "dBm",
		 "voltage": 3.3, "voltage_unit": "V",
		 "bias_current": 20.5, "bias_current_unit": "mA"}
	],
	"skipped": [{"name": "GigabitEthernet0/0/2", "reason": "设备未上报收光功率"}],
	"metric": "optical_power",
	"threshold": {"warning": -25, "critical": -30, "unit": "dBm"}
}`

// TestParseOpticalPower_ReadsDiagnosticsAndUnits 光模块明细须带诊断量及各自单位。
func TestParseOpticalPower_ReadsDiagnosticsAndUnits(t *testing.T) {
	report := parseOpticalPowerDetails(rawJSON(opticalPowerPayload))
	if report == nil {
		t.Fatal("合法的 optical_power 载荷应解析成功，实际返回 nil")
	}
	if len(report.Modules) != 1 {
		t.Fatalf("模块行数 = %d，want 1", len(report.Modules))
	}

	module := report.Modules[0]
	if module.Verdict != "warning" {
		t.Errorf("Verdict = %q，want warning", module.Verdict)
	}
	if module.RxPower != -26.4 || module.RxPowerUnit != "dBm" {
		t.Errorf("收光 = %v%s，want -26.4dBm", module.RxPower, module.RxPowerUnit)
	}
	if module.TxPower == nil || *module.TxPower != -3.1 {
		t.Errorf("发光 = %v，want -3.1", module.TxPower)
	}
	if module.Voltage == nil || *module.Voltage != 3.3 {
		t.Errorf("电压 = %v，want 3.3", module.Voltage)
	}
	if module.BiasCurrent == nil || *module.BiasCurrent != 20.5 {
		t.Errorf("偏置电流 = %v，want 20.5", module.BiasCurrent)
	}
	if module.BiasCurrentUnit != "mA" {
		t.Errorf("偏置电流单位 = %q，want mA", module.BiasCurrentUnit)
	}
	if len(report.Skipped) != 1 {
		t.Errorf("未评估模块应保留，实际 %v", report.Skipped)
	}
}

// TestParseOpticalPower_TolerantToMissingDiagnostics 缺诊断量的模块不应让整份载荷作废。
//
// 厂商对 DDM 的支持参差不齐：多数只给收光，电压与偏置电流常常缺失。
// 若因缺字段返回 nil，最有价值的收光清单会一并丢失。
func TestParseOpticalPower_TolerantToMissingDiagnostics(t *testing.T) {
	payload := `{"kind":"optical_power","total":1,"evaluated":1,
		"modules":[{"index":"1","verdict":"pass","rx_power":-12.5,"rx_power_unit":"dBm"}]}`

	report := parseOpticalPowerDetails(rawJSON(payload))
	if report == nil {
		t.Fatal("缺诊断量不应让载荷作废，实际返回 nil")
	}
	if len(report.Modules) != 1 {
		t.Fatalf("模块行数 = %d，want 1", len(report.Modules))
	}
	if report.Modules[0].TxPower != nil || report.Modules[0].Voltage != nil {
		t.Error("未上报的诊断量应保持 nil，供渲染层显示为「-」而非 0")
	}
}

// ---------------------------------------------------------------------------
// BGP 邻居
// ---------------------------------------------------------------------------

const bgpPeersPayload = `{
	"kind": "bgp_peers",
	"total": 3, "established": 2, "down": 1, "flapping": 1,
	"flapping_threshold_seconds": 3600,
	"peers": [
		{"index": "10.0.0.3", "verdict": "fail", "state": 2, "state_label": "connect",
		 "last_error": "hold timer expired"},
		{"index": "10.0.0.2", "verdict": "warning", "state": 6, "state_label": "established",
		 "established_seconds": 120},
		{"index": "10.0.0.1", "verdict": "pass", "state": 6, "established_seconds": 864000}
	]
}`

// TestParseBGPPeers_ReadsPeersAndThreshold BGP 明细须解析出逐邻居行与震荡判定线。
func TestParseBGPPeers_ReadsPeersAndThreshold(t *testing.T) {
	report := parseBGPPeersDetails(rawJSON(bgpPeersPayload))
	if report == nil {
		t.Fatal("合法的 bgp_peers 载荷应解析成功，实际返回 nil")
	}
	if report.Total != 3 || report.Established != 2 || report.Down != 1 || report.Flapping != 1 {
		t.Errorf("计数 = %d/%d/%d/%d，want 3/2/1/1",
			report.Total, report.Established, report.Down, report.Flapping)
	}
	if report.FlappingThresholdSeconds != 3600 {
		t.Errorf("震荡判定线 = %d，want 3600", report.FlappingThresholdSeconds)
	}

	if len(report.Peers) != 3 {
		t.Fatalf("邻居行数 = %d，want 3", len(report.Peers))
	}
	first := report.Peers[0]
	if first.Index != "10.0.0.3" || first.Verdict != "fail" {
		t.Errorf("首行 = %q/%q，want 10.0.0.3/fail", first.Index, first.Verdict)
	}
	if first.LastError != "hold timer expired" {
		t.Errorf("LastError = %q，want hold timer expired", first.LastError)
	}
	if first.StateLabel != "connect" {
		t.Errorf("StateLabel = %q，want connect", first.StateLabel)
	}
	if report.Peers[1].EstablishedSeconds == nil || *report.Peers[1].EstablishedSeconds != 120 {
		t.Errorf("震荡邻居建立时长 = %v，want 120", report.Peers[1].EstablishedSeconds)
	}
}

// ---------------------------------------------------------------------------
// 部件状态
// ---------------------------------------------------------------------------

const componentStatusPayload = `{
	"kind": "component_status",
	"component_kind": "fan", "label": "风扇",
	"total": 3, "normal": 1, "abnormal": 1, "unknown": 1,
	"normal_states": [1], "abnormal_states": [2],
	"components": [
		{"index": "2", "kind": "fan", "verdict": "fail", "state": 2},
		{"index": "3", "kind": "fan", "verdict": "skip", "state": 77},
		{"index": "1", "kind": "fan", "verdict": "pass", "state": 1}
	]
}`

// TestParseComponentStatus_ReadsComponentsAndCriteria 部件明细须带原始状态码与判定依据。
//
// 回显 normal_states / abnormal_states 是本类明细的核心：状态码语义因厂商而异，
// 报告只给「码 77，未知」运维无从下手，连同「本次按正常={1}、异常={2} 判的」
// 一起给出，才能据此校准模板配置。
func TestParseComponentStatus_ReadsComponentsAndCriteria(t *testing.T) {
	report := parseComponentStatusDetails(rawJSON(componentStatusPayload))
	if report == nil {
		t.Fatal("合法的 component_status 载荷应解析成功，实际返回 nil")
	}
	if report.ComponentKind != "fan" || report.Label != "风扇" {
		t.Errorf("部件类别 = %q/%q，want fan/风扇", report.ComponentKind, report.Label)
	}
	if report.Total != 3 || report.Normal != 1 || report.Abnormal != 1 || report.Unknown != 1 {
		t.Errorf("计数 = %d/%d/%d/%d，want 3/1/1/1",
			report.Total, report.Normal, report.Abnormal, report.Unknown)
	}

	if len(report.NormalStates) != 1 || report.NormalStates[0] != 1 {
		t.Errorf("NormalStates = %v，want [1]", report.NormalStates)
	}
	if len(report.AbnormalStates) != 1 || report.AbnormalStates[0] != 2 {
		t.Errorf("AbnormalStates = %v，want [2]", report.AbnormalStates)
	}

	if len(report.Components) != 3 {
		t.Fatalf("部件行数 = %d，want 3", len(report.Components))
	}
	unknown := report.Components[1]
	if unknown.Verdict != "skip" {
		t.Errorf("未知码行判定 = %q，want skip", unknown.Verdict)
	}
	if unknown.State == nil || *unknown.State != 77 {
		t.Errorf("未知码行须保留原始码，实际 %v", unknown.State)
	}
}

// ---------------------------------------------------------------------------
// LLDP 邻居与 PoE 结构化明细
// ---------------------------------------------------------------------------

const lldpNeighborsPayload = `{
	"kind": "lldp_neighbors",
	"status": "normal",
	"total": 2,
	"neighbors": [
		{
			"local_port": "GigabitEthernet0/0/1",
			"remote_sys_name": "Switch-Core-01",
			"remote_port": "GigabitEthernet1/0/24",
			"remote_mgmt_ip": "192.168.1.1",
			"remote_chassis_id": "00-11-22-33-44-55"
		},
		{
			"local_port": "GigabitEthernet0/0/2",
			"remote_sys_name": "AP-Floor-2",
			"remote_port": "eth0",
			"remote_mgmt_ip": "192.168.1.50",
			"remote_chassis_id": "00-aa-bb-cc-dd-ee"
		}
	]
}`

func TestParseLLDPNeighborsDetails_ReadsTopologyEntries(t *testing.T) {
	report := parseLLDPNeighborsDetails(rawJSON(lldpNeighborsPayload))
	if report == nil {
		t.Fatal("合法的 lldp_neighbors 载荷应解析成功，实际返回 nil")
	}
	if report.Kind != "lldp_neighbors" || report.Status != "normal" || report.Total != 2 {
		t.Fatalf("LLDPReport metadata mismatch: %+v", report)
	}
	if len(report.Neighbors) != 2 {
		t.Fatalf("Neighbors count = %d, want 2", len(report.Neighbors))
	}
	first := report.Neighbors[0]
	if first.LocalPort != "GigabitEthernet0/0/1" || first.RemoteSysName != "Switch-Core-01" {
		t.Errorf("first neighbor mismatch: %+v", first)
	}
}

func TestParseLLDPNeighborsDetails_RejectsInvalidKind(t *testing.T) {
	payload := `{"kind": "other", "total": 0}`
	if report := parseLLDPNeighborsDetails(rawJSON(payload)); report != nil {
		t.Errorf("非 lldp_neighbors kind 应返回 nil，实际返回 %+v", report)
	}
}

const poePayload = `{
	"kind": "poe",
	"total_ports": 2,
	"total_consuming_power": 45.5,
	"remaining_power": 324.5,
	"remaining_unit": "W",
	"warning_threshold": 300.0,
	"critical_threshold": 350.0,
	"ports": [
		{"index": "1", "consuming_power": 15.4, "peak_power": 18.0, "unit": "W"},
		{"index": "2", "consuming_power": 30.1, "peak_power": 30.1, "unit": "W"}
	]
}`

func TestParsePoEDetails_ReadsPowerAndThreshold(t *testing.T) {
	report := parsePoEDetails(rawJSON(poePayload))
	if report == nil {
		t.Fatal("合法的 poe 载荷应解析成功，实际返回 nil")
	}
	if report.Kind != "poe" || report.TotalPorts != 2 || report.TotalConsumingPower != 45.5 {
		t.Fatalf("PoE metadata mismatch: %+v", report)
	}
	if report.RemainingPower == nil || *report.RemainingPower != 324.5 {
		t.Fatalf("PoE remaining power mismatch: %v", report.RemainingPower)
	}
	if len(report.Ports) != 2 {
		t.Fatalf("Ports count = %d, want 2", len(report.Ports))
	}
	if report.Ports[0].Index != "1" || report.Ports[0].ConsumingPower == nil || *report.Ports[0].ConsumingPower != 15.4 {
		t.Errorf("first port mismatch: %+v", report.Ports[0])
	}
}

func TestParsePoEDetails_RejectsInvalidKind(t *testing.T) {
	payload := `{"kind": "other", "total_ports": 0}`
	if report := parsePoEDetails(rawJSON(payload)); report != nil {
		t.Errorf("非 poe kind 应返回 nil，实际返回 %+v", report)
	}
}

const stackStatusPayload = `{
	"kind": "stack_status",
	"enabled": true,
	"standalone": false,
	"topology": "ring",
	"member_count": 2,
	"port_up_count": 3,
	"port_down_count": 1,
	"members": [
		{"id": "1", "role": "master", "priority": 200, "mac": "00-11-22-33-44-01", "verdict": "pass"},
		{"id": "2", "role": "standby", "priority": 150, "mac": "00-11-22-33-44-02", "verdict": "pass"}
	],
	"ports": [
		{"name": "Stack-Port1/1", "status": "up", "verdict": "pass"},
		{"name": "Stack-Port2/2", "status": "down", "verdict": "fail"}
	]
}`

const interfaceStatusDetailPayload = `{
	"kind": "interface_status_detail",
	"sub_kind": "duplex",
	"total_evaluated": 24,
	"abnormal_count": 1,
	"entries": [
		{
			"name": "GigabitEthernet0/0/12",
			"alias": "To-Floor-AP-01",
			"speed_mbps": 1000,
			"status_label": "up",
			"duplex_label": "half-duplex",
			"verdict": "warning",
			"reason": "高速口协商为半双工"
		}
	]
}`

const flashUsagePayload = `{
	"kind": "flash_usage",
	"total": 3,
	"evaluated": 2,
	"over_warning": 1,
	"over_critical": 0,
	"warning_threshold": 80,
	"critical_threshold": 90,
	"partitions": [
		{"name": "flash:/", "total_bytes": 1073741824, "used_bytes": 891289600, "free_bytes": 182452224, "percent": 83.0, "verdict": "warning"},
		{"name": "slot2#flash:/", "total_bytes": 1073741824, "used_bytes": 214748364, "free_bytes": 858993459, "percent": 20.0, "verdict": "pass"}
	],
	"skipped": [{"name": "usb0:/", "reason": "未插拔或容量为 0"}],
	"metric": "flash_usage",
	"threshold": {"warning": 80, "critical": 90, "unit": "%"}
}`

func TestParseSwitchExtendedDetails_StackInterfaceFlash(t *testing.T) {
	t.Run("stack_status", func(t *testing.T) {
		var result reports.InspectionCheckResult
		parseCheckResultDetails(rawJSON(stackStatusPayload), &result)
		if result.StackStatus == nil {
			t.Fatal("stack_status 应分派到 StackStatus")
		}
		if result.StackStatus.Topology != "ring" || len(result.StackStatus.Members) != 2 || len(result.StackStatus.Ports) != 2 {
			t.Fatalf("StackStatus 解析不完整: %+v", result.StackStatus)
		}
	})

	t.Run("interface_status_detail", func(t *testing.T) {
		var result reports.InspectionCheckResult
		parseCheckResultDetails(rawJSON(interfaceStatusDetailPayload), &result)
		if result.InterfaceStatusDetail == nil {
			t.Fatal("interface_status_detail 应分派到 InterfaceStatusDetail")
		}
		if result.InterfaceStatusDetail.SubKind != "duplex" || len(result.InterfaceStatusDetail.Entries) != 1 {
			t.Fatalf("InterfaceStatusDetail 解析不完整: %+v", result.InterfaceStatusDetail)
		}
		if result.InterfaceStatusDetail.Entries[0].Alias != "To-Floor-AP-01" {
			t.Errorf("Alias = %q, want To-Floor-AP-01", result.InterfaceStatusDetail.Entries[0].Alias)
		}
	})

	t.Run("flash_usage", func(t *testing.T) {
		var result reports.InspectionCheckResult
		parseCheckResultDetails(rawJSON(flashUsagePayload), &result)
		if result.FlashUsage == nil {
			t.Fatal("flash_usage 应分派到 FlashUsage")
		}
		if result.Threshold == nil || result.Threshold.Metric != "flash_usage" {
			t.Errorf("FlashUsage 应同步带出 threshold: %+v", result.Threshold)
		}
		if len(result.FlashUsage.Partitions) != 2 || len(result.FlashUsage.Skipped) != 1 {
			t.Fatalf("FlashUsage 分区/跳过数不符: %+v", result.FlashUsage)
		}
	})

	t.Run("enhanced_existing_detail_fields", func(t *testing.T) {
		rawOpt := `{"kind":"optical_power","total":1,"evaluated":1,"modules":[{"index":"101","name":"XGigabitEthernet0/0/1","vendor_sn":"SN123456","verdict":"warning","rx_power":-26.0,"rx_power_unit":"dBm","temperature":78.5,"temperature_unit":"C","verdict_reason":"模块温度偏高"}]}`
		opt := parseOpticalPowerDetails(rawJSON(rawOpt))
		if opt == nil || len(opt.Modules) != 1 {
			t.Fatalf("optical_power 解析失败: %+v", opt)
		}
		if opt.Modules[0].Name != "XGigabitEthernet0/0/1" || opt.Modules[0].VendorSN != "SN123456" || opt.Modules[0].Temperature == nil || *opt.Modules[0].Temperature != 78.5 {
			t.Errorf("光模块增强字段缺失: %+v", opt.Modules[0])
		}

		rawComp := `{"kind":"component_status","component_kind":"board","label":"单板","total":1,"normal":0,"abnormal":1,"components":[{"index":"1","name":"LPU-Slot1","kind":"board","verdict":"fail","state":3,"status_label":"故障灯告警"}]}`
		comp := parseComponentStatusDetails(rawJSON(rawComp))
		if comp == nil || len(comp.Components) != 1 || comp.Components[0].Name != "LPU-Slot1" || comp.Components[0].StatusLabel != "故障灯告警" {
			t.Errorf("单板增强字段缺失: %+v", comp)
		}
	})
}

// ---------------------------------------------------------------------------
// 脏数据容错
// ---------------------------------------------------------------------------

// TestParseCheckDetails_TolerantToBadInput 空值、非 JSON、错误 kind 一律返回 nil。
//
// 报告的底线是「一条脏数据不中断出报」：解析失败就退回只渲染摘要行。
// 历史上 details 列存过手工写入的自由文本，解析器必须扛得住。
func TestParseCheckDetails_TolerantToBadInput(t *testing.T) {
	bad := []struct {
		name string
		raw  *string
	}{
		{"nil", nil},
		{"空串", rawJSON("")},
		{"空白", rawJSON("   ")},
		{"非 JSON", rawJSON("检查通过")},
		{"JSON 数组", rawJSON(`[1,2,3]`)},
		{"缺 kind", rawJSON(`{"total":3}`)},
		{"kind 不匹配", rawJSON(`{"kind":"threshold","threshold":{"warning":1}}`)},
	}

	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseInterfaceRatioDetails(tc.raw); got != nil {
				t.Errorf("parseInterfaceRatioDetails 应返回 nil，实际 %v", got)
			}
			if got := parseOpticalPowerDetails(tc.raw); got != nil {
				t.Errorf("parseOpticalPowerDetails 应返回 nil，实际 %v", got)
			}
			if got := parseBGPPeersDetails(tc.raw); got != nil {
				t.Errorf("parseBGPPeersDetails 应返回 nil，实际 %v", got)
			}
			if got := parseComponentStatusDetails(tc.raw); got != nil {
				t.Errorf("parseComponentStatusDetails 应返回 nil，实际 %v", got)
			}
			if got := parseLLDPNeighborsDetails(tc.raw); got != nil {
				t.Errorf("parseLLDPNeighborsDetails 应返回 nil，实际 %v", got)
			}
			if got := parsePoEDetails(tc.raw); got != nil {
				t.Errorf("parsePoEDetails 应返回 nil，实际 %v", got)
			}
			if got := parseStackStatusDetails(tc.raw); got != nil {
				t.Errorf("parseStackStatusDetails 应返回 nil，实际 %v", got)
			}
			if got := parseInterfaceStatusDetailDetails(tc.raw); got != nil {
				t.Errorf("parseInterfaceStatusDetailDetails 应返回 nil，实际 %v", got)
			}
			if got := parseFlashUsageDetails(tc.raw); got != nil {
				t.Errorf("parseFlashUsageDetails 应返回 nil，实际 %v", got)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// 渲染
// ---------------------------------------------------------------------------

// inspectionDataWithDetailTables 构造一台设备跑完多类明细型检查项的报告数据。
func inspectionDataWithDetailTables() reports.InspectionReportData {
	return reports.InspectionReportData{
		InspectionName: "核心区例行巡检",
		InspectionID:   "INSP-90",
		Devices: []reports.InspectionDeviceData{
			{
				DeviceName: "核心交换机-01",
				IPAddress:  "192.168.20.1",
				DeviceType: "switch",
				CheckResults: []reports.InspectionCheckResult{
					{
						CheckItemName: "接口错包率", CheckItemType: "snmp", Status: "fail",
						InterfaceRatio: parseInterfaceRatioDetails(rawJSON(interfaceRatioPayload)),
					},
					{
						CheckItemName: "光模块光功率", CheckItemType: "snmp", Status: "warning",
						OpticalPower: parseOpticalPowerDetails(rawJSON(opticalPowerPayload)),
					},
					{
						CheckItemName: "BGP 邻居状态", CheckItemType: "snmp", Status: "fail",
						BGPPeers: parseBGPPeersDetails(rawJSON(bgpPeersPayload)),
					},
					{
						CheckItemName: "风扇状态", CheckItemType: "snmp", Status: "fail",
						ComponentStatus: parseComponentStatusDetails(rawJSON(componentStatusPayload)),
					},
					{
						CheckItemName: "LLDP 邻居", CheckItemType: "snmp", Status: "pass",
						LLDPNeighbors: parseLLDPNeighborsDetails(rawJSON(lldpNeighborsPayload)),
					},
					{
						CheckItemName: "PoE 供电状态", CheckItemType: "snmp", Status: "pass",
						PoE: parsePoEDetails(rawJSON(poePayload)),
					},
					{
						CheckItemName: "堆叠与集群状态", CheckItemType: "snmp", Category: "health", Status: "fail",
						StackStatus: parseStackStatusDetails(rawJSON(stackStatusPayload)),
					},
					{
						CheckItemName: "接口双工模式", CheckItemType: "snmp", Category: "performance", Status: "warning",
						InterfaceStatusDetail: parseInterfaceStatusDetailDetails(rawJSON(interfaceStatusDetailPayload)),
					},
					{
						CheckItemName: "Flash 存储使用率", CheckItemType: "snmp", Category: "health", Status: "warning",
						FlashUsage: parseFlashUsageDetails(rawJSON(flashUsagePayload)),
					},
				},
			},
		},
	}
}

// TestInspectionPDF_RendersDetailTables 明细必须实际渲染进 PDF。
//
// CJK 走子集嵌入，pdftotext 抽不出字符，无法断言文案。这里用「带明细的 PDF
// 显著大于不带明细的同构 PDF」来证明表格确实画出去了——若渲染函数被漏调，
// 两者体积会几乎一致。
func TestInspectionPDF_RendersDetailTables(t *testing.T) {
	withDetails := inspectionDataWithDetailTables()

	bare := inspectionDataWithDetailTables()
	for i := range bare.Devices[0].CheckResults {
		bare.Devices[0].CheckResults[i].InterfaceRatio = nil
		bare.Devices[0].CheckResults[i].OpticalPower = nil
		bare.Devices[0].CheckResults[i].BGPPeers = nil
		bare.Devices[0].CheckResults[i].ComponentStatus = nil
		bare.Devices[0].CheckResults[i].LLDPNeighbors = nil
		bare.Devices[0].CheckResults[i].PoE = nil
		bare.Devices[0].CheckResults[i].StackStatus = nil
		bare.Devices[0].CheckResults[i].InterfaceStatusDetail = nil
		bare.Devices[0].CheckResults[i].FlashUsage = nil
	}

	fullSize := renderInspectionPDFSize(t, withDetails, "with-details.pdf")
	bareSize := renderInspectionPDFSize(t, bare, "bare.pdf")

	if fullSize <= bareSize {
		t.Fatalf("带明细 PDF = %d 字节，不带明细 = %d 字节；明细表未被渲染", fullSize, bareSize)
	}
}

func TestReconcileInspectionSummary_PopulatesCategoryStats(t *testing.T) {
	data := inspectionDataWithDetailTables()
	reconcileInspectionSummary(&data)
	if len(data.CategoryStats) == 0 {
		t.Fatal("reconcileInspectionSummary 应填充 CategoryStats")
	}
	foundHealth := false
	for _, stat := range data.CategoryStats {
		if stat.Category == "硬件与系统健康" {
			foundHealth = true
			if stat.Total == 0 {
				t.Errorf("硬件与系统健康 Total 不应为 0")
			}
		}
	}
	if !foundHealth {
		t.Errorf("CategoryStats 缺少「硬件与系统健康」: %+v", data.CategoryStats)
	}
}

func renderInspectionPDFSize(t *testing.T, data reports.InspectionReportData, name string) int64 {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := writeInspectionPDF(path, data); err != nil {
		if strings.Contains(err.Error(), "未找到可用的PDF中文字体") {
			t.Skipf("当前环境缺少 PDF 中文字体，跳过渲染断言: %v", err)
		}
		t.Fatalf("writeInspectionPDF(%q) error = %v", name, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(%q) error = %v", path, err)
	}
	return info.Size()
}

// ---------------------------------------------------------------------------
// 行强调条与首列文本的位置冲突
// ---------------------------------------------------------------------------

// TestBodyCellTextIndent_AvoidsAccentBar 有强调条的行，首列文本必须让开条宽。
//
// 端到端验证时发现的真实缺陷：强调条是一条 1.5mm 宽的实心矩形，为了压住单元格
// 左边框而在最后绘制。首列文本只有 gofpdf 默认约 1mm 的内边距，于是被压在条下。
// 中文首字因字形左边距较大恰好躲开，所以这个缺陷一直没暴露——直到部件编号
// 「0.3」、邻居 IP「10.0.0.3」这类以数字起头的标识列出现，首字被裁掉半个。
func TestBodyCellTextIndent_AvoidsAccentBar(t *testing.T) {
	accents := [][3]int{{220, 38, 38}}

	if got := bodyCellTextIndent(accents, 0, 0); got < 1.5 {
		t.Errorf("有强调条的行首列缩进 = %v，应不小于条宽 1.5mm", got)
	}
}

// TestBodyCellTextIndent_OnlyFirstColumn 非首列不缩进，强调条只在最左侧。
func TestBodyCellTextIndent_OnlyFirstColumn(t *testing.T) {
	accents := [][3]int{{220, 38, 38}}

	if got := bodyCellTextIndent(accents, 0, 1); got != 0 {
		t.Errorf("非首列不应缩进，实际 %v", got)
	}
}

// TestBodyCellTextIndent_NoAccentNoIndent 无强调条的行保持原有排版。
//
// 绝大多数表格没有强调条，无端多缩进 1.5mm 会让列宽计算与既有报告不一致。
func TestBodyCellTextIndent_NoAccentNoIndent(t *testing.T) {
	cases := map[string][][3]int{
		"无强调条列表": nil,
		"该行为零值":  {{0, 0, 0}},
		"行索引越界":  {},
	}

	for name, accents := range cases {
		t.Run(name, func(t *testing.T) {
			if got := bodyCellTextIndent(accents, 0, 0); got != 0 {
				t.Errorf("无强调条时不应缩进，实际 %v", got)
			}
		})
	}
}

// TestParseInterfaceDetails_FiltersIgnoredLogicalPorts 验证利用率与错包明细解析时自动剔除
// NULL0、Console9/0/0、InLoopBack0 并扣减 Total，同时保留 Vlanif1 与 Eth-Trunk1。
func TestParseInterfaceDetails_FiltersIgnoredLogicalPorts(t *testing.T) {
	t.Run("interface_utilization", func(t *testing.T) {
		raw := `{
			"kind": "interface_utilization",
			"total": 5, "evaluated": 3,
			"warning_threshold": 70, "critical_threshold": 90,
			"interfaces": [
				{"name": "Vlanif1", "direction": "入", "percent": 50.0, "speed_mbps": 1000},
				{"name": "Eth-Trunk1", "direction": "出", "percent": 60.0, "speed_mbps": 1000},
				{"name": "Console9/0/0", "direction": "入", "percent": 10.0, "speed_mbps": 100}
			],
			"skipped": [
				{"name": "NULL0", "reason": "无接口容量"},
				{"name": "InLoopBack0", "reason": "无接口容量"}
			]
		}`
		report := parseInterfaceUtilizationDetails(rawJSON(raw))
		if report == nil {
			t.Fatal("parseInterfaceUtilizationDetails 返回 nil")
		}
		if report.Total != 2 {
			t.Errorf("Total = %d, want 2 (原本5减去3个非业务口)", report.Total)
		}
		if report.Evaluated != 2 {
			t.Errorf("Evaluated = %d, want 2 (原本3减去1个在 interfaces 中的 Console9/0/0)", report.Evaluated)
		}
		if len(report.Interfaces) != 2 {
			t.Fatalf("len(Interfaces) = %d, want 2", len(report.Interfaces))
		}
		for _, iface := range report.Interfaces {
			if iface.Name != "Vlanif1" && iface.Name != "Eth-Trunk1" {
				t.Errorf("不期望的接口: %q", iface.Name)
			}
		}
		if len(report.Skipped) != 0 {
			t.Errorf("len(Skipped) = %d, want 0", len(report.Skipped))
		}
	})

	t.Run("interface_ratio", func(t *testing.T) {
		raw := `{
			"kind": "interface_errors",
			"total": 5, "evaluated": 3,
			"warning_threshold": 0.01, "critical_threshold": 0.1,
			"interfaces": [
				{"name": "Vlanif1", "direction": "入", "percent": 0.0, "count": 0, "packets": 1000},
				{"name": "Eth-Trunk1", "direction": "出", "percent": 0.0, "count": 0, "packets": 1000},
				{"name": "Console9/0/0", "direction": "入", "percent": 0.0, "count": 0, "packets": 1000}
			],
			"skipped": [
				{"name": "NULL0", "reason": "未上报"},
				{"name": "InLoopBack0", "reason": "未上报"}
			]
		}`
		report := parseInterfaceRatioDetails(rawJSON(raw))
		if report == nil {
			t.Fatal("parseInterfaceRatioDetails 返回 nil")
		}
		if report.Total != 2 {
			t.Errorf("Total = %d, want 2", report.Total)
		}
		if report.Evaluated != 2 {
			t.Errorf("Evaluated = %d, want 2", report.Evaluated)
		}
		if len(report.Interfaces) != 2 {
			t.Fatalf("len(Interfaces) = %d, want 2", len(report.Interfaces))
		}
		for _, iface := range report.Interfaces {
			if iface.Name != "Vlanif1" && iface.Name != "Eth-Trunk1" {
				t.Errorf("不期望的接口: %q", iface.Name)
			}
		}
		if len(report.Skipped) != 0 {
			t.Errorf("len(Skipped) = %d, want 0", len(report.Skipped))
		}
	})
}

func TestParseFirmwareVersionDetailsAndResolveDevicePatchVersion(t *testing.T) {
	t.Run("解析有效固件版本明细 JSON", func(t *testing.T) {
		raw := `{"kind":"firmware_version","model":"S5700-28C-HI","firmware_version":"V200R019C00SPC500","patch_version":"SPC500"}`
		report := parseFirmwareVersionDetails(rawJSON(raw))
		if report == nil {
			t.Fatal("parseFirmwareVersionDetails 返回 nil")
		}
		if report.Kind != "firmware_version" {
			t.Errorf("Kind = %q, want firmware_version", report.Kind)
		}
		if report.Model != "S5700-28C-HI" {
			t.Errorf("Model = %q, want S5700-28C-HI", report.Model)
		}
		if report.FirmwareVersion != "V200R019C00SPC500" {
			t.Errorf("FirmwareVersion = %q, want V200R019C00SPC500", report.FirmwareVersion)
		}
		if report.PatchVersion != "SPC500" {
			t.Errorf("PatchVersion = %q, want SPC500", report.PatchVersion)
		}
	})

	t.Run("非法或空 JSON 返回 nil", func(t *testing.T) {
		if got := parseFirmwareVersionDetails(nil); got != nil {
			t.Errorf("nil raw 期望返回 nil，实际 %v", got)
		}
		empty := ""
		if got := parseFirmwareVersionDetails(&empty); got != nil {
			t.Errorf("empty raw 期望返回 nil，实际 %v", got)
		}
		mismatch := `{"kind":"cpu"}`
		if got := parseFirmwareVersionDetails(rawJSON(mismatch)); got != nil {
			t.Errorf("mismatched kind 期望返回 nil，实际 %v", got)
		}
	})

	t.Run("resolveDevicePatchVersion 优先级决议", func(t *testing.T) {
		// 1. 显式 PatchVersion 优先
		dev1 := reports.InspectionDeviceData{
			SoftwareVersion: "V200R019C00SPC500",
			PatchVersion:    "V200R019SPH020",
		}
		if got := resolveDevicePatchVersion(dev1); got != "V200R019SPH020" {
			t.Errorf("dev1: got %q, want V200R019SPH020", got)
		}

		// 2. 从 CheckResults 的 FirmwareVersion 中获取（真实热补丁保留，历史误存的 SPC500 忽略）
		dev2 := reports.InspectionDeviceData{
			SoftwareVersion: "V200R019C00SPC500",
			CheckResults: []reports.InspectionCheckResult{
				{
					FirmwareVersion: &reports.FirmwareVersionReport{
						Kind:         "firmware_version",
						PatchVersion: "V200R019SPH020",
					},
				},
			},
		}
		if got := resolveDevicePatchVersion(dev2); got != "V200R019SPH020" {
			t.Errorf("dev2: got %q, want V200R019SPH020", got)
		}

		dev2Stale := reports.InspectionDeviceData{
			SoftwareVersion: "V200R019C00SPC500",
			PatchVersion:    "SPC500",
			CheckResults: []reports.InspectionCheckResult{
				{
					FirmwareVersion: &reports.FirmwareVersionReport{
						Kind:         "firmware_version",
						PatchVersion: "SPC500",
					},
				},
			},
		}
		if got := resolveDevicePatchVersion(dev2Stale); got != "无" {
			t.Errorf("dev2Stale: got %q, want 无", got)
		}

		// 3. 已删除设备
		dev3 := reports.InspectionDeviceData{
			SoftwareVersion: "设备已删除",
		}
		if got := resolveDevicePatchVersion(dev3); got != "设备已删除" {
			t.Errorf("dev3: got %q, want 设备已删除", got)
		}

		// 4. 从 SoftwareVersion 中自动提取补丁版本
		dev4 := reports.InspectionDeviceData{
			SoftwareVersion: "Release 2612P08",
		}
		if got := resolveDevicePatchVersion(dev4); got != "P08" {
			t.Errorf("dev4: got %q, want P08", got)
		}

		// 5. 无补丁固件版本返回“无”
		dev5 := reports.InspectionDeviceData{
			SoftwareVersion: "V200R001C00",
		}
		if got := resolveDevicePatchVersion(dev5); got != "无" {
			t.Errorf("dev5: got %q, want 无", got)
		}

		// 6. 空软件版本返回空串
		dev6 := reports.InspectionDeviceData{
			SoftwareVersion: "",
		}
		if got := resolveDevicePatchVersion(dev6); got != "" {
			t.Errorf("dev6: got %q, want empty", got)
		}
	})
}

func makeSkippedInterfaces(count int, reason string) []reports.InterfaceUtilizationSkippedReport {
	out := make([]reports.InterfaceUtilizationSkippedReport, 0, count)
	for i := 1; i <= count; i++ {
		out = append(out, reports.InterfaceUtilizationSkippedReport{
			Name:   fmt.Sprintf("GigabitEthernet0/0/%d", i),
			Reason: reason,
		})
	}
	return out
}

func TestSummarizeInterfaceSkippedForPDF(t *testing.T) {
	t.Run("utilization mixed down and no-rate without evaluated table", func(t *testing.T) {
		skipped := append(makeSkippedInterfaces(25, "接口未 UP"), reports.InterfaceUtilizationSkippedReport{
			Name:   "GigabitEthernet0/0/26",
			Reason: "无速率样本（尚未形成差分基线）",
		})
		remaining, note := summarizeInterfaceSkippedForPDF(false, skipped)
		if len(remaining) != 0 {
			t.Fatalf("len(remaining) = %d, want 0", len(remaining))
		}
		want := "说明：共 26 个接口暂无有效评估数据（25 个接口未 UP、1 个接口尚未形成速率采样基线），故不展开逐接口明细。"
		if note != want {
			t.Fatalf("note = %q, want %q", note, want)
		}
	})

	t.Run("all down without evaluated table", func(t *testing.T) {
		remaining, note := summarizeInterfaceSkippedForPDF(false, makeSkippedInterfaces(26, "接口未 UP"))
		if len(remaining) != 0 {
			t.Fatalf("len(remaining) = %d, want 0", len(remaining))
		}
		want := "说明：全部 26 个接口均未 UP，无有效采集数据，故不展开逐接口明细。"
		if note != want {
			t.Fatalf("note = %q, want %q", note, want)
		}
	})

	t.Run("ratio no-packet with evaluated table", func(t *testing.T) {
		remaining, note := summarizeInterfaceSkippedForPDF(true, makeSkippedInterfaces(25, "无包计数样本，无法计算比率"))
		if len(remaining) != 0 {
			t.Fatalf("len(remaining) = %d, want 0", len(remaining))
		}
		want := "说明：另有 25 个接口未 UP 或无有效流量/包计数数据，未参与评估，故不在明细表中展示。"
		if note != want {
			t.Fatalf("note = %q, want %q", note, want)
		}
	})

	t.Run("broadcast low-packet with evaluated table", func(t *testing.T) {
		remaining, note := summarizeInterfaceSkippedForPDF(true, makeSkippedInterfaces(25, "样本包数不足 1000，不计风暴比率"))
		if len(remaining) != 0 {
			t.Fatalf("len(remaining) = %d, want 0", len(remaining))
		}
		want := "说明：另有 25 个接口未 UP 或有效包数样本不足（低于 1000 包），未参与评估，故不在明细表中展示。"
		if note != want {
			t.Fatalf("note = %q, want %q", note, want)
		}
	})

	t.Run("down ports with evaluated table", func(t *testing.T) {
		remaining, note := summarizeInterfaceSkippedForPDF(true, makeSkippedInterfaces(25, "接口未 UP"))
		if len(remaining) != 0 {
			t.Fatalf("len(remaining) = %d, want 0", len(remaining))
		}
		want := "说明：另有 25 个接口未 UP，无有效采集数据，故不在明细表中展示。"
		if note != want {
			t.Fatalf("note = %q, want %q", note, want)
		}
	})

	t.Run("preserves genuine MIB counter skip alongside omitted down ports", func(t *testing.T) {
		skipped := append(
			[]reports.InterfaceUtilizationSkippedReport{{Name: "Vlanif1", Reason: "设备未上报该计数器"}},
			makeSkippedInterfaces(10, "接口未 UP")...,
		)
		remaining, note := summarizeInterfaceSkippedForPDF(true, skipped)
		if len(remaining) != 1 || remaining[0].Name != "Vlanif1" {
			t.Fatalf("remaining = %+v, want [Vlanif1]", remaining)
		}
		want := "说明：另有 10 个接口未 UP，无有效采集数据，故不在明细表中展示。"
		if note != want {
			t.Fatalf("note = %q, want %q", note, want)
		}
	})

	t.Run("remaining table counts as table above when no evaluated interfaces", func(t *testing.T) {
		skipped := append(
			[]reports.InterfaceUtilizationSkippedReport{{Name: "Vlanif1", Reason: "设备未上报该计数器"}},
			makeSkippedInterfaces(10, "接口未 UP")...,
		)
		remaining, note := summarizeInterfaceSkippedForPDF(false, skipped)
		if len(remaining) != 1 || remaining[0].Name != "Vlanif1" {
			t.Fatalf("remaining = %+v, want [Vlanif1]", remaining)
		}
		if !strings.HasPrefix(note, "说明：另有 ") {
			t.Fatalf("note = %q, want prefix '说明：另有 '", note)
		}
	})
}

func TestInspectionPDF_OmitsDownAndNoDataInterfaceRows(t *testing.T) {
	skippedJSON := `{"kind":"interface_utilization","total":26,"evaluated":0,"warning_threshold":70,"critical_threshold":90,"interfaces":[],"skipped":[`
	for i := 1; i <= 25; i++ {
		skippedJSON += fmt.Sprintf(`{"name":"GigabitEthernet0/0/%d","reason":"接口未 UP"},`, i)
	}
	skippedJSON += `{"name":"GigabitEthernet0/0/26","reason":"无速率样本（尚未形成差分基线）"}]}`

	data := reports.InspectionReportData{
		InspectionName: "接口利用率精简测试",
		InspectionID:   "INSP-SKIP-1",
		Devices: []reports.InspectionDeviceData{
			{
				DeviceName: "接入交换机-01",
				IPAddress:  "10.0.0.1",
				DeviceType: "switch",
				CheckResults: []reports.InspectionCheckResult{
					{
						CheckItemName:        "接口利用率",
						CheckItemType:        "snmp",
						Status:               "skip",
						InterfaceUtilization: parseInterfaceUtilizationDetails(rawJSON(skippedJSON)),
					},
				},
			},
		},
	}

	size := renderInspectionPDFSize(t, data, "omitted-skipped.pdf")
	if size < 5*1024 {
		t.Fatalf("PDF size = %d bytes, expected valid PDF", size)
	}
}

func TestComponentStatus_WarningRendersAlertInPDFDetailHeader(t *testing.T) {
	warningPayload := `{
		"kind": "component_status",
		"component_kind": "power",
		"label": "电源",
		"total": 2,
		"normal": 1,
		"warning": 1,
		"abnormal": 0,
		"unknown": 0,
		"normal_states": [1],
		"abnormal_states": [2],
		"components": [
			{"index": "1", "name": "PWR1", "kind": "power", "verdict": "pass", "state": 1, "status_label": "正常供电"},
			{"index": "2", "name": "PWR2", "kind": "power", "verdict": "warning", "state": 3, "status_label": "休眠/备用"}
		]
	}`

	detail := parseComponentStatusDetails(rawJSON(warningPayload))
	if detail == nil {
		t.Fatal("parseComponentStatusDetails 返回 nil")
	}
	if detail.Warning != 1 {
		t.Fatalf("detail.Warning = %d, want 1", detail.Warning)
	}

	title := componentStatusPDFSummaryTitle("电源状态", detail)
	if !strings.Contains(title, "告警 1") {
		t.Fatalf("PDF 明细表头应包含「告警 1」，实际 %q", title)
	}

	noWarn := *detail
	noWarn.Warning = 0
	if plainTitle := componentStatusPDFSummaryTitle("电源状态", &noWarn); strings.Contains(plainTitle, "告警") {
		t.Fatalf("Warning=0 时表头不应包含「告警」，实际 %q", plainTitle)
	}

	data := reports.InspectionReportData{
		InspectionName: "电源冗余降级测试",
		InspectionID:   "INSP-PWR-WARN",
		Devices: []reports.InspectionDeviceData{
			{
				DeviceName: "汇聚交换机-01",
				IPAddress:  "10.0.0.2",
				DeviceType: "switch",
				CheckResults: []reports.InspectionCheckResult{
					{
						CheckItemName:   "电源状态",
						CheckItemType:   "snmp",
						Status:          "warning",
						ComponentStatus: detail,
					},
				},
			},
		},
	}
	size := renderInspectionPDFSize(t, data, "power-warning-details.pdf")
	if size < 5*1024 {
		t.Fatalf("PDF size = %d bytes, expected valid PDF", size)
	}
}
