package reports

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/your-org/inspect-system/backend-go/internal/inspection"
)

func formatPercent(value float64, precision int) string {
	if precision < 0 {
		precision = 0
	}
	if value < 0 {
		value = 0
	}
	return fmt.Sprintf("%.*f%%", precision, value)
}

func formatPercentByTotal(count int, total int) string {
	if total <= 0 {
		return "0%"
	}
	return formatPercent(float64(count)/float64(total)*100, 1)
}

func formatDurationSeconds(seconds int) string {
	if seconds <= 0 {
		return "0 秒"
	}
	return fmt.Sprintf("%d 秒", seconds)
}

// ---------------------------------------------------------------------------
// 报告展示层中文化映射。数据库与 API 契约仍存英文枚举（switch / huawei /
// pass / completed …），仅在渲染时翻译；未识别的取值原样返回，避免把
// 型号、自定义分类等误翻。网络协议 / 采集方式（ICMP、SNMP、CLI …）按
// 用户约定保留英文原文，只做标准大写规范化。
// ---------------------------------------------------------------------------

// localizeDeviceType 复用 inspection.DeviceTypeLabel 这一份映射。空值保持为空，交给表格的
// 缺失占位（fallbackPDFValue 的「-」）：报告里类型为空与型号、版本为空一样，表示当时没有
// 这项数据，不宜写成「未分类」。
func localizeDeviceType(value string) string {
	if strings.TrimSpace(value) == "" {
		return ""
	}
	return inspection.DeviceTypeLabel(value)
}

func localizeVendor(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "huawei":
		return "华为"
	case "futurematrix", "future_matrix", "future-matrix", "huarong":
		return "FutureMatrix"
	case "cisco":
		return "思科"
	case "ruijie":
		return "锐捷"
	case "zte":
		return "中兴"
	case "h3c":
		return "H3C"
	case "qianxin", "legendsec", "secgate", "nsg":
		return "奇安信"
	case "juniper":
		return "Juniper"
	default:
		return strings.TrimSpace(value)
	}
}

// localizeStatusWord 覆盖巡检执行状态（completed / running …）、设备状态
// （online / offline …）与检查项状态（pass / fail / warning / skip）。两套
// 枚举无键冲突，合并一个字典让所有「状态」列共用一个翻译入口。
func localizeStatusWord(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "pass", "passed", "success", "ok":
		return "通过"
	case "fail", "failed":
		return "失败"
	case "warning", "warn":
		return "警告"
	case "skip", "skipped":
		return "跳过"
	case "not_applicable", "n/a", "na":
		return "不适用"
	case "error":
		return "错误"
	case "completed", "complete", "done":
		return "已完成"
	case "running", "in_progress":
		return "执行中"
	case "pending", "waiting":
		return "待执行"
	case "cancelled", "canceled":
		return "已取消"
	case "timeout":
		return "超时"
	case "online", "active", "up":
		return "在线"
	case "offline", "inactive", "down":
		return "离线"
	case "maintenance":
		return "维护中"
	case "unknown":
		return "未知"
	default:
		return strings.TrimSpace(value)
	}
}

// localizeProtocolTerm 把采集方式 / 协议名规范为标准大写写法（保留英文，
// 不翻译），如 icmp → ICMP、snmp → SNMP。未识别的取值原样返回。
func localizeProtocolTerm(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "icmp":
		return "ICMP"
	case "snmp":
		return "SNMP"
	case "cli":
		return "CLI"
	case "ssh":
		return "SSH"
	case "telnet":
		return "Telnet"
	case "ping":
		return "PING"
	case "http":
		return "HTTP"
	case "https":
		return "HTTPS"
	case "api":
		return "API"
	default:
		return strings.TrimSpace(value)
	}
}

func formatHours(value float64) string {
	if value < 0 {
		value = 0
	}
	return fmt.Sprintf("%.1f小时", value)
}

func formatFloat(value float64, precision int) string {
	return fmt.Sprintf("%.*f", precision, value)
}

func formatSummaryValue(summary map[string]interface{}) string {
	if len(summary) == 0 {
		return "{}"
	}
	orderedKeys := []string{"total", "success", "failed"}
	used := make(map[string]struct{}, len(summary))
	parts := make([]string, 0, len(summary))

	for _, key := range orderedKeys {
		if value, ok := summary[key]; ok {
			parts = append(parts, fmt.Sprintf("'%s': %s", key, formatSummaryItem(value)))
			used[key] = struct{}{}
		}
	}

	keys := make([]string, 0, len(summary))
	for key := range summary {
		if _, ok := used[key]; ok {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("'%s': %s", key, formatSummaryItem(summary[key])))
	}

	return "{" + strings.Join(parts, ", ") + "}"
}

func formatSummaryItem(value interface{}) string {
	switch v := value.(type) {
	case string:
		return fmt.Sprintf("'%s'", v)
	case []byte:
		return fmt.Sprintf("'%s'", string(v))
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32)
	case int, int64, int32, uint, uint64, uint32:
		return fmt.Sprintf("%v", v)
	case bool:
		if v {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprintf("%v", v)
	}
}

// formatValueForReport 用于把复杂结构（map/slice/array）格式化为可读文本，
// 服务于通用报表（GenericReportData）的 Extra 字段展示。
//
// 历史实现把 map/slice 一律 MarshalIndent 成 JSON 直出，趋势报告因此在
// 「补充信息」里出现整页缩进 JSON（英文键名、跨页错位）。现在的策略：
//   - []string 视为「逐行文本」按行拼接（趋势报告的指标/预测/告警行）；
//   - 空集合返回空串，交由 fallbackPDFValue 统一显示占位符，不再出现裸 []；
//   - 其余嵌套结构仍序列化，但超过 reportValueMaxRunes 时截断并标注。
func formatValueForReport(value interface{}) string {
	if value == nil {
		return ""
	}
	switch v := value.(type) {
	case string:
		return v
	case []byte:
		return string(v)
	case []string:
		return strings.Join(v, "\n")
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Map, reflect.Slice, reflect.Array:
		if rv.Len() == 0 {
			return ""
		}
		if raw, err := json.MarshalIndent(value, "", "  "); err == nil {
			return truncateReportValue(string(raw))
		}
	}
	return fmt.Sprintf("%v", value)
}

// reportValueMaxRunes 限制单个 Extra 值在报告中的最大字符数。嵌套结构的
// 文本化结果对读者价值有限，超长时截断并明确标注，避免整页被机器格式占满。
const reportValueMaxRunes = 1200

func truncateReportValue(text string) string {
	runes := []rune(text)
	if len(runes) <= reportValueMaxRunes {
		return text
	}
	return string(runes[:reportValueMaxRunes]) + "…（内容过长，已截断）"
}

// localizeIntMapKeys 用 fn 翻译计数 map 的键（如设备类型分布的
// switch/router → 交换机/路由器）；翻译后键相同的条目数值合并。
func localizeIntMapKeys(values map[string]int, fn func(string) string) map[string]int {
	if len(values) == 0 {
		return values
	}
	out := make(map[string]int, len(values))
	for key, count := range values {
		out[fn(key)] += count
	}
	return out
}

// localizeStrings 返回逐项翻译后的新切片，供 preferred 排序表与翻译后的
// map 键保持一致。
func localizeStrings(values []string, fn func(string) string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		out = append(out, fn(v))
	}
	return out
}

func sortedKeys(values map[string]interface{}) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func sortedIntKeys(values map[string]int) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func sortedKeysByCount(values map[string]int) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		left := values[keys[i]]
		right := values[keys[j]]
		if left == right {
			return keys[i] < keys[j]
		}
		return left > right
	})
	return keys
}

func orderedKeysByPreference(values map[string]int, preferred []string) []string {
	seen := make(map[string]struct{}, len(values))
	keys := make([]string, 0, len(values))
	for _, key := range preferred {
		if _, ok := values[key]; ok {
			keys = append(keys, key)
			seen[key] = struct{}{}
		}
	}

	remaining := make([]string, 0, len(values))
	for key := range values {
		if _, ok := seen[key]; ok {
			continue
		}
		remaining = append(remaining, key)
	}
	sort.Slice(remaining, func(i, j int) bool {
		left := values[remaining[i]]
		right := values[remaining[j]]
		if left == right {
			return remaining[i] < remaining[j]
		}
		return left > right
	})

	return append(keys, remaining...)
}

func normalizeReportTime(primary string, fallback time.Time) string {
	value := strings.TrimSpace(primary)
	if value != "" {
		return value
	}
	if fallback.IsZero() {
		return time.Now().Format("2006-01-02 15:04:05")
	}
	return fallback.Format("2006-01-02 15:04:05")
}

func normalizeReportTitle(title string, fallback string) string {
	value := strings.TrimSpace(title)
	if value != "" {
		return value
	}
	return fallback
}

// ---------------------------------------------------------------------------
// 巡检覆盖范围
// ---------------------------------------------------------------------------

// inspectionDimension 描述一个可巡检维度：Metric 是执行端的分派键，Label 是报告展示名。
type inspectionDimension struct {
	Metric string
	Label  string
}

// inspectionDimensions 是全部可采集维度的清单，顺序即报告中的呈现顺序，
// 与 inspection 包内置检查项的 metric 一一对应（28 项）。
//
// **这是新增 metric 的第五处同步点**：漏加会让该维度既不算覆盖也不算未覆盖，
// 报告的覆盖声明因此失真（外置测试 TestCoverage_BuiltinTemplateCoversItsDeviceTypeFully 守门）。
// 另外四处是 inspection_execution.go 的分派分支、validator.go 的
// validSNMPMetrics、外置测试 builtin_templates_test.go 的两个清单、
// 以及前端 types/index.ts 的 metric 文档注释。
var inspectionDimensions = []inspectionDimension{
	{Metric: "connectivity", Label: "连通性"},
	{Metric: "reachable", Label: "SNMP 可达"},
	{Metric: "cpu", Label: "CPU"},
	{Metric: "memory", Label: "内存"},
	{Metric: "disk_usage", Label: "磁盘使用率"},
	{Metric: "flash_usage", Label: "Flash 存储"},
	{Metric: "board_status", Label: "单板状态"},
	{Metric: "fan_status", Label: "风扇状态"},
	{Metric: "power_status", Label: "电源状态"},
	{Metric: "stack_status", Label: "堆叠状态"},
	{Metric: "temperature", Label: "温度"},
	{Metric: "uptime", Label: "运行时长"},
	{Metric: "interface", Label: "接口状态"},
	{Metric: "interface_utilization", Label: "接口利用率"},
	{Metric: "interface_errors", Label: "接口错包率"},
	{Metric: "interface_discards", Label: "接口丢弃率"},
	{Metric: "interface_admin_status", Label: "接口管理状态"},
	{Metric: "interface_duplex", Label: "接口双工模式"},
	{Metric: "interface_broadcast", Label: "接口非单播包率"},
	{Metric: "bandwidth", Label: "带宽吞吐量"},
	{Metric: "poe", Label: "PoE 供电"},
	{Metric: "optical_power", Label: "光模块光功率"},
	{Metric: "bgp_peers", Label: "BGP 邻居"},
	{Metric: "vlan_status", Label: "VLAN 与转发表"},
	{Metric: "firmware_version", Label: "固件版本"},
	{Metric: "lldp_neighbors", Label: "LLDP 邻居"},
	{Metric: "stp_status", Label: "生成树状态"},
	{Metric: "config_save_status", Label: "配置保存状态"},
}

const (
	checkDomainConnectivity = "连通与可达性"
	checkDomainHealth       = "硬件与系统健康"
	checkDomainPerformance  = "端口与链路性能"
	checkDomainCompliance   = "配置与安全合规"
)

var inspectionCategoryOrder = []string{
	checkDomainConnectivity,
	checkDomainHealth,
	checkDomainPerformance,
	checkDomainCompliance,
}

var metricDomainMap = map[string]string{
	"connectivity":           checkDomainConnectivity,
	"reachable":              checkDomainConnectivity,
	"lldp_neighbors":         checkDomainConnectivity,
	"cpu":                    checkDomainHealth,
	"memory":                 checkDomainHealth,
	"disk_usage":             checkDomainHealth,
	"flash_usage":            checkDomainHealth,
	"board_status":           checkDomainHealth,
	"fan_status":             checkDomainHealth,
	"power_status":           checkDomainHealth,
	"stack_status":           checkDomainHealth,
	"temperature":            checkDomainHealth,
	"uptime":                 checkDomainHealth,
	"poe":                    checkDomainHealth,
	"optical_power":          checkDomainHealth,
	"stp_status":             checkDomainHealth,
	"firmware_version":       checkDomainHealth,
	"interface":              checkDomainPerformance,
	"interface_utilization":  checkDomainPerformance,
	"interface_errors":       checkDomainPerformance,
	"interface_discards":     checkDomainPerformance,
	"interface_admin_status": checkDomainPerformance,
	"interface_duplex":       checkDomainPerformance,
	"interface_broadcast":    checkDomainPerformance,
	"bandwidth":              checkDomainPerformance,
	"bgp_peers":              checkDomainPerformance,
	"vlan_status":            checkDomainPerformance,
	"config_save_status":     checkDomainCompliance,
}

// mapExplicitCheckCategory 将模板/结果中的 category 字段归一到四大运维域。
func mapExplicitCheckCategory(category string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "connectivity", "连通", "连通性", "可达", checkDomainConnectivity:
		return checkDomainConnectivity, true
	case "health", "hardware", "硬件", "系统健康", checkDomainHealth:
		return checkDomainHealth, true
	case "performance", "interface", "port", "性能", "端口", "链路", checkDomainPerformance:
		return checkDomainPerformance, true
	case "security", "compliance", "config", "配置", "安全", "合规", checkDomainCompliance:
		return checkDomainCompliance, true
	default:
		return "", false
	}
}

// resolveCheckDomain 将检查项归入四大运维域：优先匹配显式 category，
// 其次按 metric 精确映射，最后用协议类型与名称关键字兜底。
func resolveCheckDomain(category, checkName, checkType, metric string) string {
	if mapped, ok := mapExplicitCheckCategory(category); ok {
		return mapped
	}
	if mapped, ok := metricDomainMap[strings.ToLower(strings.TrimSpace(metric))]; ok {
		return mapped
	}
	return resolveCheckDomainByKeywords(checkName, checkType)
}

func resolveCheckDomainByKeywords(checkName, checkType string) string {
	typ := strings.ToLower(strings.TrimSpace(checkType))
	if typ == "icmp" || typ == "ping" {
		return checkDomainConnectivity
	}
	key := strings.ToLower(strings.TrimSpace(checkName + " " + checkType))
	switch {
	case containsAnyKeyword(key, "bgp"):
		return checkDomainPerformance
	case containsAnyKeyword(key, "连通", "可达", "ping", "icmp", "lldp"):
		return checkDomainConnectivity
	case containsAnyKeyword(key, "配置", "保存", "备份", "config", "security", "合规", "安全", "凭据", "认证", "acl", "基线"):
		return checkDomainCompliance
	case containsAnyKeyword(key, "接口", "端口", "interface", "port", "带宽", "bandwidth", "利用率", "错包", "丢弃", "丢包", "双工", "非单播", "广播", "vlan", "转发表"):
		return checkDomainPerformance
	case containsAnyKeyword(key, "cpu", "内存", "memory", "磁盘", "disk", "flash", "存储", "温度", "temperature", "风扇", "fan", "电源", "power", "单板", "board", "堆叠", "stack", "irf", "poe", "光模块", "光功率", "optical", "stp", "生成树", "运行", "uptime", "固件", "firmware", "版本"):
		return checkDomainHealth
	case typ == "ssh" || typ == "http" || typ == "script":
		return checkDomainCompliance
	default:
		return checkDomainHealth
	}
}

func containsAnyKeyword(text string, keywords ...string) bool {
	for _, kw := range keywords {
		if strings.Contains(text, kw) {
			return true
		}
	}
	return false
}

// coverageUniverse 返回覆盖范围的全集（维度键集合）：模板声明的各可巡检设备类型
// 的内置维度之并集。模板按设备类型划分后，「路由器模板不含 PoE」不代表「PoE 未核查」，
// 而是路由器本就没有这一项。没有声明可巡检类型（未声明类型的存量模板）时返回 nil，
// 表示以全部维度为全集。
func coverageUniverse(deviceTypes []string) map[string]bool {
	var universe map[string]bool
	for _, deviceType := range deviceTypes {
		keys := inspection.BuiltinMetricsForDeviceType(deviceType)
		if len(keys) == 0 {
			continue
		}
		if universe == nil {
			universe = make(map[string]bool, len(inspectionDimensions))
		}
		for _, key := range keys {
			universe[key] = true
		}
	}
	return universe
}

// summarizeTemplateCoverage 从巡检模板的 check_items 推导本次覆盖与未覆盖的维度，
// deviceTypes 是模板声明的适用设备类型，决定覆盖范围的全集（见 coverageUniverse）。
//
// 覆盖范围取自模板定义而非执行结果，这是刻意的：覆盖范围要回答的是「这个模板
// 打算查什么」，某一项执行失败或跳过仍属于覆盖范围内（只是没查成，那由异常清单
// 负责呈现）。inspection_results 表也确实没有 metric 列，无从反推。
//
// 读不到模板信息时返回空，由渲染层跳过覆盖范围声明——绝不能把「读不到模板」
// 当成「什么都没查」，那会让历史报告（template_id 为 NULL）平白多出一句
// 「全部维度未核查」，比不写更误导。
func summarizeTemplateCoverage(checkItems []byte, deviceTypes []string) (covered []string, uncovered []string) {
	if len(checkItems) == 0 {
		return nil, nil
	}

	var items []map[string]interface{}
	if err := json.Unmarshal(checkItems, &items); err != nil || len(items) == 0 {
		return nil, nil
	}

	present := make(map[string]bool, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		// enabled 缺失视为启用（与执行端 filterEnabledCheckItems 的口径一致）；
		// 显式停用的项不会被执行，算进覆盖范围就等于声称查过了。
		if enabled, ok := item["enabled"].(bool); ok && !enabled {
			continue
		}
		if key := inspection.CheckItemDimensionKey(item); key != "" {
			present[key] = true
		}
	}

	universe := coverageUniverse(deviceTypes)
	covered = make([]string, 0, len(inspectionDimensions))
	uncovered = make([]string, 0, len(inspectionDimensions))
	for _, dim := range inspectionDimensions {
		if present[dim.Metric] {
			covered = append(covered, dim.Label)
			continue
		}
		// 全集之外的维度（该类设备本就没有）既不算覆盖也不算未覆盖；
		// 模板里额外加入的项已在上一分支计入覆盖，不受全集限制。
		if universe != nil && !universe[dim.Metric] {
			continue
		}
		uncovered = append(uncovered, dim.Label)
	}
	// 模板存在但没有任何一项落在已知维度上，与读不到模板同样处理：
	// 此时 uncovered 会是全部 19 项，输出出去就是那句误导性的免责声明。
	if len(covered) == 0 {
		return nil, nil
	}
	return covered, uncovered
}
