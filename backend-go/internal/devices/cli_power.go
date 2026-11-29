package devices

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/your-org/inspect-system/backend-go/internal/devices/cliconn"
	"github.com/your-org/inspect-system/backend-go/internal/snmpmib"
	"github.com/your-org/inspect-system/backend-go/internal/sshutil"
)

// CLIShellRunner 定义交互式 CLI 只读命令执行器签名，便于在巡检和单测中注入替身。
type CLIShellRunner func(ctx context.Context, target cliconn.Target, commands []string, hostKeys *sshutil.SSHHostKeyStore, timeout time.Duration) ([]string, error)

// BuildDeviceCLITarget 根据设备台账构建可用于交互式 CLI 采集的连接目标；
// 未启用 CLI 或缺少可用用户名时返回 false。
func BuildDeviceCLITarget(device *Device) (cliconn.Target, bool) {
	if device == nil {
		return cliconn.Target{}, false
	}
	host := strings.TrimSpace(device.IPAddress)
	if host == "" {
		return cliconn.Target{}, false
	}

	cliProto := strings.ToLower(strings.TrimSpace(trimmedDeref(device.CliProtocol)))
	if cliProto == "none" {
		return cliconn.Target{}, false
	}

	sshUser := trimmedDeref(device.SshUsername)
	telnetUser := trimmedDeref(device.TelnetUsername)

	if cliProto == "ssh" || (cliProto == "" && sshUser != "") {
		if sshUser == "" {
			return cliconn.Target{}, false
		}
		port := 22
		if device.SshPort != nil && *device.SshPort > 0 {
			port = *device.SshPort
		}
		privateKey, keyPassphrase := device.SSHKeyCredentials()
		return cliconn.Target{
			DeviceID:      device.ID,
			Protocol:      "ssh",
			Host:          host,
			Port:          port,
			Username:      sshUser,
			Password:      rawDeref(device.SshPassword),
			PrivateKey:    privateKey,
			KeyPassphrase: keyPassphrase,
		}, true
	}

	if cliProto == "telnet" || (cliProto == "" && sshUser == "" && telnetUser != "") {
		if telnetUser == "" {
			return cliconn.Target{}, false
		}
		port := 23
		if device.TelnetPort != nil && *device.TelnetPort > 0 {
			port = *device.TelnetPort
		}
		return cliconn.Target{
			DeviceID:       device.ID,
			Protocol:       "telnet",
			Host:           host,
			Port:           port,
			Username:       telnetUser,
			Password:       rawDeref(device.TelnetPassword),
			EnablePassword: rawDeref(device.EnablePassword),
		}, true
	}

	return cliconn.Target{}, false
}

// CollectPowerComponentsViaCLI 使用硬编码只读命令白名单通过 CLI 回退采集设备电源状态。
// 优先返回 display power 解析结果，为空时对华为/FutureMatrix 回退解析 display device。
func CollectPowerComponentsViaCLI(
	ctx context.Context,
	device *Device,
	effectiveVendor string,
	hostKeys *sshutil.SSHHostKeyStore,
	runner CLIShellRunner,
	timeout time.Duration,
) ([]ComponentStatusMetrics, string, error) {
	if device == nil {
		return nil, "", nil
	}
	vendor := strings.TrimSpace(effectiveVendor)
	if vendor == "" {
		vendor = strings.TrimSpace(device.Vendor)
	}

	var commands []string
	isHuaweiFamily := snmpmib.IsHuaweiFamilyVendor(vendor)
	isH3C := isH3CVendor(vendor)
	switch {
	case isHuaweiFamily:
		commands = []string{"screen-length 0 temporary", "display power", "display device"}
	case isH3C:
		commands = []string{"screen-length disable", "display power"}
	default:
		return nil, "", nil
	}

	target, ok := BuildDeviceCLITarget(device)
	if !ok {
		return nil, "", nil
	}
	if runner == nil {
		runner = cliconn.RunShellCommands
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	outputs, err := runner(ctx, target, commands, hostKeys, timeout)
	if len(outputs) == 0 && err != nil {
		return nil, "", err
	}

	if isHuaweiFamily {
		if len(outputs) > 1 {
			if comps := ParseHuaweiDisplayPower(outputs[1]); len(comps) > 0 {
				return comps, "display power", nil
			}
		}
		if len(outputs) > 2 {
			if comps := ParseHuaweiDisplayDevicePower(outputs[2]); len(comps) > 0 {
				return comps, "display device", nil
			}
		}
	} else if isH3C && len(outputs) > 1 {
		if comps := ParseH3CDisplayPower(outputs[1]); len(comps) > 0 {
			return comps, "display power", nil
		}
	}

	if err != nil {
		return nil, "", err
	}
	return nil, "", nil
}

// ParseHuaweiDisplayPower 解析华为 VRP `display power` 输出为标准电源部件状态。
func ParseHuaweiDisplayPower(output string) []ComponentStatusMetrics {
	lines := strings.Split(output, "\n")
	out := make([]ComponentStatusMetrics, 0)

	for _, rawLine := range lines {
		line := strings.TrimSpace(strings.TrimRight(rawLine, "\r"))
		if isIgnoredCLIOutputLine(line) || isHuaweiPowerHeaderLine(line) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}

		slot, powerID, rest, ok := splitHuaweiPowerFields(fields)
		if !ok {
			continue
		}

		state, label, level, matched := resolveHuaweiDisplayPowerTokens(rest)
		if !matched {
			continue
		}

		index, name := formatPowerComponentIdentity(slot, powerID)
		stateVal := state
		out = append(out, ComponentStatusMetrics{
			Index:       index,
			Name:        name,
			Kind:        "power",
			State:       &stateVal,
			StatusLabel: label,
			StatusLevel: level,
		})
	}
	return out
}

// ParseHuaweiDisplayDevicePower 解析华为 VRP `display device` 输出：
// 优先提取独立电源子行（PWR/POWER/PSU/PAC/PDC），无独立电源子行时提取固定内置电源主槽位行（Sub == "-"）。
func ParseHuaweiDisplayDevicePower(output string) []ComponentStatusMetrics {
	lines := strings.Split(output, "\n")
	subRows := make([]ComponentStatusMetrics, 0)
	builtinRows := make([]ComponentStatusMetrics, 0)
	currentSlot := ""

	for _, rawLine := range lines {
		line := strings.TrimSpace(strings.TrimRight(rawLine, "\r"))
		if isIgnoredCLIOutputLine(line) || isHuaweiDeviceHeaderLine(line) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}

		slot, sub, rest, updatedSlot, ok := parseDisplayDeviceRowPrefix(fields, currentSlot)
		if !ok {
			continue
		}
		currentSlot = updatedSlot

		typeTok := ""
		if len(rest) > 0 {
			typeTok = rest[0]
		}

		// Sub == "-" 始终代表主槽位整机行（即使型号名含 PWR 如 S5720-28P-PWR-LI-AC），
		// 仅非 "-" 子行才按独立电源子卡匹配，避免把整机主行误判为独立电源子行。
		if sub != "-" && (containsPowerSubKeyword(sub) || containsPowerSubKeyword(typeTok)) {
			state, label, level, matched := resolveDisplayDevicePowerState(rest, true)
			if !matched {
				continue
			}
			index, name := formatPowerComponentIdentity(slot, sub)
			stateVal := state
			subRows = append(subRows, ComponentStatusMetrics{
				Index:       index,
				Name:        name,
				Kind:        "power",
				State:       &stateVal,
				StatusLabel: label,
				StatusLevel: level,
			})
			continue
		}

		if sub == "-" && slot != "" && hasExplicitPowerColumn(rest) && IsHuaweiBuiltinFixedPowerModel("huawei", typeTok) {
			state, label, level, matched := resolveDisplayDevicePowerState(rest, false)
			if !matched {
				continue
			}
			stateVal := state
			builtinRows = append(builtinRows, ComponentStatusMetrics{
				Index:       fmt.Sprintf("slot-%s-builtin", slot),
				Name:        fmt.Sprintf("槽位 %s · 内置电源", slot),
				Kind:        "power",
				State:       &stateVal,
				StatusLabel: label,
				StatusLevel: level,
			})
		}
	}

	if len(subRows) > 0 {
		return subRows
	}
	return builtinRows
}

// ParseH3CDisplayPower 解析 H3C Comware `display power` 输出。
func ParseH3CDisplayPower(output string) []ComponentStatusMetrics {
	lines := strings.Split(output, "\n")
	out := make([]ComponentStatusMetrics, 0)
	currentSlot := ""

	for _, rawLine := range lines {
		line := strings.TrimSpace(strings.TrimRight(rawLine, "\r"))
		if isIgnoredCLIOutputLine(line) || isH3CPowerHeaderLine(line) {
			continue
		}
		if slot, ok := parseH3CSlotHeader(line); ok {
			currentSlot = slot
			continue
		}

		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		powerID := fields[0]
		if !isLikelyPowerID(powerID) {
			continue
		}

		state, label, level, matched := resolveH3CDisplayPowerTokens(fields[1:])
		if !matched {
			continue
		}

		index, name := formatH3CPowerIdentity(currentSlot, powerID)
		stateVal := state
		out = append(out, ComponentStatusMetrics{
			Index:       index,
			Name:        name,
			Kind:        "power",
			State:       &stateVal,
			StatusLabel: label,
			StatusLevel: level,
		})
	}
	return out
}

// IsHuaweiBuiltinFixedPowerModel 判断型号是否属于华为/FutureMatrix 不可插拔内置固定电源机型。
// 框式及明确支持可插拔电源的系列（-EI/-HI/-SI/S5736/S5731/S5732/S6720/S6730/S770/S970/S1270）显式排除。
func IsHuaweiBuiltinFixedPowerModel(vendor, model string) bool {
	if !snmpmib.IsHuaweiFamilyVendor(vendor) {
		return false
	}
	upper := strings.ToUpper(strings.TrimSpace(model))
	if upper == "" {
		return false
	}

	excludedKeywords := []string{
		"-EI", "-HI", "-SI",
		"S5736", "S5731", "S5732",
		"S6720", "S6730",
		"S770", "S970", "S1270",
	}
	for _, kw := range excludedKeywords {
		if strings.Contains(upper, kw) {
			return false
		}
	}

	for _, tok := range strings.Fields(upper) {
		if matchHuaweiBuiltinFixedModelToken(tok) {
			return true
		}
	}
	return false
}

func matchHuaweiBuiltinFixedModelToken(tok string) bool {
	switch {
	case strings.HasPrefix(tok, "S5720S-") && strings.Contains(tok[len("S5720S-"):], "-LI"):
		return true
	case strings.HasPrefix(tok, "S5720-") && strings.Contains(tok[len("S5720-"):], "-LI"):
		return true
	case strings.HasPrefix(tok, "S5700S-") && strings.Contains(tok[len("S5700S-"):], "-LI"):
		return true
	case strings.HasPrefix(tok, "S5700-") && strings.Contains(tok[len("S5700-"):], "-LI"):
		return true
	case strings.HasPrefix(tok, "S5735S-L"), strings.HasPrefix(tok, "S5735-L"):
		return true
	case strings.HasPrefix(tok, "S2700"), strings.HasPrefix(tok, "S2720"), strings.HasPrefix(tok, "S2750"):
		return true
	case strings.HasPrefix(tok, "S3700-") && strings.Contains(tok[len("S3700-"):], "-LI"):
		return true
	case strings.HasPrefix(tok, "S300-"):
		return true
	default:
		return false
	}
}

func isH3CVendor(vendor string) bool {
	if reg, err := snmpmib.DefaultRegistry(); err == nil && reg != nil {
		if reg.ResolveVendor(vendor) == "h3c" {
			return true
		}
	}
	norm := normalizeCollectorToken(vendor)
	return norm == "h3c" || norm == "h3c_comware"
}

func trimmedDeref(ptr *string) string {
	if ptr == nil {
		return ""
	}
	return strings.TrimSpace(*ptr)
}

func rawDeref(ptr *string) string {
	if ptr == nil {
		return ""
	}
	return *ptr
}

func isIgnoredCLIOutputLine(line string) bool {
	if line == "" {
		return true
	}
	if strings.HasPrefix(line, "<") || strings.HasPrefix(line, "[") {
		return true
	}
	if strings.Contains(line, "__INSPECT_END_") || strings.Contains(line, "__CMD_END_") {
		return true
	}
	if isSeparatorLine(line) {
		return true
	}
	lower := strings.ToLower(line)
	if line == "^" || strings.HasPrefix(lower, "error:") ||
		strings.Contains(lower, "unrecognized command") ||
		strings.Contains(lower, "wrong parameter") ||
		strings.Contains(lower, "incomplete command") ||
		strings.Contains(lower, "too many parameters") ||
		strings.HasPrefix(lower, "% ") {
		return true
	}
	return false
}

func isSeparatorLine(line string) bool {
	hasDashOrEq := false
	for _, r := range line {
		switch r {
		case '-', '=', '+', ' ':
			if r == '-' || r == '=' {
				hasDashOrEq = true
			}
		default:
			return false
		}
	}
	return hasDashOrEq
}

func isHuaweiPowerHeaderLine(line string) bool {
	lower := strings.ToLower(line)
	return strings.Contains(lower, "powerid") || (strings.Contains(lower, "online") && strings.Contains(lower, "state"))
}

func isHuaweiDeviceHeaderLine(line string) bool {
	lower := strings.ToLower(line)
	if strings.HasSuffix(lower, "device status:") {
		return true
	}
	return strings.Contains(lower, "online") && strings.Contains(lower, "power") && strings.Contains(lower, "status")
}

func isH3CPowerHeaderLine(line string) bool {
	lower := strings.ToLower(line)
	return strings.Contains(lower, "powerid") && strings.Contains(lower, "state")
}

func parseH3CSlotHeader(line string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(line))
	if !strings.HasSuffix(lower, ":") {
		return "", false
	}
	var prefix string
	switch {
	case strings.HasPrefix(lower, "slot "):
		prefix = "slot "
	case strings.HasPrefix(lower, "chassis "):
		prefix = "chassis "
	default:
		return "", false
	}
	slotPart := strings.TrimSpace(strings.TrimSuffix(lower[len(prefix):], ":"))
	if !isPureDigits(slotPart) {
		return "", false
	}
	return slotPart, true
}

func isPureDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isLikelyPowerID(tok string) bool {
	if isPureDigits(tok) {
		return true
	}
	upper := strings.ToUpper(strings.TrimSpace(tok))
	for _, prefix := range []string{"PWR", "POWER", "PSU", "PAC", "PDC"} {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

func containsPowerSubKeyword(tok string) bool {
	upper := strings.ToUpper(strings.TrimSpace(tok))
	if upper == "" || upper == "-" {
		return false
	}
	for _, kw := range []string{"PWR", "POWER", "PSU", "PAC", "PDC"} {
		if strings.Contains(upper, kw) {
			return true
		}
	}
	return false
}

func splitHuaweiPowerFields(fields []string) (slot, powerID string, rest []string, ok bool) {
	if len(fields) >= 3 && isPureDigits(fields[0]) && isLikelyPowerID(fields[1]) &&
		(isHuaweiPowerOnlineOrStateToken(fields[2]) || (len(fields) >= 4 && isHuaweiPowerOnlineOrStateToken(fields[3]))) {
		return fields[0], fields[1], fields[2:], true
	}
	if len(fields) >= 2 && isLikelyPowerID(fields[0]) && isHuaweiPowerOnlineOrStateToken(fields[1]) {
		return "", fields[0], fields[1:], true
	}
	return "", "", nil, false
}

func isHuaweiPowerOnlineOrStateToken(tok string) bool {
	switch strings.ToLower(strings.TrimSpace(tok)) {
	case "present", "absent", "notpresent", "uninstall",
		"supply", "normal", "poweron", "active",
		"notsupply", "abnormal", "fault", "fail", "poweroff", "notnormal",
		"sleep", "standby", "backup":
		return true
	default:
		return false
	}
}

func resolveHuaweiDisplayPowerTokens(tokens []string) (state int64, label, level string, ok bool) {
	hasAbsent := false
	hasAbnormal := false
	hasSleep := false
	hasNormal := false

	for _, tok := range tokens {
		switch strings.ToLower(strings.TrimSpace(tok)) {
		case "absent", "notpresent", "uninstall":
			hasAbsent = true
		case "notsupply", "abnormal", "fault", "fail", "poweroff", "notnormal":
			hasAbnormal = true
		case "sleep", "standby", "backup":
			hasSleep = true
		case "supply", "normal", "poweron", "active":
			hasNormal = true
		}
	}

	switch {
	case hasAbsent:
		return 4, "未安装", "unknown", true
	case hasAbnormal:
		return 2, "未供电/异常", "critical", true
	case hasSleep:
		return 3, "休眠/备用", "warning", true
	case hasNormal:
		return 1, "正常供电", "normal", true
	default:
		return 0, "", "", false
	}
}

func parseDisplayDeviceRowPrefix(fields []string, currentSlot string) (slot, sub string, rest []string, updatedSlot string, ok bool) {
	if isPureDigits(fields[0]) && len(fields) >= 3 {
		return fields[0], fields[1], fields[2:], fields[0], true
	}
	if len(fields) >= 2 {
		return currentSlot, fields[0], fields[1:], currentSlot, true
	}
	return "", "", nil, currentSlot, false
}

func hasExplicitPowerColumn(tokens []string) bool {
	for _, tok := range tokens {
		lower := strings.ToLower(strings.TrimSpace(tok))
		if lower == "poweron" || lower == "poweroff" {
			return true
		}
	}
	return false
}

func resolveDisplayDevicePowerState(tokens []string, allowAbsent bool) (state int64, label, level string, ok bool) {
	hasAbsent := false
	hasPowerOn := false
	hasPowerOff := false
	hasNormal := false
	hasFault := false

	for _, tok := range tokens {
		switch strings.ToLower(strings.TrimSpace(tok)) {
		case "absent", "notpresent", "uninstall":
			hasAbsent = true
		case "poweron":
			hasPowerOn = true
		case "poweroff":
			hasPowerOff = true
		case "normal":
			hasNormal = true
		case "abnormal", "fault", "fail":
			hasFault = true
		}
	}

	switch {
	case allowAbsent && hasAbsent:
		return 4, "未安装", "unknown", true
	case hasPowerOff || hasFault:
		return 2, "未供电/异常", "critical", true
	case hasPowerOn && hasNormal:
		return 1, "正常供电", "normal", true
	default:
		return 0, "", "", false
	}
}

func resolveH3CDisplayPowerTokens(tokens []string) (state int64, label, level string, ok bool) {
	for _, tok := range tokens {
		switch strings.ToLower(strings.TrimSpace(tok)) {
		case "absent", "notpresent", "uninstall":
			return 4, "未安装", "unknown", true
		case "fault", "abnormal", "fail", "notsupply", "poweroff":
			return 2, "故障", "critical", true
		case "standby", "backup", "sleep":
			return 3, "休眠/备用", "warning", true
		case "normal", "active", "supply":
			return 1, "正常", "normal", true
		}
	}
	return 0, "", "", false
}

func formatPowerComponentIdentity(slot, sub string) (index, name string) {
	subTrim := strings.TrimSpace(sub)
	if slot != "" {
		index = fmt.Sprintf("%s.%s", slot, subTrim)
		if isPureDigits(subTrim) {
			name = fmt.Sprintf("槽位 %s · 电源 %s", slot, subTrim)
		} else {
			name = fmt.Sprintf("槽位 %s · %s", slot, subTrim)
		}
		return index, name
	}
	if isPureDigits(subTrim) {
		return subTrim, fmt.Sprintf("电源 %s", subTrim)
	}
	return subTrim, fmt.Sprintf("电源 %s", subTrim)
}

func formatH3CPowerIdentity(slot, powerID string) (index, name string) {
	idTrim := strings.TrimSpace(powerID)
	if slot != "" {
		index = fmt.Sprintf("%s.%s", slot, idTrim)
		if isPureDigits(idTrim) {
			name = fmt.Sprintf("槽位 %s · 电源 %s", slot, idTrim)
		} else {
			name = fmt.Sprintf("槽位 %s · %s", slot, idTrim)
		}
		return index, name
	}
	return idTrim, fmt.Sprintf("电源 %s", idTrim)
}
