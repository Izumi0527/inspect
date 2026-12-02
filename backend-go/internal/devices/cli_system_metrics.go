package devices

import (
	"context"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/your-org/inspect-system/backend-go/internal/devices/cliconn"
	"github.com/your-org/inspect-system/backend-go/internal/snmpmib"
	"github.com/your-org/inspect-system/backend-go/internal/sshutil"
)

// CLISystemMetrics 保存通过只读 CLI 回退采集到的系统指标及来源命令。
type CLISystemMetrics struct {
	CPUUsage    *float64          `json:"cpu_usage,omitempty"`
	MemoryUsage *float64          `json:"memory_usage,omitempty"`
	MemoryTotal *int64            `json:"memory_total,omitempty"`
	MemoryUsed  *int64            `json:"memory_used,omitempty"`
	Temperature *float64          `json:"temperature,omitempty"`
	Sources     map[string]string `json:"sources,omitempty"`
}

var (
	huaweiCPUUsageLineRe = regexp.MustCompile(`(?i)\bcpu\s+usage\s*[:：]\s*(-?\d+(?:\.\d+)?)\s*%`)
	huaweiCPUFiveSecRe   = regexp.MustCompile(`(?i)(?:cpu\s+utilization\s+for\s+)?five\s+seconds\s*[:：]\s*(-?\d+(?:\.\d+)?)\s*%`)
	huaweiCPUTableHdrRe  = regexp.MustCompile(`(?i)\b5sec\b.*\b1min\b|\bcpuname\b`)
	huaweiPercentTokRe   = regexp.MustCompile(`^(-?\d+(?:\.\d+)?)\s*%$`)
	huaweiMemPctRe       = regexp.MustCompile(`(?i)(?:memory\s+using\s+percentage(?:\s+is)?|memory\s+usage|\busage)\s*[:：]\s*(-?\d+(?:\.\d+)?)\s*%`)
	huaweiMemTotalRe     = regexp.MustCompile(`(?i)(?:system\s+total\s+memory(?:\s+is)?|total\s+memory|\btotal)\s*[:：]\s*(-?\d+(?:\.\d+)?)\s*(gbytes|gbyte|gb|mbytes|mbyte|mb|kbytes|kbyte|kb|bytes|byte|b|g|m|k|)\b`)
	huaweiMemUsedRe      = regexp.MustCompile(`(?i)(?:total\s+memory\s+used(?:\s+is)?|used\s+memory|\bused)\s*[:：]\s*(-?\d+(?:\.\d+)?)\s*(gbytes|gbyte|gb|mbytes|mbyte|mb|kbytes|kbyte|kb|bytes|byte|b|g|m|k|)\b`)
	huaweiTempKVRe       = regexp.MustCompile(`(?i)(?:current\s+temperature|temperature|temp)\s*[:：]\s*(-?\d+(?:\.\d+)?)\s*(?:°?\s*c|℃)?\b`)
	huaweiMemUnitMults   = map[string]float64{"": 1, "b": 1, "byte": 1, "bytes": 1, "k": 1024, "kb": 1024, "kbyte": 1024, "kbytes": 1024, "m": 1 << 20, "mb": 1 << 20, "mbyte": 1 << 20, "mbytes": 1 << 20, "g": 1 << 30, "gb": 1 << 30, "gbyte": 1 << 30, "gbytes": 1 << 30}
)

// CollectSystemMetricsViaCLI 在单次 CLI 会话中按需采集华为系设备缺失的 CPU、内存与温度指标。
func CollectSystemMetricsViaCLI(ctx context.Context, target cliconn.Target, vendor string, needCPU, needMemory, needTemperature bool) (*CLISystemMetrics, error) {
	return CollectSystemMetricsViaCLIWithRunner(ctx, target, vendor, needCPU, needMemory, needTemperature, nil, nil, 10*time.Second)
}

// CollectSystemMetricsViaCLIWithRunner 支持注入 hostKeys 与 CLIShellRunner，便于巡检统一复用 TOFU 与单测替身。
func CollectSystemMetricsViaCLIWithRunner(ctx context.Context, target cliconn.Target, vendor string, needCPU, needMemory, needTemperature bool, hostKeys *sshutil.SSHHostKeyStore, runner CLIShellRunner, timeout time.Duration) (*CLISystemMetrics, error) {
	if !snmpmib.IsHuaweiFamilyVendor(vendor) || (!needCPU && !needMemory && !needTemperature) {
		return nil, nil
	}
	commands, cpuIdx, memIdx, envIdx, tempAllIdx := buildHuaweiSystemMetricCommands(needCPU, needMemory, needTemperature)
	if runner == nil {
		runner = cliconn.RunShellCommands
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	outputs, err := runner(ctx, target, commands, hostKeys, timeout)
	if len(outputs) == 0 && err != nil {
		return nil, err
	}
	if metrics := parseHuaweiSystemMetricOutputs(outputs, cpuIdx, memIdx, envIdx, tempAllIdx); metrics != nil || err == nil {
		return metrics, nil
	}
	return nil, err
}

func buildHuaweiSystemMetricCommands(needCPU, needMemory, needTemperature bool) ([]string, int, int, int, int) {
	commands := []string{"screen-length 0 temporary"}
	cpuIdx, memIdx, envIdx, tempAllIdx := -1, -1, -1, -1
	if needCPU {
		cpuIdx, commands = len(commands), append(commands, "display cpu-usage")
	}
	if needMemory {
		memIdx, commands = len(commands), append(commands, "display memory-usage")
	}
	if needTemperature {
		envIdx, tempAllIdx = len(commands), len(commands)+1
		commands = append(commands, "display environment", "display temperature all")
	}
	return commands, cpuIdx, memIdx, envIdx, tempAllIdx
}

func parseHuaweiSystemMetricOutputs(outputs []string, cpuIdx, memIdx, envIdx, tempAllIdx int) *CLISystemMetrics {
	res, hasAny := &CLISystemMetrics{Sources: make(map[string]string)}, false
	if cpuIdx >= 0 && cpuIdx < len(outputs) {
		if val, ok := ParseHuaweiDisplayCPUUsage(outputs[cpuIdx]); ok {
			res.CPUUsage, res.Sources["cpu"], hasAny = val, "display cpu-usage", true
		}
	}
	if memIdx >= 0 && memIdx < len(outputs) {
		if usage, total, used, ok := ParseHuaweiDisplayMemoryUsage(outputs[memIdx]); ok {
			res.MemoryUsage, res.MemoryTotal, res.MemoryUsed = usage, total, used
			res.Sources["memory"], hasAny = "display memory-usage", true
		}
	}
	for i, src := range []string{"display environment", "display temperature all"} {
		if idx := []int{envIdx, tempAllIdx}[i]; idx >= 0 && idx < len(outputs) {
			if temp, ok := ParseHuaweiDisplayTemperature(outputs[idx]); ok {
				res.Temperature, res.Sources["temperature"], hasAny = temp, src, true
				break
			}
		}
	}
	if !hasAny {
		return nil
	}
	return res
}

// ParseHuaweiDisplayCPUUsage 解析华为 VRP `display cpu-usage` 输出（校验 0 <= val <= 100）。
func ParseHuaweiDisplayCPUUsage(output string) (*float64, bool) {
	lines, inTable := cleanedCLILines(output, false), false
	for _, re := range []*regexp.Regexp{huaweiCPUUsageLineRe, huaweiCPUFiveSecRe} {
		for _, line := range lines {
			if m := re.FindStringSubmatch(line); len(m) == 2 {
				if val, ok := parseBoundedFloat(m[1], 0, 100, true); ok {
					return &val, true
				}
			}
		}
	}
	for _, line := range lines {
		if huaweiCPUTableHdrRe.MatchString(line) {
			inTable = true
			continue
		}
		if !inTable {
			continue
		}
		for _, tok := range strings.Fields(line) {
			if m := huaweiPercentTokRe.FindStringSubmatch(tok); len(m) == 2 {
				if val, ok := parseBoundedFloat(m[1], 0, 100, true); ok {
					return &val, true
				}
			}
		}
	}
	return nil, false
}

// ParseHuaweiDisplayMemoryUsage 解析华为 VRP `display memory-usage` 输出，支持多单位换算与一致性校验。
func ParseHuaweiDisplayMemoryUsage(output string) (usage *float64, totalBytes *int64, usedBytes *int64, ok bool) {
	var pctPtr *float64
	var totalPtr, usedPtr *int64
	for _, line := range cleanedCLILines(output, false) {
		if totalPtr == nil {
			totalPtr = matchMemoryBytesLine(huaweiMemTotalRe, line, false)
		}
		if usedPtr == nil {
			usedPtr = matchMemoryBytesLine(huaweiMemUsedRe, line, true)
		}
		if pctPtr == nil {
			if m := huaweiMemPctRe.FindStringSubmatch(line); len(m) == 2 {
				v, valid := parseBoundedFloat(m[1], 0, 100, true)
				if !valid {
					return nil, nil, nil, false
				}
				pctPtr = &v
			}
		}
	}
	if totalPtr != nil && *totalPtr <= 0 {
		totalPtr = nil
	}
	if usedPtr != nil && *usedPtr < 0 {
		usedPtr = nil
	}
	if totalPtr != nil && usedPtr != nil && *usedPtr > *totalPtr {
		return nil, nil, nil, false
	}
	if totalPtr != nil && usedPtr != nil && pctPtr == nil {
		computed := float64(*usedPtr) / float64(*totalPtr) * 100
		pctPtr = &computed
	}
	if pctPtr == nil || *pctPtr < 0 || *pctPtr > 100 {
		return nil, nil, nil, false
	}
	return pctPtr, totalPtr, usedPtr, true
}

// ParseHuaweiDisplayTemperature 解析华为 `display environment` / `display temperature all` 输出（0 < temp < 150 取最大值）。
func ParseHuaweiDisplayTemperature(output string) (*float64, bool) {
	tempCol, statusCol, sawHeader, everSawHeader, maxTemp, kvMax := -1, -1, false, false, 0.0, 0.0
	for _, line := range cleanedCLILines(output, true) {
		if tCol, sCol, isHdr := detectHuaweiTempHeader(line); isHdr {
			tempCol, statusCol, sawHeader, everSawHeader = tCol, sCol, true, true
		} else if sawHeader && isNonTempSectionOrHeader(line) {
			sawHeader, tempCol, statusCol = false, -1, -1
		} else if sawHeader && tempCol >= 0 {
			if val, ok := parseHuaweiTempTableRow(line, tempCol, statusCol); ok && val > maxTemp {
				maxTemp = val
			}
		} else if !everSawHeader {
			if val, ok := parseHuaweiTempKVLine(line); ok && val > kvMax {
				kvMax = val
			}
		}
	}
	if !everSawHeader {
		maxTemp = kvMax
	}
	if maxTemp <= 0 {
		return nil, false
	}
	return &maxTemp, true
}

// IsHuaweiNoTemperatureSensorModel 识别华为系无内置温度传感器的入门级盒式交换机（如 S2700-...-SI、S1700 系列）。
func IsHuaweiNoTemperatureSensorModel(vendor, model string) bool {
	if !snmpmib.IsHuaweiFamilyVendor(vendor) {
		return false
	}
	for _, tok := range strings.Fields(strings.ToUpper(strings.TrimSpace(model))) {
		if tok == "S1700" || strings.HasPrefix(tok, "S1700-") || (strings.HasPrefix(tok, "S2700-") && (strings.Contains(tok, "-SI-") || strings.HasSuffix(tok, "-SI"))) {
			return true
		}
	}
	return false
}

func cleanedCLILines(output string, keepEmpty bool) []string {
	rawLines := strings.Split(output, "\n")
	lines := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if (line == "" && keepEmpty) || !isIgnoredCLIOutputLine(line) {
			lines = append(lines, line)
		}
	}
	return lines
}

func matchMemoryBytesLine(re *regexp.Regexp, line string, allowZero bool) *int64 {
	loc := re.FindStringSubmatchIndex(line)
	if len(loc) != 6 || strings.HasPrefix(strings.TrimSpace(line[loc[3]:]), "%") {
		return nil
	}
	val, err := strconv.ParseFloat(strings.TrimSpace(line[loc[2]:loc[3]]), 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 || (!allowZero && val == 0) {
		return nil
	}
	mult, ok := huaweiMemUnitMults[strings.ToLower(strings.TrimSpace(line[loc[4]:loc[5]]))]
	if !ok || val*mult >= 0x1p63 {
		return nil
	}
	out := int64(math.Round(val * mult))
	return &out
}

func isNonTempSectionOrHeader(line string) bool {
	low := strings.ToLower(line)
	if line == "" || (!strings.Contains(low, "temp") && !strings.Contains(low, "current") && (strings.HasSuffix(line, ":") || strings.HasSuffix(line, "："))) {
		return true
	}
	return !strings.Contains(low, "temp") && !strings.Contains(low, "current") &&
		(strings.Contains(low, "fan") || strings.Contains(low, "power") || strings.Contains(low, "voltage") || strings.Contains(low, "slot")) &&
		(strings.Contains(low, "status") || strings.Contains(low, "state"))
}

func detectHuaweiTempHeader(line string) (tempCol, statusCol int, ok bool) {
	fields := strings.Fields(line)
	tempCol, statusCol, hasMeta := -1, -1, false
	for i, f := range fields {
		low := strings.ToLower(f)
		if (strings.HasPrefix(low, "temp") || strings.HasPrefix(low, "current")) && tempCol == -1 {
			tempCol = i
		} else if low == "status" || low == "state" {
			statusCol, hasMeta = i, true
		} else if low == "sensor" || low == "slot" || low == "pcb" || strings.HasPrefix(low, "lower") || strings.HasPrefix(low, "upper") || strings.HasPrefix(low, "fatal") {
			hasMeta = true
		}
	}
	return tempCol, statusCol, len(fields) >= 3 && tempCol >= 0 && hasMeta
}

func parseHuaweiTempTableRow(line string, tempCol, statusCol int) (float64, bool) {
	fields := strings.Fields(line)
	if len(fields) <= tempCol || (statusCol >= 0 && statusCol < len(fields) && strings.EqualFold(fields[statusCol], "absent")) {
		return 0, false
	}
	return parseBoundedFloat(strings.TrimRight(strings.TrimSpace(fields[tempCol]), "Cc°℃"), 0, 150, false)
}

func parseHuaweiTempKVLine(line string) (float64, bool) {
	low := strings.ToLower(line)
	if strings.Contains(low, "lower") || strings.Contains(low, "upper") || strings.Contains(low, "higher") ||
		strings.Contains(low, "fatal") || strings.Contains(low, "threshold") || strings.Contains(low, "limit") || strings.Contains(low, "warning") {
		return 0, false
	}
	if m := huaweiTempKVRe.FindStringSubmatch(line); len(m) == 2 {
		return parseBoundedFloat(m[1], 0, 150, false)
	}
	return 0, false
}

func parseBoundedFloat(raw string, minVal, maxVal float64, inclusive bool) (float64, bool) {
	val, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		return 0, false
	}
	return val, (inclusive && val >= minVal && val <= maxVal) || (!inclusive && val > minVal && val < maxVal)
}
