package settings

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

// defaultBackupRoot 为备份文件允许的根目录（相对工作目录）。可由只读环境变量
// INSPECT_BACKUP_ROOT 覆盖。所有备份路径必须解析到该根目录内。
const defaultBackupRoot = "data/backups"

// ValidationError 表示备份配置或恢复参数校验失败（handler 映射为 HTTP 400）。
type ValidationError struct {
	Message string
}

func (e ValidationError) Error() string {
	return e.Message
}

func backupRootDir() string {
	if v := strings.TrimSpace(os.Getenv("INSPECT_BACKUP_ROOT")); v != "" {
		return v
	}
	return defaultBackupRoot
}

// ResolveBackupPath 将 target 解析为绝对路径，并校验其位于备份根目录内：
// 拒绝 .. 逃逸、根目录外的绝对路径与异盘符路径。空 target 返回根目录本身。
// 用于创建/下载/恢复/删除前的统一边界校验，防止路径穿越与对污染 file_path 的信任。
func ResolveBackupPath(target string) (string, error) {
	absRoot, err := filepath.Abs(backupRootDir())
	if err != nil {
		return "", err
	}
	candidate := strings.TrimSpace(target)
	if candidate == "" {
		return absRoot, nil
	}
	absTarget, err := filepath.Abs(candidate)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return "", fmt.Errorf("备份路径越界: %s", target)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("备份路径越界: %s", target)
	}
	return absTarget, nil
}

func (s *Service) GetBackupConfig(ctx context.Context) (BackupConfig, error) {
	cfg := BackupConfig{
		AutoBackupEnabled: s.getSettingBool(ctx, "backup.auto_backup_enabled", false),
		BackupFrequency:   s.getSettingString(ctx, "backup.frequency", "daily"),
		BackupTime:        s.getSettingString(ctx, "backup.time", "02:00"),
		RetentionDays:     s.getSettingInt(ctx, "backup.retention_days", 30),
		BackupPath:        s.getSettingString(ctx, "backup.path", filepath.ToSlash(filepath.Clean("data/backups"))),
		IncludeDevices:    s.getSettingBool(ctx, "backup.include_devices", true),
		IncludeDatabase:   s.getSettingBool(ctx, "backup.include_database", true),
		IncludeFiles:      s.getSettingBool(ctx, "backup.include_files", false),
		CompressBackup:    s.getSettingBool(ctx, "backup.compress_backup", true),
	}
	return cfg, nil
}

func (s *Service) UpdateBackupConfig(ctx context.Context, cfg BackupConfig, updatedBy string) error {
	if cfg.RetentionDays < 1 || cfg.RetentionDays > 365 {
		return ValidationError{Message: "备份保留天数必须在 1 到 365 之间"}
	}
	if _, err := ResolveBackupPath(cfg.BackupPath); err != nil {
		return ValidationError{Message: err.Error()}
	}

	updates := map[string]interface{}{
		"backup.auto_backup_enabled": cfg.AutoBackupEnabled,
		"backup.frequency":           cfg.BackupFrequency,
		"backup.time":                cfg.BackupTime,
		"backup.retention_days":      cfg.RetentionDays,
		"backup.path":                cfg.BackupPath,
		"backup.include_devices":     cfg.IncludeDevices,
		"backup.include_database":    cfg.IncludeDatabase,
		"backup.include_files":       cfg.IncludeFiles,
		"backup.compress_backup":     cfg.CompressBackup,
	}

	_, err := s.BulkUpdateSettings(ctx, updates, updatedBy)
	return err
}

func (s *Service) GetBackupManagement(ctx context.Context) (BackupManagementResponse, error) {
	config, err := s.GetBackupConfig(ctx)
	if err != nil {
		return BackupManagementResponse{}, err
	}

	backups, total, err := s.listBackupRecords(ctx, 1, 20)
	if err != nil {
		return BackupManagementResponse{}, err
	}

	diskUsage := s.getDiskUsage(config.BackupPath)

	return BackupManagementResponse{
		Config:     config,
		Backups:    backups,
		TotalCount: total,
		DiskUsage:  diskUsage,
	}, nil
}

func (s *Service) ListBackupHistory(ctx context.Context, page int, pageSize int) ([]BackupRecord, int, error) {
	return s.listBackupRecords(ctx, page, pageSize)
}

func (s *Service) GetBackupRecord(ctx context.Context, backupID string) (BackupRecord, error) {
	if !s.isReady() {
		return BackupRecord{}, fmt.Errorf("database not initialized")
	}
	id, err := strconv.Atoi(strings.TrimSpace(backupID))
	if err != nil || id <= 0 {
		return BackupRecord{}, gorm.ErrRecordNotFound
	}

	var record SystemBackup
	if err := s.db.WithContext(ctx).Where("id = ?", id).Take(&record).Error; err != nil {
		return BackupRecord{}, err
	}
	return buildBackupRecord(record), nil
}

func (s *Service) ValidateBackup(ctx context.Context, backupID string) (bool, []string, error) {
	if !s.isReady() {
		return false, nil, fmt.Errorf("database not initialized")
	}

	id := strings.TrimSpace(backupID)
	if id == "" {
		return false, nil, gorm.ErrRecordNotFound
	}
	parsedID, err := strconv.Atoi(id)
	if err != nil || parsedID <= 0 {
		return false, nil, gorm.ErrRecordNotFound
	}

	var record SystemBackup
	if err := s.db.WithContext(ctx).Where("id = ?", parsedID).Take(&record).Error; err != nil {
		return false, nil, err
	}

	issues := make([]string, 0)
	filePath := ""
	if record.FilePath != nil {
		filePath = strings.TrimSpace(*record.FilePath)
	}
	if filePath == "" {
		issues = append(issues, "备份文件路径为空")
		return false, issues, nil
	}

	safePath, pathErr := ResolveBackupPath(filePath)
	if pathErr != nil {
		issues = append(issues, "备份文件路径越界")
		return false, issues, nil
	}

	if _, err := os.Stat(safePath); err != nil {
		issues = append(issues, "备份文件不存在")
		return false, issues, nil
	}

	if record.FileChecksum != nil && strings.TrimSpace(*record.FileChecksum) != "" {
		checksum, err := fileChecksum(safePath)
		if err != nil {
			issues = append(issues, "备份文件校验失败")
		} else if !strings.EqualFold(strings.TrimSpace(*record.FileChecksum), checksum) {
			issues = append(issues, "备份文件校验码不匹配")
		}
	}

	_, _, _, fileIssues, inspectErr := inspectAndReadBackupFile(safePath)
	if len(fileIssues) > 0 {
		issues = append(issues, fileIssues...)
	} else if inspectErr != nil {
		issues = append(issues, inspectErr.Error())
	}

	return len(issues) == 0, issues, nil
}

func (s *Service) CreateBackup(ctx context.Context, includeDatabase bool, includeFiles bool, description *string, createdBy string) (BackupRecord, error) {
	cfg, _ := s.GetBackupConfig(ctx)
	return s.CreateBackupWithOptions(ctx, CreateBackupOptions{
		IncludeDevices:  cfg.IncludeDevices,
		IncludeDatabase: includeDatabase,
		IncludeFiles:    includeFiles,
		Description:     description,
		CreatedBy:       createdBy,
	})
}

func (s *Service) CreateBackupWithOptions(ctx context.Context, opts CreateBackupOptions) (BackupRecord, error) {
	if !s.isReady() {
		return BackupRecord{}, fmt.Errorf("database not initialized")
	}

	cfg, _ := s.GetBackupConfig(ctx)
	backupDir, err := ResolveBackupPath(cfg.BackupPath)
	if err != nil {
		return BackupRecord{}, ValidationError{Message: err.Error()}
	}
	if err := os.MkdirAll(backupDir, 0o750); err != nil {
		return BackupRecord{}, err
	}

	compress := cfg.CompressBackup
	if opts.CompressBackup != nil {
		compress = *opts.CompressBackup
	}
	useArchive := compress || opts.IncludeFiles

	now := time.Now().UTC()
	backupName := fmt.Sprintf("settings_backup_%s", now.Format("20060102_150405"))
	compressionType, ext := "none", ".json"
	if useArchive {
		compressionType, ext = "gzip", ".tar.gz"
	}
	filePath := filepath.Join(backupDir, backupName+ext)

	var expiresAt *time.Time
	if cfg.RetentionDays > 0 {
		exp := now.AddDate(0, 0, cfg.RetentionDays)
		expiresAt = &exp
	}

	record := SystemBackup{
		BackupName:      backupName,
		BackupType:      "manual",
		Description:     opts.Description,
		IncludeDatabase: opts.IncludeDatabase,
		IncludeSettings: true,
		IncludeDevices:  opts.IncludeDevices,
		IncludeLogs:     false,
		IncludeFiles:    opts.IncludeFiles,
		CompressionType: &compressionType,
		Status:          "running",
		Progress:        0,
		StartedAt:       &now,
		CreatedBy:       emptyToNil(opts.CreatedBy),
		CreatedAt:       &now,
		UpdatedAt:       &now,
		RetentionDays:   cfg.RetentionDays,
		ExpiresAt:       expiresAt,
		AutoDelete:      true,
	}

	if err := s.db.WithContext(ctx).Create(&record).Error; err != nil {
		return BackupRecord{}, err
	}

	payload, deviceCount, err := s.buildBackupPayloadWithOptions(ctx, opts)
	if err != nil {
		return s.failBackupRecord(ctx, record, err)
	}

	configFileCount := 0
	if useArchive {
		deviceConfigsRoot := filepath.Join(backupDir, archiveDeviceConfigsDir)
		configFileCount, err = writeBackupArchive(filePath, payload, deviceConfigsRoot, opts.IncludeFiles)
	} else {
		err = writeJSONFile(filePath, payload)
	}
	if err != nil {
		return s.failBackupRecord(ctx, record, err)
	}

	fileInfo, err := os.Stat(filePath)
	if err != nil {
		return s.failBackupRecord(ctx, record, err)
	}
	checksum, err := fileChecksum(filePath)
	if err != nil {
		return s.failBackupRecord(ctx, record, err)
	}

	completed := time.Now().UTC()
	size := fileInfo.Size()
	record.FilePath = &filePath
	record.FileSize = &size
	record.FileChecksum = &checksum
	record.DeviceCount = deviceCount
	record.ConfigFileCount = configFileCount
	record.Status = "completed"
	record.Progress = 100
	record.CompletedAt = &completed
	elapsed := int(completed.Sub(now).Seconds())
	record.DurationSeconds = &elapsed
	record.UpdatedAt = &completed

	if err := s.db.WithContext(ctx).Save(&record).Error; err != nil {
		return BackupRecord{}, err
	}

	if _, _, purgeErr := s.PurgeExpiredBackups(ctx); purgeErr != nil && s.logger != nil {
		s.logger.Warn("purge expired backups failed", zap.Error(purgeErr))
	}

	return buildBackupRecord(record), nil
}

func (s *Service) RestoreBackup(ctx context.Context, backupID string, restoreDatabase bool, restoreFiles bool, updatedBy string) error {
	if restoreDatabase {
		return NotImplementedError{Message: "暂不支持恢复数据库：当前仅支持恢复系统配置(settings)、设备台账与设备配置文件"}
	}
	_, err := s.RestoreBackupWithOptions(ctx, RestoreBackupOptions{
		BackupID:        backupID,
		RestoreSettings: true,
		RestoreDevices:  false,
		RestoreFiles:    restoreFiles,
		UpdatedBy:       updatedBy,
	})
	return err
}

func (s *Service) RestoreBackupWithOptions(ctx context.Context, opts RestoreBackupOptions) (RestoreBackupResult, error) {
	result := RestoreBackupResult{Warnings: []string{}}
	if !s.isReady() {
		return result, fmt.Errorf("database not initialized")
	}

	idText := strings.TrimSpace(opts.BackupID)
	if idText == "" {
		return result, gorm.ErrRecordNotFound
	}
	parsedID, err := strconv.Atoi(idText)
	if err != nil || parsedID <= 0 {
		return result, gorm.ErrRecordNotFound
	}
	if !opts.RestoreSettings && !opts.RestoreDevices && !opts.RestoreFiles {
		return result, ValidationError{Message: "请至少选择一个要恢复的模块"}
	}

	var record SystemBackup
	if err := s.db.WithContext(ctx).Where("id = ?", parsedID).Take(&record).Error; err != nil {
		return result, err
	}
	if record.FilePath == nil || strings.TrimSpace(*record.FilePath) == "" {
		return result, fmt.Errorf("backup file not found")
	}

	safePath, err := ResolveBackupPath(*record.FilePath)
	if err != nil {
		return result, err
	}

	payload, manifest, isArchive, issues, err := inspectAndReadBackupFile(safePath)
	if err != nil {
		return result, err
	}
	if len(issues) > 0 {
		return result, ValidationError{Message: strings.Join(issues, "；")}
	}

	settingsData, snap, valErr := validateRestoreSelections(opts, record, payload, manifest, isArchive)
	if valErr != nil {
		return result, valErr
	}

	if opts.RestoreSettings {
		resp, err := s.ImportConfig(ctx, settingsData, true, opts.UpdatedBy)
		if err != nil {
			return result, err
		}
		if len(resp.FailedKeys) > 0 {
			return result, fmt.Errorf("恢复系统配置失败：%d 个配置项导入失败", len(resp.FailedKeys))
		}
		result.RestoredSettings = resp.ImportedCount
	}

	var ipToNewID map[string]int
	if opts.RestoreDevices {
		created, updated, groups, credSkipped, idMap, err := s.restoreDevicesSnapshot(ctx, snap)
		if err != nil {
			return result, err
		}
		result.CreatedDevices = created
		result.UpdatedDevices = updated
		result.RestoredGroups = groups
		result.CredentialsSkipped = credSkipped
		ipToNewID = idMap
		if credSkipped > 0 {
			result.Warnings = append(result.Warnings, fmt.Sprintf("%d 台设备因加密密钥不匹配已跳过凭据覆盖", credSkipped))
		}
	}

	if opts.RestoreFiles {
		cfg, _ := s.GetBackupConfig(ctx)
		backupDir, err := ResolveBackupPath(cfg.BackupPath)
		if err != nil {
			return result, err
		}
		targetRoot := filepath.Join(backupDir, archiveDeviceConfigsDir)
		restoredFiles, err := extractDeviceConfigsFromArchive(safePath, targetRoot, ipToNewID)
		if err != nil {
			return result, err
		}
		result.RestoredConfigFiles = restoredFiles
	}

	return result, nil
}

func validateRestoreSelections(
	opts RestoreBackupOptions,
	record SystemBackup,
	payload map[string]interface{},
	manifest *BackupArchiveManifest,
	isArchive bool,
) (map[string]interface{}, *DevicesBackupSnapshot, error) {
	var settingsData map[string]interface{}
	if opts.RestoreSettings {
		settingsData, _ = payload["settings"].(map[string]interface{})
		if settingsData == nil {
			return nil, nil, ValidationError{Message: "该备份不包含系统配置(settings)"}
		}
	}

	var snap *DevicesBackupSnapshot
	if opts.RestoreDevices {
		rawSnap, exists := payload["devices_snapshot"]
		if !record.IncludeDevices || !exists || rawSnap == nil {
			return nil, nil, ValidationError{Message: "该备份不包含设备管理台账快照"}
		}
		snapBytes, err := json.Marshal(rawSnap)
		if err != nil {
			return nil, nil, err
		}
		var parsed DevicesBackupSnapshot
		if err := json.Unmarshal(snapBytes, &parsed); err != nil {
			return nil, nil, fmt.Errorf("设备台账快照解析失败: %w", err)
		}
		snap = &parsed
	}

	if opts.RestoreFiles {
		if !isArchive || !record.IncludeFiles || (manifest != nil && !manifest.IncludeFiles) {
			return nil, nil, ValidationError{Message: "该备份不包含网络设备配置文件(device_configs)"}
		}
	}

	return settingsData, snap, nil
}

func (s *Service) DeleteBackup(ctx context.Context, backupID string) error {
	if !s.isReady() {
		return fmt.Errorf("database not initialized")
	}

	var record SystemBackup
	if err := s.db.WithContext(ctx).Where("id = ?", backupID).Take(&record).Error; err != nil {
		return err
	}

	if record.FilePath != nil {
		safePath, err := ResolveBackupPath(*record.FilePath)
		if err != nil {
			return err
		}
		_ = os.Remove(safePath)
	}

	result := s.db.WithContext(ctx).Where("id = ?", backupID).Delete(&SystemBackup{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func (s *Service) GetBackupStats(ctx context.Context) (BackupStats, error) {
	if !s.isReady() {
		return BackupStats{}, fmt.Errorf("database not initialized")
	}

	stats := BackupStats{}

	var total int64
	_ = s.db.WithContext(ctx).Model(&SystemBackup{}).Count(&total).Error
	stats.TotalBackups = int(total)

	var success int64
	_ = s.db.WithContext(ctx).Model(&SystemBackup{}).Where("status = ?", "completed").Count(&success).Error
	stats.SuccessfulBackups = int(success)

	var failed int64
	_ = s.db.WithContext(ctx).Model(&SystemBackup{}).Where("status = ?", "failed").Count(&failed).Error
	stats.FailedBackups = int(failed)

	rows := make([]SystemBackup, 0)
	_ = s.db.WithContext(ctx).
		Where("status = ?", "completed").
		Order("created_at desc").
		Limit(1).
		Find(&rows).Error
	if len(rows) > 0 {
		last := rows[0]
		if last.CreatedAt != nil {
			text := last.CreatedAt.Format(time.RFC3339)
			stats.LastBackupTime = &text
		}
		status := mapBackupStatus(last.Status)
		stats.LastBackupStatus = &status
	}

	stats.TotalSize = s.totalBackupSize(ctx)

	return stats, nil
}

func (s *Service) listBackupRecords(ctx context.Context, page int, pageSize int) ([]BackupRecord, int, error) {
	if !s.isReady() {
		return nil, 0, fmt.Errorf("database not initialized")
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}

	base := s.db.WithContext(ctx).Model(&SystemBackup{})
	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var rows []SystemBackup
	if err := base.Order("created_at desc").
		Offset((page - 1) * pageSize).
		Limit(pageSize).
		Find(&rows).Error; err != nil {
		return nil, 0, err
	}

	result := make([]BackupRecord, 0, len(rows))
	for _, row := range rows {
		result = append(result, buildBackupRecord(row))
	}

	return result, int(total), nil
}

func (s *Service) totalBackupSize(ctx context.Context) int64 {
	var rows []SystemBackup
	_ = s.db.WithContext(ctx).Model(&SystemBackup{}).Where("file_size IS NOT NULL").Find(&rows).Error
	var total int64
	for _, row := range rows {
		if row.FileSize != nil {
			total += *row.FileSize
		}
	}
	return total
}

func (s *Service) buildBackupPayloadWithOptions(ctx context.Context, opts CreateBackupOptions) (map[string]interface{}, int, error) {
	payload, err := s.buildBackupPayload(ctx, opts.IncludeDatabase)
	if err != nil {
		return nil, 0, err
	}
	deviceCount := 0
	if opts.IncludeDevices {
		snap, err := s.exportDevicesSnapshot(ctx)
		if err != nil {
			return nil, 0, err
		}
		payload["devices_snapshot"] = snap
		deviceCount = len(snap.Devices)
	}
	return payload, deviceCount, nil
}

func (s *Service) buildBackupPayload(ctx context.Context, includeDatabase bool) (map[string]interface{}, error) {
	payload := map[string]interface{}{}
	settings, err := s.ExportConfig(ctx)
	if err != nil {
		return nil, err
	}
	payload["settings"] = settings.ConfigData
	payload["created_at"] = time.Now().UTC().Format(time.RFC3339)
	payload["version"] = s.cfg.AppVersion
	payload["backup_type"] = "settings"

	if includeDatabase {
		payload["database"] = s.exportDatabaseSnapshot(ctx)
	}

	return payload, nil
}

func (s *Service) exportDatabaseSnapshot(ctx context.Context) map[string]interface{} {
	data := map[string]interface{}{}

	var users []User
	_ = s.db.WithContext(ctx).
		Select("id, username, email, full_name, role, is_active, last_login_at, created_at").
		Find(&users).Error
	data["users"] = users

	var roles []Role
	_ = s.db.WithContext(ctx).Select("id, name, display_name, description, is_built_in, created_at").Find(&roles).Error
	data["roles"] = roles

	var perms []Permission
	_ = s.db.WithContext(ctx).Select("id, name, display_name, description, module, action, resource").Find(&perms).Error
	data["permissions"] = perms

	return data
}

func (s *Service) failBackupRecord(ctx context.Context, record SystemBackup, err error) (BackupRecord, error) {
	message := err.Error()
	record.Status = "failed"
	record.ErrorMessage = &message
	now := time.Now().UTC()
	record.UpdatedAt = &now
	_ = s.db.WithContext(ctx).Save(&record).Error
	return BackupRecord{}, err
}

func buildBackupRecord(record SystemBackup) BackupRecord {
	fileName := record.BackupName
	if record.FilePath != nil && strings.TrimSpace(*record.FilePath) != "" {
		fileName = filepath.Base(*record.FilePath)
	}

	filePath := ""
	if record.FilePath != nil {
		filePath = *record.FilePath
	}

	fileSize := int64(0)
	if record.FileSize != nil {
		fileSize = *record.FileSize
	}

	createdAt := ""
	if record.CreatedAt != nil {
		createdAt = record.CreatedAt.Format(time.RFC3339)
	}

	createdBy := "system"
	if record.CreatedBy != nil {
		createdBy = *record.CreatedBy
	}

	duration := 0
	if record.DurationSeconds != nil {
		duration = *record.DurationSeconds
	}

	compressionType := ""
	if record.CompressionType != nil {
		compressionType = strings.TrimSpace(*record.CompressionType)
	}
	if compressionType == "" {
		if strings.HasSuffix(strings.ToLower(fileName), ".tar.gz") {
			compressionType = "gzip"
		} else {
			compressionType = "none"
		}
	}

	return BackupRecord{
		ID:              fmt.Sprintf("%d", record.ID),
		FileName:        fileName,
		FilePath:        filePath,
		FileSize:        fileSize,
		BackupType:      mapBackupType(record.BackupType),
		Status:          mapBackupStatus(record.Status),
		CreatedAt:       createdAt,
		CreatedBy:       createdBy,
		Duration:        duration,
		ErrorMessage:    record.ErrorMessage,
		Description:     record.Description,
		IncludeSettings: record.IncludeSettings,
		IncludeDevices:  record.IncludeDevices,
		IncludeDatabase: record.IncludeDatabase,
		IncludeFiles:    record.IncludeFiles,
		CompressionType: compressionType,
		DeviceCount:     record.DeviceCount,
		ConfigFileCount: record.ConfigFileCount,
	}
}

func mapBackupType(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "manual":
		return "manual"
	default:
		return "auto"
	}
}

func mapBackupStatus(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "completed":
		return "success"
	case "failed", "cancelled":
		return "failed"
	default:
		return "in_progress"
	}
}

func (s *Service) getDiskUsage(path string) DiskUsage {
	if strings.TrimSpace(path) == "" {
		return DiskUsage{}
	}
	usage, err := diskUsage(path)
	if err != nil {
		return DiskUsage{}
	}
	percentage := 0.0
	if usage.Total > 0 {
		percentage = float64(usage.Used) / float64(usage.Total) * 100
	}
	return DiskUsage{
		Used:       usage.Used,
		Total:      usage.Total,
		Percentage: roundFloat(percentage, 2),
	}
}

func (s *Service) getSettingBool(ctx context.Context, key string, fallback bool) bool {
	item, err := s.GetSetting(ctx, key)
	if err != nil || item == nil || item.Value == nil {
		return fallback
	}
	if value, ok := item.Value.(bool); ok {
		return value
	}
	if value, ok := item.Value.(string); ok {
		if parsed, err := strconv.ParseBool(strings.TrimSpace(value)); err == nil {
			return parsed
		}
	}
	return fallback
}

func (s *Service) getSettingString(ctx context.Context, key string, fallback string) string {
	item, err := s.GetSetting(ctx, key)
	if err != nil || item == nil || item.Value == nil {
		return fallback
	}
	if value, ok := item.Value.(string); ok {
		trimmed := strings.TrimSpace(value)
		if trimmed != "" {
			return trimmed
		}
	}
	return fallback
}

func (s *Service) getSettingInt(ctx context.Context, key string, fallback int) int {
	item, err := s.GetSetting(ctx, key)
	if err != nil || item == nil || item.Value == nil {
		return fallback
	}
	if value, ok := item.Value.(int64); ok {
		return int(value)
	}
	if value, ok := item.Value.(int); ok {
		return value
	}
	if value, ok := item.Value.(float64); ok {
		return int(value)
	}
	if value, ok := item.Value.(string); ok {
		if parsed, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
			return parsed
		}
	}
	return fallback
}

func writeJSONFile(path string, payload map[string]interface{}) error {
	return writeTempFile0600(path, func(file *os.File) error {
		encoder := json.NewEncoder(file)
		encoder.SetIndent("", "  ")
		return encoder.Encode(payload)
	})
}

func resolveSafeSubPath(absRoot, relSlash string) (string, error) {
	destPath := filepath.Join(absRoot, filepath.FromSlash(relSlash))
	rel, err := filepath.Rel(absRoot, destPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("解压目标路径越界: %s", relSlash)
	}
	return destPath, nil
}

func writeTempFile0600(destPath string, writeFn func(*os.File) error) error {
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".backup-*.tmp")
	if err != nil {
		return err
	}
	tmpPath, cleanup := tmp.Name(), true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if err := writeFn(tmp); err != nil {
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func isTarGzBackup(path string) bool {
	lower := strings.ToLower(strings.TrimSpace(path))
	if strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") {
		return true
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	var magic [2]byte
	_, err = io.ReadFull(file, magic[:])
	return err == nil && magic[0] == 0x1f && magic[1] == 0x8b
}

func buildArchiveManifest(payload map[string]interface{}, includeFiles bool, configCount int) BackupArchiveManifest {
	_, hasSettings := payload["settings"]
	_, hasDB := payload["database"]
	appVersion, _ := payload["version"].(string)
	createdAt, _ := payload["created_at"].(string)
	if createdAt == "" {
		createdAt = time.Now().UTC().Format(time.RFC3339)
	}
	includeDevices, deviceCount := false, 0
	if snap, ok := payload["devices_snapshot"].(*DevicesBackupSnapshot); ok && snap != nil {
		includeDevices, deviceCount = true, len(snap.Devices)
	} else if snapVal, ok := payload["devices_snapshot"].(DevicesBackupSnapshot); ok {
		includeDevices, deviceCount = true, len(snapVal.Devices)
	}
	return BackupArchiveManifest{
		FormatVersion: archiveFormatVersion, CreatedAt: createdAt, AppVersion: appVersion,
		IncludeSettings: hasSettings, IncludeDevices: includeDevices, IncludeDatabase: hasDB,
		IncludeFiles: includeFiles, DeviceCount: deviceCount, ConfigFileCount: configCount,
	}
}

func rewriteDeviceConfigManifestIDs(raw []byte, ipToNewID map[string]int) []byte {
	var manifest map[string]interface{}
	if json.Unmarshal(raw, &manifest) != nil {
		return raw
	}
	items, ok := manifest["items"].([]interface{})
	if !ok {
		return raw
	}
	changed := false
	for _, entry := range items {
		if itemMap, ok := entry.(map[string]interface{}); ok {
			if ip, _ := itemMap["ip_address"].(string); ip != "" {
				if newID, found := ipToNewID[strings.TrimSpace(ip)]; found {
					itemMap["device_id"] = newID
					changed = true
				}
			}
		}
	}
	if !changed {
		return raw
	}
	if updated, err := json.MarshalIndent(manifest, "", "  "); err == nil {
		return updated
	}
	return raw
}

func readJSONFile(path string) (map[string]interface{}, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	payload := map[string]interface{}{}
	if err := decoder.Decode(&payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func fileChecksum(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()

	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}

	return hex.EncodeToString(hash.Sum(nil)), nil
}
