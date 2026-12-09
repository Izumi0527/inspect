package monitoring

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
	"gorm.io/gorm"

	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/snmpmib"
)

const (
	huaweiEnterpriseRootOID = "1.3.6.1.4.1.2011"
	fmEnterpriseRootOID     = "1.3.6.1.4.1.56813"

	oidWlanApMac             = "1.3.6.1.4.1.2011.6.139.13.3.3.1.1"
	oidWlanApSn              = "1.3.6.1.4.1.2011.6.139.13.3.3.1.2"
	oidWlanApTypeInfo        = "1.3.6.1.4.1.2011.6.139.13.3.3.1.3"
	oidWlanApName            = "1.3.6.1.4.1.2011.6.139.13.3.3.1.4"
	oidWlanApGroup           = "1.3.6.1.4.1.2011.6.139.13.3.3.1.5"
	oidWlanApRunState        = "1.3.6.1.4.1.2011.6.139.13.3.3.1.6"
	oidWlanApSoftwareVersion = "1.3.6.1.4.1.2011.6.139.13.3.3.1.7"
	oidWlanApIpAddress       = "1.3.6.1.4.1.2011.6.139.13.3.3.1.13"
	oidWlanApRunTime         = "1.3.6.1.4.1.2011.6.139.13.3.3.1.18"
	oidWlanApOnlineTime      = "1.3.6.1.4.1.2011.6.139.13.3.3.1.21"
	oidWlanApMemoryUseRate   = "1.3.6.1.4.1.2011.6.139.13.3.3.1.40"
	oidWlanApCpuUseRate      = "1.3.6.1.4.1.2011.6.139.13.3.3.1.41"
	oidWlanApTemperature     = "1.3.6.1.4.1.2011.6.139.13.3.3.1.43"
	oidWlanApOnlineUserNum   = "1.3.6.1.4.1.2011.6.139.13.3.3.1.44"
	oidWlanApId              = "1.3.6.1.4.1.2011.6.139.13.3.3.1.67"

	oidWlanRadioFreqType             = "1.3.6.1.4.1.2011.6.139.16.1.2.1.5"
	oidWlanRadioRunState             = "1.3.6.1.4.1.2011.6.139.16.1.2.1.6"
	oidWlanRadioWorkingChannel       = "1.3.6.1.4.1.2011.6.139.16.1.2.1.7"
	oidWlanRadioChannelBandwidth     = "1.3.6.1.4.1.2011.6.139.16.1.2.1.10"
	oidWlanRadioWorkMode             = "1.3.6.1.4.1.2011.6.139.16.1.2.1.11"
	oidWlanRadioNoise                = "1.3.6.1.4.1.2011.6.139.16.1.2.1.24"
	oidWlanRadioChUtilizationRate    = "1.3.6.1.4.1.2011.6.139.16.1.2.1.25"
	oidWlanRadioChannelFreeRate      = "1.3.6.1.4.1.2011.6.139.16.1.2.1.26"
	oidWlanRadioOnlineStaCnt         = "1.3.6.1.4.1.2011.6.139.16.1.2.1.40"
	oidWlanRadioStaAveSignalStrength = "1.3.6.1.4.1.2011.6.139.16.1.2.1.41"
)

var wlanACKeywordPattern = regexp.MustCompile(`(?i)\b(ac\d{3,4}|wac|wlc|wlan)\b|airengine\s*97|无线控制器`)

// WlanControllerSummary 表示无线控制器（AC）候选设备摘要。
type WlanControllerSummary struct {
	ID                 int    `json:"id"`
	Name               string `json:"name"`
	IPAddress          string `json:"ip_address"`
	Vendor             string `json:"vendor"`
	Model              string `json:"model,omitempty"`
	DeviceType         string `json:"device_type"`
	DetectedDeviceType string `json:"detected_device_type,omitempty"`
	Status             string `json:"status"`
	GroupID            *int   `json:"group_id,omitempty"`
	IsRecommendedAC    bool   `json:"is_recommended_ac"`
}

// WlanAPRadioDetail 表示单台 FIT AP 单个射频（2.4G/5G/6G）的运行与空口指标。
type WlanAPRadioDetail struct {
	RadioID            int    `json:"radio_id"`
	FreqBand           string `json:"freq_band"`
	RunState           string `json:"run_state"`
	Channel            *int   `json:"channel,omitempty"`
	Bandwidth          string `json:"bandwidth,omitempty"`
	WorkMode           string `json:"work_mode,omitempty"`
	OnlineStaCount     int    `json:"online_sta_count"`
	ChannelUtilization *int   `json:"channel_utilization,omitempty"`
	ChannelFreeRate    *int   `json:"channel_free_rate,omitempty"`
	NoiseDBm           *int   `json:"noise_dbm,omitempty"`
	AvgSignalDBm       *int   `json:"avg_signal_dbm,omitempty"`
}

// WlanAPDetail 表示单个纳管 FIT AP 的完整状态与射频列表。
type WlanAPDetail struct {
	APID            *int                `json:"ap_id,omitempty"`
	MACAddress      string              `json:"mac_address"`
	Name            string              `json:"name"`
	IPAddress       string              `json:"ip_address,omitempty"`
	Model           string              `json:"model,omitempty"`
	SerialNumber    string              `json:"serial_number,omitempty"`
	APGroup         string              `json:"ap_group,omitempty"`
	SoftwareVersion string              `json:"software_version,omitempty"`
	RunStateCode    int                 `json:"run_state_code"`
	RunState        string              `json:"run_state"`
	RunStateLabel   string              `json:"run_state_label"`
	StatusCategory  string              `json:"status_category"`
	OnlineUsers     int                 `json:"online_users"`
	CPUUsage        *int                `json:"cpu_usage,omitempty"`
	MemoryUsage     *int                `json:"memory_usage,omitempty"`
	Temperature     *int                `json:"temperature,omitempty"`
	OnlineTimeSec   *int64              `json:"online_time_sec,omitempty"`
	RunTimeSec      *int64              `json:"run_time_sec,omitempty"`
	Radios          []WlanAPRadioDetail `json:"radios"`
}

// WlanAPSummary 汇总当前无线控制器下全部 FIT AP 的运行概览。
type WlanAPSummary struct {
	TotalAPs     int `json:"total_aps"`
	OnlineAPs    int `json:"online_aps"`
	FaultAPs     int `json:"fault_aps"`
	StandbyAPs   int `json:"standby_aps"`
	OtherAPs     int `json:"other_aps"`
	TotalClients int `json:"total_clients"`
	TotalRadios  int `json:"total_radios"`
	ActiveRadios int `json:"active_radios"`
}

// WlanControllerAPsResponse 为单台无线控制器的 FIT AP 实时监控响应。
type WlanControllerAPsResponse struct {
	Controller   WlanControllerSummary `json:"controller"`
	CollectedAt  time.Time             `json:"collected_at"`
	Cached       bool                  `json:"cached"`
	DurationMS   int64                 `json:"duration_ms"`
	Truncated    bool                  `json:"truncated"`
	ErrorCode    string                `json:"error_code,omitempty"`
	ErrorMessage string                `json:"error_message,omitempty"`
	Summary      WlanAPSummary         `json:"summary"`
	APGroups     []string              `json:"ap_groups"`
	APs          []WlanAPDetail        `json:"aps"`
}

// ListWlanControllers 返回推荐无线控制器列表（includeAll=true 时包含全部活跃设备以兼容随板 AC）。
func (w *MetricsWriter) ListWlanControllers(ctx context.Context, groupID *int, includeAll bool) ([]WlanControllerSummary, error) {
	if w == nil || w.db == nil {
		return nil, fmt.Errorf("database not initialized")
	}

	var rows []rawDeviceCandidate
	q := w.db.WithContext(ctx).Table("devices").
		Select("id, name, ip_address, vendor, model, device_type, detected_device_type, description, status, group_id").
		Where("is_active = ?", true)
	if groupID != nil && *groupID > 0 {
		q = q.Where("group_id = ?", *groupID)
	}
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}

	items := make([]WlanControllerSummary, 0, len(rows))
	for _, row := range rows {
		recommended := isRecommendedWlanController(row)
		if !includeAll && !recommended {
			continue
		}
		items = append(items, toWlanControllerSummary(row, recommended))
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].IsRecommendedAC != items[j].IsRecommendedAC {
			return items[i].IsRecommendedAC
		}
		oi := deviceStatusSortRank(items[i].Status)
		oj := deviceStatusSortRank(items[j].Status)
		if oi != oj {
			return oi < oj
		}
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].ID < items[j].ID
	})
	return items, nil
}

// QueryWlanControllerAPs 实时采集（或命中 60s 缓存）并返回无线控制器纳管 FIT AP 与射频详细信息。
func (w *MetricsWriter) QueryWlanControllerAPs(ctx context.Context, deviceID int, forceRefresh bool) (WlanControllerAPsResponse, error) {
	if w == nil || w.db == nil {
		return WlanControllerAPsResponse{}, fmt.Errorf("database not initialized")
	}
	if deviceID <= 0 {
		return WlanControllerAPsResponse{}, fmt.Errorf("invalid device_id")
	}

	var dev devices.Device
	if err := w.db.WithContext(ctx).Table("devices").Where("id = ? AND is_active = ?", deviceID, true).Take(&dev).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return WlanControllerAPsResponse{}, ErrDeviceNotFound
		}
		return WlanControllerAPsResponse{}, err
	}

	raw := rawDeviceCandidate{
		ID:                 dev.ID,
		Name:               dev.Name,
		IPAddress:          dev.IPAddress,
		Vendor:             dev.Vendor,
		Model:              dev.Model,
		DeviceType:         dev.DeviceType,
		DetectedDeviceType: dev.DetectedDeviceType,
		Description:        dev.Description,
		Status:             dev.Status,
		GroupID:            dev.GroupID,
	}
	ctrlSummary := toWlanControllerSummary(raw, isRecommendedWlanController(raw))

	cacheKey := "wlan_aps:" + strconv.Itoa(deviceID)
	cache := w.tableCache()
	if !forceRefresh && cache != nil {
		if cachedVal, ok := cache.get(cacheKey); ok {
			if cachedResp, ok := cachedVal.(WlanControllerAPsResponse); ok {
				cloned := cloneWlanControllerAPsResponse(cachedResp)
				cloned.Cached = true
				return cloned, nil
			}
		}
	}

	fetchFn := func() (any, error) {
		if !forceRefresh && cache != nil {
			if cachedVal, ok := cache.get(cacheKey); ok {
				if cachedResp, ok := cachedVal.(WlanControllerAPsResponse); ok {
					cloned := cloneWlanControllerAPsResponse(cachedResp)
					cloned.Cached = true
					return cloned, nil
				}
			}
		}
		resp := w.collectWlanControllerAPsLive(ctx, dev, ctrlSummary)
		if resp.ErrorCode == "" && cache != nil {
			cache.set(cacheKey, cloneWlanControllerAPsResponse(resp))
		}
		return resp, nil
	}

	if cache != nil {
		val, err := cache.doOrJoin(cacheKey, fetchFn)
		if err != nil {
			return WlanControllerAPsResponse{}, err
		}
		if resp, ok := val.(WlanControllerAPsResponse); ok {
			return cloneWlanControllerAPsResponse(resp), nil
		}
		return WlanControllerAPsResponse{}, fmt.Errorf("unexpected wlan ap response")
	}
	val, err := fetchFn()
	if err != nil {
		return WlanControllerAPsResponse{}, err
	}
	resp, ok := val.(WlanControllerAPsResponse)
	if !ok {
		return WlanControllerAPsResponse{}, fmt.Errorf("unexpected wlan ap response")
	}
	return cloneWlanControllerAPsResponse(resp), nil
}

func (w *MetricsWriter) collectWlanControllerAPsLive(
	ctx context.Context,
	dev devices.Device,
	ctrlSummary WlanControllerSummary,
) WlanControllerAPsResponse {
	started := time.Now()
	resp := WlanControllerAPsResponse{
		Controller:  ctrlSummary,
		CollectedAt: time.Now().UTC(),
		APGroups:    []string{},
		APs:         []WlanAPDetail{},
	}

	baseOIDs := []string{
		oidWlanApMac,
		oidWlanApSn,
		oidWlanApTypeInfo,
		oidWlanApName,
		oidWlanApGroup,
		oidWlanApRunState,
		oidWlanApSoftwareVersion,
		oidWlanApIpAddress,
		oidWlanApRunTime,
		oidWlanApOnlineTime,
		oidWlanApMemoryUseRate,
		oidWlanApCpuUseRate,
		oidWlanApTemperature,
		oidWlanApOnlineUserNum,
		oidWlanApId,
		oidWlanRadioFreqType,
		oidWlanRadioRunState,
		oidWlanRadioWorkingChannel,
		oidWlanRadioChannelBandwidth,
		oidWlanRadioWorkMode,
		oidWlanRadioNoise,
		oidWlanRadioChUtilizationRate,
		oidWlanRadioChannelFreeRate,
		oidWlanRadioOnlineStaCnt,
		oidWlanRadioStaAveSignalStrength,
	}

	useFM := strings.EqualFold(strings.TrimSpace(dev.Vendor), "futurematrix")
	walkOIDs := make([]string, len(baseOIDs))
	oidAliasToCanonical := make(map[string]string, len(baseOIDs))
	for i, oid := range baseOIDs {
		mapped := oid
		if useFM {
			mapped = snmpmib.RewriteOIDPrefix(oid, huaweiEnterpriseRootOID, fmEnterpriseRootOID)
		}
		walkOIDs[i] = mapped
		oidAliasToCanonical[mapped] = oid
	}

	creds := dev.BuildSNMPTargetCredentials()
	rawPDUs, err := w.snmpWalker()(ctx, creds, walkOIDs)
	if err != nil {
		code, msg := classifyLiveSNMPError(err)
		resp.ErrorCode = code
		resp.ErrorMessage = msg
		resp.DurationMS = time.Since(started).Milliseconds()
		return resp
	}

	truncated := detectTruncatedPDUs(rawPDUs)
	pdus := make(map[string][]gosnmp.SnmpPDU, len(rawPDUs))
	for k, list := range rawPDUs {
		canon := snmpmib.NormalizeOID(k)
		if mapped, ok := oidAliasToCanonical[canon]; ok {
			canon = mapped
		}
		if useFM {
			for i := range list {
				list[i].Name = snmpmib.RewriteOIDPrefix(list[i].Name, fmEnterpriseRootOID, huaweiEnterpriseRootOID)
			}
		}
		pdus[canon] = list
	}

	apMap := buildWlanAPMap(pdus)
	attachWlanRadios(pdus, apMap)

	aps := make([]WlanAPDetail, 0, len(apMap))
	groupSet := make(map[string]struct{})
	var summary WlanAPSummary

	for _, ap := range apMap {
		sort.Slice(ap.Radios, func(i, j int) bool {
			return ap.Radios[i].RadioID < ap.Radios[j].RadioID
		})
		if ap.Name == "" {
			ap.Name = ap.MACAddress
		}
		if ap.APGroup != "" {
			groupSet[ap.APGroup] = struct{}{}
		}
		switch ap.StatusCategory {
		case "online":
			summary.OnlineAPs++
		case "fault":
			summary.FaultAPs++
		case "standby":
			summary.StandbyAPs++
		default:
			summary.OtherAPs++
		}
		summary.TotalClients += ap.OnlineUsers
		summary.TotalRadios += len(ap.Radios)
		for _, r := range ap.Radios {
			if r.RunState == "up" {
				summary.ActiveRadios++
			}
		}
		aps = append(aps, *ap)
	}
	summary.TotalAPs = len(aps)

	sort.Slice(aps, func(i, j int) bool {
		ri := apStatusCategoryRank(aps[i].StatusCategory)
		rj := apStatusCategoryRank(aps[j].StatusCategory)
		if ri != rj {
			return ri < rj
		}
		if aps[i].Name != aps[j].Name {
			return aps[i].Name < aps[j].Name
		}
		return aps[i].MACAddress < aps[j].MACAddress
	})

	groups := make([]string, 0, len(groupSet))
	for g := range groupSet {
		groups = append(groups, g)
	}
	sort.Strings(groups)

	resp.CollectedAt = time.Now().UTC()
	resp.DurationMS = time.Since(started).Milliseconds()
	resp.Truncated = truncated
	resp.Summary = summary
	resp.APGroups = groups
	resp.APs = aps
	return resp
}

func buildWlanAPMap(pdus map[string][]gosnmp.SnmpPDU) map[string]*WlanAPDetail {
	apMap := make(map[string]*WlanAPDetail)
	ensureAP := func(mac string) *WlanAPDetail {
		if existing, ok := apMap[mac]; ok {
			return existing
		}
		state, label, category := mapWlanAPRunState(0)
		entry := &WlanAPDetail{
			MACAddress:     mac,
			RunState:       state,
			RunStateLabel:  label,
			StatusCategory: category,
			Radios:         []WlanAPRadioDetail{},
		}
		apMap[mac] = entry
		return entry
	}

	walkAPCol := func(baseOID string, apply func(ap *WlanAPDetail, pdu gosnmp.SnmpPDU)) {
		for _, pdu := range pdus[baseOID] {
			parts, ok := extractOIDIndexSuffix(pdu.Name, baseOID)
			if !ok || len(parts) != 6 {
				continue
			}
			mac, ok := parseOIDDecimalMAC(parts)
			if !ok {
				continue
			}
			apply(ensureAP(mac), pdu)
		}
	}

	walkAPCol(oidWlanApMac, func(ap *WlanAPDetail, pdu gosnmp.SnmpPDU) {
		if mac := parseMACFromPDU(pdu); mac != "" {
			ap.MACAddress = mac
		}
	})
	walkAPCol(oidWlanApSn, func(ap *WlanAPDetail, pdu gosnmp.SnmpPDU) {
		ap.SerialNumber = parseStringFromPDU(pdu)
	})
	walkAPCol(oidWlanApTypeInfo, func(ap *WlanAPDetail, pdu gosnmp.SnmpPDU) {
		ap.Model = parseStringFromPDU(pdu)
	})
	walkAPCol(oidWlanApName, func(ap *WlanAPDetail, pdu gosnmp.SnmpPDU) {
		ap.Name = parseStringFromPDU(pdu)
	})
	walkAPCol(oidWlanApGroup, func(ap *WlanAPDetail, pdu gosnmp.SnmpPDU) {
		ap.APGroup = parseStringFromPDU(pdu)
	})
	walkAPCol(oidWlanApRunState, func(ap *WlanAPDetail, pdu gosnmp.SnmpPDU) {
		if code, ok := parseIntFromPDU(pdu); ok {
			ap.RunStateCode = code
			ap.RunState, ap.RunStateLabel, ap.StatusCategory = mapWlanAPRunState(code)
		}
	})
	walkAPCol(oidWlanApSoftwareVersion, func(ap *WlanAPDetail, pdu gosnmp.SnmpPDU) {
		ap.SoftwareVersion = parseStringFromPDU(pdu)
	})
	walkAPCol(oidWlanApIpAddress, func(ap *WlanAPDetail, pdu gosnmp.SnmpPDU) {
		if ip := parseIPFromPDU(pdu); ip != "" && ip != "0.0.0.0" {
			ap.IPAddress = ip
		}
	})
	walkAPCol(oidWlanApRunTime, func(ap *WlanAPDetail, pdu gosnmp.SnmpPDU) {
		if ticks, ok := parseIntFromPDU(pdu); ok && ticks >= 0 {
			sec := int64(ticks) / 100
			ap.RunTimeSec = &sec
		}
	})
	walkAPCol(oidWlanApOnlineTime, func(ap *WlanAPDetail, pdu gosnmp.SnmpPDU) {
		if secVal, ok := parseIntFromPDU(pdu); ok && secVal >= 0 {
			sec := int64(secVal)
			ap.OnlineTimeSec = &sec
		}
	})
	walkAPCol(oidWlanApMemoryUseRate, func(ap *WlanAPDetail, pdu gosnmp.SnmpPDU) {
		if pct, ok := parseIntFromPDU(pdu); ok && pct >= 0 && pct <= 100 {
			ap.MemoryUsage = &pct
		}
	})
	walkAPCol(oidWlanApCpuUseRate, func(ap *WlanAPDetail, pdu gosnmp.SnmpPDU) {
		if pct, ok := parseIntFromPDU(pdu); ok && pct >= 0 && pct <= 100 {
			ap.CPUUsage = &pct
		}
	})
	walkAPCol(oidWlanApTemperature, func(ap *WlanAPDetail, pdu gosnmp.SnmpPDU) {
		if temp, ok := parseIntFromPDU(pdu); ok && temp != 255 && temp >= -40 && temp <= 150 {
			ap.Temperature = &temp
		}
	})
	walkAPCol(oidWlanApOnlineUserNum, func(ap *WlanAPDetail, pdu gosnmp.SnmpPDU) {
		if cnt, ok := parseIntFromPDU(pdu); ok && cnt >= 0 {
			ap.OnlineUsers = cnt
		}
	})
	walkAPCol(oidWlanApId, func(ap *WlanAPDetail, pdu gosnmp.SnmpPDU) {
		if id, ok := parseIntFromPDU(pdu); ok && id >= 0 {
			ap.APID = &id
		}
	})

	return apMap
}

func attachWlanRadios(pdus map[string][]gosnmp.SnmpPDU, apMap map[string]*WlanAPDetail) {
	type radioKey struct {
		mac     string
		radioID int
	}
	radioMap := make(map[radioKey]*WlanAPRadioDetail)

	walkRadioCol := func(baseOID string, apply func(r *WlanAPRadioDetail, pdu gosnmp.SnmpPDU)) {
		for _, pdu := range pdus[baseOID] {
			parts, ok := extractOIDIndexSuffix(pdu.Name, baseOID)
			if !ok || len(parts) != 7 {
				continue
			}
			mac, ok := parseOIDDecimalMAC(parts[:6])
			if !ok {
				continue
			}
			_, exists := apMap[mac]
			if !exists {
				continue
			}
			radioID, err := strconv.Atoi(parts[6])
			if err != nil || radioID < 0 {
				continue
			}
			key := radioKey{mac: mac, radioID: radioID}
			r, ok := radioMap[key]
			if !ok {
				r = &WlanAPRadioDetail{
					RadioID:  radioID,
					FreqBand: "未知",
					RunState: "unknown",
				}
				radioMap[key] = r
			}
			apply(r, pdu)
		}
	}

	walkRadioCol(oidWlanRadioFreqType, func(r *WlanAPRadioDetail, pdu gosnmp.SnmpPDU) {
		if code, ok := parseIntFromPDU(pdu); ok {
			r.FreqBand = mapWlanRadioFreqBand(code)
		}
	})
	walkRadioCol(oidWlanRadioRunState, func(r *WlanAPRadioDetail, pdu gosnmp.SnmpPDU) {
		if code, ok := parseIntFromPDU(pdu); ok {
			r.RunState = mapWlanRadioRunState(code)
		}
	})
	walkRadioCol(oidWlanRadioWorkingChannel, func(r *WlanAPRadioDetail, pdu gosnmp.SnmpPDU) {
		if ch, ok := parseIntFromPDU(pdu); ok && ch > 0 && ch != 255 {
			r.Channel = &ch
		}
	})
	walkRadioCol(oidWlanRadioChannelBandwidth, func(r *WlanAPRadioDetail, pdu gosnmp.SnmpPDU) {
		if code, ok := parseIntFromPDU(pdu); ok {
			r.Bandwidth = mapWlanRadioBandwidth(code)
		}
	})
	walkRadioCol(oidWlanRadioWorkMode, func(r *WlanAPRadioDetail, pdu gosnmp.SnmpPDU) {
		if code, ok := parseIntFromPDU(pdu); ok {
			r.WorkMode = mapWlanRadioWorkMode(code)
		}
	})
	walkRadioCol(oidWlanRadioNoise, func(r *WlanAPRadioDetail, pdu gosnmp.SnmpPDU) {
		if noise, ok := parseIntFromPDU(pdu); ok && noise != 0 {
			r.NoiseDBm = &noise
		}
	})
	walkRadioCol(oidWlanRadioChUtilizationRate, func(r *WlanAPRadioDetail, pdu gosnmp.SnmpPDU) {
		if util, ok := parseIntFromPDU(pdu); ok && util >= 0 && util <= 100 {
			r.ChannelUtilization = &util
		}
	})
	walkRadioCol(oidWlanRadioChannelFreeRate, func(r *WlanAPRadioDetail, pdu gosnmp.SnmpPDU) {
		if free, ok := parseIntFromPDU(pdu); ok && free >= 0 && free <= 100 {
			r.ChannelFreeRate = &free
		}
	})
	walkRadioCol(oidWlanRadioOnlineStaCnt, func(r *WlanAPRadioDetail, pdu gosnmp.SnmpPDU) {
		if cnt, ok := parseIntFromPDU(pdu); ok && cnt >= 0 {
			r.OnlineStaCount = cnt
		}
	})
	walkRadioCol(oidWlanRadioStaAveSignalStrength, func(r *WlanAPRadioDetail, pdu gosnmp.SnmpPDU) {
		if sig, ok := parseIntFromPDU(pdu); ok && sig != 0 {
			r.AvgSignalDBm = &sig
		}
	})

	for key, radio := range radioMap {
		if ap, ok := apMap[key.mac]; ok {
			ap.Radios = append(ap.Radios, *radio)
		}
	}
}

func mapWlanAPRunState(code int) (string, string, string) {
	switch code {
	case 1:
		return "idle", "空闲", "transitioning"
	case 2:
		return "autofind", "自动发现", "transitioning"
	case 3:
		return "typeNotMatch", "型号不匹配", "fault"
	case 4:
		return "fault", "故障离线", "fault"
	case 5:
		return "config", "配置中", "transitioning"
	case 6:
		return "configFailed", "配置失败", "fault"
	case 7:
		return "download", "版本下载中", "transitioning"
	case 8:
		return "normal", "正常在线", "online"
	case 9:
		return "committing", "提交中", "transitioning"
	case 10:
		return "commitFailed", "提交失败", "fault"
	case 11:
		return "standby", "备机在线", "standby"
	case 12:
		return "verMismatch", "版本不匹配", "fault"
	case 13:
		return "nameConflicted", "名称冲突", "fault"
	case 14:
		return "invalid", "无效状态", "fault"
	case 15:
		return "countryCodeMismatch", "国家码不匹配", "fault"
	default:
		return "unknown", "未知状态", "transitioning"
	}
}

func mapWlanRadioFreqBand(code int) string {
	switch code {
	case 1:
		return "2.4G"
	case 2:
		return "5G"
	case 3:
		return "6G"
	default:
		return "未知"
	}
}

func mapWlanRadioRunState(code int) string {
	switch code {
	case 1:
		return "up"
	case 2:
		return "down"
	default:
		return "unknown"
	}
}

func mapWlanRadioBandwidth(code int) string {
	switch code {
	case 1:
		return "20MHz"
	case 2:
		return "40MHz+"
	case 3:
		return "40MHz-"
	case 4:
		return "80MHz"
	case 5:
		return "160MHz"
	case 6:
		return "320MHz"
	default:
		return ""
	}
}

func mapWlanRadioWorkMode(code int) string {
	switch code {
	case 1:
		return "普通模式"
	case 2:
		return "监控模式"
	case 4:
		return "跨频段扫描"
	case 5:
		return "代理扫描"
	default:
		return ""
	}
}

func apStatusCategoryRank(cat string) int {
	switch cat {
	case "fault":
		return 0
	case "transitioning":
		return 1
	case "standby":
		return 2
	case "online":
		return 3
	default:
		return 4
	}
}

func isRecommendedWlanController(row rawDeviceCandidate) bool {
	detected := strings.TrimSpace(derefString(row.DetectedDeviceType))
	if strings.EqualFold(detected, "ap") || strings.EqualFold(strings.TrimSpace(row.DeviceType), "ap") {
		return true
	}
	combined := strings.Join([]string{
		row.Name,
		derefString(row.Model),
		derefString(row.Description),
	}, " ")
	return wlanACKeywordPattern.MatchString(combined)
}

func toWlanControllerSummary(row rawDeviceCandidate, recommended bool) WlanControllerSummary {
	return WlanControllerSummary{
		ID:                 row.ID,
		Name:               row.Name,
		IPAddress:          row.IPAddress,
		Vendor:             row.Vendor,
		Model:              strings.TrimSpace(derefString(row.Model)),
		DeviceType:         row.DeviceType,
		DetectedDeviceType: strings.TrimSpace(derefString(row.DetectedDeviceType)),
		Status:             row.Status,
		GroupID:            row.GroupID,
		IsRecommendedAC:    recommended,
	}
}

func cloneWlanControllerAPsResponse(src WlanControllerAPsResponse) WlanControllerAPsResponse {
	out := src
	out.APGroups = slices.Clone(src.APGroups)
	if out.APGroups == nil {
		out.APGroups = []string{}
	}
	if len(src.APs) > 0 {
		out.APs = make([]WlanAPDetail, len(src.APs))
		for i, ap := range src.APs {
			ap.Radios = slices.Clone(ap.Radios)
			if ap.Radios == nil {
				ap.Radios = []WlanAPRadioDetail{}
			}
			out.APs[i] = ap
		}
	} else {
		out.APs = []WlanAPDetail{}
	}
	return out
}
