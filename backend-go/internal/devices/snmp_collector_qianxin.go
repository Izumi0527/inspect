package devices

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gosnmp/gosnmp"
	"github.com/your-org/inspect-system/backend-go/internal/snmpmib"
)

const (
	qianxinBytesPerMB          = int64(1024 * 1024)
	qianxinMaxDiskCapacityMB   = math.MaxInt64 / (1024 * 1024)
	qianxinMaxNumericStringLen = 32
	qianxinMaxNumericStringAbs = 1e15
	qianxinMaxTextRunes        = 128
)

var qianxinDecimalPattern = regexp.MustCompile(`^[+-]?(?:\d+\.?\d*|\.\d+)$`)

type qianxinCollectCtx struct {
	client   snmpClient
	metrics  *SNMPMetrics
	registry *snmpmib.Registry
	diag     *SNMPCollectionDiagnostics
}

type qianxinDiskSpec struct {
	mount   string
	diagID  string
	capID   string
	usageID string
}

var qianxinDiskSpecs = []qianxinDiskSpec{
	{
		mount:   "CFDisk",
		diagID:  "qianxin_nsg_cf_disk",
		capID:   "qianxin_nsg_cf_disk_capacity",
		usageID: "qianxin_nsg_cf_disk_usage",
	},
	{
		mount:   "HardDisk",
		diagID:  "qianxin_nsg_hard_disk",
		capID:   "qianxin_nsg_hard_disk_capacity",
		usageID: "qianxin_nsg_hard_disk_usage",
	},
}

// collectQianxinSystemName 先采集标准 sysName.0；为空时回退读取奇安信私有 deviceName。
func collectQianxinSystemName(ctx qianxinCollectCtx) {
	if ctx.client == nil || ctx.metrics == nil || ctx.registry == nil {
		return
	}
	if name := readQianxinDecodedText(ctx.client, ctx.registry.Common.System.SysName.OID); name != "" {
		ctx.metrics.SysName = &name
		return
	}
	deviceNameOID := qianxinCatalogOIDMap(ctx.registry, "identity")["qianxin_nsg_device_name"]
	if name := readQianxinDecodedText(ctx.client, deviceNameOID); name != "" {
		ctx.metrics.SysName = &name
	}
}

// collectQianxinDiskStorage 从奇安信私有 disk 目录采集 CFDisk 与 HardDisk 容量及使用率。
func collectQianxinDiskStorage(ctx qianxinCollectCtx) {
	if ctx.client == nil || ctx.metrics == nil || ctx.registry == nil {
		return
	}
	oidByID := qianxinCatalogOIDMap(ctx.registry, "disk")
	for _, spec := range qianxinDiskSpecs {
		capOID := oidByID[spec.capID]
		if capOID == "" || oidByID[spec.usageID] == "" {
			continue
		}
		start, probe := time.Now(), newDiagnosticSNMPClient(ctx.client)
		disk, ok := readQianxinSingleDisk(probe, spec, oidByID)
		recordCandidateDiagnostic(ctx.diag, "host_storage", spec.diagID, "get", capOID, ok, probe, time.Since(start))
		if ok {
			ctx.metrics.Disks = append(ctx.metrics.Disks, disk)
		}
	}
}

func readQianxinSingleDisk(client snmpClient, spec qianxinDiskSpec, oidByID map[string]string) (DiskMetrics, bool) {
	capPDU, ok := readQianxinScalarPDU(client, oidByID[spec.capID])
	if !ok {
		return DiskMetrics{}, false
	}
	usagePDU, ok := readQianxinScalarPDU(client, oidByID[spec.usageID])
	if !ok {
		return DiskMetrics{}, false
	}
	capMB, ok1 := numericPDUValue(capPDU)
	usage, ok2 := numericPDUValue(usagePDU)
	if !ok1 || !ok2 || capMB <= 0 || capMB > float64(qianxinMaxDiskCapacityMB) || usage < 0 || usage > 100 {
		return DiskMetrics{}, false
	}
	units := int64(capMB)
	if units <= 0 || units > qianxinMaxDiskCapacityMB {
		return DiskMetrics{}, false
	}
	total := units * qianxinBytesPerMB
	return DiskMetrics{Mount: spec.mount, TotalBytes: total, UsedBytes: calculateUsedBytes(total, usage)}, true
}

func readQianxinScalarPDU(client snmpClient, oid string) (gosnmp.SnmpPDU, bool) {
	if oid == "" {
		return gosnmp.SnmpPDU{}, false
	}
	packet, err := client.Get([]string{oid})
	if err != nil || packet == nil {
		return gosnmp.SnmpPDU{}, false
	}
	for _, variable := range packet.Variables {
		if !isNoSuchPDU(variable) {
			return variable, true
		}
	}
	return gosnmp.SnmpPDU{}, false
}

func readQianxinDecodedText(client snmpClient, oid string) string {
	pdu, ok := readQianxinScalarPDU(client, oid)
	if !ok {
		return ""
	}
	return decodeQianxinText(pdu.Value)
}

// enrichQianxinComponentNames 为奇安信缺失实体名称的风扇与电源回填私有描述/名称。
func enrichQianxinComponentNames(client snmpClient, components []ComponentStatusMetrics, registry *snmpmib.Registry) {
	if client == nil || len(components) == 0 || registry == nil {
		return
	}
	needFan, needPower := qianxinNeededComponentKinds(components)
	if !needFan && !needPower {
		return
	}
	oidByID := qianxinCatalogOIDMap(registry, "environment")
	fanDescByIdx := walkQianxinStringColumnIfNeeded(client, oidByID["qianxin_nsg_fan_desc"], needFan)
	powerName := ""
	if needPower {
		powerName = readQianxinDecodedText(client, oidByID["qianxin_nsg_power_name"])
	}
	applyQianxinComponentNames(components, fanDescByIdx, powerName)
}

func qianxinNeededComponentKinds(components []ComponentStatusMetrics) (needFan, needPower bool) {
	for _, comp := range components {
		if !needsQianxinComponentName(comp) {
			continue
		}
		needFan = needFan || comp.Kind == "fan"
		needPower = needPower || comp.Kind == "power"
	}
	return needFan, needPower
}

func applyQianxinComponentNames(components []ComponentStatusMetrics, fanDescByIdx map[string]string, powerName string) {
	for i := range components {
		comp := &components[i]
		if !needsQianxinComponentName(*comp) {
			continue
		}
		idx := strings.TrimSpace(comp.Index)
		if comp.Kind == "fan" && fanDescByIdx[idx] != "" {
			comp.Name = fanDescByIdx[idx]
		} else if comp.Kind == "power" && powerName != "" {
			comp.Name = powerName
		}
	}
}

func needsQianxinComponentName(comp ComponentStatusMetrics) bool {
	name, idx := strings.TrimSpace(comp.Name), strings.TrimSpace(comp.Index)
	return name == "" || (idx != "" && name == fmt.Sprintf("%s %s", kindLabelZH(comp.Kind), idx))
}

func walkQianxinStringColumnIfNeeded(client snmpClient, oid string, needed bool) map[string]string {
	if !needed || oid == "" {
		return nil
	}
	rows, err := client.BulkWalkAll(oid)
	if err != nil || len(rows) == 0 {
		return nil
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		idx := extractOIDIndexSuffix(row.Name, oid)
		text := decodeQianxinText(row.Value)
		if idx != "" && text != "" {
			out[idx] = text
		}
	}
	return out
}

func decodeQianxinText(value any) string {
	text := decodeSNMPTextValue(value)
	if strings.TrimSpace(text) == "" {
		text = formatSNMPValue(value)
	}
	return sanitizeQianxinText(text, qianxinMaxTextRunes)
}

func sanitizeQianxinText(raw string, maxRunes int) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || r == utf8.RuneError {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" || isGenericModelPlaceholder(cleaned) {
		return ""
	}
	runes := []rune(cleaned)
	if maxRunes > 0 && len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes]))
	}
	return cleaned
}

func qianxinCatalogOIDMap(registry *snmpmib.Registry, category string) map[string]string {
	entries := registry.CatalogEntries("qianxin", category)
	out := make(map[string]string, len(entries))
	for _, entry := range entries {
		if oid := strings.TrimSpace(entry.OID); oid != "" {
			out[entry.ID] = oid
		}
	}
	return out
}

// parseNumericSNMPString 解析纯数字或带单个单位后缀（% / ℃ / °C / C）的 SNMP OctetString。
func parseNumericSNMPString(raw any) (float64, bool) {
	text := strings.TrimSpace(strings.Trim(decodeSNMPTextValue(raw), "\x00"))
	if text == "" || len(text) > qianxinMaxNumericStringLen {
		return 0, false
	}
	for _, suffix := range []string{"%", "℃", "°C", "C"} {
		if strings.HasSuffix(text, suffix) {
			text = strings.TrimSpace(strings.TrimSuffix(text, suffix))
			break
		}
	}
	if !qianxinDecimalPattern.MatchString(text) {
		return 0, false
	}
	val, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || math.Abs(val) > qianxinMaxNumericStringAbs {
		return 0, false
	}
	return val, true
}
