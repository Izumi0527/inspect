package devices

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

const (
	defaultSnmpCommunity = "public"
	defaultSnmpVersion   = "2c"
	defaultSnmpPort      = 161
	defaultSshPort       = 22
	defaultTelnetPort    = 23
	defaultCliProtocol   = "none"
	defaultStatus        = "unknown"
)

type Service struct {
	db     *gorm.DB
	logger *zap.Logger
}

func NewService(db *gorm.DB, logger *zap.Logger) *Service {
	return &Service{
		db:     db,
		logger: logger,
	}
}

func (s *Service) GetDeviceByID(ctx context.Context, deviceID int) (*DeviceResponse, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not initialized")
	}

	device, err := s.GetDeviceRecord(ctx, deviceID)
	if err != nil {
		return nil, err
	}

	response := buildDeviceResponse(device, nil)
	return &response, nil
}

func (s *Service) GetDeviceRecord(ctx context.Context, deviceID int) (Device, error) {
	var device Device
	if s.db == nil {
		return device, fmt.Errorf("database not initialized")
	}
	if err := s.db.WithContext(ctx).Table("devices").Where("id = ?", deviceID).Take(&device).Error; err != nil {
		return device, err
	}
	return device, nil
}

func (s *Service) GetDevices(
	ctx context.Context,
	page int,
	pageSize int,
	deviceType string,
	status string,
	groupID *int,
	search string,
	isActive *bool,
	includeAlertCount bool,
) ([]DeviceResponse, int, error) {
	if s.db == nil {
		return nil, 0, fmt.Errorf("database not initialized")
	}

	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}

	base := s.db.WithContext(ctx).Table("devices")
	base = applyDeviceFilters(base, deviceType, status, groupID, search, isActive)

	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var rows []Device
	if err := base.Order("created_at desc").
		Offset((page - 1) * pageSize).
		Limit(pageSize).
		Find(&rows).Error; err != nil {
		return nil, 0, err
	}

	alertCounts := map[int]int{}
	if includeAlertCount && len(rows) > 0 {
		ids := make([]int, 0, len(rows))
		for _, item := range rows {
			ids = append(ids, item.ID)
		}
		counts, err := s.loadAlertCounts(ctx, ids)
		if err != nil && s.logger != nil {
			s.logger.Warn("load device alert counts failed", zap.Error(err))
		} else {
			alertCounts = counts
		}
	}

	result := make([]DeviceResponse, 0, len(rows))
	for _, item := range rows {
		var countPtr *int
		if value, ok := alertCounts[item.ID]; ok {
			v := value
			countPtr = &v
		}
		result = append(result, buildDeviceResponse(item, countPtr))
	}

	return result, int(total), nil
}

func (s *Service) CreateDevice(ctx context.Context, req DeviceCreateRequest, createdBy string) (*DeviceResponse, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not initialized")
	}

	name := strings.TrimSpace(req.Name)
	ip := strings.TrimSpace(req.IPAddress)
	deviceType := normalizeDeviceType(req.DeviceType)
	vendor := strings.ToLower(strings.TrimSpace(req.Vendor))
	if name == "" || ip == "" || deviceType == "" || vendor == "" {
		return nil, fmt.Errorf("name, ip_address, device_type, vendor are required")
	}

	exists, err := s.checkIPExists(ctx, ip, 0)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, fmt.Errorf("ip address already exists")
	}

	snmpVersion := defaultSnmpVersion
	if req.SnmpVersion != nil && strings.TrimSpace(*req.SnmpVersion) != "" {
		snmpVersion = sanitizeSnmpVersion(*req.SnmpVersion)
	}

	snmpCommunity := req.SnmpCommunity
	if snmpCommunity == nil || strings.TrimSpace(*snmpCommunity) == "" {
		value := defaultSnmpCommunity
		snmpCommunity = &value
	}

	snmpPort := req.SnmpPort
	if snmpPort == nil || *snmpPort <= 0 {
		value := defaultSnmpPort
		snmpPort = &value
	}

	sshPort := req.SshPort
	if sshPort == nil || *sshPort <= 0 {
		value := defaultSshPort
		sshPort = &value
	}

	telnetPort := req.TelnetPort
	if telnetPort == nil || *telnetPort <= 0 {
		value := defaultTelnetPort
		telnetPort = &value
	}

	cliProtocol := resolveCliProtocol(req)

	tags, err := encodeTags(req.Tags)
	if err != nil {
		return nil, err
	}

	topologyRole := TopologyRoleAccess
	topologyRoleManual := false
	if req.TopologyRole != nil {
		role, manual, err := NormalizeManualTopologyRole(*req.TopologyRole)
		if err != nil {
			return nil, err
		}
		if manual {
			topologyRole = role
			topologyRoleManual = true
		}
	}

	device := Device{
		Name:               name,
		IPAddress:          ip,
		DeviceType:         deviceType,
		TopologyRole:       topologyRole,
		TopologyRoleManual: topologyRoleManual,
		Vendor:             vendor,
		Model:          req.Model,
		Location:       req.Location,
		GroupID:        req.GroupID,
		SnmpCommunity:  snmpCommunity,
		SnmpVersion:    &snmpVersion,
		SnmpPort:       snmpPort,
		CliProtocol:    &cliProtocol,
		SshUsername:    req.SshUsername,
		SshPassword:    req.SshPassword,
		SshPort:        sshPort,
		TelnetUsername: req.TelnetUsername,
		TelnetPassword: req.TelnetPassword,
		TelnetPort:     telnetPort,
		EnablePassword: req.EnablePassword,
		Status:         defaultStatus,
		IsActive:       true,
		IsMonitored:    true,
		Description:    req.Description,
		Tags:           tags,
	}
	if strings.TrimSpace(createdBy) != "" {
		device.CreatedBy = &createdBy
	}

	if err := s.db.WithContext(ctx).Create(&device).Error; err != nil {
		return nil, err
	}

	response := buildDeviceResponse(device, nil)
	return &response, nil
}

func (s *Service) UpdateDevice(ctx context.Context, deviceID int, updates map[string]interface{}) (*DeviceResponse, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not initialized")
	}

	var device Device
	if err := s.db.WithContext(ctx).Table("devices").Where("id = ?", deviceID).Take(&device).Error; err != nil {
		return nil, err
	}

	if raw, ok := updates["name"]; ok {
		if raw == nil {
			return nil, fmt.Errorf("name cannot be empty")
		}
		text, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("name must be a string")
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return nil, fmt.Errorf("name cannot be empty")
		}
		updates["name"] = text
	}

	if raw, ok := updates["vendor"]; ok {
		if raw == nil {
			return nil, fmt.Errorf("vendor cannot be empty")
		}
		text, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("vendor must be a string")
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return nil, fmt.Errorf("vendor cannot be empty")
		}
		updates["vendor"] = text
	}

	if ipRaw, ok := updates["ip_address"]; ok {
		if ipRaw == nil {
			return nil, fmt.Errorf("ip_address cannot be empty")
		}
		ip, ok := ipRaw.(string)
		if !ok {
			return nil, fmt.Errorf("ip_address must be a string")
		}
		ip = strings.TrimSpace(ip)
		if ip == "" {
			return nil, fmt.Errorf("ip_address cannot be empty")
		}
		exists, err := s.checkIPExists(ctx, ip, deviceID)
		if err != nil {
			return nil, err
		}
		if exists {
			return nil, fmt.Errorf("ip address already exists")
		}
		updates["ip_address"] = ip
	}

	if raw, ok := updates["device_type"]; ok {
		if raw == nil {
			return nil, fmt.Errorf("device_type cannot be empty")
		}
		text, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("device_type must be a string")
		}
		normalized := normalizeDeviceType(text)
		if strings.TrimSpace(normalized) == "" {
			return nil, fmt.Errorf("device_type cannot be empty")
		}
		updates["device_type"] = normalized
	}

	// 防御性防绕过：严禁外部直接写入 topology_role_manual，只能通过 topology_role 联动更新。
	delete(updates, "topology_role_manual")
	if raw, ok := updates["topology_role"]; ok {
		if raw == nil {
			updates["topology_role"] = TopologyRoleAccess
			updates["topology_role_manual"] = false
		} else if text, ok := raw.(string); ok {
			role, manual, err := NormalizeManualTopologyRole(text)
			if err != nil {
				return nil, err
			}
			if manual {
				updates["topology_role"] = role
				updates["topology_role_manual"] = true
			} else {
				updates["topology_role"] = TopologyRoleAccess
				updates["topology_role_manual"] = false
			}
		} else {
			return nil, fmt.Errorf("topology_role must be a string")
		}
	}

	if value, ok := updates["snmp_version"]; ok {
		if raw, ok := value.(string); ok {
			updates["snmp_version"] = sanitizeSnmpVersion(raw)
		}
	}

	if value, ok := updates["tags"]; ok {
		encoded, err := encodeTags(value)
		if err != nil {
			return nil, err
		}
		// 敏感凭据"留空=保持原值"：新 tags 中缺失/为空的凭据键从旧 tags（AfterFind 已解密）
		// 继承，避免整体替换把未重新输入的密码/私钥抹掉（私钥仅存于 tags，无顶层列可回退）。
		encoded = mergeTagsCredentials(encoded, device.Tags)
		// 加密 tags 内嵌套凭据（CLI 密码 / SNMP community 等）。
		// map 更新不触发 BeforeSave 钩子，需在此显式处理。
		if credentialCipher != nil {
			encryptedTags, err := transformTagsCredentials(encoded, credentialCipher.Encrypt)
			if err != nil {
				return nil, err
			}
			encoded = encryptedTags
		}
		updates["tags"] = encoded
	}

	// 设备凭据加密：map 形式的 Updates 不触发 Device.BeforeSave 钩子，需在此显式加密。
	// 空串视为“不修改/未提供”，跳过（前端编辑回填遵循“留空=保持原值”）。
	for _, key := range []string{"ssh_password", "telnet_password", "enable_password", "snmp_community"} {
		raw, ok := updates[key]
		if !ok {
			continue
		}
		text, ok := raw.(string)
		if !ok || text == "" {
			continue
		}
		enc, err := encryptCredential(text)
		if err != nil {
			return nil, err
		}
		updates[key] = enc
	}

	updates["updated_at"] = time.Now().UTC()

	if err := s.db.WithContext(ctx).Table("devices").Where("id = ?", deviceID).Updates(updates).Error; err != nil {
		return nil, err
	}

	if err := s.db.WithContext(ctx).Table("devices").Where("id = ?", deviceID).Take(&device).Error; err != nil {
		return nil, err
	}

	response := buildDeviceResponse(device, nil)
	return &response, nil
}

// DeleteDevice 物理删除设备。删除前在同一事务里把该设备尚无快照的历史巡检补上设备快照：
// 巡检报告的设备身份原先只靠 LEFT JOIN 当前 devices 表，设备一删历史报告就一片空白；
// 删除后再清掉它的监控数据（三张指标/接口表无外键，不清会在监控中心复活成幽灵设备），
// 再把它从巡检策略的目标设备里摘掉。任一步失败则整体回滚、不删设备。
func (s *Service) DeleteDevice(ctx context.Context, deviceID int) error {
	if s.db == nil {
		return fmt.Errorf("database not initialized")
	}

	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := snapshotDevicesIntoInspections(tx, "i.device_id = ? AND i.device_snapshot IS NULL", deviceID).Error; err != nil {
			return fmt.Errorf("保存历史巡检的设备快照失败: %w", err)
		}
		result := tx.Table("devices").Where("id = ?", deviceID).Delete(&Device{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		if err := purgeDeviceMonitoringData(tx, deviceID); err != nil {
			return err
		}
		if err := pruneDeletedDevicesFromStrategies(tx).Error; err != nil {
			return fmt.Errorf("清理巡检策略中的设备引用失败: %w", err)
		}
		return nil
	})
}

// PruneDeletedDevicesFromStrategies 清理本机制上线前删设备留在巡检策略里的悬空引用（幂等），
// 返回被修正的策略数。
func (s *Service) PruneDeletedDevicesFromStrategies(ctx context.Context) (int64, error) {
	if s.db == nil {
		return 0, fmt.Errorf("database not initialized")
	}
	result := pruneDeletedDevicesFromStrategies(s.db.WithContext(ctx))
	return result.RowsAffected, result.Error
}

// PurgeOrphanMonitoringData 清理本机制上线前删设备留在监控表里的指标与接口清单（幂等），
// 返回清理的设备数。逐台独立事务：单台失败只中断后续，已清理的不回滚。
func (s *Service) PurgeOrphanMonitoringData(ctx context.Context) (int64, error) {
	if s.db == nil {
		return 0, fmt.Errorf("database not initialized")
	}
	present, err := existingTables(s.db.WithContext(ctx), allOptionalPurgeTableNames())
	if err != nil {
		return 0, fmt.Errorf("探测监控关联表失败: %w", err)
	}
	orphanIDs := make([]int, 0)
	query := buildOrphanMonitoringDeviceIDsSQL(present)
	if err := s.db.WithContext(ctx).Raw(query).Scan(&orphanIDs).Error; err != nil {
		return 0, fmt.Errorf("查找已删除设备残留的监控数据失败: %w", err)
	}
	var purged int64
	for _, deviceID := range orphanIDs {
		err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return purgeDeviceMonitoringData(tx, deviceID)
		})
		if err != nil {
			return purged, err
		}
		purged++
	}
	return purged, nil
}

// CountInspections 统计所选设备的巡检记录总数，供删除确认框提示删除影响。
func (s *Service) CountInspections(ctx context.Context, deviceIDs []int) (int64, error) {
	if s.db == nil {
		return 0, fmt.Errorf("database not initialized")
	}
	if len(deviceIDs) == 0 {
		return 0, nil
	}
	var count int64
	err := s.db.WithContext(ctx).Table("inspections").Where("device_id IN ?", deviceIDs).Count(&count).Error
	return count, err
}

// SnapshotDeviceForInspection 在巡检执行时把设备当下的身份写入该巡检行（覆盖写），
// 报告据此展示「巡检那一刻」的设备信息，不再随设备改名、删除而变化。
func (s *Service) SnapshotDeviceForInspection(ctx context.Context, inspectionID int) error {
	if s.db == nil {
		return fmt.Errorf("database not initialized")
	}
	return snapshotDevicesIntoInspections(s.db.WithContext(ctx), "i.id = ?", inspectionID).Error
}

// BackfillInspectionDeviceSnapshots 为快照机制上线前、设备仍存在的历史巡检补快照（幂等）。
// 设备已删除的行无从补起，报告对其标注「已删除设备」。
func (s *Service) BackfillInspectionDeviceSnapshots(ctx context.Context) (int64, error) {
	if s.db == nil {
		return 0, fmt.Errorf("database not initialized")
	}
	result := snapshotDevicesIntoInspections(s.db.WithContext(ctx), "i.device_snapshot IS NULL")
	return result.RowsAffected, result.Error
}

// snapshotDevicesIntoInspections 是设备快照的唯一写入口。键名是报告数据源按 ->> 读取的
// 契约（reports.buildInspectionReportDataFromDB），改键须两处同步。
func snapshotDevicesIntoInspections(db *gorm.DB, scope string, args ...interface{}) *gorm.DB {
	return db.Exec(`UPDATE inspections AS i SET device_snapshot = jsonb_build_object(`+
		`'name', d.name, 'ip_address', d.ip_address, 'device_type', d.device_type, 'vendor', d.vendor, `+
		`'model', d.model, 'firmware_version', d.firmware_version, 'patch_version', d.patch_version, 'uptime', d.uptime, `+
		`'serial_number', d.serial_number, 'location', d.location) `+
		`FROM devices AS d WHERE d.id = i.device_id AND `+scope, args...)
}

// pruneDeletedDevicesFromStrategies 把巡检策略 devices（jsonb 数组，外键管不到）里已不在
// devices 表中的 ID 摘掉，保持原顺序；只改含悬空引用的策略。按文本比对 ID，兼容历史数据里
// 字符串形式的元素，也避免强转失败拖垮删设备事务。删设备与启动清理共用这一条 SQL。
func pruneDeletedDevicesFromStrategies(db *gorm.DB) *gorm.DB {
	return db.Exec(`UPDATE inspection_strategies AS s SET devices = COALESCE((` +
		`SELECT jsonb_agg(e.value ORDER BY e.ord) FROM jsonb_array_elements(s.devices) WITH ORDINALITY AS e(value, ord) ` +
		`WHERE EXISTS (SELECT 1 FROM devices AS d WHERE d.id::text = e.value #>> '{}')), '[]'::jsonb) ` +
		`WHERE jsonb_typeof(s.devices) = 'array' AND EXISTS (SELECT 1 FROM jsonb_array_elements(s.devices) AS e ` +
		`WHERE NOT EXISTS (SELECT 1 FROM devices AS d WHERE d.id::text = e.value #>> '{}'))`)
}

// monitoringTablesByDevice 是删设备时需要按 device_id 显式清理的核心关联表。
// device_metrics / interface_metrics 是 TimescaleDB hypertable，外键级联挂不上；
// device_interfaces 与 device_ssh_host_keys（SSH 主机密钥指纹）也未建外键。
// 不清理会让监控中心按 device_id 聚合把已删设备捞回来，指纹则留下孤儿记录
// 阻塞同 IP 重新导入设备后的首次信任语义。
// 注意：无 device_id 列的多态目标表（如 monitor_maintenance_targets）严禁放入本切片。
var monitoringTablesByDevice = []string{"device_metrics", "interface_metrics", "device_interfaces", "device_ssh_host_keys"}

// optionalMonitoringTablesByDevice 列出后续阶段按 device_id 关联的可选监控扩展表；
// 清理前先探测表是否存在，避免 Phase 0 尚未建表时删设备报错。
var optionalMonitoringTablesByDevice = []string{
	"device_latest_metrics",
	"device_collection_states",
	"user_pinned_devices",
	"device_template_bindings",
	"trigger_eval_states",
}

type polymorphicDeviceTargetTable struct {
	table         string
	targetTypeCol string
	targetTypeVal string
	targetIDCol   string
}

// polymorphicMonitoringTablesByDevice 列出使用 (target_type, target_id) 多态关联设备的可选表；
// 严禁放入 monitoringTablesByDevice，清理与孤儿扫描均需按表存在探测 + target_type 条件保护执行。
var polymorphicMonitoringTablesByDevice = []polymorphicDeviceTargetTable{
	{
		table:         "monitor_maintenance_targets",
		targetTypeCol: "target_type",
		targetTypeVal: "device",
		targetIDCol:   "target_id",
	},
}

func allOptionalPurgeTableNames() []string {
	names := make([]string, 0, len(optionalMonitoringTablesByDevice)+len(polymorphicMonitoringTablesByDevice))
	names = append(names, optionalMonitoringTablesByDevice...)
	for _, spec := range polymorphicMonitoringTablesByDevice {
		names = append(names, spec.table)
	}
	return names
}

// orphanMonitoringDeviceIDsSQL 找出核心关联表里引用、却已不在 devices 表中的 device_id。
// device_id 是各表索引的首列，UNION 走 index-only scan 后再反连 devices 小表；
// device_interfaces.device_id 可空，先滤掉 NULL 免得 Scan 到 int 报错。
const orphanMonitoringDeviceIDsSQL = `SELECT referenced.device_id FROM (` +
	`SELECT device_id FROM device_metrics UNION SELECT device_id FROM interface_metrics UNION SELECT device_id FROM device_interfaces UNION SELECT device_id FROM device_ssh_host_keys` +
	`) AS referenced WHERE referenced.device_id IS NOT NULL ` +
	`AND NOT EXISTS (SELECT 1 FROM devices AS d WHERE d.id = referenced.device_id) ORDER BY referenced.device_id`

func buildOrphanMonitoringDeviceIDsSQL(present map[string]bool) string {
	unions := make([]string, 0, len(monitoringTablesByDevice)+len(optionalMonitoringTablesByDevice)+len(polymorphicMonitoringTablesByDevice))
	for _, table := range monitoringTablesByDevice {
		unions = append(unions, "SELECT device_id FROM "+table)
	}
	for _, table := range optionalMonitoringTablesByDevice {
		if present[table] {
			unions = append(unions, "SELECT device_id FROM "+table)
		}
	}
	for _, spec := range polymorphicMonitoringTablesByDevice {
		if present[spec.table] {
			unions = append(unions, fmt.Sprintf(
				"SELECT %s AS device_id FROM %s WHERE %s = '%s'",
				spec.targetIDCol, spec.table, spec.targetTypeCol, spec.targetTypeVal,
			))
		}
	}
	return `SELECT referenced.device_id FROM (` +
		strings.Join(unions, " UNION ") +
		`) AS referenced WHERE referenced.device_id IS NOT NULL ` +
		`AND NOT EXISTS (SELECT 1 FROM devices AS d WHERE d.id = referenced.device_id) ORDER BY referenced.device_id`
}

// purgeDeviceMonitoringData 清掉一台设备在监控表、指纹表与多态目标表里的全部行。
// 删设备与启动清理共用；扩展表与多态表先探测存在性再清理，兼容分阶段迁移。
func purgeDeviceMonitoringData(db *gorm.DB, deviceID int) error {
	for _, table := range monitoringTablesByDevice {
		if err := db.Exec("DELETE FROM "+table+" WHERE device_id = ?", deviceID).Error; err != nil {
			return fmt.Errorf("清理 %s 中的设备数据失败: %w", table, err)
		}
	}

	present, err := existingTables(db, allOptionalPurgeTableNames())
	if err != nil {
		return fmt.Errorf("探测设备关联扩展表失败: %w", err)
	}

	for _, table := range optionalMonitoringTablesByDevice {
		if !present[table] {
			continue
		}
		if err := db.Exec("DELETE FROM "+table+" WHERE device_id = ?", deviceID).Error; err != nil {
			return fmt.Errorf("清理 %s 中的设备数据失败: %w", table, err)
		}
	}

	for _, spec := range polymorphicMonitoringTablesByDevice {
		if !present[spec.table] {
			continue
		}
		stmt := fmt.Sprintf("DELETE FROM %s WHERE %s = ? AND %s = ?", spec.table, spec.targetTypeCol, spec.targetIDCol)
		if err := db.Exec(stmt, spec.targetTypeVal, deviceID).Error; err != nil {
			return fmt.Errorf("清理 %s 中的设备关联失败: %w", spec.table, err)
		}
	}
	return nil
}

func (s *Service) BatchCreateDevices(
	ctx context.Context,
	devices []DeviceCreateRequest,
	createdBy string,
	skipDuplicates bool,
) ([]DeviceResponse, []SkippedDevice, error) {
	imported := make([]DeviceResponse, 0)
	skipped := make([]SkippedDevice, 0)

	for _, item := range devices {
		ip := strings.TrimSpace(item.IPAddress)
		if ip == "" {
			skipped = append(skipped, SkippedDevice{IPAddress: ip, Reason: "invalid ip_address"})
			continue
		}

		if skipDuplicates {
			exists, err := s.checkIPExists(ctx, ip, 0)
			if err != nil {
				return imported, skipped, err
			}
			if exists {
				skipped = append(skipped, SkippedDevice{IPAddress: ip, Reason: "device already exists"})
				continue
			}
		}

		device, err := s.CreateDevice(ctx, item, createdBy)
		if err != nil {
			skipped = append(skipped, SkippedDevice{IPAddress: ip, Reason: err.Error()})
			continue
		}

		imported = append(imported, *device)
	}

	return imported, skipped, nil
}

func (s *Service) GetDeviceStatistics(ctx context.Context) (DeviceStatistics, error) {
	if s.db == nil {
		return DeviceStatistics{}, fmt.Errorf("database not initialized")
	}

	// 合并 4 次 COUNT 为 1 次条件聚合查询
	type statusCounts struct {
		Total   int64 `gorm:"column:total"`
		Online  int64 `gorm:"column:online"`
		Offline int64 `gorm:"column:offline"`
		Warning int64 `gorm:"column:warning"`
	}
	var counts statusCounts
	if err := s.db.WithContext(ctx).
		Table("devices").
		Select(`COUNT(*) as total,
			SUM(CASE WHEN status = 'online' THEN 1 ELSE 0 END) as online,
			SUM(CASE WHEN status = 'offline' THEN 1 ELSE 0 END) as offline,
			SUM(CASE WHEN status = 'warning' THEN 1 ELSE 0 END) as warning`).
		Scan(&counts).Error; err != nil {
		return DeviceStatistics{}, err
	}

	// 统计总告警数
	var totalAlerts int64
	if err := s.db.WithContext(ctx).
		Table("alerts").
		Joins("JOIN devices ON devices.id = alerts.device_id").
		Where("alerts.status IN ?", []string{"open", "acknowledged"}).
		Count(&totalAlerts).Error; err != nil {
		totalAlerts = 0
	}

	var alertingDevices int64
	if err := s.db.WithContext(ctx).
		Table("alerts").
		Joins("JOIN devices ON devices.id = alerts.device_id").
		Select("COUNT(DISTINCT alerts.device_id)").
		Where("alerts.status IN ?", []string{"open", "acknowledged"}).
		Scan(&alertingDevices).Error; err != nil {
		alertingDevices = 0
	}

	type typeRow struct {
		DeviceType string `gorm:"column:device_type"`
		Count      int    `gorm:"column:count"`
	}
	rows := make([]typeRow, 0)
	if err := s.db.WithContext(ctx).
		Table("devices").
		Select("device_type, COUNT(*) as count").
		Group("device_type").
		Scan(&rows).Error; err != nil {
		return DeviceStatistics{}, err
	}

	typeDistribution := map[string]int{}
	for _, row := range rows {
		if strings.TrimSpace(row.DeviceType) == "" {
			continue
		}
		typeDistribution[row.DeviceType] = row.Count
	}

	return buildDeviceStatistics(counts.Total, counts.Online, counts.Offline, counts.Warning, totalAlerts, alertingDevices, typeDistribution), nil
}

func (s *Service) UpdateDeviceProbeStatus(
	ctx context.Context,
	deviceID int,
	status string,
	icmpStatus string,
	snmpStatus string,
	responseTime *float64,
	lastSeen *time.Time,
	lastProbeTime *time.Time,
) error {
	if s.db == nil {
		return fmt.Errorf("database not initialized")
	}

	updates := map[string]interface{}{
		"status":          status,
		"icmp_status":     icmpStatus,
		"snmp_status":     snmpStatus,
		"last_probe_time": time.Now().UTC(),
		"updated_at":      time.Now().UTC(),
	}

	if responseTime != nil {
		updates["response_time"] = *responseTime
	}
	if lastSeen != nil {
		updates["last_seen"] = *lastSeen
	}
	if lastProbeTime != nil {
		updates["last_probe_time"] = *lastProbeTime
	}

	result := s.db.WithContext(ctx).Table("devices").Where("id = ?", deviceID).Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}

	collectedAt := time.Now().UTC()
	if lastProbeTime != nil {
		collectedAt = lastProbeTime.UTC()
	}
	s.appendDeviceStatusHistory(ctx, deviceID, status, responseTime, collectedAt)

	return nil
}

// appendDeviceStatusHistory 记录一条设备状态历史快照。
//
// device_status_history 是可用性趋势的唯一数据源：没有历史记录，
// 趋势接口只能退化成「当前值」单点，折线图画不出任何趋势。
//
// 采用尽力而为语义：历史是派生数据，写入失败只记日志，
// 绝不让它导致设备状态本身更新失败。
// device_ip 通过子查询从 devices 取，既省去调用方传参，
// 又能在设备已被删除时自然跳过插入（外键安全）。
func (s *Service) appendDeviceStatusHistory(
	ctx context.Context,
	deviceID int,
	status string,
	responseTime *float64,
	collectedAt time.Time,
) {
	if s.db == nil {
		return
	}

	var responseTimeValue interface{}
	if responseTime != nil {
		responseTimeValue = *responseTime
	}

	if err := s.db.WithContext(ctx).Exec(`
		INSERT INTO device_status_history (device_id, device_ip, status, response_time, collected_at)
		SELECT id, ip_address, ?, ?, ?
		FROM devices
		WHERE id = ?
	`, status, responseTimeValue, collectedAt, deviceID).Error; err != nil {
		if s.logger != nil {
			s.logger.Warn("append device status history failed",
				zap.Int("device_id", deviceID),
				zap.String("status", status),
				zap.Error(err))
		}
	}
}

func (s *Service) ListActiveDevices(ctx context.Context) ([]Device, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not initialized")
	}

	var rows []Device
	if err := s.db.WithContext(ctx).
		Table("devices").
		Where("is_active = ?", true).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *Service) GetDevicesByIDs(ctx context.Context, ids []int) ([]Device, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not initialized")
	}
	if len(ids) == 0 {
		return []Device{}, nil
	}

	var rows []Device
	if err := s.db.WithContext(ctx).Table("devices").Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *Service) checkIPExists(ctx context.Context, ip string, excludeID int) (bool, error) {
	var count int64
	query := s.db.WithContext(ctx).Table("devices").Where("ip_address = ?", ip)
	if excludeID > 0 {
		query = query.Where("id != ?", excludeID)
	}
	if err := query.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func (s *Service) loadAlertCounts(ctx context.Context, deviceIDs []int) (map[int]int, error) {
	if len(deviceIDs) == 0 {
		return map[int]int{}, nil
	}

	type row struct {
		DeviceID int `gorm:"column:device_id"`
		Count    int `gorm:"column:count"`
	}

	rows := make([]row, 0)
	err := s.db.WithContext(ctx).
		Table("alerts").
		Select("device_id, COUNT(*) as count").
		Where("status IN ?", []string{"open", "acknowledged"}).
		Where("device_id IN ?", deviceIDs).
		Group("device_id").
		Scan(&rows).Error

	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return map[int]int{}, nil
		}
		return nil, err
	}

	result := map[int]int{}
	for _, item := range rows {
		result[item.DeviceID] = item.Count
	}
	return result, nil
}

func buildDeviceStatistics(
	total int64,
	online int64,
	offline int64,
	warning int64,
	totalAlerts int64,
	alertingDevices int64,
	typeDistribution map[string]int,
) DeviceStatistics {
	unknown := int(total - online - offline - warning)
	if unknown < 0 {
		unknown = 0
	}
	if typeDistribution == nil {
		typeDistribution = map[string]int{}
	}

	return DeviceStatistics{
		TotalDevices:     int(total),
		OnlineDevices:    int(online),
		OfflineDevices:   int(offline),
		WarningDevices:   int(warning),
		UnknownDevices:   unknown,
		TotalAlerts:      int(totalAlerts),
		AlertingDevices:  int(alertingDevices),
		TypeDistribution: typeDistribution,
	}
}

func normalizeDeviceType(value string) string {
	normalized := strings.ToLower(strings.TrimSpace(value))
	switch normalized {
	case "wireless_ap", "wirelessap", "accesspoint", "access_point", "ap":
		return "ap"
	default:
		return normalized
	}
}

func applyDeviceFilters(db *gorm.DB, deviceType string, status string, groupID *int, search string, isActive *bool) *gorm.DB {
	normalizedDeviceType := normalizeDeviceType(deviceType)
	if normalizedDeviceType != "" {
		if normalizedDeviceType == "ap" {
			db = db.Where("device_type IN ?", []string{"ap", "wireless_ap"})
		} else {
			db = db.Where("device_type = ?", normalizedDeviceType)
		}
	}
	if strings.TrimSpace(status) != "" {
		db = db.Where("status = ?", status)
	}
	if groupID != nil {
		db = db.Where("group_id = ?", *groupID)
	}
	if isActive != nil {
		db = db.Where("is_active = ?", *isActive)
	}
	if strings.TrimSpace(search) != "" {
		pattern := "%" + strings.TrimSpace(search) + "%"
		db = db.Where("(name ILIKE ? OR ip_address ILIKE ? OR location ILIKE ? OR description ILIKE ?)", pattern, pattern, pattern, pattern)
	}
	return db
}

// resolveCliProtocol 决定新建设备的 CLI 协议：显式给出则采用；否则按已提供的 CLI 凭据
// 推断（SSH 优先于 Telnet）。批量导入模板只填用户名/密码不填协议，若一律落 none，
// 这些凭据在巡检里永远不会被使用，编辑保存时还会被表单按 none 抹掉。
func resolveCliProtocol(req DeviceCreateRequest) string {
	if req.CliProtocol != nil {
		if value := strings.ToLower(strings.TrimSpace(*req.CliProtocol)); value != "" {
			return value
		}
	}
	if req.SshUsername != nil && strings.TrimSpace(*req.SshUsername) != "" {
		return "ssh"
	}
	if req.TelnetUsername != nil && strings.TrimSpace(*req.TelnetUsername) != "" {
		return "telnet"
	}
	return defaultCliProtocol
}

func sanitizeSnmpVersion(value string) string {
	normalized := normalizeSNMPVersion(value)
	switch normalized {
	case "1", "2c", "3":
		return normalized
	default:
		return defaultSnmpVersion
	}
}

func buildDeviceResponse(device Device, alertCount *int) DeviceResponse {
	status := strings.TrimSpace(device.Status)
	if status == "" {
		status = defaultStatus
	}

	topologyRole := ""
	topologyRoleManual := false
	if device.TopologyRoleManual {
		if norm, ok := NormalizeTopologyRoleValue(device.TopologyRole); ok {
			topologyRole = norm
			topologyRoleManual = true
		}
	}

	response := DeviceResponse{
		ID:                 device.ID,
		Name:               device.Name,
		IPAddress:          device.IPAddress,
		DeviceType:         device.DeviceType,
		TopologyRole:       topologyRole,
		TopologyRoleManual: topologyRoleManual,
		Vendor:             device.Vendor,
		Model:           device.Model,
		SerialNumber:    device.SerialNumber,
		FirmwareVersion: device.FirmwareVersion,
		PatchVersion:    device.PatchVersion,
		Location:        device.Location,
		GroupID:         device.GroupID,
		Status:          status,
		LastSeen:        device.LastSeen,
		IsActive:        device.IsActive,
		CreatedBy:       device.CreatedBy,
		SnmpCommunity:   nil, // 脱敏：凭据不随列表/详情响应下发，仅存于 DB，编辑回填靠"留空=保持原值"
		SnmpVersion:     device.SnmpVersion,
		SnmpPort:        device.SnmpPort,
		CliProtocol:     device.CliProtocol,
		SshUsername:     device.SshUsername,
		SshPort:         device.SshPort,
		TelnetUsername:  device.TelnetUsername,
		TelnetPort:      device.TelnetPort,
		EnablePassword:  nil, // 脱敏：同 SnmpCommunity，不外泄明文
		Tags:            sanitizeDeviceResponseTags(device.Tags),
		Description:     device.Description,
		IcmpStatus:      device.IcmpStatus,
		SnmpStatus:      device.SnmpStatus,
		ResponseTime:    device.ResponseTime,
		LastProbeTime:   device.LastProbeTime,
		CPUUsage:        device.CPUUsage,
		MemoryUsage:     device.MemoryUsage,
		Temperature:     device.Temperature,
		Uptime:          device.Uptime,
		AlertCount:      device.AlertCount,
		CreatedAt:       device.CreatedAt,
		UpdatedAt:       device.UpdatedAt,
	}

	if alertCount != nil {
		response.AlertCount = alertCount
	}

	return response
}
