package settings_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/labstack/echo/v4"
	"go.uber.org/zap"

	"github.com/your-org/inspect-system/backend-go/internal/auth"
	"github.com/your-org/inspect-system/backend-go/internal/config"
	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/http/handlers"
	"github.com/your-org/inspect-system/backend-go/internal/settings"
)

type fakeSettingsPermService struct {
	perms []string
}

func (f fakeSettingsPermService) GetActiveUserFromToken(_ context.Context, _ string) (*auth.UserRecord, error) {
	return &auth.UserRecord{ID: "admin-1", Username: "admin", Role: "admin"}, nil
}

func (f fakeSettingsPermService) GetPermissionsByRole(_ context.Context, _ string) ([]string, error) {
	return append([]string{}, f.perms...), nil
}

func newBackupHandlerEcho(svc *settings.Service, perms []string) *echo.Echo {
	e := echo.New()
	handlers.SettingsHandler{
		Service: svc,
		Auth:    fakeSettingsPermService{perms: perms},
	}.Register(e.Group("/api/v1"))
	return e
}

func doBackupHTTP(e *echo.Echo, method, path string, body interface{}) *httptest.ResponseRecorder {
	var reader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set(echo.HeaderAuthorization, "Bearer token")
	if body != nil {
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func expectGetSettingMissing(mock sqlmock.Sqlmock, key string) {
	mock.ExpectQuery(`SELECT \* FROM "system_settings" WHERE key = \$1`).
		WithArgs(key, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "category", "data_type"}))
}

func expectGetSettingBool(mock sqlmock.Sqlmock, key string, val string) {
	mock.ExpectQuery(`SELECT \* FROM "system_settings" WHERE key = \$1`).
		WithArgs(key, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "category", "data_type"}).
			AddRow(1, key, val, "backup", "boolean"))
}

func expectGetSettingString(mock sqlmock.Sqlmock, key string, val string, dataType string) {
	mock.ExpectQuery(`SELECT \* FROM "system_settings" WHERE key = \$1`).
		WithArgs(key, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "category", "data_type"}).
			AddRow(1, key, val, "backup", dataType))
}

func TestBackupConfig_ValidationAndIncludeDevicesFiles(t *testing.T) {
	db, mock, cleanup := newSettingsGormDBWithSQLMock(t)
	defer cleanup()
	svc := settings.NewService(db, nil, config.Config{}, zap.NewNop())

	// RetentionDays out of range 1..365 must return ValidationError
	for _, bad := range []int{0, -5, 366} {
		err := svc.UpdateBackupConfig(context.Background(), settings.BackupConfig{
			RetentionDays: bad,
			BackupPath:    "data/backups",
		}, "admin-1")
		var valErr settings.ValidationError
		if !errors.As(err, &valErr) {
			t.Fatalf("RetentionDays=%d expected ValidationError, got %v", bad, err)
		}
	}

	// Reading config exposes IncludeDevices (default true) & IncludeFiles (stored true)
	expectGetSettingBool(mock, "backup.auto_backup_enabled", "false")
	expectGetSettingString(mock, "backup.frequency", "daily", "string")
	expectGetSettingString(mock, "backup.time", "02:00", "string")
	expectGetSettingString(mock, "backup.retention_days", "30", "integer")
	expectGetSettingString(mock, "backup.path", "data/backups", "string")
	expectGetSettingBool(mock, "backup.include_devices", "true")
	expectGetSettingBool(mock, "backup.include_database", "true")
	expectGetSettingBool(mock, "backup.include_files", "true")
	expectGetSettingBool(mock, "backup.compress_backup", "true")

	cfg, err := svc.GetBackupConfig(context.Background())
	if err != nil {
		t.Fatalf("GetBackupConfig: %v", err)
	}
	if !cfg.IncludeDevices || !cfg.IncludeFiles || !cfg.CompressBackup {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}
}

func TestCreateValidateRestoreBackup_ArchiveEndToEnd(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv("INSPECT_BACKUP_ROOT", backupRoot)
	devices.SetCredentialCipher(nil)

	cfgDir := filepath.Join(backupRoot, "device_configs", "20261201_120000")
	if err := os.MkdirAll(cfgDir, 0o750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "1_10_0_0_1.cfg"), []byte("sysname SW1\n"), 0o600); err != nil {
		t.Fatalf("write cfg: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "manifest.json"), []byte(`{"items":[{"device_id":1,"ip_address":"10.0.0.1"}]}`), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	db, mock, cleanup := newSettingsGormDBWithSQLMock(t)
	defer cleanup()
	svc := settings.NewService(db, nil, config.Config{AppVersion: "2.0.0"}, zap.NewNop())

	// 1. GetBackupConfig inside CreateBackupWithOptions
	for _, k := range []string{
		"backup.auto_backup_enabled", "backup.frequency", "backup.time",
		"backup.retention_days", "backup.path", "backup.include_devices",
		"backup.include_database", "backup.include_files", "backup.compress_backup",
	} {
		if k == "backup.path" {
			expectGetSettingString(mock, k, backupRoot, "string")
		} else {
			expectGetSettingMissing(mock, k)
		}
	}
	// Create running SystemBackup record
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO "system_backups"`)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(10))
	// ExportConfig -> ListSettings
	mock.ExpectQuery(`SELECT \* FROM "system_settings"`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "category", "data_type"}).
			AddRow(1, "system.timezone", "Asia/Shanghai", "system", "string"))
	// exportDevicesSnapshot
	mock.ExpectQuery(`SELECT \* FROM "device_groups"`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name"}).AddRow(1, "Core"))
	mock.ExpectQuery(`SELECT \* FROM "devices"`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "ip_address", "device_type", "vendor", "group_id", "status", "is_active", "is_monitored"}).
			AddRow(1, "SW1", "10.0.0.1", "switch", "huawei", 1, "online", true, true))
	// Save completed SystemBackup
	mock.ExpectExec(`UPDATE "system_backups" SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// Post-create PurgeExpiredBackups (no expired)
	mock.ExpectQuery(`SELECT \* FROM "system_backups" WHERE auto_delete =`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	desc := "full archive backup"
	rec, err := svc.CreateBackupWithOptions(context.Background(), settings.CreateBackupOptions{
		IncludeDevices:  true,
		IncludeDatabase: false,
		IncludeFiles:    true,
		Description:     &desc,
		CreatedBy:       "admin-1",
	})
	if err != nil {
		t.Fatalf("CreateBackupWithOptions: %v", err)
	}
	if !strings.HasSuffix(rec.FileName, ".tar.gz") || rec.CompressionType != "gzip" {
		t.Fatalf("expected .tar.gz with gzip, got fileName=%q compressionType=%q", rec.FileName, rec.CompressionType)
	}
	if rec.DeviceCount != 1 || rec.ConfigFileCount != 2 || !rec.IncludeDevices || !rec.IncludeFiles {
		t.Fatalf("unexpected record metadata: %+v", rec)
	}

	// Compute checksum for ValidateBackup mock
	rawArchive, err := os.ReadFile(rec.FilePath)
	if err != nil {
		t.Fatalf("read created archive: %v", err)
	}
	sum := sha256.Sum256(rawArchive)
	checksum := hex.EncodeToString(sum[:])

	mock.ExpectQuery(`SELECT \* FROM "system_backups" WHERE id = \$1`).
		WithArgs(10, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "backup_name", "backup_type", "include_settings", "include_devices", "include_database",
			"include_files", "file_path", "file_size", "file_checksum", "compression_type", "status",
		}).AddRow(10, rec.FileName, "manual", true, true, false, true, rec.FilePath, rec.FileSize, checksum, "gzip", "completed"))

	valid, issues, err := svc.ValidateBackup(context.Background(), "10")
	if err != nil || !valid || len(issues) != 0 {
		t.Fatalf("ValidateBackup = (%v, %v, %v), want (true, [], nil)", valid, issues, err)
	}

	// Restore only devices & files
	mock.ExpectQuery(`SELECT \* FROM "system_backups" WHERE id = \$1`).
		WithArgs(10, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "backup_name", "backup_type", "include_settings", "include_devices", "include_database",
			"include_files", "file_path", "compression_type", "status",
		}).AddRow(10, rec.FileName, "manual", true, true, false, true, rec.FilePath, "gzip", "completed"))
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "device_groups"`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name"}))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO "device_groups"`)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(50))
	mock.ExpectQuery(`SELECT \* FROM "devices" WHERE ip_address = \$1`).
		WithArgs("10.0.0.1", sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO "devices"`)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(777))
	mock.ExpectCommit()
	// GetBackupConfig for target device_configs path
	for _, k := range []string{
		"backup.auto_backup_enabled", "backup.frequency", "backup.time",
		"backup.retention_days", "backup.path", "backup.include_devices",
		"backup.include_database", "backup.include_files", "backup.compress_backup",
	} {
		if k == "backup.path" {
			expectGetSettingString(mock, k, backupRoot, "string")
		} else {
			expectGetSettingMissing(mock, k)
		}
	}

	// Remove original device_configs before restore to verify extraction
	_ = os.RemoveAll(filepath.Join(backupRoot, "device_configs"))
	res, err := svc.RestoreBackupWithOptions(context.Background(), settings.RestoreBackupOptions{
		BackupID:        "10",
		RestoreSettings: false,
		RestoreDevices:  true,
		RestoreFiles:    true,
		UpdatedBy:       "admin-1",
	})
	if err != nil {
		t.Fatalf("RestoreBackupWithOptions: %v", err)
	}
	if res.RestoredSettings != 0 || res.CreatedDevices != 1 || res.RestoredGroups != 1 || res.RestoredConfigFiles != 2 {
		t.Fatalf("unexpected RestoreBackupResult: %+v", res)
	}

	manifestBytes, err := os.ReadFile(filepath.Join(cfgDir, "manifest.json"))
	if err != nil || !strings.Contains(string(manifestBytes), `"device_id": 777`) {
		t.Fatalf("expected manifest.json device_id updated to 777, got %s (err=%v)", string(manifestBytes), err)
	}
}

func TestLegacyJSONBackup_ValidateAndRestoreCompatibility(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv("INSPECT_BACKUP_ROOT", backupRoot)

	legacyPath := filepath.Join(backupRoot, "settings_backup_20250101_000000.json")
	legacyPayload := `{"backup_type":"settings","settings":{"system.timezone":{"value":"UTC"}}}`
	if err := os.WriteFile(legacyPath, []byte(legacyPayload), 0o600); err != nil {
		t.Fatalf("write legacy json: %v", err)
	}

	db, mock, cleanup := newSettingsGormDBWithSQLMock(t)
	defer cleanup()
	svc := settings.NewService(db, nil, config.Config{}, zap.NewNop())

	mock.ExpectQuery(`SELECT \* FROM "system_backups" WHERE id = \$1`).
		WithArgs(5, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "backup_name", "backup_type", "include_settings", "include_devices", "include_database",
			"include_files", "file_path", "status",
		}).AddRow(5, "settings_backup_20250101_000000", "manual", true, false, false, false, legacyPath, "completed"))

	valid, issues, err := svc.ValidateBackup(context.Background(), "5")
	if err != nil || !valid || len(issues) != 0 {
		t.Fatalf("legacy ValidateBackup = (%v, %v, %v), want (true, [], nil)", valid, issues, err)
	}

	// Requesting RestoreFiles on legacy JSON backup must return ValidationError
	mock.ExpectQuery(`SELECT \* FROM "system_backups" WHERE id = \$1`).
		WithArgs(5, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "backup_name", "backup_type", "include_settings", "include_devices", "include_database",
			"include_files", "file_path", "status",
		}).AddRow(5, "settings_backup_20250101_000000", "manual", true, false, false, false, legacyPath, "completed"))

	_, err = svc.RestoreBackupWithOptions(context.Background(), settings.RestoreBackupOptions{
		BackupID:        "5",
		RestoreSettings: true,
		RestoreFiles:    true,
	})
	var valErr settings.ValidationError
	if !errors.As(err, &valErr) {
		t.Fatalf("expected ValidationError for RestoreFiles on legacy json, got %v", err)
	}

	// Restoring settings only on legacy JSON backup succeeds
	mock.ExpectQuery(`SELECT \* FROM "system_backups" WHERE id = \$1`).
		WithArgs(5, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "backup_name", "backup_type", "include_settings", "include_devices", "include_database",
			"include_files", "file_path", "status",
		}).AddRow(5, "settings_backup_20250101_000000", "manual", true, false, false, false, legacyPath, "completed"))
	expectGetSettingString(mock, "system.timezone", "Asia/Shanghai", "string")
	mock.ExpectExec(`UPDATE "system_settings" SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectGetSettingString(mock, "system.timezone", "UTC", "string")

	res, err := svc.RestoreBackupWithOptions(context.Background(), settings.RestoreBackupOptions{
		BackupID:        "5",
		RestoreSettings: true,
		UpdatedBy:       "admin-1",
	})
	if err != nil || res.RestoredSettings != 1 {
		t.Fatalf("legacy settings restore = (%+v, %v), want RestoredSettings=1", res, err)
	}
}

func TestPurgeExpiredBackups_DeletesOnlyExpiredAutoDeleteRecords(t *testing.T) {
	backupRoot := t.TempDir()
	t.Setenv("INSPECT_BACKUP_ROOT", backupRoot)

	expiredFile := filepath.Join(backupRoot, "settings_backup_expired.tar.gz")
	if err := os.WriteFile(expiredFile, []byte("1234567890"), 0o600); err != nil {
		t.Fatalf("write expired file: %v", err)
	}
	activeFile := filepath.Join(backupRoot, "settings_backup_active.tar.gz")
	if err := os.WriteFile(activeFile, []byte("keep-me"), 0o600); err != nil {
		t.Fatalf("write active file: %v", err)
	}

	db, mock, cleanup := newSettingsGormDBWithSQLMock(t)
	defer cleanup()
	svc := settings.NewService(db, nil, config.Config{}, zap.NewNop())

	past := time.Now().UTC().Add(-48 * time.Hour)
	mock.ExpectQuery(`SELECT \* FROM "system_backups" WHERE auto_delete =`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "backup_name", "file_path", "status", "auto_delete", "expires_at"}).
			AddRow(91, "settings_backup_expired", expiredFile, "completed", true, past))
	mock.ExpectExec(`DELETE FROM "system_backups" WHERE id = \$1`).
		WithArgs(91).
		WillReturnResult(sqlmock.NewResult(0, 1))

	deleted, freed, err := svc.PurgeExpiredBackups(context.Background())
	if err != nil {
		t.Fatalf("PurgeExpiredBackups: %v", err)
	}
	if deleted != 1 || freed != 10 {
		t.Fatalf("deleted=%d freed=%d, want (1, 10)", deleted, freed)
	}
	if _, statErr := os.Stat(expiredFile); !os.IsNotExist(statErr) {
		t.Fatalf("expected expired file to be removed")
	}
	if _, statErr := os.Stat(activeFile); statErr != nil {
		t.Fatalf("expected active file to remain intact: %v", statErr)
	}
}

func TestBackupHTTPHandlers_ContractsAndPermissions(t *testing.T) {
	db, mock, cleanup := newSettingsGormDBWithSQLMock(t)
	defer cleanup()
	svc := settings.NewService(db, nil, config.Config{}, zap.NewNop())

	t.Run("cleanup requires system:config permission", func(t *testing.T) {
		e := newBackupHandlerEcho(svc, []string{"devices:read"})
		rec := doBackupHTTP(e, http.MethodPost, "/api/v1/settings/backup/cleanup", nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status=%d, want 403", rec.Code)
		}
	})

	t.Run("cleanup returns deletedCount and freedBytes", func(t *testing.T) {
		mock.ExpectQuery(`SELECT \* FROM "system_backups" WHERE auto_delete =`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		e := newBackupHandlerEcho(svc, []string{"system:config"})
		rec := doBackupHTTP(e, http.MethodPost, "/api/v1/settings/backup/cleanup", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"deletedCount":0`) || !strings.Contains(rec.Body.String(), `"freedBytes":0`) {
			t.Fatalf("unexpected cleanup JSON: %s", rec.Body.String())
		}
	})

	t.Run("update backup config returns 400 for invalid retentionDays", func(t *testing.T) {
		e := newBackupHandlerEcho(svc, []string{"system:config"})
		rec := doBackupHTTP(e, http.MethodPut, "/api/v1/settings/backup/config", map[string]interface{}{
			"retentionDays": 999,
			"backupPath":    "data/backups",
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d body=%s, want 400", rec.Code, rec.Body.String())
		}
	})

	t.Run("restore returns 400 when all modules are false", func(t *testing.T) {
		e := newBackupHandlerEcho(svc, []string{"system:config"})
		rec := doBackupHTTP(e, http.MethodPost, "/api/v1/settings/backup/restore", map[string]interface{}{
			"backupId":        "1",
			"restoreSettings": false,
			"restoreDevices":  false,
			"restoreFiles":    false,
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d body=%s, want 400", rec.Code, rec.Body.String())
		}
	})

	t.Run("validate returns non-null empty issues array", func(t *testing.T) {
		backupRoot := t.TempDir()
		t.Setenv("INSPECT_BACKUP_ROOT", backupRoot)
		jsonPath := filepath.Join(backupRoot, "settings_backup_ok.json")
		_ = os.WriteFile(jsonPath, []byte(`{"settings":{"a":1}}`), 0o600)

		mock.ExpectQuery(`SELECT \* FROM "system_backups" WHERE id = \$1`).
			WithArgs(2, sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id", "backup_name", "backup_type", "file_path", "status"}).
				AddRow(2, "settings_backup_ok", "manual", jsonPath, "completed"))

		e := newBackupHandlerEcho(svc, []string{"system:config"})
		rec := doBackupHTTP(e, http.MethodPost, "/api/v1/settings/backup/2/validate", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"issues":[]`) {
			t.Fatalf("expected non-null empty issues array, got %s", rec.Body.String())
		}
	})
}
