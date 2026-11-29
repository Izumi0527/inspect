package reports

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/inspection"
)

type InspectionReportData struct {
	InspectionName    string
	InspectionID      string
	InspectionTime    string
	Status            string
	ExecutionDuration int
	SummaryStats      InspectionSummaryStats
	Devices           []InspectionDeviceData
	// TemplateName 本次采用的巡检模板名。跨模板聚合时为空——
	// 此时用 TemplateCount 说明「汇总自 N 种模板」，而不是随便挑一个来代表。
	TemplateName string
	// TemplateCount 本次数据涉及的不同模板数，0 表示模板信息不可得
	// （历史记录 template_id 为 NULL）。
	TemplateCount int
	// CoveredMetrics / UncoveredMetrics 由 summarizeTemplateCoverage 从模板
	// check_items 推导，两者同时为空表示覆盖范围不可得，渲染层须整段省略。
	CoveredMetrics     []string
	UncoveredMetrics   []string
	GeneratedBy        string
	GeneratedTimestamp string
	CategoryStats      []InspectionCategoryStat
}

type InspectionSummaryStats struct {
	TotalChecks   int
	PassedChecks  int
	FailedChecks  int
	WarningChecks int
	ErrorChecks   int
	// SkippedChecks / UnknownChecks 是「统计摘要对不上」的根因补位：旧版
	// 只统计 通过/警告/失败/错误 四类，明细里 skipped 或状态词未识别的
	// 检查项既不计入任何一类、又被设备问题数的 `status != pass` 口径算作
	// 问题，于是出现「只看到 1 个告警却显示 2 个问题点」。
	SkippedChecks int
	UnknownChecks int
	// NotApplicableChecks 是因设备类型不适用而未执行的检查项（交换机上的 BGP、
	// 路由器上的 PoE）。与 SkippedChecks 的区别是关键：skip 是"该查却没查成"，
	// 需要运维关注、要压低通过率；不适用是"这台设备根本没这个特性"，属预期内，
	// 既不算异常也不进通过率分母。
	NotApplicableChecks int
	PassRate            float64
}

// AbnormalChecks 返回需要人工关注的检查项数（跳过项不算问题）。设备
// IssueCount 与异常清单行数都以此为准，保证三处口径一致。
func (s InspectionSummaryStats) AbnormalChecks() int {
	return s.WarningChecks + s.FailedChecks + s.ErrorChecks + s.UnknownChecks
}

// 检查项状态归一枚举。数据库里同一语义有多种写法（pass/passed/ok、
// fail/failed、warn/warning…），统计前必须先收敛，否则同一状态会同时
// 落进「已识别」和「未识别」两个桶。
const (
	checkStatusPass    = "pass"
	checkStatusWarning = "warning"
	checkStatusFailed  = "failed"
	checkStatusError   = "error"
	checkStatusSkipped = "skipped"
	checkStatusUnknown = "unknown"
	// checkStatusNotApplicable 与 skipped 分开：前者是设备天然没有该特性，
	// 后者是采集失败或缺基线。混在一起会让"这台设备没有光模块"和
	// "光模块数据采集失败"在报告里长得一模一样。
	checkStatusNotApplicable = "not_applicable"
)

// normalizeCheckStatus 把检查项状态收敛到六个枚举之一。空值与无法识别
// 的取值一律归入 unknown —— 宁可在报告里显式暴露「未知 N 项」，也不要
// 让它悄悄消失在总数与分项之间的差额里。
func normalizeCheckStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "pass", "passed", "success", "ok", "normal":
		return checkStatusPass
	case "warning", "warn":
		return checkStatusWarning
	case "fail", "failed", "timeout":
		return checkStatusFailed
	case "error":
		return checkStatusError
	case "skip", "skipped":
		return checkStatusSkipped
	case "not_applicable", "n/a", "na":
		return checkStatusNotApplicable
	default:
		return checkStatusUnknown
	}
}

// reconcileInspectionSummary 用检查项明细重算统计摘要与各设备问题数，
// 让报告内部自洽。
//
// 旧实现有两个独立数据源：统计摘要累加 inspections 表的汇总列，设备
// 问题数遍历 inspection_results 明细。两者由不同代码路径写入，既不保证
// 同步、状态词汇也不对齐，导致「总检查项 9 = 通过 7 + 警告 1 + 失败 0」
// 这种缺一项的算式，以及同一次巡检「1 个告警 / 2 个问题点」的矛盾。
//
// 明细可用时以明细为唯一事实来源，恒等式 总数 = 各分项之和 必然成立；
// 明细缺失（汇总类报告只取到聚合行）时保留原汇总列，仅补齐 PassRate。
func reconcileInspectionSummary(data *InspectionReportData) {
	if data == nil {
		return
	}

	totalDetails := 0
	summary := InspectionSummaryStats{}
	for i := range data.Devices {
		device := &data.Devices[i]
		deviceSummary := InspectionSummaryStats{}
		for _, item := range device.CheckResults {
			switch normalizeCheckStatus(item.Status) {
			case checkStatusPass:
				deviceSummary.PassedChecks++
			case checkStatusWarning:
				deviceSummary.WarningChecks++
			case checkStatusFailed:
				deviceSummary.FailedChecks++
			case checkStatusError:
				deviceSummary.ErrorChecks++
			case checkStatusSkipped:
				deviceSummary.SkippedChecks++
			case checkStatusNotApplicable:
				deviceSummary.NotApplicableChecks++
			default:
				deviceSummary.UnknownChecks++
			}
		}
		deviceSummary.TotalChecks = len(device.CheckResults)
		totalDetails += deviceSummary.TotalChecks

		if deviceSummary.TotalChecks > 0 {
			device.IssueCount = deviceSummary.AbnormalChecks()
			// 通过率分母同时剔除跳过项与不适用项：前者未执行成功，后者设备
			// 天然没有该特性，都不该算通过、也不该拉低通过率。若把不适用计入
			// 分母，一台健康交换机跑全面巡检会因 BGP 不适用而从 100% 掉到 75%——
			// 运维看到的是"设备有问题"，实际是"统计口径有问题"。
			// 分母为 0 时记 0%，避免除零。
			evaluated := deviceSummary.TotalChecks - deviceSummary.SkippedChecks - deviceSummary.NotApplicableChecks
			if evaluated > 0 {
				device.PassRate = float64(deviceSummary.PassedChecks) / float64(evaluated) * 100
			} else {
				device.PassRate = 0
			}
		}

		summary.TotalChecks += deviceSummary.TotalChecks
		summary.PassedChecks += deviceSummary.PassedChecks
		summary.WarningChecks += deviceSummary.WarningChecks
		summary.FailedChecks += deviceSummary.FailedChecks
		summary.ErrorChecks += deviceSummary.ErrorChecks
		summary.SkippedChecks += deviceSummary.SkippedChecks
		summary.UnknownChecks += deviceSummary.UnknownChecks
		summary.NotApplicableChecks += deviceSummary.NotApplicableChecks
	}

	if totalDetails == 0 {
		data.CategoryStats = nil
		if data.SummaryStats.PassRate == 0 && data.SummaryStats.TotalChecks > 0 {
			data.SummaryStats.PassRate = float64(data.SummaryStats.PassedChecks) / float64(data.SummaryStats.TotalChecks) * 100
		}
		return
	}

	evaluated := summary.TotalChecks - summary.SkippedChecks - summary.NotApplicableChecks
	if evaluated > 0 {
		summary.PassRate = float64(summary.PassedChecks) / float64(evaluated) * 100
	}
	data.SummaryStats = summary
	data.CategoryStats = computeInspectionCategoryStats(data.Devices)
}

type InspectionDeviceData struct {
	DeviceName         string
	IPAddress          string
	DeviceType         string
	Vendor             string
	Model              string
	SerialNumber       string
	Location           string
	SoftwareVersion    string
	PatchVersion       string
	Uptime             string
	LastInspectionTime string
	InspectionStatus   string
	PassRate           float64
	IssueCount         int
	Performance        InspectionPerformanceMetrics
	CheckResults       []InspectionCheckResult
}

type InspectionPerformanceMetrics struct {
	CPUUsage    float64
	MemoryUsage float64
}

type InspectionCheckResult struct {
	CheckItemName string
	CheckItemType string
	Category      string
	Status        string
	ExpectedValue string
	ActualValue   string
	Message       string
	ExecutionTime int
	// 以下明细字段互斥，至多一个非空：details 列的载荷用顶层 kind 区分类型，
	// 一条检查结果只会命中其中一种。渲染由 writeCheckDetailTables 统一分派。
	//
	// InterfaceUtilization 仅接口利用率检查项非空，用于在报告中输出逐接口明细表
	InterfaceUtilization *InterfaceUtilizationReport
	// InterfaceRatio 承载接口错包率与丢弃率——两者载荷结构相同，只是 kind 不同
	InterfaceRatio *InterfaceRatioReport
	// OpticalPower 承载光模块逐模块收发光与诊断量
	OpticalPower *OpticalPowerReport
	// BGPPeers 承载逐邻居状态与会话稳定性
	BGPPeers *BGPPeersReport
	// ComponentStatus 承载逐风扇/电源/单板部件的原始状态码与判定
	ComponentStatus *ComponentStatusReport
	// DiskUsage 承载服务器逐分区磁盘使用率
	DiskUsage *DiskUsageReport
	// LLDPNeighbors 承载交换机 LLDP 邻居明细表
	LLDPNeighbors *LLDPNeighborsReport
	// PoE 承载交换机 PoE 端口供电与 PSE 余量明细表
	PoE *PoEReport
	// FirmwareVersion 承载型号、固件版本与补丁版本明细
	FirmwareVersion *FirmwareVersionReport
	// StackStatus 承载交换机堆叠成员与堆叠端口明细
	StackStatus *StackStatusReport
	// InterfaceStatusDetail 承载接口状态一致性 / 半双工异常明细
	InterfaceStatusDetail *InterfaceStatusDetailReport
	// FlashUsage 承载设备 Flash 存储分区使用率明细
	FlashUsage *FlashUsageReport
	// Threshold 本次实际生效的判定阈值，与上面明细正交——
	// 带阈值的检查项无论有没有逐项明细，details 里都会带 threshold 字段。
	// inspection_results 表没有阈值列，报告要说明「按什么口径判的」只能靠它。
	Threshold *CheckThresholdReport
}

// CheckThresholdReport 是一个检查项本次生效的阈值口径。
type CheckThresholdReport struct {
	Metric   string  `json:"metric"`
	Warning  float64 `json:"warning"`
	Critical float64 `json:"critical"`
	Unit     string  `json:"unit"`
}

// InterfaceUtilizationEntryReport 报告中的单接口利用率行
type InterfaceUtilizationEntryReport struct {
	Name       string   `json:"name"`
	Alias      string   `json:"alias"`
	Direction  string   `json:"direction"`
	Percent    float64  `json:"percent"`
	SpeedMbps  int64    `json:"speed_mbps"`
	InRateBps  *float64 `json:"in_rate_bps"`
	OutRateBps *float64 `json:"out_rate_bps"`
}

// InterfaceUtilizationSkippedReport 未参与评估的接口及原因
type InterfaceUtilizationSkippedReport struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// InterfaceUtilizationReport 对应 inspection_results.details 中 kind=interface_utilization 的载荷
type InterfaceUtilizationReport struct {
	Kind              string                              `json:"kind"`
	Total             int                                 `json:"total"`
	Evaluated         int                                 `json:"evaluated"`
	OverWarning       int                                 `json:"over_warning"`
	OverCritical      int                                 `json:"over_critical"`
	WarningThreshold  float64                             `json:"warning_threshold"`
	CriticalThreshold float64                             `json:"critical_threshold"`
	Interfaces        []InterfaceUtilizationEntryReport   `json:"interfaces"`
	Skipped           []InterfaceUtilizationSkippedReport `json:"skipped"`
}

// parseInterfaceUtilizationDetails 解析检查项明细。
// 非接口利用率或格式不符时返回 nil，报告退回只渲染摘要行，不因一条脏数据中断出报。
func parseInterfaceUtilizationDetails(raw *string) *InterfaceUtilizationReport {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	var payload InterfaceUtilizationReport
	if err := json.Unmarshal([]byte(*raw), &payload); err != nil {
		return nil
	}
	if payload.Kind != "interface_utilization" {
		return nil
	}

	filteredInterfaces := make([]InterfaceUtilizationEntryReport, 0, len(payload.Interfaces))
	removedInterfaces := 0
	for _, item := range payload.Interfaces {
		if devices.IsIgnoredInspectionInterface(item.Name) {
			removedInterfaces++
			continue
		}
		filteredInterfaces = append(filteredInterfaces, item)
	}
	payload.Interfaces = filteredInterfaces

	filteredSkipped := make([]InterfaceUtilizationSkippedReport, 0, len(payload.Skipped))
	removedSkipped := 0
	for _, item := range payload.Skipped {
		if devices.IsIgnoredInspectionInterface(item.Name) {
			removedSkipped++
			continue
		}
		filteredSkipped = append(filteredSkipped, item)
	}
	payload.Skipped = filteredSkipped

	payload.Total -= (removedInterfaces + removedSkipped)
	if payload.Total < 0 {
		payload.Total = 0
	}
	payload.Evaluated -= removedInterfaces
	if payload.Evaluated < 0 {
		payload.Evaluated = 0
	}

	return &payload
}

// ---------------------------------------------------------------------------
// 其余四类结构化明细
//
// 全部沿用同一套契约：顶层 kind 区分类型，解析失败或 kind 不匹配返回 nil，
// 报告退回只渲染摘要行。details 列历史上存过手工写入的自由文本，
// 解析器必须扛得住非 JSON 输入而不是让整份报告出不来。
// ---------------------------------------------------------------------------

// InterfaceRatioEntryReport 报告中的单接口计数器比率行。
//
// Count 与 Packets 是原始值，必须与 Percent 一起给出：累计比率会被历史上
// 一次性故障长期拉高，只看「1.2%」无法区分持续劣化与三年前的一次抖动。
type InterfaceRatioEntryReport struct {
	Name      string  `json:"name"`
	Alias     string  `json:"alias"`
	Direction string  `json:"direction"`
	Percent   float64 `json:"percent"`
	Count     uint64  `json:"count"`
	Packets   uint64  `json:"packets"`
}

// InterfaceRatioReport 对应 details 中 kind=interface_errors / interface_discards 的载荷。
// 两者结构完全相同，只有表头文案不同，共用一个类型。
type InterfaceRatioReport struct {
	Kind              string                              `json:"kind"`
	Total             int                                 `json:"total"`
	Evaluated         int                                 `json:"evaluated"`
	OverWarning       int                                 `json:"over_warning"`
	OverCritical      int                                 `json:"over_critical"`
	WarningThreshold  float64                             `json:"warning_threshold"`
	CriticalThreshold float64                             `json:"critical_threshold"`
	Interfaces        []InterfaceRatioEntryReport         `json:"interfaces"`
	Skipped           []InterfaceUtilizationSkippedReport `json:"skipped"`
}

func parseInterfaceRatioDetails(raw *string) *InterfaceRatioReport {
	payload, ok := decodeDetailsPayload[InterfaceRatioReport](raw, "interface_errors", "interface_discards", "interface_broadcast")
	if !ok {
		return nil
	}

	filteredInterfaces := make([]InterfaceRatioEntryReport, 0, len(payload.Interfaces))
	removedInterfaces := 0
	for _, item := range payload.Interfaces {
		if devices.IsIgnoredInspectionInterface(item.Name) {
			removedInterfaces++
			continue
		}
		filteredInterfaces = append(filteredInterfaces, item)
	}
	payload.Interfaces = filteredInterfaces

	filteredSkipped := make([]InterfaceUtilizationSkippedReport, 0, len(payload.Skipped))
	removedSkipped := 0
	for _, item := range payload.Skipped {
		if devices.IsIgnoredInspectionInterface(item.Name) {
			removedSkipped++
			continue
		}
		filteredSkipped = append(filteredSkipped, item)
	}
	payload.Skipped = filteredSkipped

	payload.Total -= (removedInterfaces + removedSkipped)
	if payload.Total < 0 {
		payload.Total = 0
	}
	payload.Evaluated -= removedInterfaces
	if payload.Evaluated < 0 {
		payload.Evaluated = 0
	}

	return payload
}

// OpticalModuleEntryReport 报告中的单光模块行。
//
// 诊断量用指针：厂商对 DDM 的支持参差不齐，多数只给收光。缺失与 0 必须可区分，
// 否则报告会把「未上报电压」渲染成「电压 0V」这个明确错误的结论。
type OpticalModuleEntryReport struct {
	Index           string   `json:"index"`
	Name            string   `json:"name"`
	VendorSN        string   `json:"vendor_sn"`
	Verdict         string   `json:"verdict"`
	VerdictReason   string   `json:"verdict_reason"`
	RxPower         float64  `json:"rx_power"`
	RxPowerUnit     string   `json:"rx_power_unit"`
	TxPower         *float64 `json:"tx_power"`
	TxPowerUnit     string   `json:"tx_power_unit"`
	Temperature     *float64 `json:"temperature"`
	TemperatureUnit string   `json:"temperature_unit"`
	Voltage         *float64 `json:"voltage"`
	VoltageUnit     string   `json:"voltage_unit"`
	BiasCurrent     *float64 `json:"bias_current"`
	BiasCurrentUnit string   `json:"bias_current_unit"`
}

// OpticalPowerReport 对应 details 中 kind=optical_power 的载荷。
type OpticalPowerReport struct {
	Kind              string                              `json:"kind"`
	Total             int                                 `json:"total"`
	Evaluated         int                                 `json:"evaluated"`
	OverWarning       int                                 `json:"over_warning"`
	OverCritical      int                                 `json:"over_critical"`
	WarningThreshold  float64                             `json:"warning_threshold"`
	CriticalThreshold float64                             `json:"critical_threshold"`
	Modules           []OpticalModuleEntryReport          `json:"modules"`
	Skipped           []InterfaceUtilizationSkippedReport `json:"skipped"`
}

func parseOpticalPowerDetails(raw *string) *OpticalPowerReport {
	payload, ok := decodeDetailsPayload[OpticalPowerReport](raw, "optical_power")
	if !ok {
		return nil
	}
	return payload
}

// BGPPeerEntryReport 报告中的单 BGP 邻居行。
type BGPPeerEntryReport struct {
	Index              string `json:"index"`
	Verdict            string `json:"verdict"`
	State              *int   `json:"state"`
	StateLabel         string `json:"state_label"`
	EstablishedSeconds *int64 `json:"established_seconds"`
	LastError          string `json:"last_error"`
}

// BGPPeersReport 对应 details 中 kind=bgp_peers 的载荷。
type BGPPeersReport struct {
	Kind        string `json:"kind"`
	Total       int    `json:"total"`
	Established int    `json:"established"`
	Down        int    `json:"down"`
	Flapping    int    `json:"flapping"`
	// FlappingThresholdSeconds 是震荡判定线。「建立时长 120 秒」本身不说明问题，
	// 报告要能写出「低于 N 秒视为近期重建」才是完整结论。
	FlappingThresholdSeconds int64                `json:"flapping_threshold_seconds"`
	Peers                    []BGPPeerEntryReport `json:"peers"`
}

func parseBGPPeersDetails(raw *string) *BGPPeersReport {
	payload, ok := decodeDetailsPayload[BGPPeersReport](raw, "bgp_peers")
	if !ok {
		return nil
	}
	return payload
}

// ComponentStatusEntryReport 报告中的单部件行，State 保留厂商原始状态码。
type ComponentStatusEntryReport struct {
	Index       string `json:"index"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Verdict     string `json:"verdict"`
	State       *int64 `json:"state"`
	StatusLabel string `json:"status_label"`
}

// ComponentStatusReport 对应 details 中 kind=component_status 的载荷。
type ComponentStatusReport struct {
	Kind          string `json:"kind"`
	ComponentKind string `json:"component_kind"`
	Label         string `json:"label"`
	Total         int    `json:"total"`
	Normal        int    `json:"normal"`
	Warning       int    `json:"warning"`
	Abnormal      int    `json:"abnormal"`
	Unknown       int    `json:"unknown"`
	// NormalStates / AbnormalStates 回显本次生效的判定依据。状态码语义因厂商
	// 而异，只给「码 77，未知」运维无从下手；连同「本次按正常={1}、异常={2}
	// 判的」一起给出，才能据此校准模板配置。
	NormalStates   []float64                    `json:"normal_states"`
	AbnormalStates []float64                    `json:"abnormal_states"`
	Components     []ComponentStatusEntryReport `json:"components"`
}

func parseComponentStatusDetails(raw *string) *ComponentStatusReport {
	payload, ok := decodeDetailsPayload[ComponentStatusReport](raw, "component_status")
	if !ok {
		return nil
	}
	return payload
}

// DiskUsageEntryReport 报告中的单分区行。容量与已用字节数一并保留：只给「95%」
// 看不出是 10 GB 的系统盘还是 10 TB 的数据盘，两者的处置紧迫程度完全不同。
type DiskUsageEntryReport struct {
	Name       string  `json:"name"`
	TotalBytes int64   `json:"total_bytes"`
	UsedBytes  int64   `json:"used_bytes"`
	Percent    float64 `json:"percent"`
	Verdict    string  `json:"verdict"`
}

// DiskUsageReport 对应 details 中 kind=disk_usage 的载荷（服务器逐分区磁盘使用率）。
type DiskUsageReport struct {
	Kind              string                              `json:"kind"`
	Total             int                                 `json:"total"`
	Evaluated         int                                 `json:"evaluated"`
	OverWarning       int                                 `json:"over_warning"`
	OverCritical      int                                 `json:"over_critical"`
	WarningThreshold  float64                             `json:"warning_threshold"`
	CriticalThreshold float64                             `json:"critical_threshold"`
	Disks             []DiskUsageEntryReport              `json:"disks"`
	Skipped           []InterfaceUtilizationSkippedReport `json:"skipped"`
}

func parseDiskUsageDetails(raw *string) *DiskUsageReport {
	payload, ok := decodeDetailsPayload[DiskUsageReport](raw, "disk_usage")
	if !ok {
		return nil
	}
	return payload
}

// LLDPNeighborEntryReport 报告中的单个 LLDP 邻居行。
type LLDPNeighborEntryReport struct {
	LocalPort       string `json:"local_port"`
	RemoteSysName   string `json:"remote_sys_name"`
	RemotePort      string `json:"remote_port"`
	RemoteMgmtIP    string `json:"remote_mgmt_ip"`
	RemoteChassisID string `json:"remote_chassis_id"`
}

// LLDPNeighborsReport 对应 details 中 kind=lldp_neighbors 的载荷。
type LLDPNeighborsReport struct {
	Kind      string                    `json:"kind"`
	Status    string                    `json:"status"`
	Total     int                       `json:"total"`
	Neighbors []LLDPNeighborEntryReport `json:"neighbors"`
}

func parseLLDPNeighborsDetails(raw *string) *LLDPNeighborsReport {
	payload, ok := decodeDetailsPayload[LLDPNeighborsReport](raw, "lldp_neighbors")
	if !ok {
		return nil
	}
	return payload
}

// PoEPortEntryReport 报告中的单个 PoE 端口供电行。
type PoEPortEntryReport struct {
	Index          string   `json:"index"`
	Name           string   `json:"name"`
	ConsumingPower *float64 `json:"consuming_power"`
	PeakPower      *float64 `json:"peak_power"`
	Unit           string   `json:"unit"`
}

// PoEReport 对应 details 中 kind=poe 的载荷。
type PoEReport struct {
	Kind                string               `json:"kind"`
	TotalPorts          int                  `json:"total_ports"`
	TotalConsumingPower float64              `json:"total_consuming_power"`
	RemainingPower      *float64             `json:"remaining_power"`
	RemainingUnit       string               `json:"remaining_unit"`
	WarningThreshold    float64              `json:"warning_threshold"`
	CriticalThreshold   float64              `json:"critical_threshold"`
	Ports               []PoEPortEntryReport `json:"ports"`
}

func parsePoEDetails(raw *string) *PoEReport {
	payload, ok := decodeDetailsPayload[PoEReport](raw, "poe")
	if !ok {
		return nil
	}
	return payload
}

// detailsKindProbe 只取顶层 kind，用于在完整反序列化前判断载荷类型。
type detailsKindProbe struct {
	Kind string `json:"kind"`
}

// decodeDetailsPayload 校验 kind 后反序列化 details 载荷。
// 空值、非 JSON、kind 不在 wantKinds 内一律返回 ok=false。
func decodeDetailsPayload[T any](raw *string, wantKinds ...string) (*T, bool) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil, false
	}
	var probe detailsKindProbe
	if err := json.Unmarshal([]byte(*raw), &probe); err != nil {
		return nil, false
	}
	matched := false
	for _, kind := range wantKinds {
		if probe.Kind == kind {
			matched = true
			break
		}
	}
	if !matched {
		return nil, false
	}
	var payload T
	if err := json.Unmarshal([]byte(*raw), &payload); err != nil {
		return nil, false
	}
	return &payload, true
}

// parseTypedDetails 校验 kind 后反序列化 details 载荷，失败或不匹配时返回 nil。
func parseTypedDetails[T any](raw *string, wantKinds ...string) *T {
	payload, ok := decodeDetailsPayload[T](raw, wantKinds...)
	if !ok {
		return nil
	}
	return payload
}

// FirmwareVersionReport 对应 details 中 kind=firmware_version 的载荷。
type FirmwareVersionReport struct {
	Kind            string `json:"kind"`
	Model           string `json:"model"`
	FirmwareVersion string `json:"firmware_version"`
	PatchVersion    string `json:"patch_version"`
}

func parseFirmwareVersionDetails(raw *string) *FirmwareVersionReport {
	return parseTypedDetails[FirmwareVersionReport](raw, "firmware_version")
}

// resolveDevicePatchVersion 解析设备的补丁版本。
// 优先级：
// 1. 若 device.PatchVersion 非空、非“无”且非误提取的华为 SPCxxx 服务包后缀则直接返回；
// 2. 遍历 CheckResults，若 item.FirmwareVersion 带有有效 PatchVersion 则返回；
// 3. 若 device.SoftwareVersion 为 deletedDeviceField 则返回 deletedDeviceField；
// 4. 若 device.SoftwareVersion 非空，调用 devices.ExtractPatchVersion，非空返回该补丁，为空返回“无”；
// 5. 若 device.PatchVersion 显式为“无”则返回“无”，否则返回空串。
func resolveDevicePatchVersion(device InspectionDeviceData) string {
	if trimmed := strings.TrimSpace(device.PatchVersion); trimmed != "" && trimmed != "无" && !devices.IsHuaweiSPCSegment(trimmed, device.SoftwareVersion) {
		return trimmed
	}
	for _, item := range device.CheckResults {
		if item.FirmwareVersion == nil {
			continue
		}
		if patch := strings.TrimSpace(item.FirmwareVersion.PatchVersion); patch != "" && patch != "无" && !devices.IsHuaweiSPCSegment(patch, device.SoftwareVersion) {
			return patch
		}
	}
	if strings.TrimSpace(device.SoftwareVersion) == deletedDeviceField {
		return deletedDeviceField
	}
	if strings.TrimSpace(device.SoftwareVersion) != "" {
		if patch := devices.ExtractPatchVersion("", device.SoftwareVersion); patch != "" {
			return patch
		}
		return "无"
	}
	if strings.TrimSpace(device.PatchVersion) == "无" {
		return "无"
	}
	return ""
}

// parseCheckResultDetails 按 kind 把 details 载荷分派到对应的明细字段。
// 各类载荷互斥，至多命中一种；都不命中时全部为 nil，报告只渲染摘要行。
func parseCheckResultDetails(raw *string, result *InspectionCheckResult) {
	// 阈值与明细正交：带阈值的检查项无论有没有逐项明细，载荷里都会带
	// threshold 字段（thresholdDetailsPayload 合并进各类载荷）。因此先单独取，
	// 不能塞进下面的 kind 分派——那样只有命中某一种明细的检查项才拿得到阈值。
	result.Threshold = parseCheckThreshold(raw)

	if result.FirmwareVersion = parseFirmwareVersionDetails(raw); result.FirmwareVersion != nil {
		return
	}
	result.InterfaceUtilization = parseInterfaceUtilizationDetails(raw)
	if result.InterfaceUtilization != nil {
		return
	}
	if result.InterfaceRatio = parseInterfaceRatioDetails(raw); result.InterfaceRatio != nil {
		return
	}
	if result.OpticalPower = parseOpticalPowerDetails(raw); result.OpticalPower != nil {
		return
	}
	if result.BGPPeers = parseBGPPeersDetails(raw); result.BGPPeers != nil {
		return
	}
	if result.DiskUsage = parseDiskUsageDetails(raw); result.DiskUsage != nil {
		return
	}
	if result.LLDPNeighbors = parseLLDPNeighborsDetails(raw); result.LLDPNeighbors != nil {
		return
	}
	if result.PoE = parsePoEDetails(raw); result.PoE != nil {
		return
	}
	if result.StackStatus = parseStackStatusDetails(raw); result.StackStatus != nil {
		return
	}
	if result.InterfaceStatusDetail = parseInterfaceStatusDetailDetails(raw); result.InterfaceStatusDetail != nil {
		return
	}
	if result.FlashUsage = parseFlashUsageDetails(raw); result.FlashUsage != nil {
		return
	}
	result.ComponentStatus = parseComponentStatusDetails(raw)
}

type StatisticsReportData struct {
	Title              string
	GeneratedTimestamp string
	Overview           StatisticsOverview
	Distribution       DeviceDistribution
	Performance        PerformanceStats
	TopDevices         []TopDevice
}

type StatisticsOverview struct {
	TotalDevices    int
	ActiveDevices   int
	OfflineDevices  int
	WarningDevices  int
	ErrorDevices    int
	AvgUptimeHours  float64
	TotalExecutions int
	AvgScore        float64
}

type DeviceDistribution struct {
	ByType     map[string]int
	ByLocation map[string]int
}

type PerformanceStats struct {
	ByDevice []PerformanceDeviceStats
}

type PerformanceDeviceStats struct {
	DeviceName string
	Metrics    PerformanceDeviceMetrics
}

type PerformanceDeviceMetrics struct {
	CPUUsage     float64
	MemoryUsage  float64
	Availability float64
	HealthScore  float64
}

type TopDevice struct {
	DeviceName string
	DeviceType string
	Score      float64
}

type DeviceSummaryData struct {
	Total              int
	Online             int
	Offline            int
	Warning            int
	Devices            []DeviceSummaryItem
	GeneratedTimestamp string
}

type DeviceSummaryItem struct {
	Name       string
	IP         string
	DeviceType string
	Status     string
	Location   string
}

type GenericReportData struct {
	ReportType         string
	ReportTitle        string
	ReportName         string
	Range              string
	GeneratedBy        string
	GeneratedTimestamp string
	Summary            map[string]interface{}
	Notes              string
	Extra              map[string]interface{}
}

func buildInspectionReportData(ctx context.Context, db *gorm.DB, report Report, params map[string]interface{}) (InspectionReportData, error) {
	loc := reportDisplayLocation(ctx, db)
	creator := resolveReportCreatorName(ctx, db, report)
	payload := findPayload(params, "inspection_data", "report_data")
	if len(payload) > 0 {
		data := parseInspectionReportPayload(payload)
		if strings.TrimSpace(creator) != "" {
			data.GeneratedBy = creator
		}
		reconcileInspectionSummary(&data)
		data.GeneratedTimestamp = reportTimestampDisplay(data.GeneratedTimestamp, report, loc)
		return data, nil
	}
	data, err := buildInspectionReportDataFromDB(ctx, db, report, params)
	if err != nil {
		return data, err
	}
	if strings.TrimSpace(creator) != "" {
		data.GeneratedBy = creator
	}
	reconcileInspectionSummary(&data)
	data.GeneratedTimestamp = reportTimestampDisplay(data.GeneratedTimestamp, report, loc)
	return data, nil
}

func buildStatisticsReportData(ctx context.Context, db *gorm.DB, report Report, params map[string]interface{}) (StatisticsReportData, error) {
	loc := reportDisplayLocation(ctx, db)
	payload := findPayload(params, "statistics_data", "report_data")
	if len(payload) > 0 {
		data := parseStatisticsReportPayload(payload, report.Title)
		data.GeneratedTimestamp = reportTimestampDisplay(data.GeneratedTimestamp, report, loc)
		return data, nil
	}
	data, err := buildStatisticsReportDataFromDB(ctx, db, report, params)
	if err != nil {
		return data, err
	}
	data.GeneratedTimestamp = reportTimestampDisplay(data.GeneratedTimestamp, report, loc)
	return data, nil
}

func buildDeviceSummaryData(ctx context.Context, db *gorm.DB, report Report, params map[string]interface{}) (DeviceSummaryData, error) {
	loc := reportDisplayLocation(ctx, db)
	payload := findPayload(params, "device_summary", "summary_data", "report_data")
	if len(payload) > 0 {
		data := parseDeviceSummaryPayload(payload)
		data.GeneratedTimestamp = reportTimestampDisplay(data.GeneratedTimestamp, report, loc)
		return data, nil
	}
	data, err := buildDeviceSummaryFromDB(ctx, db, params)
	if err != nil {
		return data, err
	}
	data.GeneratedTimestamp = reportTimestampDisplay(data.GeneratedTimestamp, report, loc)
	return data, nil
}

func buildGenericReportData(ctx context.Context, db *gorm.DB, report Report, params map[string]interface{}) GenericReportData {
	loc := reportDisplayLocation(ctx, db)
	creator := resolveReportCreatorName(ctx, db, report)

	payload := findPayload(params, "generic_data", "report_data")
	if len(payload) == 0 {
		data := defaultGenericReportData(report)
		if strings.TrimSpace(creator) != "" {
			data.GeneratedBy = creator
		}
		data.GeneratedTimestamp = reportGeneratedAtInLocation(report, loc)
		return data
	}
	data := parseGenericReportPayload(payload, report)
	data.ReportTitle = resolveGenericReportTitle(report.ReportType, report.Title, data.ReportName)
	// 生成人以数据库记录为准（payload 里可能是 UUID），解析不到才保留原值。
	if strings.TrimSpace(creator) != "" {
		data.GeneratedBy = creator
	}
	data.GeneratedTimestamp = reportTimestampDisplay(data.GeneratedTimestamp, report, loc)
	return data
}

func parseInspectionReportPayload(payload map[string]interface{}) InspectionReportData {
	data := InspectionReportData{
		InspectionName: toString(payload["inspection_name"]),
		InspectionID:   toString(payload["inspection_id"]),
		InspectionTime: toString(payload["inspection_time"]),
		Status:         toString(payload["status"]),
		GeneratedBy:    toString(payload["generated_by"]),
	}
	data.ExecutionDuration = toInt(payload["execution_duration"])
	data.GeneratedTimestamp = toString(payload["generated_at"])

	stats := toMap(payload["summary_stats"])
	data.SummaryStats = InspectionSummaryStats{
		TotalChecks:   toInt(stats["total_checks"]),
		PassedChecks:  toInt(stats["passed_checks"]),
		FailedChecks:  toInt(stats["failed_checks"]),
		WarningChecks: toInt(stats["warning_checks"]),
		ErrorChecks:   toInt(stats["error_checks"]),
		PassRate:      toFloat(stats["pass_rate"]),
	}
	if data.SummaryStats.PassRate == 0 && data.SummaryStats.TotalChecks > 0 {
		data.SummaryStats.PassRate = float64(data.SummaryStats.PassedChecks) / float64(data.SummaryStats.TotalChecks) * 100
	}

	devicesRaw := toSlice(payload["devices"])
	devices := make([]InspectionDeviceData, 0, len(devicesRaw))
	for _, raw := range devicesRaw {
		deviceMap := toMap(raw)
		perf := toMap(deviceMap["performance_metrics"])
		device := InspectionDeviceData{
			DeviceName:         toString(deviceMap["device_name"]),
			IPAddress:          toString(deviceMap["ip_address"]),
			DeviceType:         toString(deviceMap["device_type"]),
			Vendor:             toString(deviceMap["vendor"]),
			Model:              toString(deviceMap["model"]),
			SerialNumber:       toString(deviceMap["serial_number"]),
			Location:           toString(deviceMap["location"]),
			SoftwareVersion:    toString(deviceMap["software_version"]),
			PatchVersion:       toString(deviceMap["patch_version"]),
			Uptime:             toString(deviceMap["uptime"]),
			LastInspectionTime: toString(deviceMap["last_inspection"]),
			InspectionStatus:   toString(deviceMap["inspection_status"]),
			PassRate:           toFloat(deviceMap["pass_rate"]),
			IssueCount:         toInt(deviceMap["issue_count"]),
			Performance: InspectionPerformanceMetrics{
				CPUUsage:    toFloat(perf["cpu_usage"]),
				MemoryUsage: toFloat(perf["memory_usage"]),
			},
		}

		checkResultsRaw := toSlice(deviceMap["check_results"])
		for _, item := range checkResultsRaw {
			resultMap := toMap(item)
			device.CheckResults = append(device.CheckResults, InspectionCheckResult{
				CheckItemName: toString(resultMap["check_item_name"]),
				CheckItemType: toString(resultMap["check_item_type"]),
				Category:      firstNonEmptyString(toString(resultMap["category"]), toString(resultMap["check_item_category"])),
				Status:        toString(resultMap["status"]),
				ExpectedValue: toString(resultMap["expected_value"]),
				ActualValue:   toString(resultMap["actual_value"]),
				Message:       toString(resultMap["message"]),
				ExecutionTime: toInt(resultMap["execution_time"]),
			})
		}
		device.PatchVersion = resolveDevicePatchVersion(device)

		if device.IssueCount == 0 && len(device.CheckResults) > 0 {
			issueCount := 0
			for _, result := range device.CheckResults {
				if !strings.EqualFold(result.Status, "pass") {
					issueCount++
				}
			}
			device.IssueCount = issueCount
		}
		if device.PassRate == 0 && len(device.CheckResults) > 0 {
			passed := 0
			for _, result := range device.CheckResults {
				if strings.EqualFold(result.Status, "pass") {
					passed++
				}
			}
			device.PassRate = float64(passed) / float64(len(device.CheckResults)) * 100
		}
		devices = append(devices, device)
	}
	data.Devices = devices
	return data
}

func parseStatisticsReportPayload(payload map[string]interface{}, fallbackTitle string) StatisticsReportData {
	title := toString(payload["title"])
	if title == "" {
		title = toString(payload["report_title"])
	}
	if title == "" {
		title = fallbackTitle
	}
	data := StatisticsReportData{
		Title:              title,
		GeneratedTimestamp: toString(payload["generated_at"]),
	}

	overview := toMap(payload["overview"])
	data.Overview = StatisticsOverview{
		TotalDevices:    toInt(overview["total_devices"]),
		ActiveDevices:   toInt(overview["active_devices"]),
		OfflineDevices:  toInt(overview["offline_devices"]),
		WarningDevices:  toInt(overview["warning_devices"]),
		ErrorDevices:    toInt(overview["error_devices"]),
		AvgUptimeHours:  toFloat(overview["avg_uptime"]),
		TotalExecutions: toInt(overview["total_executions"]),
		AvgScore:        toFloat(overview["avg_score"]),
	}

	distribution := toMap(payload["device_distribution"])
	data.Distribution = DeviceDistribution{
		ByType:     toIntMap(distribution["by_type"]),
		ByLocation: toIntMap(distribution["by_location"]),
	}

	performance := toMap(payload["performance_stats"])
	byDeviceRaw := toSlice(performance["by_device"])
	byDevice := make([]PerformanceDeviceStats, 0, len(byDeviceRaw))
	for _, item := range byDeviceRaw {
		itemMap := toMap(item)
		metrics := toMap(itemMap["metrics"])
		byDevice = append(byDevice, PerformanceDeviceStats{
			DeviceName: toString(itemMap["device_name"]),
			Metrics: PerformanceDeviceMetrics{
				CPUUsage:     toFloat(metrics["cpu_usage"]),
				MemoryUsage:  toFloat(metrics["memory_usage"]),
				Availability: toFloat(metrics["availability"]),
				HealthScore:  toFloat(metrics["health_score"]),
			},
		})
	}
	data.Performance = PerformanceStats{ByDevice: byDevice}

	topRaw := toSlice(toMap(payload["top_devices"])["by_performance"])
	topDevices := make([]TopDevice, 0, len(topRaw))
	for _, item := range topRaw {
		itemMap := toMap(item)
		topDevices = append(topDevices, TopDevice{
			DeviceName: toString(itemMap["device_name"]),
			DeviceType: toString(itemMap["device_type"]),
			Score:      toFloat(itemMap["score"]),
		})
	}
	data.TopDevices = topDevices
	return data
}

// TrendMetricReport 是趋势报告中单个指标的汇总行：窗内首末值对比
// （current=窗内末值、previous=窗内首值）与变化量/变化率。
type TrendMetricReport struct {
	DisplayName      string
	MetricName       string
	Unit             string
	Current          float64
	Previous         float64
	Change           float64
	ChangePercentage float64
	Direction        string
}

// TrendPredictionReport 是单个指标的预测结果（当前值 → 预测值），
// Timeframe 为预测周期（week/month 等），Confidence 取值 0-1。
type TrendPredictionReport struct {
	MetricName     string
	DisplayName    string
	CurrentValue   float64
	PredictedValue float64
	Confidence     float64
	Timeframe      string
	Recommendation string
}

// TrendAlertReport 是趋势异常检测产出的一条告警。
type TrendAlertReport struct {
	Severity    string
	Title       string
	Description string
	DetectedAt  string
}

// TrendAlertsMetaReport 描述异常检测的执行情况。Evaluated=false 且
// MinPointsRequired>0 表示数据点不足、检测未执行；MinPointsRequired=0
// 表示报告未携带检测元信息（历史报告），渲染侧按中性说明处理。
type TrendAlertsMetaReport struct {
	Evaluated         bool
	MinPointsRequired int
	ActualPoints      int
	// Sensitivity 与 Threshold 是检测判据口径（z-score 阈值随灵敏度而定），
	// 供说明区呈现，使「无异常」可被判断宽严。历史报告可能为空/0。
	Sensitivity string
	Threshold   float64
}

// TrendReportData 是趋势分析报告的数据载体。趋势报告刻意定位为
// 「摘要版」：只承载指标汇总、预测与异常告警，不含时序数据点
// （生成侧会先删掉 data_points，避免报告体积失控）。
type TrendReportData struct {
	ReportName  string
	Range       string
	GeneratedAt string
	GeneratedBy string
	Notes       string
	MetricCount int
	DeviceCount int
	Metrics     []TrendMetricReport
	Predictions []TrendPredictionReport
	Alerts      []TrendAlertReport
	AlertsMeta  TrendAlertsMetaReport
}

// parseTrendReportPayload 把生成侧写入的 report_data 解析为强类型结构。
// 与其它 parse*Payload 一致走容错路线：字段缺失/类型异常降级为零值或
// 跳过该元素，绝不 panic —— 历史报告与新报告共用一份渲染代码。
func parseTrendReportPayload(payload map[string]interface{}) TrendReportData {
	reportName := toString(payload["report_name"])
	if reportName == "" {
		reportName = firstNonEmptyString(
			toString(payload["title"]),
			toString(payload["report_title"]),
			"趋势分析报告",
		)
	}
	data := TrendReportData{
		ReportName:  reportName,
		Range:       toString(payload["range"]),
		GeneratedAt: toString(payload["generated_at"]),
		GeneratedBy: toString(payload["generated_by"]),
		Notes:       toString(payload["notes"]),
	}

	summary := toMap(payload["summary"])
	data.MetricCount = toInt(summary["metrics"])
	data.DeviceCount = toInt(summary["devices"])

	metrics := make([]TrendMetricReport, 0)
	displayByMetric := map[string]string{}
	for _, item := range toSlice(payload["metrics"]) {
		itemMap, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		metricName := firstNonEmptyString(toString(itemMap["metric_name"]), toString(itemMap["name"]))
		displayName := firstNonEmptyString(toString(itemMap["display_name"]), metricName)
		if metricName == "" && displayName == "" {
			continue
		}
		metrics = append(metrics, TrendMetricReport{
			DisplayName:      displayName,
			MetricName:       metricName,
			Unit:             toString(itemMap["unit"]),
			Current:          toFloat(itemMap["current"]),
			Previous:         toFloat(itemMap["previous"]),
			Change:           toFloat(itemMap["change"]),
			ChangePercentage: toFloat(itemMap["change_percentage"]),
			Direction:        toString(itemMap["trend_direction"]),
		})
		if metricName != "" && displayName != "" {
			displayByMetric[metricName] = displayName
		}
	}
	data.Metrics = metrics
	if data.MetricCount == 0 && len(metrics) > 0 {
		data.MetricCount = len(metrics)
	}

	predictions := make([]TrendPredictionReport, 0)
	for _, item := range toSlice(payload["predictions"]) {
		itemMap, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		metricName := toString(itemMap["metric"])
		if metricName == "" {
			continue
		}
		predictions = append(predictions, TrendPredictionReport{
			MetricName:     metricName,
			DisplayName:    firstNonEmptyString(toString(itemMap["display_name"]), displayByMetric[metricName], metricName),
			CurrentValue:   toFloat(itemMap["current_value"]),
			PredictedValue: toFloat(itemMap["predicted_value"]),
			Confidence:     toFloat(itemMap["confidence"]),
			Timeframe:      toString(itemMap["timeframe"]),
			Recommendation: toString(itemMap["recommendation"]),
		})
	}
	data.Predictions = predictions

	alerts := make([]TrendAlertReport, 0)
	for _, item := range toSlice(payload["alerts"]) {
		itemMap, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		title := toString(itemMap["title"])
		if title == "" {
			continue
		}
		alerts = append(alerts, TrendAlertReport{
			Severity:    toString(itemMap["severity"]),
			Title:       title,
			Description: toString(itemMap["description"]),
			DetectedAt:  toString(itemMap["detected_at"]),
		})
	}
	data.Alerts = alerts

	meta := toMap(payload["alerts_meta"])
	data.AlertsMeta = TrendAlertsMetaReport{
		Evaluated:         toBool(meta["evaluated"]),
		MinPointsRequired: toInt(meta["min_points_required"]),
		ActualPoints:      toInt(meta["actual_points"]),
		Sensitivity:       toString(meta["sensitivity"]),
		Threshold:         toFloat(meta["z_score_threshold"]),
	}
	return data
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// toGenericReportData 把趋势数据降级为通用报表结构，供没有趋势专属渲染器
// 的格式（excel / html / word）复用。降级后的各区块是逐行人类可读文本，
// 而不是 JSON dump —— 与 PDF 侧「消除难读内容」是同一诉求。
func (data TrendReportData) toGenericReportData() GenericReportData {
	summary := map[string]interface{}{}
	if data.MetricCount > 0 {
		summary["metrics"] = data.MetricCount
	}
	if data.DeviceCount > 0 {
		summary["devices"] = data.DeviceCount
	}
	extra := map[string]interface{}{}
	if len(data.Metrics) > 0 {
		extra["metrics"] = trendMetricReportLines(data.Metrics)
	}
	if len(data.Predictions) > 0 {
		extra["predictions"] = trendPredictionReportLines(data.Predictions)
	}
	if len(data.Alerts) > 0 {
		extra["alerts"] = trendAlertReportLines(data.Alerts)
	}
	return GenericReportData{
		ReportType:         "trend",
		ReportTitle:        data.ReportName,
		ReportName:         data.ReportName,
		Range:              data.Range,
		GeneratedBy:        data.GeneratedBy,
		GeneratedTimestamp: data.GeneratedAt,
		Summary:            summary,
		Notes:              data.Notes,
		Extra:              extra,
	}
}

// reportDisplayLocation 返回报告展示用的业务时区（system_settings 的
// system.timezone，默认 Asia/Shanghai）。与 handlers 侧的 businessLoc 同源，
// 只是渲染路径拿不到 Settings 服务，直接读同一配置；查询失败或时区名非法
// 时退回服务器本地时区，展示层不因此报错。
func reportDisplayLocation(ctx context.Context, db *gorm.DB) *time.Location {
	const defaultTimezone = "Asia/Shanghai"
	if db != nil {
		var name string
		if err := db.WithContext(ctx).
			Raw(`SELECT COALESCE(value, '') FROM system_settings WHERE key = 'system.timezone' LIMIT 1`).
			Scan(&name).Error; err == nil && strings.TrimSpace(name) != "" {
			if loc, err := time.LoadLocation(strings.TrimSpace(name)); err == nil {
				return loc
			}
		}
	}
	if loc, err := time.LoadLocation(defaultTimezone); err == nil {
		return loc
	}
	return time.Local
}

// normalizeReportTimestamp 把报告时间戳规范成展示文本：带时区信息的
// RFC3339（如 2026-10-18T13:23:03Z，生成侧历史写入的格式）转业务时区
// 可读格式；已是可读格式或无法解析的输入原样返回，不二次解释。
func normalizeReportTimestamp(raw string, loc *time.Location) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, value); err == nil {
			if loc == nil {
				loc = time.Local
			}
			return parsed.In(loc).Format("2006-01-02 15:04:05")
		}
	}
	return value
}

// resolveReportCreatorName 把 report.generated_by（用户 UUID）解析成可读
// 名称：全名优先，否则用户名（与报表列表的 attachReportCreatorNames 同口径）。
// 没有数据库或查不到时保留原值 —— 宁可显示原始标识，也不静默丢信息。
func resolveReportCreatorName(ctx context.Context, db *gorm.DB, report Report) string {
	if report.GeneratedBy == nil {
		return ""
	}
	raw := strings.TrimSpace(*report.GeneratedBy)
	if raw == "" {
		return ""
	}
	if db == nil {
		return raw
	}
	var name string
	if err := db.WithContext(ctx).
		Raw(`SELECT COALESCE(NULLIF(TRIM(full_name), ''), username) AS name FROM users WHERE id = ? LIMIT 1`, raw).
		Scan(&name).Error; err != nil {
		return raw
	}
	if strings.TrimSpace(name) == "" {
		return raw
	}
	return strings.TrimSpace(name)
}

// buildTrendReportData 组装趋势报告数据：优先读生成侧写入的 report_data，
// 缺失时退化为「只有报告名的空态」（渲染侧走空态分支，不产 JSON dump）。
func buildTrendReportData(ctx context.Context, db *gorm.DB, report Report, params map[string]interface{}) TrendReportData {
	loc := reportDisplayLocation(ctx, db)
	creator := resolveReportCreatorName(ctx, db, report)

	payload := findPayload(params, "trend_data", "report_data")
	if len(payload) == 0 {
		return TrendReportData{
			ReportName:  strings.TrimSpace(report.Title),
			Range:       formatRange(report.StartDate, report.EndDate),
			GeneratedBy: creator,
			GeneratedAt: reportGeneratedAtInLocation(report, loc),
		}
	}

	data := parseTrendReportPayload(payload)
	if strings.TrimSpace(data.ReportName) == "" {
		data.ReportName = strings.TrimSpace(report.Title)
	}
	if strings.TrimSpace(data.Range) == "" {
		data.Range = formatRange(report.StartDate, report.EndDate)
	}
	// 生成人以数据库记录为准：payload 里可能是 UUID（历史写法），
	// 直接渲染会把 UUID 印进 PDF；解析不到才回退 payload 值。
	if strings.TrimSpace(creator) != "" {
		data.GeneratedBy = creator
	}
	// 生成时间：payload 可能是 UTC RFC3339（历史写法），统一换算成业务时区
	// 可读格式；payload 缺失时用报表记录的生成时间补位。
	data.GeneratedAt = reportTimestampDisplay(data.GeneratedAt, report, loc)
	for i := range data.Alerts {
		data.Alerts[i].DetectedAt = trendDetectedAtTextInLocation(data.Alerts[i].DetectedAt, loc)
		data.Alerts[i].Description = localizeTrendTimestampsInLocation(data.Alerts[i].Description, loc)
	}
	return data
}

// reportGeneratedAtInLocation 以业务时区输出报表记录的生成时间。
// report.GeneratedAt / UpdatedAt / CreatedAt 存的是 UTC，直接按原值渲染会让人读成本地时间（差一个时区）。
func reportGeneratedAtInLocation(report Report, loc *time.Location) string {
	formatInLoc := func(t time.Time) string {
		stamp := t.UTC()
		if loc != nil {
			stamp = stamp.In(loc)
		}
		return stamp.Format("2006-01-02 15:04:05")
	}
	if report.GeneratedAt != nil && !report.GeneratedAt.IsZero() {
		return formatInLoc(*report.GeneratedAt)
	}
	if !report.EndDate.IsZero() {
		return report.EndDate.Format("2006-01-02 15:04:05")
	}
	if !report.StartDate.IsZero() {
		return report.StartDate.Format("2006-01-02 15:04:05")
	}
	if report.UpdatedAt != nil && !report.UpdatedAt.IsZero() {
		return formatInLoc(*report.UpdatedAt)
	}
	if report.CreatedAt != nil && !report.CreatedAt.IsZero() {
		return formatInLoc(*report.CreatedAt)
	}
	return ""
}

// reportTimestampDisplay 把报告生成时间统一成业务时区可读文本：RFC3339
// （生成侧历史写入的 UTC 写法）按业务时区换算；缺失或不可解析时回退到
// 报表记录里的生成时间。所有报表类型的「生成时间」都走这里，避免同类
// 报表一半显示可读时间、一半显示 UTC 原始串。
func reportTimestampDisplay(raw string, report Report, loc *time.Location) string {
	if normalized := normalizeReportTimestamp(raw, loc); normalized != "" {
		return normalized
	}
	return reportGeneratedAtInLocation(report, loc)
}

// ---------------------------------------------------------------------------
// 趋势数据的展示文案（PDF 与降级格式共用同一口径）
// ---------------------------------------------------------------------------

// trendValueText 数值带单位（"72.08%"）；单位缺失时只显示数值。
func trendValueText(value float64, unit string) string {
	return formatFloat(value, 2) + unit
}

// trendDeltaText 变化量带符号（"+0.04%" / "-0.12%"）。注意 change_percentage
// 由生成侧按 change/previous*100 计算，本身就是百分数，不可再乘 100。
// trendChangePercentText 渲染变化率：常规 2 位小数；小于 0.01 的非零值多留
// 2 位，避免「有变化却显示 0.00%」。正数补加号，与 trendDeltaText 同风格。
func trendChangePercentText(value float64) string {
	precision := 2
	if value != 0 && math.Abs(value) < 0.01 {
		precision = 4
	}
	sign := ""
	if value > 0 {
		sign = "+"
	}
	return sign + formatFloat(value, precision) + "%"
}

// trendSensitivityText 灵敏度本地化；空值（历史报告未携带）显示「默认」。
func trendSensitivityText(sensitivity string) string {
	switch strings.ToLower(strings.TrimSpace(sensitivity)) {
	case "high":
		return "高"
	case "medium":
		return "中"
	case "low":
		return "低"
	default:
		return "默认"
	}
}

// trendDetectionCriteriaText 说明异常检测口径（灵敏度 / z-score 阈值 / 点数门槛），
// 让读者在「无告警」时能判断判据宽严，而不是把「未检测」误读成「一切正常」。
func trendDetectionCriteriaText(meta TrendAlertsMetaReport) string {
	criteria := fmt.Sprintf("异常检测口径：灵敏度 %s", trendSensitivityText(meta.Sensitivity))
	if meta.Threshold > 0 {
		criteria += fmt.Sprintf("（z-score 阈值 %.1f）", meta.Threshold)
	}
	return criteria + fmt.Sprintf("，需至少 %d 个数据点。", meta.MinPointsRequired)
}

func trendDeltaText(value float64, unit string) string {
	sign := ""
	if value > 0 {
		sign = "+"
	}
	return sign + formatFloat(value, 2) + unit
}

// trendDirectionText 箭头 + 方向文案，与前端趋势页的语义一致。
func trendDirectionText(direction string) string {
	switch strings.ToLower(strings.TrimSpace(direction)) {
	case "up":
		return "↑ 上升"
	case "down":
		return "↓ 下降"
	case "stable":
		return "→ 持平"
	default:
		return pdfEmptyValuePlaceholder
	}
}

// trendTimeframeText 与前端 PREDICTION_PERIOD_LABELS 对齐，避免 week 等
// 英文枚举直接暴露给用户。
func trendTimeframeText(timeframe string) string {
	switch strings.ToLower(strings.TrimSpace(timeframe)) {
	case "day":
		return "未来 1 天"
	case "week":
		return "未来 1 周"
	case "month":
		return "未来 1 个月"
	case "quarter":
		return "未来 1 季度"
	case "year":
		return "未来 1 年"
	default:
		return pdfEmptyValuePlaceholder
	}
}

// trendSeverityText 告警级别本地化；未知级别保留原文，便于发现新增枚举。
func trendSeverityText(severity string) string {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical":
		return "严重"
	case "warning", "warn":
		return "警告"
	case "info", "information":
		return "提示"
	case "":
		return pdfEmptyValuePlaceholder
	default:
		return severity
	}
}

// trendConfidenceText 置信度（0-1）转百分比文本。
func trendConfidenceText(confidence float64) string {
	return formatPercent(confidence*100, 1)
}

// trendDetectedAtText 把 RFC3339（生成侧写入的格式）转为本地可读时间；
// 解析失败时原样返回，避免静默丢信息。
func trendDetectedAtText(raw string) string {
	return trendDetectedAtTextInLocation(raw, time.Local)
}

func trendDetectedAtTextInLocation(raw string, loc *time.Location) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return pdfEmptyValuePlaceholder
	}
	if loc == nil {
		loc = time.Local
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", time.RFC3339Nano} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.In(loc).Format("2006-01-02 15:04")
		}
	}
	return value
}

// trendTimestampPattern 匹配文本中内嵌的 RFC3339 时间戳。
var trendTimestampPattern = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:Z|[+-]\d{2}:\d{2})`)

// localizeTrendTimestamps 把文本里的 RFC3339 时间戳转成本地可读格式。
// 生成侧的告警描述按模板拼入了原始时间戳（"检测到内存使用在
// 2026-10-15T03:00:00Z 出现异常值"），PDF 面向读者应当本地化；
// 这里在渲染侧替换而不改生成侧，前端展示语义保持不变。
func localizeTrendTimestamps(text string) string {
	return localizeTrendTimestampsInLocation(text, time.Local)
}

func localizeTrendTimestampsInLocation(text string, loc *time.Location) string {
	if strings.TrimSpace(text) == "" {
		return text
	}
	return trendTimestampPattern.ReplaceAllStringFunc(text, func(match string) string {
		return trendDetectedAtTextInLocation(match, loc)
	})
}

func trendMetricReportLines(metrics []TrendMetricReport) []string {
	lines := make([]string, 0, len(metrics))
	for _, metric := range metrics {
		lines = append(lines, fmt.Sprintf("%s：当前 %s，上期 %s，变化 %s，变化率 %s，趋势 %s",
			fallbackPDFValue(metric.DisplayName),
			trendValueText(metric.Current, metric.Unit),
			trendValueText(metric.Previous, metric.Unit),
			trendDeltaText(metric.Change, metric.Unit),
			trendChangePercentText(metric.ChangePercentage),
			trendDirectionText(metric.Direction),
		))
	}
	return lines
}

func trendPredictionReportLines(predictions []TrendPredictionReport) []string {
	lines := make([]string, 0, len(predictions))
	for _, item := range predictions {
		line := fmt.Sprintf("%s：%s → %s（%s，置信水平 %s）",
			fallbackPDFValue(item.DisplayName),
			formatFloat(item.CurrentValue, 2),
			formatFloat(item.PredictedValue, 2),
			trendTimeframeText(item.Timeframe),
			trendConfidenceText(item.Confidence),
		)
		if recommendation := strings.TrimSpace(item.Recommendation); recommendation != "" {
			line += "；建议：" + recommendation
		}
		lines = append(lines, line)
	}
	return lines
}

func trendAlertReportLines(alerts []TrendAlertReport) []string {
	lines := make([]string, 0, len(alerts))
	for _, alert := range alerts {
		line := fmt.Sprintf("[%s] %s（%s）",
			trendSeverityText(alert.Severity),
			fallbackPDFValue(alert.Title),
			trendDetectedAtText(alert.DetectedAt),
		)
		if description := strings.TrimSpace(alert.Description); description != "" {
			line += "：" + localizeTrendTimestamps(description)
		}
		lines = append(lines, line)
	}
	return lines
}

func parseDeviceSummaryPayload(payload map[string]interface{}) DeviceSummaryData {
	generatedAt := toString(payload["generated_at"])
	if generatedAt == "" {
		generatedAt = toString(payload["generatedAt"])
	}
	data := DeviceSummaryData{
		Total:              toInt(payload["total"]),
		Online:             toInt(payload["online"]),
		Offline:            toInt(payload["offline"]),
		Warning:            toInt(payload["warning"]),
		GeneratedTimestamp: generatedAt,
	}
	devicesRaw := toSlice(payload["devices"])
	devices := make([]DeviceSummaryItem, 0, len(devicesRaw))
	for _, item := range devicesRaw {
		itemMap := toMap(item)
		devices = append(devices, DeviceSummaryItem{
			Name:       toString(itemMap["name"]),
			IP:         toString(itemMap["ip"]),
			DeviceType: toString(itemMap["device_type"]),
			Status:     toString(itemMap["status"]),
			Location:   toString(itemMap["location"]),
		})
	}
	data.Devices = devices
	return data
}

func parseGenericReportPayload(payload map[string]interface{}, report Report) GenericReportData {
	generatedAt := toString(payload["generated_at"])
	if generatedAt == "" {
		generatedAt = toString(payload["generatedAt"])
	}
	data := GenericReportData{
		ReportType:         report.ReportType,
		ReportName:         toString(payload["report_name"]),
		Range:              toString(payload["range"]),
		GeneratedBy:        toString(payload["generated_by"]),
		GeneratedTimestamp: generatedAt,
		Notes:              toString(payload["notes"]),
	}
	if data.ReportName == "" {
		data.ReportName = report.Title
	}
	if data.GeneratedBy == "" && report.GeneratedBy != nil {
		data.GeneratedBy = *report.GeneratedBy
	}
	data.ReportTitle = resolveGenericReportTitle(report.ReportType, report.Title, data.ReportName)
	data.Summary = toMap(payload["summary"])
	data.Extra = map[string]interface{}{}
	for key, value := range payload {
		switch key {
		case "report_name", "range", "generated_by", "generated_at", "generatedAt", "summary", "notes":
			continue
		default:
			data.Extra[key] = value
		}
	}
	return data
}

func buildInspectionReportDataFromDB(ctx context.Context, db *gorm.DB, report Report, params map[string]interface{}) (InspectionReportData, error) {
	result := defaultInspectionReportData(report)
	if db == nil {
		return result, fmt.Errorf("database not initialized")
	}

	start, end := resolveReportRange(report, params)
	if start.IsZero() || end.IsZero() {
		now := time.Now().UTC()
		start = now.Add(-24 * time.Hour)
		end = now
	}

	deviceIDs := parseIDList(params["device_ids"])
	if len(deviceIDs) == 0 {
		deviceIDs = parseIDList(params["devices"])
	}

	type inspectionRow struct {
		ID            int        `gorm:"column:id"`
		DeviceID      int        `gorm:"column:device_id"`
		Name          *string    `gorm:"column:name"`
		Status        *string    `gorm:"column:status"`
		Duration      *int       `gorm:"column:duration"`
		CompletedAt   *time.Time `gorm:"column:completed_at"`
		CreatedAt     *time.Time `gorm:"column:created_at"`
		TotalChecks   *int       `gorm:"column:total_checks"`
		PassedChecks  *int       `gorm:"column:passed_checks"`
		FailedChecks  *int       `gorm:"column:failed_checks"`
		WarningChecks *int       `gorm:"column:warning_checks"`
		DeviceName    *string    `gorm:"column:device_name"`
		IPAddress     *string    `gorm:"column:ip_address"`
		DeviceType    *string    `gorm:"column:device_type"`
		Vendor        *string    `gorm:"column:vendor"`
		Model         *string    `gorm:"column:model"`
		SerialNumber  *string    `gorm:"column:serial_number"`
		Location      *string    `gorm:"column:location"`
		Version       *string    `gorm:"column:firmware_version"`
		PatchVersion  *string    `gorm:"column:patch_version"`
		Uptime        *int       `gorm:"column:uptime"`
		CPUUsage      *float64   `gorm:"column:cpu_usage"`
		MemoryUsage   *float64   `gorm:"column:memory_usage"`
		// TemplateName / TemplateItems / TemplateTypes 用于推导覆盖范围声明。LEFT JOIN 而非 JOIN：
		// 历史记录的 template_id 可能为 NULL，内连接会让这些巡检整条消失。
		TemplateName  *string `gorm:"column:template_name"`
		TemplateItems *string `gorm:"column:template_check_items"`
		TemplateTypes *string `gorm:"column:template_device_types"`
		// IdentityLost 为 true 表示设备已被物理删除且巡检行无快照，身份字段全为 NULL、无从还原。
		IdentityLost bool `gorm:"column:identity_lost"`
	}

	// 设备身份逐字段「快照优先、当前设备表兜底」：快照记录巡检那一刻的设备，
	// 设备改名/删除都不影响历史报告；快照机制上线前的行没有快照，退回当前设备表。
	// 快照键名由 devices.snapshotDevicesIntoInspections 写入，两处须同步。
	query := db.WithContext(ctx).
		Table("inspections AS i").
		Select(`i.id, i.device_id, i.name, i.status, i.duration, i.completed_at, i.created_at,
		        i.total_checks, i.passed_checks, i.failed_checks, i.warning_checks,
		        COALESCE(i.device_snapshot->>'name', d.name) AS device_name,
		        COALESCE(i.device_snapshot->>'ip_address', d.ip_address) AS ip_address,
		        COALESCE(i.device_snapshot->>'device_type', d.device_type) AS device_type,
		        COALESCE(i.device_snapshot->>'vendor', d.vendor) AS vendor,
		        COALESCE(i.device_snapshot->>'model', d.model) AS model,
		        COALESCE(i.device_snapshot->>'serial_number', d.serial_number) AS serial_number,
		        COALESCE(i.device_snapshot->>'location', d.location) AS location,
		        COALESCE(i.device_snapshot->>'firmware_version', d.firmware_version) AS firmware_version,
		        COALESCE(i.device_snapshot->>'patch_version', d.patch_version) AS patch_version,
		        COALESCE((i.device_snapshot->>'uptime')::bigint, d.uptime) AS uptime,
		        d.cpu_usage, d.memory_usage, (d.id IS NULL AND i.device_snapshot IS NULL) AS identity_lost,
		        t.name AS template_name, t.check_items AS template_check_items, t.device_types AS template_device_types`).
		Joins("LEFT JOIN devices d ON d.id = i.device_id").
		Joins("LEFT JOIN inspection_templates t ON t.id = i.template_id")

	// 执行记录页面按「单次执行（整批）」出报告：params["inspection_ids"] 是
	// handler 把 execution_id（批次 UUID 或代表行数字 id）经批次展开得到的
	// inspections 行 id 列表，按 i.id IN ? 精确取行，不受时间窗口约束。
	// 历史教训：旧逻辑只按时间范围（默认最近 24h）过滤，同窗口内多次执行的
	// total/passed 会被统计摘要全部累加（执行 5 次 8 项检查就显示 40 项）；
	// 窗口外的历史执行则查不到数据、产出全 0 报告。task_id 单值分支保留兼容
	// 未升级的旧报告载荷；仅在两者都未指定的汇总场景（报表中心/调度器）保留
	// 时间窗口 + 设备过滤。
	// scopeInspectionIDs 只作行级过滤，与下方查询结果收集用的 inspectionIDs 无关。
	scopeInspectionIDs := parseIDList(params["inspection_ids"])
	taskID := toInt(params["task_id"])
	switch {
	case len(scopeInspectionIDs) > 0:
		query = query.Where("i.id IN ?", scopeInspectionIDs)
	case taskID > 0:
		query = query.Where("i.id = ?", taskID)
	default:
		query = query.Where("(i.completed_at BETWEEN ? AND ?) OR (i.created_at BETWEEN ? AND ?)", start, end, start, end)
		if len(deviceIDs) > 0 {
			query = query.Where("i.device_id IN ?", deviceIDs)
		}
	}

	rows := make([]inspectionRow, 0)
	if err := query.Order("COALESCE(i.completed_at, i.created_at) DESC").Find(&rows).Error; err != nil {
		return result, err
	}
	if len(rows) == 0 {
		result.InspectionTime = end.Format("2006-01-02 15:04:05")
		result.GeneratedTimestamp = result.InspectionTime
		return result, nil
	}

	inspectionIDs := make([]int, 0, len(rows))
	for _, row := range rows {
		inspectionIDs = append(inspectionIDs, row.ID)
	}

	type resultRow struct {
		InspectionID int     `gorm:"column:inspection_id"`
		Name         string  `gorm:"column:check_item_name"`
		Type         string  `gorm:"column:check_item_type"`
		Category     *string `gorm:"column:check_item_category"`
		Status       string  `gorm:"column:status"`
		Expected     *string `gorm:"column:expected_value"`
		Actual       *string `gorm:"column:actual_value"`
		Message      *string `gorm:"column:message"`
		Execution    *int    `gorm:"column:execution_time"`
		Details      *string `gorm:"column:details"`
	}
	results := make([]resultRow, 0)
	if err := db.WithContext(ctx).
		Table("inspection_results").
		Select("inspection_id, check_item_name, check_item_type, check_item_category, status, expected_value, actual_value, message, execution_time, details").
		Where("inspection_id IN ?", inspectionIDs).
		Order("inspection_id, id").
		Scan(&results).Error; err != nil {
		return result, err
	}

	resultsByInspection := make(map[int][]InspectionCheckResult)
	for _, row := range results {
		result := InspectionCheckResult{
			CheckItemName: row.Name,
			CheckItemType: row.Type,
			Category:      defaultStringPtr(row.Category),
			Status:        row.Status,
			ExpectedValue: defaultStringPtr(row.Expected),
			ActualValue:   defaultStringPtr(row.Actual),
			Message:       defaultStringPtr(row.Message),
			ExecutionTime: defaultIntPtr(row.Execution),
		}
		parseCheckResultDetails(row.Details, &result)
		resultsByInspection[row.InspectionID] = append(resultsByInspection[row.InspectionID], result)
	}

	latestByDevice := map[int]inspectionRow{}
	latestTimeByDevice := map[int]time.Time{}
	for _, row := range rows {
		inspectedAt := coalesceTime(row.CompletedAt, row.CreatedAt)
		if inspectedAt.IsZero() {
			inspectedAt = start
		}
		if prev, ok := latestTimeByDevice[row.DeviceID]; !ok || inspectedAt.After(prev) {
			latestByDevice[row.DeviceID] = row
			latestTimeByDevice[row.DeviceID] = inspectedAt
		}
	}

	deviceIDsUnique := make([]int, 0, len(latestByDevice))
	for deviceID := range latestByDevice {
		deviceIDsUnique = append(deviceIDsUnique, deviceID)
	}
	sort.Ints(deviceIDsUnique)

	summary := InspectionSummaryStats{}
	errorChecks := 0
	for _, row := range rows {
		summary.TotalChecks += defaultIntPtr(row.TotalChecks)
		summary.PassedChecks += defaultIntPtr(row.PassedChecks)
		summary.FailedChecks += defaultIntPtr(row.FailedChecks)
		summary.WarningChecks += defaultIntPtr(row.WarningChecks)
	}
	for _, items := range resultsByInspection {
		for _, item := range items {
			if strings.EqualFold(item.Status, "error") {
				errorChecks++
			}
		}
	}
	summary.ErrorChecks = errorChecks
	if summary.TotalChecks > 0 {
		summary.PassRate = float64(summary.PassedChecks) / float64(summary.TotalChecks) * 100
	}
	result.SummaryStats = summary

	templateRefs := make([]templateRef, 0, len(rows))
	for _, row := range rows {
		templateRefs = append(templateRefs, templateRef{
			Name:        defaultStringPtr(row.TemplateName),
			CheckItems:  defaultStringPtr(row.TemplateItems),
			DeviceTypes: defaultStringPtr(row.TemplateTypes),
		})
	}
	applyTemplateCoverage(&result, templateRefs)

	devices := make([]InspectionDeviceData, 0, len(latestByDevice))
	for _, deviceID := range deviceIDsUnique {
		row := latestByDevice[deviceID]
		inspectedAt := latestTimeByDevice[deviceID]
		checks := resultsByInspection[row.ID]
		issueCount := 0
		for _, item := range checks {
			if !strings.EqualFold(item.Status, "pass") {
				issueCount++
			}
		}
		totalChecks := defaultIntPtr(row.TotalChecks)
		passRate := 0.0
		if totalChecks > 0 {
			passRate = float64(defaultIntPtr(row.PassedChecks)) / float64(totalChecks) * 100
		} else if len(checks) > 0 {
			passed := 0
			for _, item := range checks {
				if strings.EqualFold(item.Status, "pass") {
					passed++
				}
			}
			passRate = float64(passed) / float64(len(checks)) * 100
		}

		devices = append(devices, InspectionDeviceData{
			DeviceName:         defaultStringPtr(row.DeviceName),
			IPAddress:          defaultStringPtr(row.IPAddress),
			DeviceType:         defaultStringPtr(row.DeviceType),
			Vendor:             defaultStringPtr(row.Vendor),
			Model:              defaultStringPtr(row.Model),
			SerialNumber:       defaultStringPtr(row.SerialNumber),
			Location:           defaultStringPtr(row.Location),
			SoftwareVersion:    defaultStringPtr(row.Version),
			PatchVersion:       defaultStringPtr(row.PatchVersion),
			Uptime:             formatUptimeSeconds(row.Uptime),
			LastInspectionTime: inspectedAt.Format("2006-01-02 15:04:05"),
			InspectionStatus:   defaultStringPtr(row.Status),
			PassRate:           passRate,
			IssueCount:         issueCount,
			Performance: InspectionPerformanceMetrics{
				CPUUsage:    defaultFloatPtr(row.CPUUsage),
				MemoryUsage: defaultFloatPtr(row.MemoryUsage),
			},
			CheckResults: checks,
		})
		markDeletedInspectionDevice(&devices[len(devices)-1], deviceID, row.IdentityLost)
		devices[len(devices)-1].PatchVersion = resolveDevicePatchVersion(devices[len(devices)-1])
	}
	result.Devices = devices

	latestInspection := rows[0]
	result.InspectionName = resolveInspectionTaskName(report.Title, latestInspection.Name)
	result.InspectionID = fmt.Sprintf("INSP-%d", latestInspection.ID)
	inspectionTime := coalesceTime(latestInspection.CompletedAt, latestInspection.CreatedAt)
	if !inspectionTime.IsZero() {
		result.InspectionTime = inspectionTime.Format("2006-01-02 15:04:05")
	}
	result.Status = defaultStringPtr(latestInspection.Status)
	result.ExecutionDuration = defaultIntPtr(latestInspection.Duration)
	result.GeneratedTimestamp = result.InspectionTime
	return result, nil
}

func buildStatisticsReportDataFromDB(ctx context.Context, db *gorm.DB, report Report, params map[string]interface{}) (StatisticsReportData, error) {
	data := StatisticsReportData{
		Title: report.Title,
	}
	if db == nil {
		return data, fmt.Errorf("database not initialized")
	}
	start, end := resolveReportRange(report, params)
	if start.IsZero() || end.IsZero() {
		now := time.Now().UTC()
		start = now.AddDate(0, 0, -7)
		end = now
	}

	var totalDevices int64
	if err := db.WithContext(ctx).Table("devices").Count(&totalDevices).Error; err != nil {
		return data, err
	}

	type statusRow struct {
		Status string `gorm:"column:status"`
		Count  int    `gorm:"column:count"`
	}
	statusRows := make([]statusRow, 0)
	_ = db.WithContext(ctx).Table("devices").
		Select("status, COUNT(*) AS count").
		Group("status").
		Scan(&statusRows).Error

	statusCounts := map[string]int{}
	for _, row := range statusRows {
		statusCounts[row.Status] = row.Count
	}

	var avgUptime float64
	_ = db.WithContext(ctx).Table("devices").Select("AVG(uptime) AS avg_uptime").Scan(&avgUptime).Error

	const reportExecutionGroupKeyExpr = `CASE WHEN batch_id IS NOT NULL AND batch_id <> '' ` +
		`THEN 'b:' || batch_id ` +
		`ELSE 'l:' || COALESCE(CAST(schedule_id AS VARCHAR(255)), '0') || ':' || COALESCE(name, '') || ':' || COALESCE(CAST(created_at AS VARCHAR(255)), '') END`

	subExecutions := db.WithContext(ctx).
		Table("inspections").
		Select(reportExecutionGroupKeyExpr+" AS group_key, "+
			"CASE WHEN SUM(CASE WHEN status IN ('running', 'pending') THEN 1 ELSE 0 END) = 0 AND SUM(CASE WHEN status = 'completed' THEN 1 ELSE 0 END) > 0 THEN 1 ELSE 0 END AS batch_completed, "+
			"CASE WHEN SUM(passed_checks + failed_checks + warning_checks) > 0 THEN SUM(passed_checks)::float / SUM(passed_checks + failed_checks + warning_checks) * 100 ELSE NULL END AS batch_score").
		Where("started_at >= ? AND started_at <= ?", start, end).
		Group(reportExecutionGroupKeyExpr)

	type inspectionOverviewAgg struct {
		TotalExecutions int     `gorm:"column:total_executions"`
		AvgScore        float64 `gorm:"column:avg_score"`
	}
	inspAgg := inspectionOverviewAgg{}
	if err := db.WithContext(ctx).
		Table("(?) AS batch_stats", subExecutions).
		Select("COUNT(*) AS total_executions, COALESCE(AVG(CASE WHEN batch_completed = 1 THEN batch_score ELSE NULL END), 0) AS avg_score").
		Scan(&inspAgg).Error; err != nil {
		return data, err
	}

	totalExecutions := int64(inspAgg.TotalExecutions)
	avgScore := inspAgg.AvgScore

	overview := StatisticsOverview{
		TotalDevices:    int(totalDevices),
		ActiveDevices:   statusCounts["online"],
		OfflineDevices:  statusCounts["offline"],
		WarningDevices:  statusCounts["warning"],
		ErrorDevices:    statusCounts["error"],
		AvgUptimeHours:  avgUptime / 3600,
		TotalExecutions: int(totalExecutions),
		AvgScore:        avgScore,
	}

	type typeRow struct {
		DeviceType string `gorm:"column:device_type"`
		Count      int    `gorm:"column:count"`
	}
	typeRows := make([]typeRow, 0)
	_ = db.WithContext(ctx).Table("devices").
		Select("device_type, COUNT(*) AS count").
		Group("device_type").
		Scan(&typeRows).Error

	byType := map[string]int{}
	for _, row := range typeRows {
		if row.DeviceType != "" {
			byType[row.DeviceType] = row.Count
		}
	}

	type locationRow struct {
		Location string `gorm:"column:location"`
		Count    int    `gorm:"column:count"`
	}
	locationRows := make([]locationRow, 0)
	_ = db.WithContext(ctx).Table("devices").
		Select("location, COUNT(*) AS count").
		Where("location IS NOT NULL AND location <> ''").
		Group("location").
		Scan(&locationRows).Error

	byLocation := map[string]int{}
	for _, row := range locationRows {
		if row.Location != "" {
			byLocation[row.Location] = row.Count
		}
	}

	type perfRow struct {
		Name        string   `gorm:"column:name"`
		DeviceType  string   `gorm:"column:device_type"`
		Status      string   `gorm:"column:status"`
		CPUUsage    *float64 `gorm:"column:cpu_usage"`
		MemoryUsage *float64 `gorm:"column:memory_usage"`
	}
	perfRows := make([]perfRow, 0)
	_ = db.WithContext(ctx).Table("devices").
		Select("name, device_type, status, cpu_usage, memory_usage").
		Where("cpu_usage IS NOT NULL OR memory_usage IS NOT NULL").
		Limit(50).
		Scan(&perfRows).Error

	perfStats := make([]PerformanceDeviceStats, 0, len(perfRows))
	topCandidates := make([]TopDevice, 0, len(perfRows))
	for _, row := range perfRows {
		cpu := defaultFloatPtr(row.CPUUsage)
		mem := defaultFloatPtr(row.MemoryUsage)
		availability := availabilityFromStatus(row.Status)
		health := healthScoreFromUsage(cpu, mem)
		perfStats = append(perfStats, PerformanceDeviceStats{
			DeviceName: row.Name,
			Metrics: PerformanceDeviceMetrics{
				CPUUsage:     cpu,
				MemoryUsage:  mem,
				Availability: availability,
				HealthScore:  health,
			},
		})
		if health > 0 {
			topCandidates = append(topCandidates, TopDevice{
				DeviceName: row.Name,
				DeviceType: row.DeviceType,
				Score:      health,
			})
		}
	}

	sort.Slice(topCandidates, func(i, j int) bool {
		return topCandidates[i].Score > topCandidates[j].Score
	})
	if len(topCandidates) > 10 {
		topCandidates = topCandidates[:10]
	}

	data.Overview = overview
	data.Distribution = DeviceDistribution{
		ByType:     byType,
		ByLocation: byLocation,
	}
	data.Performance = PerformanceStats{ByDevice: perfStats}
	data.TopDevices = topCandidates
	data.GeneratedTimestamp = end.Format("2006-01-02 15:04:05")
	if data.Title == "" {
		data.Title = "统计报表"
	}
	return data, nil
}

func buildDeviceSummaryFromDB(ctx context.Context, db *gorm.DB, params map[string]interface{}) (DeviceSummaryData, error) {
	data := DeviceSummaryData{}
	if db == nil {
		return data, fmt.Errorf("database not initialized")
	}
	deviceIDs := parseIDList(params["device_ids"])
	if len(deviceIDs) == 0 {
		deviceIDs = parseIDList(params["devices"])
	}

	type deviceRow struct {
		Name       string  `gorm:"column:name"`
		IPAddress  string  `gorm:"column:ip_address"`
		DeviceType string  `gorm:"column:device_type"`
		Status     string  `gorm:"column:status"`
		Location   *string `gorm:"column:location"`
	}

	query := db.WithContext(ctx).Table("devices").Select("name, ip_address, device_type, status, location")
	if len(deviceIDs) > 0 {
		query = query.Where("id IN ?", deviceIDs)
	}
	rows := make([]deviceRow, 0)
	if err := query.Order("id").Scan(&rows).Error; err != nil {
		return data, err
	}

	for _, row := range rows {
		data.Total++
		switch strings.ToLower(strings.TrimSpace(row.Status)) {
		case "online":
			data.Online++
		case "warning":
			data.Warning++
		case "offline":
			data.Offline++
		default:
		}
		data.Devices = append(data.Devices, DeviceSummaryItem{
			Name:       row.Name,
			IP:         row.IPAddress,
			DeviceType: row.DeviceType,
			Status:     row.Status,
			Location:   defaultStringPtr(row.Location),
		})
	}

	return data, nil
}

func defaultInspectionReportData(report Report) InspectionReportData {
	now := time.Now().UTC()
	title := strings.TrimSpace(report.Title)
	if title == "" {
		title = "巡检报告"
	}
	inspectionTime := now.Format("2006-01-02 15:04:05")
	if !report.EndDate.IsZero() {
		inspectionTime = report.EndDate.Format("2006-01-02 15:04:05")
	}
	return InspectionReportData{
		InspectionName:     title,
		InspectionTime:     inspectionTime,
		Status:             report.Status,
		GeneratedTimestamp: inspectionTime,
		SummaryStats:       InspectionSummaryStats{},
		Devices:            []InspectionDeviceData{},
	}
}

// resolveInspectionTaskName 解析巡检报告展示的「巡检任务名称」：
// 当底层巡检记录带有实际任务/策略名称，且 Report.Title 为空或仅为默认占位词（"巡检报告"/"报表"）时，
// 优先采用巡检记录上的真实任务名称，避免报告中出现「巡检任务名称: 巡检报告」。
func resolveInspectionTaskName(reportTitle string, inspectionRowName *string) string {
	rowName := defaultStringPtr(inspectionRowName)
	title := strings.TrimSpace(reportTitle)
	if rowName != "" && (title == "" || title == "巡检报告" || title == "报表") {
		return rowName
	}
	if title != "" {
		return title
	}
	if rowName != "" {
		return rowName
	}
	return "巡检报告"
}

func defaultGenericReportData(report Report) GenericReportData {
	name := strings.TrimSpace(report.Title)
	if name == "" {
		name = report.ReportType
	}
	rangeValue := formatRange(report.StartDate, report.EndDate)
	generatedBy := ""
	if report.GeneratedBy != nil {
		generatedBy = *report.GeneratedBy
	}
	title := resolveGenericReportTitle(report.ReportType, report.Title, name)
	return GenericReportData{
		ReportType:         report.ReportType,
		ReportTitle:        title,
		ReportName:         name,
		Range:              rangeValue,
		GeneratedBy:        generatedBy,
		GeneratedTimestamp: reportGeneratedTimestamp(report),
		Summary:            map[string]interface{}{},
		Notes:              "",
		Extra:              map[string]interface{}{},
	}
}

func resolveGenericReportTitle(reportType string, reportTitle string, reportName string) string {
	if strings.TrimSpace(reportTitle) != "" {
		return strings.TrimSpace(reportTitle)
	}
	normalized := strings.ToLower(strings.TrimSpace(reportType))
	switch normalized {
	case "inspection_report":
		return "巡检结果报表"
	case "trend", "trend_report", "trend_analysis":
		return "趋势分析报表"
	case "statistics", "statistics_report":
		return "统计报表"
	case "custom", "custom_report":
		return "自定义报表"
	case "alert_report", "alert", "alert_summary":
		return "告警统计报表"
	case "performance_report", "performance":
		return "性能分析报表"
	case "device_summary", "availability", "device_status":
		return "设备汇总报表"
	}
	if strings.TrimSpace(reportName) != "" {
		return strings.TrimSpace(reportName)
	}
	if normalized != "" {
		return reportType
	}
	return "报表"
}

func reportGeneratedTimestamp(report Report) string {
	if report.GeneratedAt != nil && !report.GeneratedAt.IsZero() {
		return report.GeneratedAt.UTC().Format("2006-01-02 15:04:05")
	}
	if !report.EndDate.IsZero() {
		return report.EndDate.Format("2006-01-02 15:04:05")
	}
	if !report.StartDate.IsZero() {
		return report.StartDate.Format("2006-01-02 15:04:05")
	}
	if report.UpdatedAt != nil && !report.UpdatedAt.IsZero() {
		return report.UpdatedAt.UTC().Format("2006-01-02 15:04:05")
	}
	if report.CreatedAt != nil && !report.CreatedAt.IsZero() {
		return report.CreatedAt.UTC().Format("2006-01-02 15:04:05")
	}
	return ""
}

func findPayload(params map[string]interface{}, keys ...string) map[string]interface{} {
	for _, key := range keys {
		if value := toMap(params[key]); len(value) > 0 {
			return value
		}
	}
	custom := toMap(params["custom_config"])
	for _, key := range keys {
		if value := toMap(custom[key]); len(value) > 0 {
			return value
		}
	}
	return map[string]interface{}{}
}

func resolveReportRange(report Report, params map[string]interface{}) (time.Time, time.Time) {
	start := report.StartDate
	end := report.EndDate
	if start.IsZero() || end.IsZero() {
		rangeMap := toMap(params["dateRange"])
		if len(rangeMap) == 0 {
			rangeMap = toMap(params["date_range"])
		}
		if len(rangeMap) > 0 {
			if parsed := parseTime(toString(rangeMap["startDate"])); !parsed.IsZero() {
				start = parsed
			}
			if parsed := parseTime(toString(rangeMap["start_date"])); !parsed.IsZero() {
				start = parsed
			}
			if parsed := parseTime(toString(rangeMap["endDate"])); !parsed.IsZero() {
				end = parsed
			}
			if parsed := parseTime(toString(rangeMap["end_date"])); !parsed.IsZero() {
				end = parsed
			}
		}
	}
	return start, end
}

func parseTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed
	}
	if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return parsed
	}
	if parsed, err := time.Parse("2006-01-02 15:04:05", value); err == nil {
		return parsed
	}
	if parsed, err := time.Parse("2006-01-02", value); err == nil {
		return parsed
	}
	return time.Time{}
}

func parseIDList(value interface{}) []int {
	raw := toSlice(value)
	ids := make([]int, 0, len(raw))
	for _, item := range raw {
		switch v := item.(type) {
		case int:
			ids = append(ids, v)
		case int64:
			ids = append(ids, int(v))
		case float64:
			ids = append(ids, int(v))
		case string:
			if parsed := toInt(v); parsed > 0 {
				ids = append(ids, parsed)
			}
		}
	}
	return ids
}

func availabilityFromStatus(status string) float64 {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "online":
		return 99.9
	case "warning":
		return 95
	case "offline":
		return 0
	case "error":
		return 80
	default:
		return 0
	}
}

func healthScoreFromUsage(cpu float64, mem float64) float64 {
	if cpu <= 0 && mem <= 0 {
		return 0
	}
	value := 100 - (cpu+mem)/2
	if value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return value
}

func formatRange(start time.Time, end time.Time) string {
	if start.IsZero() || end.IsZero() {
		return ""
	}
	return fmt.Sprintf("%s ~ %s", start.Format("2006-01-02"), end.Format("2006-01-02"))
}

// deletedDeviceField 设备身份无从还原时各字段的占位文案。
const deletedDeviceField = "设备已删除"

// markDeletedInspectionDevice 为身份无从还原的设备补上可读标注。快照机制上线前的历史行没有快照，
// 设备一删身份字段全为空，报告若照常输出会是一排空白或「-」，读者只会以为报告坏了。
// 有快照或设备仍在时字段为空就是巡检那一刻未采集到，原样保留：
// 否则同一份历史报告在删设备前后内容不同，违背快照不随删除变化的初衷。
func markDeletedInspectionDevice(device *InspectionDeviceData, deviceID int, identityLost bool) {
	if device == nil || !identityLost {
		return
	}
	if strings.TrimSpace(device.DeviceName) == "" {
		device.DeviceName = fmt.Sprintf("已删除设备（ID %d）", deviceID)
	}
	for _, field := range []*string{
		&device.IPAddress, &device.DeviceType, &device.Vendor,
		&device.Model, &device.SerialNumber, &device.Location,
		&device.SoftwareVersion, &device.PatchVersion, &device.Uptime,
	} {
		if strings.TrimSpace(*field) == "" {
			*field = deletedDeviceField
		}
	}
}

// formatUptimeSeconds 把运行时长（秒）渲染为「N 天 N 小时 N 分钟」。
// 精确到分钟：此前 days>0 只输出天数、hours>0 只输出小时，"12 天" 这种粒度
// 无法判断设备是否刚重启过，运维核对重启时间时必须看到分钟。
// 不足 1 分钟仍显示秒，避免刚重启的设备显示成"0 分钟"。
func formatUptimeSeconds(value *int) string {
	if value == nil || *value <= 0 {
		return ""
	}
	seconds := *value
	days := seconds / 86400
	hours := (seconds % 86400) / 3600
	minutes := (seconds % 3600) / 60

	switch {
	case days > 0:
		return fmt.Sprintf("%d 天 %d 小时 %d 分钟", days, hours, minutes)
	case hours > 0:
		return fmt.Sprintf("%d 小时 %d 分钟", hours, minutes)
	case minutes > 0:
		return fmt.Sprintf("%d 分钟", minutes)
	default:
		return fmt.Sprintf("%d 秒", seconds)
	}
}

func coalesceTime(times ...*time.Time) time.Time {
	for _, item := range times {
		if item != nil && !item.IsZero() {
			return item.UTC()
		}
	}
	return time.Time{}
}

func toMap(value interface{}) map[string]interface{} {
	if value == nil {
		return map[string]interface{}{}
	}
	if result, ok := value.(map[string]interface{}); ok {
		return result
	}
	return map[string]interface{}{}
}

func toSlice(value interface{}) []interface{} {
	if value == nil {
		return []interface{}{}
	}
	if result, ok := value.([]interface{}); ok {
		return result
	}
	return []interface{}{}
}

func toString(value interface{}) string {
	if value == nil {
		return ""
	}
	switch v := value.(type) {
	case string:
		return v
	case []byte:
		return string(v)
	case fmt.Stringer:
		return v.String()
	case float64:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), ".")
	case int:
		return fmt.Sprintf("%d", v)
	case int64:
		return fmt.Sprintf("%d", v)
	case bool:
		if v {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprintf("%v", v)
	}
}

func toInt(value interface{}) int {
	if value == nil {
		return 0
	}
	switch v := value.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case string:
		parsed, _ := strconv.Atoi(strings.TrimSpace(v))
		return parsed
	}
	return 0
}

func toFloat(value interface{}) float64 {
	if value == nil {
		return 0
	}
	switch v := value.(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case string:
		parsed, _ := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return parsed
	}
	return 0
}

func toIntMap(value interface{}) map[string]int {
	raw := toMap(value)
	result := map[string]int{}
	for key, item := range raw {
		result[key] = toInt(item)
	}
	return result
}

func toBool(value interface{}) bool {
	switch v := value.(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "true")
	case int:
		return v != 0
	case int64:
		return v != 0
	case float64:
		return v != 0
	}
	return false
}

func defaultStringPtr(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

func defaultIntPtr(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}

func defaultFloatPtr(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}

// templateRef 是一条巡检记录关联的模板信息，从查询结果里剥离出来，
// 好让覆盖范围推导不依赖查询函数内的局部行类型。
type templateRef struct {
	Name       string
	CheckItems string
	// DeviceTypes 是模板 device_types 列的原始 JSON，决定覆盖范围的全集
	DeviceTypes string
}

// applyTemplateCoverage 推导本次报告的模板归属与覆盖范围。
//
// 三种情形分别处理，区分它们是这段代码的全部意义所在：
//   - 模板信息不可得（历史记录 template_id 为 NULL）：TemplateCount 记 0，
//     渲染层据此整段省略声明。绝不能当成「什么都没查」。
//   - 单一模板：给出模板名与覆盖/未覆盖维度。
//   - 跨模板聚合（报表中心按时间窗口聚合，各设备跑的档位不同）：只报模板种类数，
//     不给覆盖范围——各档位覆盖维度不同，挑任一个来代表全部都是错的。
func applyTemplateCoverage(data *InspectionReportData, refs []templateRef) {
	if data == nil {
		return
	}

	names := make(map[string]templateRef, 4) // 模板名 -> 首次出现的模板引用
	for _, ref := range refs {
		name := strings.TrimSpace(ref.Name)
		if name == "" {
			continue
		}
		if _, seen := names[name]; !seen {
			names[name] = ref
		}
	}

	data.TemplateCount = len(names)
	if len(names) != 1 {
		return
	}
	for name, ref := range names {
		data.TemplateName = name
		data.CoveredMetrics, data.UncoveredMetrics = summarizeTemplateCoverage(
			[]byte(ref.CheckItems), inspection.TemplateDeviceTypes(datatypes.JSON(ref.DeviceTypes)))
	}
}

// checkThresholdEnvelope 对应 details 载荷里的阈值片段，
// 由执行端 thresholdDetailsPayload 写入，各类 kind 共有。
type checkThresholdEnvelope struct {
	Metric    string `json:"metric"`
	Threshold *struct {
		Warning  float64 `json:"warning"`
		Critical float64 `json:"critical"`
		Unit     string  `json:"unit"`
	} `json:"threshold"`
}

// parseCheckThreshold 从 details 载荷里取出本次生效的判定阈值。
//
// 不校验 kind：threshold 字段在 kind=threshold 的纯阈值载荷与各类明细载荷里
// 都存在。metric 为空则视为不可用——没有指标名的阈值无法归入任何维度，
// 报告写出来是「 70/85%」这样的残句。
func parseCheckThreshold(raw *string) *CheckThresholdReport {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	var envelope checkThresholdEnvelope
	if err := json.Unmarshal([]byte(*raw), &envelope); err != nil {
		return nil
	}
	metric := strings.TrimSpace(envelope.Metric)
	if metric == "" || envelope.Threshold == nil {
		return nil
	}
	return &CheckThresholdReport{
		Metric:   metric,
		Warning:  envelope.Threshold.Warning,
		Critical: envelope.Threshold.Critical,
		Unit:     envelope.Threshold.Unit,
	}
}
