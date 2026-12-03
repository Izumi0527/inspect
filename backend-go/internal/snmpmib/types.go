package snmpmib

import (
	"fmt"
	"sort"
	"strings"
)

type Registry struct {
	SchemaVersion int               `json:"schema_version"`
	Description   string            `json:"description"`
	Vendors       map[string]Vendor `json:"vendors"`
	Common        CommonSection     `json:"common"`
	Metrics       MetricsSection    `json:"metrics"`
	Catalog       FeatureCatalog    `json:"catalog,omitempty"`
	Trap          TrapSection       `json:"trap"`
}

type Vendor struct {
	DisplayName        string   `json:"display_name"`
	MIBFamily          string   `json:"mib_family,omitempty"`
	Aliases            []string `json:"aliases"`
	EnterprisePrefixes []string `json:"enterprise_prefixes"`
	// LLDPEnable 是厂商私有 MIB 里的 LLDP 全局开关（华为 hwLldpEnable：1=enabled、2=disabled）。
	// 它位于企业子树、在缺省 SNMP 视图内可读，因此即使 LLDP-MIB(1.0.8802) 被视图拒绝也能
	// 判断「设备根本没开 LLDP」；未核实的厂商留空。
	LLDPEnable OIDDefinition `json:"lldp_enable,omitempty"`
}

type CommonSection struct {
	Probe      ProbeSection      `json:"probe"`
	System     SystemSection     `json:"system"`
	Interfaces InterfacesSection `json:"interfaces"`
	Ethernet   EthernetSection   `json:"ethernet"`
	LLDP       LLDPSection       `json:"lldp"`
	// HostResources 是 HOST-RESOURCES-MIB(RFC 2790) 的主机资源，服务器巡检使用；
	// 网络设备普遍不实现，读不到属预期（对应检查项判 skip）。
	HostResources HostResourcesSection `json:"host_resources"`
	// BridgeSTP 是 RFC 1493 (BRIDGE-MIB) 的生成树 OID，交换机巡检使用；
	// 标量 OID，单次 GET 即可读取。
	BridgeSTP BridgeSTPSection `json:"bridge_stp"`
	// QBridge 是 BRIDGE-MIB / Q-BRIDGE-MIB 的交换机 VLAN 与转发表 OID。
	QBridge QBridgeSection `json:"q_bridge"`
}

// QBridgeSection 承载 BRIDGE-MIB / Q-BRIDGE-MIB 的端口数、VLAN 容量及 FDB 动态表项 OID。
type QBridgeSection struct {
	Dot1dBaseNumPorts      OIDDefinition `json:"dot1d_base_num_ports"`
	Dot1qMaxVlanID         OIDDefinition `json:"dot1q_max_vlan_id"`
	Dot1qMaxSupportedVlans OIDDefinition `json:"dot1q_max_supported_vlans"`
	Dot1qNumVlans          OIDDefinition `json:"dot1q_num_vlans"`
	Dot1qGvrpStatus        OIDDefinition `json:"dot1q_gvrp_status"`
	Dot1qFdbDynamicCount   OIDDefinition `json:"dot1q_fdb_dynamic_count"`
}

// BridgeSTPSection 承载 RFC 1493 (BRIDGE-MIB) 的 dot1dStp 标量 OID。
type BridgeSTPSection struct {
	StpProtocolSpec            OIDDefinition `json:"stp_protocol_spec"`
	StpTimeSinceTopologyChange OIDDefinition `json:"stp_time_since_topology_change"`
	StpTopChanges              OIDDefinition `json:"stp_top_changes"`
	StpPriority                OIDDefinition `json:"stp_priority"`
	StpDesignatedRoot          OIDDefinition `json:"stp_designated_root"`
	StpRootCost                OIDDefinition `json:"stp_root_cost"`
	StpRootPort                OIDDefinition `json:"stp_root_port"`
}

// HostResourcesSection 承载主机资源 OID。各项均可选，为空时采集端跳过。
type HostResourcesSection struct {
	// SystemUptime(hrSystemUptime) 是主机开机时长。服务器上的 sysUpTime 只是
	// SNMP 代理进程的运行时长，重启 snmpd 就会清零。
	SystemUptime OIDDefinition `json:"system_uptime"`
	// StorageEntry(hrStorageEntry) 整行一次 walk 取回类型、描述、分配单元、容量、已用五列，
	// 采集端据此挑出固定磁盘（hrStorageFixedDisk）计算分区使用率。
	StorageEntry OIDDefinition `json:"storage_entry"`
}

// LLDPSection 承载 LLDP-MIB(IEEE 802.1AB, 1.0.8802.1.1.2) 的邻居发现 OID。
// lldpRemTable 索引为 TimeMark.LocalPortNum.RemIndex；
// lldpRemManAddrTable 在其后再接 AddrSubtype.AddrLen.Addr...，管理地址藏在索引里而非值里。
// 各项均可选：设备未启用 LLDP 或 SNMP 视图未放行时采集端跳过，不影响其他指标。
//
// 1.0.8802 不在 internet(1.3.6.1) 之下，华为等设备的缺省视图不包含它；被视图拒绝时 walk
// 得到 0 行且无错误，与「表可读但无邻居」不可区分。LocChassisID 标量因此兼作可读性探针：
// 返回 NoSuchObject/NoSuchInstance 即整个子树不可读。
type LLDPSection struct {
	LocChassisIDSubtype OIDDefinition `json:"loc_chassis_id_subtype"`
	LocChassisID        OIDDefinition `json:"loc_chassis_id"`
	LocSysCapEnabled    OIDDefinition `json:"loc_sys_cap_enabled"`
	LocPortID           OIDDefinition `json:"loc_port_id"`
	LocPortDesc         OIDDefinition `json:"loc_port_desc"`
	RemChassisIDSubtype OIDDefinition `json:"rem_chassis_id_subtype"`
	RemChassisID        OIDDefinition `json:"rem_chassis_id"`
	RemPortIDSubtype    OIDDefinition `json:"rem_port_id_subtype"`
	RemPortID           OIDDefinition `json:"rem_port_id"`
	RemPortDesc         OIDDefinition `json:"rem_port_desc"`
	RemSysName          OIDDefinition `json:"rem_sys_name"`
	RemSysDesc          OIDDefinition `json:"rem_sys_desc"`
	RemSysCapEnabled    OIDDefinition `json:"rem_sys_cap_enabled"`
	RemManAddrIfSubtype OIDDefinition `json:"rem_man_addr_if_subtype"`
}

// EthernetSection 承载 EtherLike-MIB 的以太网专有指标。
// 与 InterfacesSection 分开：后者是 IF-MIB（所有接口类型通用），
// 本节仅对以太网口有意义，非以太网设备取不到属预期。
type EthernetSection struct {
	Dot3DuplexStatus OIDDefinition `json:"dot3_duplex_status"`
}

type ProbeSection struct {
	SysDescr OIDDefinition `json:"sys_descr"`
}

type SystemSection struct {
	SysObjectID OIDDefinition `json:"sys_object_id"`
	SysUptime   OIDDefinition `json:"sys_uptime"`
	SysName     OIDDefinition `json:"sys_name"`
	SysLocation OIDDefinition `json:"sys_location"`
	// sysServices 是 OSI 层能力位图：bit1(0x02)=数据链路层(L2)、bit2(0x04)=网络层(L3)。
	// 作为设备分类的最后兜底信号，可靠度低于 LLDP 能力位与产品线关键字。
	SysServices OIDDefinition `json:"sys_services"`
	// ENTITY-MIB(RFC 4133) 物理实体表，用于采集设备型号与软件版本。
	// 整机通常是实体表中 entPhysicalClass=chassis 的那一行，实践中取首个非空值即可。
	EntPhysicalDescr       OIDDefinition `json:"ent_physical_descr"`
	EntPhysicalModelName   OIDDefinition `json:"ent_physical_model_name"`
	EntPhysicalSoftwareRev OIDDefinition `json:"ent_physical_software_rev"`
	EntPhysicalClass       OIDDefinition `json:"ent_physical_class"`
	EntPhysicalName        OIDDefinition `json:"ent_physical_name"`
	EntPhysicalSerialNum   OIDDefinition `json:"ent_physical_serial_num"`
	// BRIDGE-MIB 桥 MAC。华为/H3C 的 LLDP 机箱 ID（macAddress 子类型）就是桥 MAC，且它在缺省
	// 视图内可读，用作 lldpLocChassisId 不可读时的设备身份兜底，让别的设备上报的邻居能匹配回本机。
	Dot1dBaseBridgeAddress OIDDefinition `json:"dot1d_base_bridge_address"`
}

type InterfacesSection struct {
	IfDescr       OIDDefinition `json:"if_descr"`
	IfName        OIDDefinition `json:"if_name"`
	IfAlias       OIDDefinition `json:"if_alias"`
	IfSpeed       OIDDefinition `json:"if_speed"`
	IfInOctets    OIDDefinition `json:"if_in_octets"`
	IfOutOctets   OIDDefinition `json:"if_out_octets"`
	IfHCInOctets  OIDDefinition `json:"if_hc_in_octets"`
	IfHCOutOctets OIDDefinition `json:"if_hc_out_octets"`
	IfHighSpeed   OIDDefinition `json:"if_high_speed"`
	IfOperStatus  OIDDefinition `json:"if_oper_status"`

	// 以下为接口健康类 OID。它们都是可选的：registry 里为空时采集端跳过，
	// 对应检查项判 skip 而非 fail——老设备或精简 agent 不上报属预期。
	IfAdminStatus   OIDDefinition `json:"if_admin_status"`
	IfInErrors      OIDDefinition `json:"if_in_errors"`
	IfOutErrors     OIDDefinition `json:"if_out_errors"`
	IfInDiscards    OIDDefinition `json:"if_in_discards"`
	IfOutDiscards   OIDDefinition `json:"if_out_discards"`
	IfInUcastPkts   OIDDefinition `json:"if_in_ucast_pkts"`
	IfOutUcastPkts  OIDDefinition `json:"if_out_ucast_pkts"`
	IfInNUcastPkts  OIDDefinition `json:"if_in_nucast_pkts"`
	IfOutNUcastPkts OIDDefinition `json:"if_out_nucast_pkts"`
}

type OIDDefinition struct {
	OID       string `json:"oid"`
	Method    string `json:"method"`
	ValueType string `json:"value_type"`
}

type MetricsSection struct {
	CPUUsage    []MetricCandidate `json:"cpu_usage"`
	MemoryUsage []MetricCandidate `json:"memory_usage"`
	Temperature []MetricCandidate `json:"temperature"`
}

type MetricCandidate struct {
	ID        string   `json:"id"`
	Vendors   []string `json:"vendors"`
	Method    string   `json:"method"`
	OIDs      []string `json:"oids"`
	Strategy  string   `json:"strategy"`
	Aggregate string   `json:"aggregate,omitempty"`
}

type FeatureCatalog map[string]VendorFeatureCatalog

type VendorFeatureCatalog map[string][]CatalogOID

type CatalogOID struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	OID         string `json:"oid"`
	Method      string `json:"method"`
	ValueType   string `json:"value_type"`
	Unit        string `json:"unit,omitempty"`
	Description string `json:"description"`
}

type TrapSection struct {
	Core      TrapCoreSection         `json:"core"`
	Overrides map[string]TrapOverride `json:"overrides"`
}

type TrapCoreSection struct {
	TrapOID      string `json:"trap_oid"`
	SysUptime    string `json:"sys_uptime"`
	Community    string `json:"community"`
	Enterprise   string `json:"enterprise"`
	AgentAddress string `json:"agent_address"`
}

type TrapOverride struct {
	Level    string `json:"level"`
	Facility string `json:"facility"`
}

func (r Registry) Validate() error {
	if r.SchemaVersion != 1 {
		return fmt.Errorf("unsupported schema_version: %d", r.SchemaVersion)
	}

	if len(r.Vendors) == 0 {
		return fmt.Errorf("vendors is required")
	}

	if err := validateOIDDefinition("common.probe.sys_descr", r.Common.Probe.SysDescr); err != nil {
		return err
	}
	if err := validateOIDDefinition("common.system.sys_uptime", r.Common.System.SysUptime); err != nil {
		return err
	}
	if err := validateOIDDefinition("common.interfaces.if_descr", r.Common.Interfaces.IfDescr); err != nil {
		return err
	}
	if err := validateOIDDefinition("common.interfaces.if_hc_in_octets", r.Common.Interfaces.IfHCInOctets); err != nil {
		return err
	}
	if err := validateOIDDefinition("common.interfaces.if_hc_out_octets", r.Common.Interfaces.IfHCOutOctets); err != nil {
		return err
	}

	if err := validateMetricCandidates("metrics.cpu_usage", r.Metrics.CPUUsage); err != nil {
		return err
	}
	if err := validateMetricCandidates("metrics.memory_usage", r.Metrics.MemoryUsage); err != nil {
		return err
	}
	if err := validateMetricCandidates("metrics.temperature", r.Metrics.Temperature); err != nil {
		return err
	}
	if err := validateFeatureCatalog(r.Catalog, r.Vendors); err != nil {
		return err
	}

	if strings.TrimSpace(r.Trap.Core.TrapOID) == "" {
		return fmt.Errorf("trap.core.trap_oid is required")
	}
	if strings.TrimSpace(r.Trap.Core.SysUptime) == "" {
		return fmt.Errorf("trap.core.sys_uptime is required")
	}
	if strings.TrimSpace(r.Trap.Core.Community) == "" {
		return fmt.Errorf("trap.core.community is required")
	}
	if strings.TrimSpace(r.Trap.Core.Enterprise) == "" {
		return fmt.Errorf("trap.core.enterprise is required")
	}
	if strings.TrimSpace(r.Trap.Core.AgentAddress) == "" {
		return fmt.Errorf("trap.core.agent_address is required")
	}

	for key, vendor := range r.Vendors {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("vendors key cannot be empty")
		}
		if strings.TrimSpace(vendor.DisplayName) == "" {
			return fmt.Errorf("vendors.%s.display_name is required", key)
		}
		if err := validateVendorMIBFamily(key, vendor, r.Vendors); err != nil {
			return err
		}
	}

	for oid, override := range r.Trap.Overrides {
		if strings.TrimSpace(oid) == "" {
			return fmt.Errorf("trap.overrides key cannot be empty")
		}
		if strings.TrimSpace(override.Level) == "" {
			return fmt.Errorf("trap.overrides.%s.level is required", oid)
		}
		if strings.TrimSpace(override.Facility) == "" {
			return fmt.Errorf("trap.overrides.%s.facility is required", oid)
		}
	}

	return nil
}

func (r Registry) ResolveVendor(vendor string) string {
	normalized := normalizeToken(vendor)
	if normalized == "" {
		return ""
	}

	if _, ok := r.Vendors[normalized]; ok {
		return normalized
	}

	for key, item := range r.Vendors {
		for _, alias := range item.Aliases {
			if normalizeToken(alias) == normalized {
				return key
			}
		}
	}

	return normalized
}

// ResolveMIBFamily 解析厂商所属的共享 MIB 家族键（例如 futurematrix -> huawei）；未配置时返回规范化厂商键本身。
func (r Registry) ResolveMIBFamily(vendor string) string {
	resolved := r.ResolveVendor(vendor)
	if resolved == "" {
		return ""
	}
	cur := resolved
	seen := map[string]bool{cur: true}
	maxDepth := len(r.Vendors) + 1
	for i := 0; i < maxDepth; i++ {
		item, ok := r.Vendors[cur]
		if !ok {
			break
		}
		family := normalizeToken(item.MIBFamily)
		if family == "" || seen[family] {
			break
		}
		seen[family] = true
		cur = family
	}
	return cur
}

// IsHuaweiFamilyVendor 判定给定厂商名/别名是否属于华为 VRP MIB 家族（含 huawei 与 futurematrix）。
func IsHuaweiFamilyVendor(vendor string) bool {
	norm := normalizeToken(vendor)
	if norm == "" {
		return false
	}
	if reg, err := DefaultRegistry(); err == nil && reg != nil {
		family := reg.ResolveMIBFamily(vendor)
		resolved := reg.ResolveVendor(vendor)
		if family == "huawei" || resolved == "huawei" || resolved == "futurematrix" {
			return true
		}
	}
	switch norm {
	case "huawei", "futurematrix", "future_matrix", "huarong",
		"cloudengine", "quidway", "huawei_vrp", "huawei_v600",
		"huawei_vrp8", "huawei_technologies", "华为":
		return true
	default:
		return false
	}
}

// ResolveVendorByContext 结合台账 vendor、SNMP sysObjectID 与 sysDescr 综合推断规范厂商键。
// 先查显式 vendor / aliases；若已注册厂商与硬件 sysObjectID / sysDescr 属于同一 MIB 家族（如 huawei <-> futurematrix），
// 以硬件权威特征为准纠正具体品牌；不得跨越不同 MIB 家族覆盖（如 h3c）。
func (r Registry) ResolveVendorByContext(vendor, sysObjectID, sysDescr string) string {
	resolved := r.ResolveVendor(vendor)
	sysObjMatched := r.matchVendorByEnterprisePrefix(sysObjectID)
	if resolved != "" {
		if _, ok := r.Vendors[resolved]; ok {
			resolvedFamily := r.ResolveMIBFamily(resolved)
			if sysObjMatched != "" && resolvedFamily == r.ResolveMIBFamily(sysObjMatched) {
				return sysObjMatched
			}
			if sysObjMatched == "" && !hasThirdPartyEnterpriseOID(sysObjectID) {
				if sysDescrMatched := matchExplicitBrandBySysDescr(sysDescr); sysDescrMatched != "" &&
					resolvedFamily == r.ResolveMIBFamily(sysDescrMatched) {
					return sysDescrMatched
				}
			}
			return resolved
		}
	}

	if sysObjMatched != "" {
		return sysObjMatched
	}

	// 若台账已显式指明未注册的第三方厂商（如 cisco/ruijie/linux），
	// 或 sysObjectID 属于明确的非注册企业号（如 .9/.8072），尊重原归属不以 sysDescr 强行覆盖。
	if !isGenericVendorPlaceholder(resolved) || hasThirdPartyEnterpriseOID(sysObjectID) {
		return resolved
	}

	if matched := matchVendorBySysDescr(sysDescr); matched != "" {
		return matched
	}

	return resolved
}

func isGenericVendorPlaceholder(resolved string) bool {
	switch resolved {
	case "", "other", "unknown", "auto", "default":
		return true
	default:
		return false
	}
}

func hasThirdPartyEnterpriseOID(sysObjectID string) bool {
	normalized := NormalizeOID(sysObjectID)
	return strings.HasPrefix(normalized, "1.3.6.1.4.1.")
}

func (r Registry) matchVendorByEnterprisePrefix(sysObjectID string) string {
	normalizedOID := NormalizeOID(sysObjectID)
	if normalizedOID == "" || len(r.Vendors) == 0 {
		return ""
	}

	vendorKeys := make([]string, 0, len(r.Vendors))
	for key := range r.Vendors {
		vendorKeys = append(vendorKeys, key)
	}
	sort.Strings(vendorKeys)

	bestVendor := ""
	bestPrefixLen := -1
	for _, key := range vendorKeys {
		prefixLen := longestMatchingPrefixLen(normalizedOID, r.Vendors[key].EnterprisePrefixes)
		if prefixLen > bestPrefixLen {
			bestPrefixLen = prefixLen
			bestVendor = key
		}
	}
	return bestVendor
}

func longestMatchingPrefixLen(normalizedOID string, prefixes []string) int {
	bestLen := -1
	for _, rawPrefix := range prefixes {
		prefix := NormalizeOID(rawPrefix)
		if prefix == "" {
			continue
		}
		// 检查精确相等或 "." 边界，防止 1.3.6.1.4.1.2011 误匹配 1.3.6.1.4.1.20110
		if (normalizedOID == prefix || strings.HasPrefix(normalizedOID, prefix+".")) && len(prefix) > bestLen {
			bestLen = len(prefix)
		}
	}
	return bestLen
}

func matchExplicitBrandBySysDescr(sysDescr string) string {
	lower := strings.ToLower(strings.TrimSpace(sysDescr))
	if lower == "" {
		return ""
	}
	if containsFutureMatrixBrand(lower) {
		return "futurematrix"
	}
	if strings.Contains(lower, "huawei versatile routing platform") ||
		strings.Contains(lower, "cloudengine") ||
		strings.Contains(lower, "quidway") ||
		strings.HasPrefix(lower, "huawei ") {
		return "huawei"
	}
	if strings.Contains(lower, "h3c comware") ||
		strings.Contains(lower, "comware platform") ||
		strings.Contains(lower, "new h3c") ||
		strings.HasPrefix(lower, "h3c ") {
		return "h3c"
	}
	if strings.Contains(lower, "legendsec") ||
		strings.Contains(lower, "secgate") ||
		strings.Contains(lower, "qianxin") ||
		hasNSGTokenPrefix(lower) {
		return "qianxin"
	}
	return ""
}

func hasNSGTokenPrefix(lower string) bool {
	for _, token := range strings.Fields(lower) {
		trimmed := strings.TrimLeft(token, "([\"'")
		if strings.HasPrefix(trimmed, "nsg") {
			return true
		}
	}
	return false
}

func matchVendorBySysDescr(sysDescr string) string {
	if matched := matchExplicitBrandBySysDescr(sysDescr); matched != "" {
		return matched
	}
	lower := strings.ToLower(strings.TrimSpace(sysDescr))
	if strings.Contains(lower, "vrp (r) software") {
		return "huawei"
	}
	return ""
}

func (r Registry) lookupCatalogEntriesForKey(vendorKey, normalizedCategory string) []CatalogOID {
	vendorCatalog, ok := r.Catalog[vendorKey]
	if !ok {
		return nil
	}
	for key, entries := range vendorCatalog {
		if normalizeToken(key) != normalizedCategory {
			continue
		}
		return append([]CatalogOID(nil), entries...)
	}
	return nil
}

func (r Registry) CatalogEntries(vendor string, category string) []CatalogOID {
	if len(r.Catalog) == 0 {
		return nil
	}

	resolvedVendor := r.ResolveVendor(vendor)
	if resolvedVendor == "" {
		return nil
	}

	normalizedCategory := normalizeToken(category)
	if normalizedCategory == "" {
		return nil
	}

	if entries := r.lookupCatalogEntriesForKey(resolvedVendor, normalizedCategory); len(entries) > 0 {
		return entries
	}
	if family := r.ResolveMIBFamily(resolvedVendor); family != "" && family != resolvedVendor {
		return r.lookupCatalogEntriesForKey(family, normalizedCategory)
	}
	return nil
}

func (r Registry) MetricCandidates(metricName string, vendor string) []MetricCandidate {
	var source []MetricCandidate
	switch metricName {
	case "cpu_usage":
		source = r.Metrics.CPUUsage
	case "memory_usage":
		source = r.Metrics.MemoryUsage
	case "temperature":
		source = r.Metrics.Temperature
	default:
		return nil
	}

	if len(source) == 0 {
		return nil
	}

	resolvedVendor := r.ResolveVendor(vendor)
	if resolvedVendor == "" {
		return append([]MetricCandidate(nil), source...)
	}

	mibFamily := r.ResolveMIBFamily(resolvedVendor)
	exact := make([]MetricCandidate, 0, len(source))
	family := make([]MetricCandidate, 0, len(source))
	fallback := make([]MetricCandidate, 0, len(source))
	for _, candidate := range source {
		if candidateSupportsVendor(candidate, resolvedVendor) {
			exact = append(exact, candidate)
			continue
		}
		if mibFamily != "" && mibFamily != resolvedVendor && candidateSupportsVendor(candidate, mibFamily) {
			family = append(family, candidate)
			continue
		}
		if candidateIsWildcard(candidate) {
			fallback = append(fallback, candidate)
		}
	}

	out := make([]MetricCandidate, 0, len(exact)+len(family)+len(fallback))
	out = append(out, exact...)
	out = append(out, family...)
	out = append(out, fallback...)
	return out
}

const (
	huaweiCanonicalEnterprisePrefix = "1.3.6.1.4.1.2011"
	futureMatrixEnterprisePrefix    = "1.3.6.1.4.1.56813"
)

// RewriteOIDPrefix 严格按精确相等或 "." 边界把 oid 前缀由 fromPrefix 替换为 toPrefix，
// 防止误改 1.3.6.1.4.1.20110 或标准 MIB（1.3.6.1.2.1.* / 1.0.8802.*）。
func RewriteOIDPrefix(oid, fromPrefix, toPrefix string) string {
	normOID := NormalizeOID(oid)
	if normOID == "" {
		return ""
	}
	from := NormalizeOID(fromPrefix)
	to := NormalizeOID(toPrefix)
	if from == "" || to == "" || from == to {
		return normOID
	}
	if normOID == from {
		return to
	}
	if strings.HasPrefix(normOID, from+".") {
		return to + normOID[len(from):]
	}
	return normOID
}

// CanonicalizeHuaweiEnterpriseOID 将 FutureMatrix (PEN 56813) OID 按 "." 边界归一到华为基线 (PEN 2011)。
func CanonicalizeHuaweiEnterpriseOID(oid string) string {
	return RewriteOIDPrefix(oid, futureMatrixEnterprisePrefix, huaweiCanonicalEnterprisePrefix)
}

func firstOptionalArg(args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	return ""
}

func containsFutureMatrixBrand(values ...string) bool {
	for _, raw := range values {
		lower := strings.ToLower(strings.TrimSpace(raw))
		if lower == "" {
			continue
		}
		if strings.Contains(lower, "futurematrix") ||
			strings.Contains(lower, "future_matrix") ||
			strings.Contains(lower, "future-matrix") ||
			strings.Contains(lower, "huarong") {
			return true
		}
	}
	return false
}

func findMatchingPrefix(normalizedOID string, prefixes []string) string {
	if normalizedOID == "" {
		return ""
	}
	best := ""
	for _, raw := range prefixes {
		prefix := NormalizeOID(raw)
		if prefix == "" {
			continue
		}
		if (normalizedOID == prefix || strings.HasPrefix(normalizedOID, prefix+".")) && len(prefix) > len(best) {
			best = prefix
		}
	}
	return best
}

// ResolveEnterprisePrefix 解析设备当前应使用的企业 OID 前缀：
// 当 sysObjectID 命中非基线前缀（如 56813）、resolvedVendor 自身前缀不同于家族基线（如 futurematrix），
// 或未命中且 vendor/sysDescr 明确含 FutureMatrix/Huarong 时，返回 ("1.3.6.1.4.1.2011", "1.3.6.1.4.1.56813")。
func (r Registry) ResolveEnterprisePrefix(vendor, sysObjectID string, sysDescr ...string) (canonicalPrefix, activePrefix string) {
	descr := firstOptionalArg(sysDescr)
	resolvedVendor := r.ResolveVendorByContext(vendor, sysObjectID, descr)
	resolvedItem, hasResolved := r.Vendors[resolvedVendor]
	familyVendor := r.ResolveMIBFamily(resolvedVendor)
	familyItem, hasFamily := r.Vendors[familyVendor]

	if hasFamily && len(familyItem.EnterprisePrefixes) > 0 {
		canonicalPrefix = NormalizeOID(familyItem.EnterprisePrefixes[0])
	}
	if canonicalPrefix == "" && hasResolved && len(resolvedItem.EnterprisePrefixes) > 0 {
		canonicalPrefix = NormalizeOID(resolvedItem.EnterprisePrefixes[0])
	}
	if canonicalPrefix == "" {
		return "", ""
	}
	activePrefix = canonicalPrefix

	normSysObj := NormalizeOID(sysObjectID)
	if hasResolved {
		if matched := findMatchingPrefix(normSysObj, resolvedItem.EnterprisePrefixes); matched != "" {
			return canonicalPrefix, matched
		}
	}
	if hasFamily && familyVendor != resolvedVendor {
		if matched := findMatchingPrefix(normSysObj, familyItem.EnterprisePrefixes); matched != "" {
			return canonicalPrefix, matched
		}
	}
	if hasResolved && len(resolvedItem.EnterprisePrefixes) > 0 {
		if primary := NormalizeOID(resolvedItem.EnterprisePrefixes[0]); primary != "" && primary != canonicalPrefix {
			activePrefix = primary
		}
	}
	if activePrefix == canonicalPrefix && (resolvedVendor == "huawei" || familyVendor == "huawei") && containsFutureMatrixBrand(vendor, descr) {
		if hasFamily && len(familyItem.EnterprisePrefixes) > 1 {
			if secondary := NormalizeOID(familyItem.EnterprisePrefixes[1]); secondary != "" {
				activePrefix = secondary
			}
		} else if len(resolvedItem.EnterprisePrefixes) > 1 {
			if secondary := NormalizeOID(resolvedItem.EnterprisePrefixes[1]); secondary != "" {
				activePrefix = secondary
			}
		} else {
			activePrefix = futureMatrixEnterprisePrefix
		}
	}
	return canonicalPrefix, activePrefix
}

// RewriteVendorOID 根据设备上下文动态重写厂商私有 OID（例如 2011.* -> 56813.*）。
func (r Registry) RewriteVendorOID(vendor, sysObjectID, oid string, sysDescr ...string) string {
	canonical, active := r.ResolveEnterprisePrefix(vendor, sysObjectID, sysDescr...)
	if canonical == "" || active == "" || canonical == active {
		return NormalizeOID(oid)
	}
	return RewriteOIDPrefix(oid, canonical, active)
}

// MetricCandidatesForDevice 返回按设备上下文深拷贝并完成企业 OID 重写的指标候选列表。
func (r Registry) MetricCandidatesForDevice(metricName, vendor, sysObjectID string, sysDescr ...string) []MetricCandidate {
	descr := firstOptionalArg(sysDescr)
	resolvedVendor := r.ResolveVendorByContext(vendor, sysObjectID, descr)
	base := r.MetricCandidates(metricName, resolvedVendor)
	if len(base) == 0 {
		return nil
	}
	out := make([]MetricCandidate, len(base))
	for i, cand := range base {
		cloned := cand
		cloned.Vendors = append([]string(nil), cand.Vendors...)
		cloned.OIDs = make([]string, len(cand.OIDs))
		for j, oid := range cand.OIDs {
			cloned.OIDs[j] = r.RewriteVendorOID(vendor, sysObjectID, oid, descr)
		}
		out[i] = cloned
	}
	return out
}

// CatalogEntriesForDevice 返回按设备上下文完成企业 OID 重写的扩展特征目录条目。
func (r Registry) CatalogEntriesForDevice(vendor, category, sysObjectID string, sysDescr ...string) []CatalogOID {
	descr := firstOptionalArg(sysDescr)
	resolvedVendor := r.ResolveVendorByContext(vendor, sysObjectID, descr)
	entries := r.CatalogEntries(resolvedVendor, category)
	if len(entries) == 0 {
		return nil
	}
	for i := range entries {
		entries[i].OID = r.RewriteVendorOID(vendor, sysObjectID, entries[i].OID, descr)
	}
	return entries
}

// VendorLLDPEnableOIDForDevice 返回按设备上下文重写后的厂商 LLDP 全局开关 OID。
func (r Registry) VendorLLDPEnableOIDForDevice(vendor, sysObjectID string, sysDescr ...string) string {
	descr := firstOptionalArg(sysDescr)
	resolvedVendor := r.ResolveVendorByContext(vendor, sysObjectID, descr)
	item, ok := r.Vendors[resolvedVendor]
	if !ok {
		return ""
	}
	rawOID := strings.TrimSpace(item.LLDPEnable.OID)
	if rawOID == "" {
		return ""
	}
	return r.RewriteVendorOID(vendor, sysObjectID, rawOID, descr)
}

func validateVendorMIBFamily(key string, vendor Vendor, vendors map[string]Vendor) error {
	rawFamily := strings.TrimSpace(vendor.MIBFamily)
	if rawFamily == "" {
		return nil
	}
	normKey := normalizeToken(key)
	visited := map[string]bool{normKey: true}
	cur := normalizeToken(rawFamily)
	if cur == "" {
		return fmt.Errorf("vendors.%s.mib_family cannot be blank", key)
	}
	for {
		if visited[cur] {
			if cur == normKey {
				return fmt.Errorf("vendors.%s.mib_family cannot reference itself", key)
			}
			return fmt.Errorf("vendors.%s.mib_family forms a cycle at %q", key, cur)
		}
		target, ok := vendors[cur]
		if !ok {
			return fmt.Errorf("vendors.%s.mib_family %q must reference an existing vendor", key, vendor.MIBFamily)
		}
		visited[cur] = true
		next := normalizeToken(target.MIBFamily)
		if next == "" {
			return nil
		}
		cur = next
	}
}

func validateOIDDefinition(path string, item OIDDefinition) error {
	if strings.TrimSpace(item.OID) == "" {
		return fmt.Errorf("%s.oid is required", path)
	}
	if strings.TrimSpace(item.Method) == "" {
		return fmt.Errorf("%s.method is required", path)
	}
	return nil
}

func validateMetricCandidates(path string, items []MetricCandidate) error {
	if len(items) == 0 {
		return fmt.Errorf("%s cannot be empty", path)
	}
	for idx, item := range items {
		if strings.TrimSpace(item.ID) == "" {
			return fmt.Errorf("%s[%d].id is required", path, idx)
		}
		if strings.TrimSpace(item.Method) == "" {
			return fmt.Errorf("%s[%d].method is required", path, idx)
		}
		if len(item.OIDs) == 0 {
			return fmt.Errorf("%s[%d].oids cannot be empty", path, idx)
		}
		for oidIdx, oid := range item.OIDs {
			if strings.TrimSpace(oid) == "" {
				return fmt.Errorf("%s[%d].oids[%d] cannot be empty", path, idx, oidIdx)
			}
		}
		if strings.TrimSpace(item.Strategy) == "" {
			return fmt.Errorf("%s[%d].strategy is required", path, idx)
		}
	}
	return nil
}

func validateFeatureCatalog(catalog FeatureCatalog, vendors map[string]Vendor) error {
	if len(catalog) == 0 {
		return nil
	}

	for vendorKey, categories := range catalog {
		normalizedVendor := normalizeToken(vendorKey)
		if normalizedVendor == "" {
			return fmt.Errorf("catalog vendor key cannot be empty")
		}
		if _, ok := vendors[normalizedVendor]; !ok {
			return fmt.Errorf("catalog.%s must reference an existing vendor", vendorKey)
		}
		if len(categories) == 0 {
			return fmt.Errorf("catalog.%s cannot be empty", vendorKey)
		}

		for categoryKey, entries := range categories {
			normalizedCategory := normalizeToken(categoryKey)
			if normalizedCategory == "" {
				return fmt.Errorf("catalog.%s category key cannot be empty", vendorKey)
			}
			if len(entries) == 0 {
				return fmt.Errorf("catalog.%s.%s cannot be empty", vendorKey, categoryKey)
			}
			for idx, entry := range entries {
				if err := validateCatalogOID(
					fmt.Sprintf("catalog.%s.%s[%d]", vendorKey, categoryKey, idx),
					entry,
				); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

func validateCatalogOID(path string, item CatalogOID) error {
	if strings.TrimSpace(item.ID) == "" {
		return fmt.Errorf("%s.id is required", path)
	}
	if strings.TrimSpace(item.Name) == "" {
		return fmt.Errorf("%s.name is required", path)
	}
	if strings.TrimSpace(item.OID) == "" {
		return fmt.Errorf("%s.oid is required", path)
	}
	if strings.TrimSpace(item.Method) == "" {
		return fmt.Errorf("%s.method is required", path)
	}
	if strings.TrimSpace(item.ValueType) == "" {
		return fmt.Errorf("%s.value_type is required", path)
	}
	if strings.TrimSpace(item.Description) == "" {
		return fmt.Errorf("%s.description is required", path)
	}
	return nil
}

func candidateSupportsVendor(candidate MetricCandidate, vendor string) bool {
	for _, item := range candidate.Vendors {
		if normalizeToken(item) == vendor {
			return true
		}
	}
	return false
}

func candidateIsWildcard(candidate MetricCandidate) bool {
	if len(candidate.Vendors) == 0 {
		return true
	}
	for _, item := range candidate.Vendors {
		if strings.TrimSpace(item) == "*" {
			return true
		}
	}
	return false
}

func normalizeToken(value string) string {
	normalized := strings.TrimSpace(strings.ToLower(value))
	normalized = strings.ReplaceAll(normalized, "-", "_")
	normalized = strings.ReplaceAll(normalized, " ", "_")
	return normalized
}
