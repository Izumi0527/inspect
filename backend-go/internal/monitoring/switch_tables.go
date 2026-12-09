package monitoring

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
	"gorm.io/gorm"

	"github.com/your-org/inspect-system/backend-go/internal/devices"
)

const (
	oidIfName                     = "1.3.6.1.2.1.31.1.1.1.1"
	oidIfDescr                    = "1.3.6.1.2.1.2.2.1.2"
	oidDot1dBasePortIfIndex       = "1.3.6.1.2.1.17.1.4.1.2"
	oidIPNetToMediaPhysAddress    = "1.3.6.1.2.1.4.22.1.2"
	oidIPNetToMediaType           = "1.3.6.1.2.1.4.22.1.4"
	oidIPNetToPhysicalPhysAddress = "1.3.6.1.2.1.4.35.1.4"
	oidIPNetToPhysicalType        = "1.3.6.1.2.1.4.35.1.6"
	oidIPNetToPhysicalState       = "1.3.6.1.2.1.4.35.1.7"
	oidDot1qTpFdbPort             = "1.3.6.1.2.1.17.7.1.2.2.1.2"
	oidDot1qTpFdbStatus           = "1.3.6.1.2.1.17.7.1.2.2.1.3"
	oidDot1dTpFdbPort             = "1.3.6.1.2.1.17.4.3.1.2"
	oidDot1dTpFdbStatus           = "1.3.6.1.2.1.17.4.3.1.3"
)

// SwitchTableDeviceSummary 表示「ARP/MAC 地址表」页面可选设备摘要。
type SwitchTableDeviceSummary struct {
	ID                 int    `json:"id"`
	Name               string `json:"name"`
	IPAddress          string `json:"ip_address"`
	Vendor             string `json:"vendor"`
	Model              string `json:"model,omitempty"`
	DeviceType         string `json:"device_type"`
	DetectedDeviceType string `json:"detected_device_type,omitempty"`
	Status             string `json:"status"`
	GroupID            *int   `json:"group_id,omitempty"`
	IsSwitch           bool   `json:"is_switch"`
}

// SwitchARPEntry 表示单条 ARP 邻居映射记录。
type SwitchARPEntry struct {
	IPAddress     string `json:"ip_address"`
	MACAddress    string `json:"mac_address"`
	InterfaceName string `json:"interface_name"`
	VLANID        int    `json:"vlan_id"`
	PhysicalPort  string `json:"physical_port,omitempty"`
	EntryType     string `json:"entry_type"`
	State         string `json:"state,omitempty"`
}

// SwitchMACEntry 表示单条 MAC/FDB 转发表记录。
type SwitchMACEntry struct {
	MACAddress  string   `json:"mac_address"`
	VLANID      int      `json:"vlan_id"`
	PortName    string   `json:"port_name"`
	BridgePort  int      `json:"bridge_port"`
	Status      string   `json:"status"`
	IPAddresses []string `json:"ip_addresses,omitempty"`
}

// SwitchTableSummary 汇总交换机 ARP/MAC 地址表统计指标。
type SwitchTableSummary struct {
	ARPTotal     int `json:"arp_total"`
	ARPDynamic   int `json:"arp_dynamic"`
	ARPStatic    int `json:"arp_static"`
	MACTotal     int `json:"mac_total"`
	MACLearned   int `json:"mac_learned"`
	MACStatic    int `json:"mac_static"`
	VLANCount    int `json:"vlan_count"`
	MatchedCount int `json:"matched_count"`
}

// SwitchAddressTableResponse 为单台交换机 ARP/MAC 实时查询完整响应。
type SwitchAddressTableResponse struct {
	Device       SwitchTableDeviceSummary `json:"device"`
	CollectedAt  time.Time                `json:"collected_at"`
	Cached       bool                     `json:"cached"`
	DurationMS   int64                    `json:"duration_ms"`
	Truncated    bool                     `json:"truncated"`
	ErrorCode    string                   `json:"error_code,omitempty"`
	ErrorMessage string                   `json:"error_message,omitempty"`
	Summary      SwitchTableSummary       `json:"summary"`
	VLANs        []int                    `json:"vlans"`
	ARPEntries   []SwitchARPEntry         `json:"arp_entries"`
	MACEntries   []SwitchMACEntry         `json:"mac_entries"`
}

type rawDeviceCandidate struct {
	ID                 int     `gorm:"column:id"`
	Name               string  `gorm:"column:name"`
	IPAddress          string  `gorm:"column:ip_address"`
	Vendor             string  `gorm:"column:vendor"`
	Model              *string `gorm:"column:model"`
	DeviceType         string  `gorm:"column:device_type"`
	DetectedDeviceType *string `gorm:"column:detected_device_type"`
	Description        *string `gorm:"column:description"`
	Status             string  `gorm:"column:status"`
	GroupID            *int    `gorm:"column:group_id"`
}

// ListSwitchTableDevices 返回可用于查询 ARP/MAC 地址表的设备列表。
func (w *MetricsWriter) ListSwitchTableDevices(ctx context.Context, groupID *int, includeAll bool) ([]SwitchTableDeviceSummary, error) {
	if w == nil || w.db == nil {
		return nil, fmt.Errorf("database not initialized")
	}

	var rows []rawDeviceCandidate
	q := w.db.WithContext(ctx).Table("devices").
		Select("id, name, ip_address, vendor, model, device_type, detected_device_type, status, group_id").
		Where("is_active = ?", true)
	if groupID != nil && *groupID > 0 {
		q = q.Where("group_id = ?", *groupID)
	}
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}

	items := make([]SwitchTableDeviceSummary, 0, len(rows))
	for _, row := range rows {
		isSwitch := isSwitchDeviceCandidate(row)
		if !includeAll && !isSwitch {
			continue
		}
		items = append(items, toSwitchDeviceSummary(row, isSwitch))
	}

	sort.Slice(items, func(i, j int) bool {
		oi := deviceStatusSortRank(items[i].Status)
		oj := deviceStatusSortRank(items[j].Status)
		if oi != oj {
			return oi < oj
		}
		if items[i].IsSwitch != items[j].IsSwitch {
			return items[i].IsSwitch
		}
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].ID < items[j].ID
	})
	return items, nil
}

// QuerySwitchAddressTables 实时采集（或命中 60s 缓存）并返回交换机的 ARP、MAC 及交叉关联视图。
func (w *MetricsWriter) QuerySwitchAddressTables(ctx context.Context, deviceID int, forceRefresh bool) (SwitchAddressTableResponse, error) {
	if w == nil || w.db == nil {
		return SwitchAddressTableResponse{}, fmt.Errorf("database not initialized")
	}
	if deviceID <= 0 {
		return SwitchAddressTableResponse{}, fmt.Errorf("invalid device_id")
	}

	var dev devices.Device
	if err := w.db.WithContext(ctx).Table("devices").Where("id = ? AND is_active = ?", deviceID, true).Take(&dev).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return SwitchAddressTableResponse{}, ErrDeviceNotFound
		}
		return SwitchAddressTableResponse{}, err
	}

	devSummary := toSwitchDeviceSummary(rawDeviceCandidate{
		ID:                 dev.ID,
		Name:               dev.Name,
		IPAddress:          dev.IPAddress,
		Vendor:             dev.Vendor,
		Model:              dev.Model,
		DeviceType:         dev.DeviceType,
		DetectedDeviceType: dev.DetectedDeviceType,
		Status:             dev.Status,
		GroupID:            dev.GroupID,
	}, isSwitchDeviceCandidate(rawDeviceCandidate{
		DeviceType:         dev.DeviceType,
		DetectedDeviceType: dev.DetectedDeviceType,
	}))

	cacheKey := "switch_tables:" + strconv.Itoa(deviceID)
	cache := w.tableCache()
	if !forceRefresh && cache != nil {
		if cachedVal, ok := cache.get(cacheKey); ok {
			if cachedResp, ok := cachedVal.(SwitchAddressTableResponse); ok {
				cloned := cloneSwitchAddressTableResponse(cachedResp)
				cloned.Cached = true
				return cloned, nil
			}
		}
	}

	fetchFn := func() (any, error) {
		if !forceRefresh && cache != nil {
			if cachedVal, ok := cache.get(cacheKey); ok {
				if cachedResp, ok := cachedVal.(SwitchAddressTableResponse); ok {
					cloned := cloneSwitchAddressTableResponse(cachedResp)
					cloned.Cached = true
					return cloned, nil
				}
			}
		}
		resp := w.collectSwitchAddressTablesLive(ctx, dev, devSummary)
		if resp.ErrorCode == "" && cache != nil {
			cache.set(cacheKey, cloneSwitchAddressTableResponse(resp))
		}
		return resp, nil
	}

	if cache != nil {
		val, err := cache.doOrJoin(cacheKey, fetchFn)
		if err != nil {
			return SwitchAddressTableResponse{}, err
		}
		if resp, ok := val.(SwitchAddressTableResponse); ok {
			return cloneSwitchAddressTableResponse(resp), nil
		}
		return SwitchAddressTableResponse{}, fmt.Errorf("unexpected switch table response")
	}
	val, err := fetchFn()
	if err != nil {
		return SwitchAddressTableResponse{}, err
	}
	resp, ok := val.(SwitchAddressTableResponse)
	if !ok {
		return SwitchAddressTableResponse{}, fmt.Errorf("unexpected switch table response")
	}
	return cloneSwitchAddressTableResponse(resp), nil
}

func (w *MetricsWriter) collectSwitchAddressTablesLive(
	ctx context.Context,
	dev devices.Device,
	devSummary SwitchTableDeviceSummary,
) SwitchAddressTableResponse {
	started := time.Now()
	resp := SwitchAddressTableResponse{
		Device:      devSummary,
		CollectedAt: time.Now().UTC(),
		VLANs:       []int{},
		ARPEntries:  []SwitchARPEntry{},
		MACEntries:  []SwitchMACEntry{},
	}

	creds := dev.BuildSNMPTargetCredentials()
	walker := w.snmpWalker()

	primaryOIDs := []string{
		oidIfName,
		oidIfDescr,
		oidDot1dBasePortIfIndex,
		oidIPNetToMediaPhysAddress,
		oidIPNetToMediaType,
		oidDot1qTpFdbPort,
		oidDot1qTpFdbStatus,
	}
	pdus, err := walker(ctx, creds, primaryOIDs)
	if err != nil {
		code, msg := classifyLiveSNMPError(err)
		resp.ErrorCode = code
		resp.ErrorMessage = msg
		resp.DurationMS = time.Since(started).Milliseconds()
		return resp
	}

	truncated := detectTruncatedPDUs(pdus)

	// 若 RFC1213 ARP 表为空，回退到 IP-MIB ipNetToPhysicalTable
	if len(pdus[oidIPNetToMediaPhysAddress]) == 0 {
		fbARP, fbErr := walker(ctx, creds, []string{
			oidIPNetToPhysicalPhysAddress,
			oidIPNetToPhysicalType,
			oidIPNetToPhysicalState,
		})
		if fbErr == nil {
			if detectTruncatedPDUs(fbARP) {
				truncated = true
			}
			for k, v := range fbARP {
				pdus[k] = v
			}
		}
	}

	// 若 Q-BRIDGE-MIB 转发表为空，回退到 BRIDGE-MIB dot1dTpFdbTable
	if len(pdus[oidDot1qTpFdbPort]) == 0 {
		fbMAC, fbErr := walker(ctx, creds, []string{
			oidDot1dTpFdbPort,
			oidDot1dTpFdbStatus,
		})
		if fbErr == nil {
			if detectTruncatedPDUs(fbMAC) {
				truncated = true
			}
			for k, v := range fbMAC {
				pdus[k] = v
			}
		}
	}

	ifNames := parseInterfaceNameMap(pdus[oidIfName], pdus[oidIfDescr])
	bridgeToIf := parseBridgePortMap(pdus[oidDot1dBasePortIfIndex])

	arpEntries := parseARPEntriesFromPDUs(pdus, ifNames)
	macEntries := parseMACEntriesFromPDUs(pdus, bridgeToIf, ifNames)
	matchedCount := correlateARPAndMAC(arpEntries, macEntries)

	sortARPEntries(arpEntries)
	sortMACEntries(macEntries)

	vlanSet := make(map[int]struct{})
	var arpDyn, arpStat int
	for _, a := range arpEntries {
		if a.VLANID > 0 {
			vlanSet[a.VLANID] = struct{}{}
		}
		switch a.EntryType {
		case "dynamic":
			arpDyn++
		case "static":
			arpStat++
		}
	}
	var macLearn, macStat int
	for _, m := range macEntries {
		if m.VLANID > 0 {
			vlanSet[m.VLANID] = struct{}{}
		}
		switch m.Status {
		case "learned":
			macLearn++
		case "mgmt":
			macStat++
		}
	}

	vlans := make([]int, 0, len(vlanSet))
	for v := range vlanSet {
		vlans = append(vlans, v)
	}
	sort.Ints(vlans)

	resp.CollectedAt = time.Now().UTC()
	resp.DurationMS = time.Since(started).Milliseconds()
	resp.Truncated = truncated
	resp.VLANs = vlans
	resp.ARPEntries = arpEntries
	resp.MACEntries = macEntries
	resp.Summary = SwitchTableSummary{
		ARPTotal:     len(arpEntries),
		ARPDynamic:   arpDyn,
		ARPStatic:    arpStat,
		MACTotal:     len(macEntries),
		MACLearned:   macLearn,
		MACStatic:    macStat,
		VLANCount:    len(vlans),
		MatchedCount: matchedCount,
	}
	return resp
}

func detectTruncatedPDUs(pdus map[string][]gosnmp.SnmpPDU) bool {
	truncated := false
	for k, list := range pdus {
		if len(list) > maxSNMPTableRows {
			pdus[k] = list[:maxSNMPTableRows]
			truncated = true
		}
	}
	return truncated
}

func parseInterfaceNameMap(ifNamePDUs, ifDescrPDUs []gosnmp.SnmpPDU) map[int]string {
	out := make(map[int]string)
	for _, pdu := range ifDescrPDUs {
		parts, ok := extractOIDIndexSuffix(pdu.Name, oidIfDescr)
		if !ok || len(parts) != 1 {
			continue
		}
		ifIdx, err := strconv.Atoi(parts[0])
		if err != nil || ifIdx <= 0 {
			continue
		}
		if name := parseStringFromPDU(pdu); name != "" {
			out[ifIdx] = name
		}
	}
	for _, pdu := range ifNamePDUs {
		parts, ok := extractOIDIndexSuffix(pdu.Name, oidIfName)
		if !ok || len(parts) != 1 {
			continue
		}
		ifIdx, err := strconv.Atoi(parts[0])
		if err != nil || ifIdx <= 0 {
			continue
		}
		if name := parseStringFromPDU(pdu); name != "" {
			out[ifIdx] = name
		}
	}
	return out
}

func parseBridgePortMap(pdus []gosnmp.SnmpPDU) map[int]int {
	out := make(map[int]int)
	for _, pdu := range pdus {
		parts, ok := extractOIDIndexSuffix(pdu.Name, oidDot1dBasePortIfIndex)
		if !ok || len(parts) != 1 {
			continue
		}
		bp, err := strconv.Atoi(parts[0])
		if err != nil || bp <= 0 {
			continue
		}
		if ifIdx, ok := parseIntFromPDU(pdu); ok && ifIdx > 0 {
			out[bp] = ifIdx
		}
	}
	return out
}

func parseARPEntriesFromPDUs(pdus map[string][]gosnmp.SnmpPDU, ifNames map[int]string) []SwitchARPEntry {
	if len(pdus[oidIPNetToMediaPhysAddress]) > 0 {
		typeMap := make(map[string]int)
		for _, pdu := range pdus[oidIPNetToMediaType] {
			parts, ok := extractOIDIndexSuffix(pdu.Name, oidIPNetToMediaType)
			if !ok || len(parts) != 5 {
				continue
			}
			if val, ok := parseIntFromPDU(pdu); ok {
				typeMap[strings.Join(parts, ".")] = val
			}
		}

		entries := make([]SwitchARPEntry, 0, len(pdus[oidIPNetToMediaPhysAddress]))
		for _, pdu := range pdus[oidIPNetToMediaPhysAddress] {
			parts, ok := extractOIDIndexSuffix(pdu.Name, oidIPNetToMediaPhysAddress)
			if !ok || len(parts) != 5 {
				continue
			}
			ifIdx, err := strconv.Atoi(parts[0])
			if err != nil {
				continue
			}
			ipStr, ok := parseOIDIPv4(parts[1:5])
			if !ok {
				continue
			}
			macStr := parseMACFromPDU(pdu)
			if macStr == "" {
				continue
			}
			tVal := typeMap[strings.Join(parts, ".")]
			if tVal == 2 { // invalid(2)
				continue
			}
			ifName := resolveIfNameLabel(ifNames, ifIdx)
			entries = append(entries, SwitchARPEntry{
				IPAddress:     ipStr,
				MACAddress:    macStr,
				InterfaceName: ifName,
				VLANID:        extractVLANFromInterfaceName(ifName),
				EntryType:     mapARPTypeCode(tVal),
			})
		}
		return entries
	}

	// 回退：IP-MIB ipNetToPhysicalTable
	physTypeMap := make(map[string]int)
	for _, pdu := range pdus[oidIPNetToPhysicalType] {
		if parts, ok := extractOIDIndexSuffix(pdu.Name, oidIPNetToPhysicalType); ok {
			if val, ok := parseIntFromPDU(pdu); ok {
				physTypeMap[strings.Join(parts, ".")] = val
			}
		}
	}
	physStateMap := make(map[string]int)
	for _, pdu := range pdus[oidIPNetToPhysicalState] {
		if parts, ok := extractOIDIndexSuffix(pdu.Name, oidIPNetToPhysicalState); ok {
			if val, ok := parseIntFromPDU(pdu); ok {
				physStateMap[strings.Join(parts, ".")] = val
			}
		}
	}

	entries := make([]SwitchARPEntry, 0, len(pdus[oidIPNetToPhysicalPhysAddress]))
	for _, pdu := range pdus[oidIPNetToPhysicalPhysAddress] {
		parts, ok := extractOIDIndexSuffix(pdu.Name, oidIPNetToPhysicalPhysAddress)
		if !ok || len(parts) < 6 {
			continue
		}
		ifIdx, ipStr, ok := parseIPNetToPhysicalIndex(parts)
		if !ok {
			continue
		}
		macStr := parseMACFromPDU(pdu)
		if macStr == "" {
			continue
		}
		key := strings.Join(parts, ".")
		tVal := physTypeMap[key]
		if tVal == 2 {
			continue
		}
		ifName := resolveIfNameLabel(ifNames, ifIdx)
		entries = append(entries, SwitchARPEntry{
			IPAddress:     ipStr,
			MACAddress:    macStr,
			InterfaceName: ifName,
			VLANID:        extractVLANFromInterfaceName(ifName),
			EntryType:     mapARPTypeCode(tVal),
			State:         mapARPStateCode(physStateMap[key]),
		})
	}
	return entries
}

func parseMACEntriesFromPDUs(pdus map[string][]gosnmp.SnmpPDU, bridgeToIf map[int]int, ifNames map[int]string) []SwitchMACEntry {
	if len(pdus[oidDot1qTpFdbPort]) > 0 {
		statusMap := make(map[string]int)
		for _, pdu := range pdus[oidDot1qTpFdbStatus] {
			parts, ok := extractOIDIndexSuffix(pdu.Name, oidDot1qTpFdbStatus)
			if !ok || len(parts) != 7 {
				continue
			}
			if val, ok := parseIntFromPDU(pdu); ok {
				statusMap[strings.Join(parts, ".")] = val
			}
		}

		entries := make([]SwitchMACEntry, 0, len(pdus[oidDot1qTpFdbPort]))
		for _, pdu := range pdus[oidDot1qTpFdbPort] {
			parts, ok := extractOIDIndexSuffix(pdu.Name, oidDot1qTpFdbPort)
			if !ok || len(parts) != 7 {
				continue
			}
			fdbID, err := strconv.Atoi(parts[0])
			if err != nil {
				continue
			}
			vlanID := 0
			if fdbID >= 1 && fdbID <= 4094 {
				vlanID = fdbID
			}
			macStr, ok := parseOIDDecimalMAC(parts[1:7])
			if !ok {
				continue
			}
			bp, ok := parseIntFromPDU(pdu)
			if !ok {
				bp = 0
			}
			stVal := statusMap[strings.Join(parts, ".")]
			if stVal == 2 { // invalid(2)
				continue
			}
			entries = append(entries, SwitchMACEntry{
				MACAddress: macStr,
				VLANID:     vlanID,
				PortName:   resolveBridgePortName(bp, bridgeToIf, ifNames),
				BridgePort: bp,
				Status:     mapMACStatusCode(stVal),
			})
		}
		return entries
	}

	// 回退：BRIDGE-MIB dot1dTpFdbTable
	statusMap := make(map[string]int)
	for _, pdu := range pdus[oidDot1dTpFdbStatus] {
		parts, ok := extractOIDIndexSuffix(pdu.Name, oidDot1dTpFdbStatus)
		if !ok || len(parts) != 6 {
			continue
		}
		if val, ok := parseIntFromPDU(pdu); ok {
			statusMap[strings.Join(parts, ".")] = val
		}
	}

	entries := make([]SwitchMACEntry, 0, len(pdus[oidDot1dTpFdbPort]))
	for _, pdu := range pdus[oidDot1dTpFdbPort] {
		parts, ok := extractOIDIndexSuffix(pdu.Name, oidDot1dTpFdbPort)
		if !ok || len(parts) != 6 {
			continue
		}
		macStr, ok := parseOIDDecimalMAC(parts)
		if !ok {
			continue
		}
		bp, ok := parseIntFromPDU(pdu)
		if !ok {
			bp = 0
		}
		stVal := statusMap[strings.Join(parts, ".")]
		if stVal == 2 {
			continue
		}
		entries = append(entries, SwitchMACEntry{
			MACAddress: macStr,
			VLANID:     0,
			PortName:   resolveBridgePortName(bp, bridgeToIf, ifNames),
			BridgePort: bp,
			Status:     mapMACStatusCode(stVal),
		})
	}
	return entries
}

func correlateARPAndMAC(arpEntries []SwitchARPEntry, macEntries []SwitchMACEntry) int {
	if len(arpEntries) == 0 || len(macEntries) == 0 {
		return 0
	}

	macIndex := make(map[string][]int, len(macEntries))
	for i := range macEntries {
		macIndex[macEntries[i].MACAddress] = append(macIndex[macEntries[i].MACAddress], i)
	}
	arpIPsByMAC := make(map[string]map[string]struct{}, len(arpEntries))

	matched := 0
	for i := range arpEntries {
		mac := arpEntries[i].MACAddress
		ipSet := arpIPsByMAC[mac]
		if ipSet == nil {
			ipSet = make(map[string]struct{})
			arpIPsByMAC[mac] = ipSet
		}
		ipSet[arpEntries[i].IPAddress] = struct{}{}

		candidates := macIndex[mac]
		if len(candidates) == 0 {
			continue
		}
		chosen := macEntries[candidates[0]]
		if arpEntries[i].VLANID > 0 {
			for _, idx := range candidates {
				if macEntries[idx].VLANID == arpEntries[i].VLANID {
					chosen = macEntries[idx]
					break
				}
			}
		}
		if chosen.PortName != "" && chosen.PortName != "CPU/本机" {
			arpEntries[i].PhysicalPort = chosen.PortName
			matched++
		}
		if arpEntries[i].VLANID == 0 && chosen.VLANID > 0 {
			arpEntries[i].VLANID = chosen.VLANID
		}
	}

	for i := range macEntries {
		ipSet := arpIPsByMAC[macEntries[i].MACAddress]
		if len(ipSet) == 0 {
			continue
		}
		ips := make([]string, 0, len(ipSet))
		for ip := range ipSet {
			ips = append(ips, ip)
		}
		sortIPStrings(ips)
		macEntries[i].IPAddresses = ips
	}
	return matched
}

func resolveIfNameLabel(ifNames map[int]string, ifIdx int) string {
	if name := strings.TrimSpace(ifNames[ifIdx]); name != "" {
		return name
	}
	if ifIdx > 0 {
		return fmt.Sprintf("IfIndex#%d", ifIdx)
	}
	return "—"
}

func resolveBridgePortName(bridgePort int, bridgeToIf map[int]int, ifNames map[int]string) string {
	if bridgePort <= 0 {
		return "CPU/本机"
	}
	if ifIdx, ok := bridgeToIf[bridgePort]; ok {
		if name := strings.TrimSpace(ifNames[ifIdx]); name != "" {
			return name
		}
	}
	if name := strings.TrimSpace(ifNames[bridgePort]); name != "" {
		return name
	}
	return fmt.Sprintf("Port#%d", bridgePort)
}

func parseOIDIPv4(parts []string) (string, bool) {
	if len(parts) != 4 {
		return "", false
	}
	var b [4]byte
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || n > 255 {
			return "", false
		}
		b[i] = byte(n)
	}
	return net.IPv4(b[0], b[1], b[2], b[3]).String(), true
}

func parseIPNetToPhysicalIndex(parts []string) (int, string, bool) {
	if len(parts) < 6 {
		return 0, "", false
	}
	ifIdx, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, "", false
	}
	addrType, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, "", false
	}
	switch addrType {
	case 1: // ipv4
		if len(parts) == 7 && parts[2] == "4" {
			ip, ok := parseOIDIPv4(parts[3:7])
			return ifIdx, ip, ok
		}
		if len(parts) == 6 {
			ip, ok := parseOIDIPv4(parts[2:6])
			return ifIdx, ip, ok
		}
	case 2: // ipv6
		if len(parts) == 19 && parts[2] == "16" {
			var b [16]byte
			for i := 0; i < 16; i++ {
				n, convErr := strconv.Atoi(parts[3+i])
				if convErr != nil || n < 0 || n > 255 {
					return 0, "", false
				}
				b[i] = byte(n)
			}
			return ifIdx, net.IP(b[:]).String(), true
		}
	}
	return 0, "", false
}

func mapARPTypeCode(code int) string {
	switch code {
	case 3:
		return "dynamic"
	case 4:
		return "static"
	case 5:
		return "local"
	default:
		return "other"
	}
}

func mapARPStateCode(code int) string {
	switch code {
	case 1:
		return "reachable"
	case 2:
		return "stale"
	case 3:
		return "delay"
	case 4:
		return "probe"
	case 7:
		return "incomplete"
	default:
		return ""
	}
}

func mapMACStatusCode(code int) string {
	switch code {
	case 3:
		return "learned"
	case 4:
		return "self"
	case 5:
		return "mgmt"
	default:
		return "other"
	}
}

func sortARPEntries(entries []SwitchARPEntry) {
	sort.Slice(entries, func(i, j int) bool {
		cmp := compareIPStrings(entries[i].IPAddress, entries[j].IPAddress)
		if cmp != 0 {
			return cmp < 0
		}
		return entries[i].MACAddress < entries[j].MACAddress
	})
}

func sortMACEntries(entries []SwitchMACEntry) {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].VLANID != entries[j].VLANID {
			return entries[i].VLANID < entries[j].VLANID
		}
		if entries[i].MACAddress != entries[j].MACAddress {
			return entries[i].MACAddress < entries[j].MACAddress
		}
		return entries[i].PortName < entries[j].PortName
	})
}

func sortIPStrings(ips []string) {
	sort.Slice(ips, func(i, j int) bool {
		return compareIPStrings(ips[i], ips[j]) < 0
	})
}

func compareIPStrings(a, b string) int {
	ipa := net.ParseIP(a)
	ipb := net.ParseIP(b)
	if ipa != nil && ipb != nil {
		return bytes.Compare(ipa.To16(), ipb.To16())
	}
	return strings.Compare(a, b)
}

func isSwitchDeviceCandidate(row rawDeviceCandidate) bool {
	detected := strings.TrimSpace(derefString(row.DetectedDeviceType))
	if detected != "" {
		return strings.EqualFold(detected, "switch")
	}
	return strings.EqualFold(strings.TrimSpace(row.DeviceType), "switch")
}

func toSwitchDeviceSummary(row rawDeviceCandidate, isSwitch bool) SwitchTableDeviceSummary {
	return SwitchTableDeviceSummary{
		ID:                 row.ID,
		Name:               row.Name,
		IPAddress:          row.IPAddress,
		Vendor:             row.Vendor,
		Model:              strings.TrimSpace(derefString(row.Model)),
		DeviceType:         row.DeviceType,
		DetectedDeviceType: strings.TrimSpace(derefString(row.DetectedDeviceType)),
		Status:             row.Status,
		GroupID:            row.GroupID,
		IsSwitch:           isSwitch,
	}
}

func deviceStatusSortRank(status string) int {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "online", "warning", "critical":
		return 0
	case "maintenance":
		return 1
	default:
		return 2
	}
}

func cloneSwitchAddressTableResponse(src SwitchAddressTableResponse) SwitchAddressTableResponse {
	out := src
	out.VLANs = slices.Clone(src.VLANs)
	out.ARPEntries = slices.Clone(src.ARPEntries)
	if len(src.MACEntries) > 0 {
		out.MACEntries = make([]SwitchMACEntry, len(src.MACEntries))
		for i, entry := range src.MACEntries {
			entry.IPAddresses = slices.Clone(entry.IPAddresses)
			out.MACEntries[i] = entry
		}
	} else {
		out.MACEntries = []SwitchMACEntry{}
	}
	if out.VLANs == nil {
		out.VLANs = []int{}
	}
	if out.ARPEntries == nil {
		out.ARPEntries = []SwitchARPEntry{}
	}
	return out
}
