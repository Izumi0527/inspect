package db

import (
	"database/sql"
	"fmt"
	"strings"

	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/your-org/inspect-system/backend-go/internal/alerts"
	"github.com/your-org/inspect-system/backend-go/internal/config"
	"github.com/your-org/inspect-system/backend-go/internal/dashboard"
	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/inspection"
	"github.com/your-org/inspect-system/backend-go/internal/logs"
	"github.com/your-org/inspect-system/backend-go/internal/monitoring"
	"github.com/your-org/inspect-system/backend-go/internal/reports"
	"github.com/your-org/inspect-system/backend-go/internal/scheduler"
	"github.com/your-org/inspect-system/backend-go/internal/settings"
	"github.com/your-org/inspect-system/backend-go/internal/sshutil"
)

func Migrate(db *gorm.DB, cfg config.Config, logger *zap.Logger) error {
	if db == nil {
		return fmt.Errorf("database not initialized")
	}
	if !cfg.DatabaseAutoMigrate {
		if logger != nil {
			logger.Info("database auto-migrate disabled")
		}
		return nil
	}

	if cfg.TimescaleEnabled {
		if err := execSQL(db, `CREATE EXTENSION IF NOT EXISTS "timescaledb";`); err != nil {
			return fmt.Errorf("enable timescaledb extension failed: %w", err)
		}
	}
	if err := execSQL(db, `CREATE EXTENSION IF NOT EXISTS "uuid-ossp";`); err != nil {
		return fmt.Errorf("enable uuid-ossp extension failed: %w", err)
	}

	// device_ssh_host_keys 由单指纹迁移到多算法多指纹，需在 AutoMigrate 之前
	// 清洗数据并删除旧唯一索引（AutoMigrate 只建不删索引）。
	if err := migrateDeviceSSHHostKeys(db, logger); err != nil {
		return err
	}

	// 迁移非 TimescaleDB hypertable 的表
	if err := db.AutoMigrate(
		&settings.SystemSetting{},
		&settings.SystemBackup{},
		&settings.User{},
		&settings.UserSession{},
		&settings.UserPasswordHistory{},
		&settings.Role{},
		&settings.Permission{},
		&settings.RolePermission{},
		&settings.UserRole{},
		&settings.AuditLog{},

		&devices.Device{},
		&devices.DeviceGroup{},
		&devices.NetworkScan{},
		&devices.DiscoveredDevice{},
		&devices.DeviceInterface{},
		&devices.DeviceNeighbor{},

		&alerts.Alert{},
		&alerts.AlertRule{},
		&alerts.AlertOperationHistory{},
		&alerts.TriggerEvalState{},

		&inspection.Template{},
		&inspection.Strategy{},
		&inspection.Inspection{},
		&inspection.Result{},

		&logs.DeviceLog{},
		&logs.LogParsingRule{},
		&sshutil.DeviceSSHHostKey{},

		&reports.ReportTemplate{},
		&reports.ReportSchedule{},
		&reports.Report{},

		&dashboard.UserNotificationState{},
		&dashboard.TopologyLayoutRecord{},

		&monitoring.DeviceLatestMetric{},
		&monitoring.DeviceCollectionState{},
		&monitoring.UserPinnedDevice{},
		&monitoring.MonitorTemplate{},
		&monitoring.MonitorItem{},
		&monitoring.MonitorLLDRule{},
		&monitoring.TemplateGroupBinding{},
		&monitoring.DeviceTemplateBinding{},
		&monitoring.MonitorMaintenance{},
		&monitoring.MonitorMaintenanceTarget{},

		&scheduler.ScheduledTask{},
		&scheduler.TaskExecution{},
	); err != nil {
		return fmt.Errorf("auto migrate failed: %w", err)
	}

	// 单独处理 TimescaleDB hypertable 表的迁移
	// 对于已存在的 hypertable，跳过 AutoMigrate 以避免 ALTER COLUMN 错误
	if err := migrateMetricTables(db, cfg, logger); err != nil {
		return fmt.Errorf("migrate metric tables failed: %w", err)
	}

	if cfg.TimescaleEnabled {
		metricTables := []string{
			"device_metrics",
			"interface_metrics",
			"system_metrics",
		}
		for _, table := range metricTables {
			// TimescaleDB 要求：任何 UNIQUE/PRIMARY KEY 都必须包含分区列（collected_at）。
			// 旧表常见为仅包含 id 的主键，直接 create_hypertable 会触发 TS103。
			if err := ensureTimescaleCompatibleUniques(db, table, "collected_at", logger); err != nil {
				return err
			}
			if err := ensureHypertable(db, table, "collected_at"); err != nil {
				return err
			}
		}
	}

	if err := ensureMetricIndexes(db); err != nil {
		return err
	}

	if err := EnsureTimescaleCompressionAndRetention(db, cfg); err != nil {
		if logger != nil {
			logger.Warn("ensure timescale compression and retention failed", zap.Error(err))
		}
		return err
	}

	if logger != nil {
		logger.Info("database migration completed")
	}

	return nil
}

// migrateDeviceSSHHostKeys 把 device_ssh_host_keys 从"每设备单指纹"迁移到
// "每设备每算法多指纹"：SSH 服务器可同时提供多种主机密钥，单指纹设计会在
// 协商算法变化时误报"指纹变化"。
//   - 清洗 algorithm 空值：复合唯一索引与查询都要求非空（历史行理论上都有值，
//     此处防御性兜底）。
//   - 删除旧的 device_id 单列唯一索引：GORM AutoMigrate 只创建缺失索引、
//     不会删除不再需要的旧索引，必须显式清理。
//
// 复合唯一索引 (device_id, algorithm) 与 algorithm NOT NULL 由随后的
// AutoMigrate 按模型定义创建。本函数幂等，重复启动无副作用。
func migrateDeviceSSHHostKeys(db *gorm.DB, logger *zap.Logger) error {
	statements := []string{
		`UPDATE device_ssh_host_keys SET algorithm = 'unknown' WHERE algorithm IS NULL OR algorithm = ''`,
		`DROP INDEX IF EXISTS idx_device_ssh_host_keys_device_id`,
	}
	for _, stmt := range statements {
		if err := execSQL(db, stmt); err != nil {
			return fmt.Errorf("migrate device_ssh_host_keys failed: %w", err)
		}
	}
	if logger != nil {
		logger.Info("migrated device_ssh_host_keys to multi-algorithm fingerprints")
	}
	return nil
}

// migrateMetricTables 处理监控指标表的迁移
// 对于已存在的 TimescaleDB hypertable，跳过 AutoMigrate 以避免 ALTER COLUMN 错误
// TimescaleDB 不支持在启用压缩的 hypertable 上执行 ALTER COLUMN 操作
func migrateMetricTables(db *gorm.DB, cfg config.Config, logger *zap.Logger) error {
	metricModels := []struct {
		model     interface{}
		tableName string
	}{
		{&monitoring.DeviceMetric{}, "device_metrics"},
		{&monitoring.InterfaceMetric{}, "interface_metrics"},
		{&monitoring.SystemMetric{}, "system_metrics"},
	}

	for _, m := range metricModels {
		// 检查表是否已存在
		tableExists := db.Migrator().HasTable(m.model)

		if tableExists && cfg.TimescaleEnabled {
			// 检查是否是 hypertable（可能启用了压缩）
			isHT := isHypertable(db, m.tableName)
			if isHT {
				// 对于已存在的 hypertable，跳过 AutoMigrate
				// 因为 TimescaleDB 不支持在启用压缩的 hypertable 上执行 ALTER COLUMN
				if logger != nil {
					logger.Info("skipping AutoMigrate for existing hypertable (compression may be enabled)",
						zap.String("table", m.tableName))
				}
				continue
			}
		}

		// 对于新表或非 hypertable，执行正常的 AutoMigrate
		if err := db.AutoMigrate(m.model); err != nil {
			return fmt.Errorf("migrate %s failed: %w", m.tableName, err)
		}

		if logger != nil {
			if tableExists {
				logger.Info("migrated existing table", zap.String("table", m.tableName))
			} else {
				logger.Info("created new table", zap.String("table", m.tableName))
			}
		}
	}

	return nil
}

// isHypertable 检查表是否是 TimescaleDB hypertable
func isHypertable(db *gorm.DB, tableName string) bool {
	var count int64
	err := db.Raw(`
		SELECT COUNT(*) FROM timescaledb_information.hypertables 
		WHERE hypertable_name = ?
	`, tableName).Scan(&count).Error
	if err != nil {
		// 如果查询失败（可能 TimescaleDB 未安装），返回 false
		return false
	}
	return count > 0
}

// quoteSQLLiteral 将字符串转换为安全的 SQL 字面量（单引号包裹，并转义内部单引号）。
// 说明：这里的输入来自代码内固定表名/列名，但仍保持严格转义，避免语法错误与潜在隐患。
func quoteSQLLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// ensureTimescaleCompatibleUniques 会清理 hypertable 不兼容的唯一约束/索引。
//
// TimescaleDB 规则：任何 UNIQUE/PRIMARY KEY 都必须包含分区列（这里是 collected_at）。
// 若表上存在不包含分区列的唯一约束（最常见是 id 主键），create_hypertable 会报 TS103：
//
//	ERROR: cannot create a unique index without the column "collected_at" (used in partitioning)
//
// 该函数是幂等的：重复执行不会报错。
func ensureTimescaleCompatibleUniques(db *gorm.DB, table string, timeColumn string, logger *zap.Logger) error {
	if table == "" || timeColumn == "" {
		return fmt.Errorf("invalid hypertable arguments: table=%q timeColumn=%q", table, timeColumn)
	}

	// 使用 DO 块在数据库侧动态枚举并删除不兼容的约束/索引，避免依赖固定命名（如 *_pkey）。
	// - 先删约束（PRIMARY KEY/UNIQUE），其底层索引通常会随约束自动删除
	// - 再兜底删除残留的 UNIQUE 索引（非约束创建的 UNIQUE INDEX）
	stmt := fmt.Sprintf(`
DO $$
DECLARE
    tbl text := %s;
    time_col text := %s;
    tbl_reg regclass;
    r record;
BEGIN
    tbl_reg := to_regclass(tbl);
    IF tbl_reg IS NULL THEN
        RETURN;
    END IF;

    -- 删除不包含分区列的 PRIMARY KEY/UNIQUE 约束
    FOR r IN (
        SELECT c.conname
        FROM pg_constraint c
        WHERE c.conrelid = tbl_reg
          AND c.contype IN ('p','u')
          AND NOT EXISTS (
              SELECT 1
              FROM unnest(c.conkey) AS k(attnum)
              JOIN pg_attribute a
                ON a.attrelid = c.conrelid
               AND a.attnum = k.attnum
              WHERE a.attname = time_col
          )
    ) LOOP
        EXECUTE format('ALTER TABLE %%I DROP CONSTRAINT IF EXISTS %%I;', tbl, r.conname);
    END LOOP;

    -- 删除不包含分区列的 UNIQUE 索引（非约束创建的 UNIQUE INDEX）
    FOR r IN (
        SELECT i.relname AS index_name
        FROM pg_index x
        JOIN pg_class i ON i.oid = x.indexrelid
        WHERE x.indrelid = tbl_reg
          AND x.indisunique
          AND NOT EXISTS (
              SELECT 1
              FROM unnest(x.indkey) AS k(attnum)
              JOIN pg_attribute a
                ON a.attrelid = x.indrelid
               AND a.attnum = k.attnum
              WHERE a.attname = time_col
          )
    ) LOOP
        EXECUTE format('DROP INDEX IF EXISTS %%I;', r.index_name);
    END LOOP;
END $$;
`, quoteSQLLiteral(table), quoteSQLLiteral(timeColumn))

	if err := execSQL(db, stmt); err != nil {
		return fmt.Errorf("ensure timescale compatible uniques failed for %s: %w", table, err)
	}

	if logger != nil {
		logger.Info("ensured timescale compatible uniques",
			zap.String("table", table),
			zap.String("time_column", timeColumn))
	}
	return nil
}

func ensureHypertable(db *gorm.DB, table string, timeColumn string) error {
	query := fmt.Sprintf(
		"SELECT create_hypertable('%s', '%s', if_not_exists => TRUE, migrate_data => TRUE);",
		table,
		timeColumn,
	)
	if err := execSQL(db, query); err != nil {
		return fmt.Errorf("create hypertable for %s failed: %w", table, err)
	}
	return nil
}

func ensureMetricIndexes(db *gorm.DB) error {
	// Ensure sequences exist for metric tables
	sequenceStatements := []string{
		`CREATE SEQUENCE IF NOT EXISTS device_metrics_id_seq;`,
		`CREATE SEQUENCE IF NOT EXISTS interface_metrics_id_seq;`,
		`CREATE SEQUENCE IF NOT EXISTS system_metrics_id_seq;`,
	}
	for _, stmt := range sequenceStatements {
		if err := execSQL(db, stmt); err != nil {
			return err
		}
	}

	// Ensure id column defaults are bound to sequences.
	defaultStatements := []string{
		`ALTER TABLE device_metrics ALTER COLUMN id SET DEFAULT nextval('device_metrics_id_seq');`,
		`ALTER TABLE interface_metrics ALTER COLUMN id SET DEFAULT nextval('interface_metrics_id_seq');`,
		`ALTER TABLE system_metrics ALTER COLUMN id SET DEFAULT nextval('system_metrics_id_seq');`,
	}
	for _, stmt := range defaultStatements {
		if err := execSQL(db, stmt); err != nil {
			return err
		}
	}

	// Create indexes
	statements := []string{
		`CREATE INDEX IF NOT EXISTS idx_device_metrics_device_metric_time ON device_metrics (device_id, metric_name, collected_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_interface_metrics_device_interface_metric_time ON interface_metrics (device_id, interface_name, metric_name, collected_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_system_metrics_metric_time ON system_metrics (metric_name, collected_at DESC);`,
	}
	for _, stmt := range statements {
		if err := execSQL(db, stmt); err != nil {
			return err
		}
	}
	return nil
}

func execSQL(db *gorm.DB, sql string) error {
	return db.Exec(sql).Error
}

type timescalePolicyTarget struct {
	table          string
	segmentBy      string
	chunkInterval  string
	compressAfter  string
	retentionAfter string
}

type timescalePolicySpec struct {
	table      string
	procName   string
	configKey  string
	addFunc    string
	removeFunc string
	interval   string
}

// EnsureTimescaleCompressionAndRetention 为 TimescaleDB hypertable 幂等配置列压缩、分块间隔与保留策略。
// 非 TimescaleDB（普通 PostgreSQL 或 SQLite）优雅跳过，绝不抛错污染事务。
func EnsureTimescaleCompressionAndRetention(db *gorm.DB, cfg config.Config) error {
	if db == nil || !cfg.TimescaleEnabled {
		return nil
	}
	if db.Dialector != nil && db.Dialector.Name() != "postgres" {
		return nil
	}

	targets := []timescalePolicyTarget{
		{
			table:          "device_metrics",
			segmentBy:      "device_id,metric_name",
			chunkInterval:  "",
			compressAfter:  "7 days",
			retentionAfter: "90 days",
		},
		{
			table:          "interface_metrics",
			segmentBy:      "device_id,interface_name,metric_name",
			chunkInterval:  "1 day",
			compressAfter:  "1 day",
			retentionAfter: "30 days",
		},
	}

	for _, target := range targets {
		if err := ensureTargetTimescalePolicies(db, target); err != nil {
			return err
		}
	}
	return nil
}

func ensureTargetTimescalePolicies(db *gorm.DB, target timescalePolicyTarget) error {
	if !isHypertable(db, target.table) {
		return nil
	}
	if err := ensureHypertableCompression(db, target.table, target.segmentBy); err != nil {
		return err
	}
	if target.chunkInterval != "" {
		if err := ensureChunkTimeInterval(db, target.table, target.chunkInterval); err != nil {
			return err
		}
	}
	if err := reconcileTimescalePolicy(db, timescalePolicySpec{
		table:      target.table,
		procName:   "policy_compression",
		configKey:  "compress_after",
		addFunc:    "add_compression_policy",
		removeFunc: "remove_compression_policy",
		interval:   target.compressAfter,
	}); err != nil {
		return err
	}
	return reconcileTimescalePolicy(db, timescalePolicySpec{
		table:      target.table,
		procName:   "policy_retention",
		configKey:  "drop_after",
		addFunc:    "add_retention_policy",
		removeFunc: "remove_retention_policy",
		interval:   target.retentionAfter,
	})
}

func isHypertableCompressionEnabled(db *gorm.DB, table string) (bool, error) {
	var enabled bool
	query := `SELECT COALESCE(bool_or(compression_enabled), FALSE) FROM timescaledb_information.hypertables WHERE hypertable_schema = current_schema() AND hypertable_name = ?`
	if err := db.Raw(query, table).Scan(&enabled).Error; err != nil {
		return false, fmt.Errorf("check compression_enabled for %s failed: %w", table, err)
	}
	return enabled, nil
}

func ensureHypertableCompression(db *gorm.DB, table string, segmentBy string) error {
	enabled, err := isHypertableCompressionEnabled(db, table)
	if err != nil {
		return err
	}
	if enabled {
		return nil
	}
	alterSQL := fmt.Sprintf(
		`ALTER TABLE %s SET (timescaledb.compress, timescaledb.compress_segmentby = %s, timescaledb.compress_orderby = 'collected_at DESC');`,
		table, quoteSQLLiteral(segmentBy),
	)
	if err := execSQL(db, alterSQL); err != nil {
		return fmt.Errorf("enable compression for %s failed: %w", table, err)
	}
	return nil
}

func ensureChunkTimeInterval(db *gorm.DB, table string, chunkInterval string) error {
	stmt := fmt.Sprintf(
		`SELECT set_chunk_time_interval(%s, INTERVAL %s);`,
		quoteSQLLiteral(table), quoteSQLLiteral(chunkInterval),
	)
	if err := execSQL(db, stmt); err != nil {
		return fmt.Errorf("set chunk_time_interval for %s failed: %w", table, err)
	}
	return nil
}

func checkTimescalePolicyMatch(db *gorm.DB, spec timescalePolicySpec) (bool, bool, error) {
	query := fmt.Sprintf(
		`SELECT config->>%s FROM timescaledb_information.jobs WHERE hypertable_schema = current_schema() AND hypertable_name = ? AND proc_name = ? LIMIT 1`,
		quoteSQLLiteral(spec.configKey),
	)
	rows, err := db.Raw(query, spec.table, spec.procName).Rows()
	if err != nil {
		return false, false, fmt.Errorf("check %s for %s failed: %w", spec.procName, spec.table, err)
	}
	defer rows.Close()

	if !rows.Next() {
		return false, false, rows.Err()
	}
	var raw sql.NullString
	if err := rows.Scan(&raw); err != nil {
		return false, false, fmt.Errorf("scan %s for %s failed: %w", spec.procName, spec.table, err)
	}
	return true, raw.Valid && timescaleIntervalMatches(raw.String, spec.interval), rows.Err()
}

func timescaleIntervalMatches(raw string, want string) bool {
	normRaw := normalizeTimescaleInterval(raw)
	normWant := normalizeTimescaleInterval(want)
	if normRaw == "" || normWant == "" {
		return false
	}
	return normRaw == normWant
}

func normalizeTimescaleInterval(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "1 day", "1 days", "24:00:00", "p1d":
		return "1d"
	case "7 day", "7 days", "168:00:00", "p7d":
		return "7d"
	case "30 day", "30 days", "720:00:00", "p30d":
		return "30d"
	case "90 day", "90 days", "2160:00:00", "p90d":
		return "90d"
	default:
		return ""
	}
}

func reconcileTimescalePolicy(db *gorm.DB, spec timescalePolicySpec) error {
	exists, matched, err := checkTimescalePolicyMatch(db, spec)
	if err != nil {
		return err
	}
	if exists && matched {
		return nil
	}
	addSQL := fmt.Sprintf(
		`SELECT %s(%s, INTERVAL %s, if_not_exists => TRUE);`,
		spec.addFunc, quoteSQLLiteral(spec.table), quoteSQLLiteral(spec.interval),
	)
	if !exists {
		if err := execSQL(db, addSQL); err != nil {
			return fmt.Errorf("%s for %s failed: %w", spec.addFunc, spec.table, err)
		}
		return nil
	}
	removeSQL := fmt.Sprintf(
		`SELECT %s(%s, if_exists => TRUE);`,
		spec.removeFunc, quoteSQLLiteral(spec.table),
	)
	return db.Transaction(func(tx *gorm.DB) error {
		if err := execSQL(tx, removeSQL); err != nil {
			return fmt.Errorf("%s for %s failed: %w", spec.removeFunc, spec.table, err)
		}
		if err := execSQL(tx, addSQL); err != nil {
			return fmt.Errorf("%s for %s failed: %w", spec.addFunc, spec.table, err)
		}
		return nil
	})
}
