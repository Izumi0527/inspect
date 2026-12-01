package settings_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	_ "unsafe"

	"github.com/DATA-DOG/go-sqlmock"
	"go.uber.org/zap"
	"gorm.io/datatypes"

	"github.com/your-org/inspect-system/backend-go/internal/config"
	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/secrets"
	"github.com/your-org/inspect-system/backend-go/internal/settings"
)

//go:linkname exportDevicesSnapshot github.com/your-org/inspect-system/backend-go/internal/settings.(*Service).exportDevicesSnapshot
func exportDevicesSnapshot(s *settings.Service, ctx context.Context) (*settings.DevicesBackupSnapshot, error)

//go:linkname restoreDevicesSnapshot github.com/your-org/inspect-system/backend-go/internal/settings.(*Service).restoreDevicesSnapshot
func restoreDevicesSnapshot(s *settings.Service, ctx context.Context, snap *settings.DevicesBackupSnapshot) (int, int, int, int, map[string]int, error)

//go:linkname writeBackupArchive github.com/your-org/inspect-system/backend-go/internal/settings.writeBackupArchive
func writeBackupArchive(archivePath string, payload map[string]interface{}, deviceConfigsRoot string, includeFiles bool) (int, error)

//go:linkname inspectAndReadBackupFile github.com/your-org/inspect-system/backend-go/internal/settings.inspectAndReadBackupFile
func inspectAndReadBackupFile(backupFilePath string) (map[string]interface{}, *settings.BackupArchiveManifest, bool, []string, error)

//go:linkname extractDeviceConfigsFromArchive github.com/your-org/inspect-system/backend-go/internal/settings.extractDeviceConfigsFromArchive
func extractDeviceConfigsFromArchive(archivePath string, targetDeviceConfigsRoot string, ipToNewID map[string]int) (int, error)

func mustCipher(t *testing.T, key string) *secrets.Cipher {
	t.Helper()
	c, err := secrets.NewCipher(key)
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	return c
}

func readTarEntryBytes(t *testing.T, archivePath, targetName string) []byte {
	t.Helper()
	f, err := os.Open(archivePath)
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar.Next: %v", err)
		}
		if hdr.Name == targetName {
			data, err := io.ReadAll(tr)
			if err != nil {
				t.Fatalf("read %s: %v", targetName, err)
			}
			return data
		}
	}
	t.Fatalf("entry %q not found in %s", targetName, archivePath)
	return nil
}

func listTarEntryNames(t *testing.T, archivePath string) []string {
	t.Helper()
	f, err := os.Open(archivePath)
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip: %v", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var names []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar.Next: %v", err)
		}
		names = append(names, hdr.Name)
	}
	return names
}

func TestExportDevicesSnapshot_EncryptsCredentialsAndOrdersGroupTree(t *testing.T) {
	cipherA := mustCipher(t, "export-cipher-key-A-12345")
	devices.SetCredentialCipher(cipherA)
	t.Cleanup(func() { devices.SetCredentialCipher(nil) })

	db, mock, cleanup := newSettingsGormDBWithSQLMock(t)
	defer cleanup()
	svc := settings.NewService(db, nil, config.Config{AppVersion: "1.0.0"}, zap.NewNop())

	now := time.Now().UTC()
	encSSH, _ := cipherA.Encrypt("ssh-secret-pw")
	encSNMP, _ := cipherA.Encrypt("snmp-secret-comm")
	encV3Auth, _ := cipherA.Encrypt("v3-auth-secret")
	tagsBytes, _ := json.Marshal(map[string]interface{}{
		"snmp_config": map[string]interface{}{
			"v3_config": map[string]interface{}{
				"username":      "ops",
				"auth_password": encV3Auth,
			},
		},
	})

	// Return groups out-of-order (leaf first, root last) to verify topological parent->child ordering.
	mock.ExpectQuery(`SELECT \* FROM "device_groups"`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "description", "parent_id", "device_count", "is_active", "created_at", "updated_at"}).
			AddRow(3, "Access", "leaf", 2, 1, true, now, now).
			AddRow(2, "Distribution", "mid", 1, 0, true, now, now).
			AddRow(1, "Core", "root", nil, 0, true, now, now))

	mock.ExpectQuery(`SELECT \* FROM "devices"`).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "name", "ip_address", "device_type", "topology_role", "vendor", "group_id",
			"status", "is_active", "is_monitored", "snmp_community", "ssh_password", "tags",
		}).AddRow(
			42, "Core-SW-1", "10.0.0.1", "switch", "core", "huawei", 3,
			"online", true, true, encSNMP, encSSH, string(tagsBytes),
		))

	snap, err := exportDevicesSnapshot(svc, context.Background())
	if err != nil {
		t.Fatalf("exportDevicesSnapshot: %v", err)
	}
	if len(snap.Groups) != 3 {
		t.Fatalf("groups len = %d, want 3", len(snap.Groups))
	}
	if snap.Groups[0].Name != "Core" || snap.Groups[1].Name != "Distribution" || snap.Groups[2].Name != "Access" {
		t.Fatalf("unexpected group order: %+v", snap.Groups)
	}
	if snap.Groups[2].ParentName == nil || *snap.Groups[2].ParentName != "Distribution" {
		t.Fatalf("Access ParentName = %v, want Distribution", snap.Groups[2].ParentName)
	}
	if len(snap.Devices) != 1 || snap.Devices[0].GroupName == nil || *snap.Devices[0].GroupName != "Access" {
		t.Fatalf("unexpected device group mapping: %+v", snap.Devices)
	}

	// Write into archive and assert payload.json contains NO plaintext secrets.
	tmpDir := t.TempDir()
	archivePath := filepath.Join(tmpDir, "settings_backup_test.tar.gz")
	payload := map[string]interface{}{
		"settings":         map[string]interface{}{"system.timezone": map[string]interface{}{"value": "Asia/Shanghai"}},
		"devices_snapshot": snap,
	}
	if _, err := writeBackupArchive(archivePath, payload, "", false); err != nil {
		t.Fatalf("writeBackupArchive: %v", err)
	}

	rawPayload := string(readTarEntryBytes(t, archivePath, "payload.json"))
	for _, secret := range []string{"ssh-secret-pw", "snmp-secret-comm", "v3-auth-secret"} {
		if strings.Contains(rawPayload, secret) {
			t.Fatalf("payload.json leaked plaintext %q", secret)
		}
	}
	if !strings.Contains(rawPayload, "enc:v1:") {
		t.Fatalf("payload.json missing enc:v1: ciphertext")
	}
}

func TestRestoreDevicesSnapshot_ThreeLevelTreeAndCrossKeyPreservation(t *testing.T) {
	cipherA := mustCipher(t, "restore-cipher-key-A-11111")
	cipherB := mustCipher(t, "restore-cipher-key-B-22222")

	devices.SetCredentialCipher(cipherA)
	t.Cleanup(func() { devices.SetCredentialCipher(nil) })

	sshCipherA, _ := cipherA.Encrypt("alpha-ssh")
	dev := devices.Device{
		Name:         "Agg-SW",
		IPAddress:    "10.1.1.10",
		DeviceType:   "switch",
		TopologyRole: "aggregation",
		Vendor:       "cisco",
		Status:       "online",
		IsActive:     true,
		IsMonitored:  true,
		SshPassword:  &sshCipherA,
		Tags:         datatypes.JSON([]byte(`{"region":"east"}`)),
	}
	midName := "Mid"
	rootName := "Root"
	snap := &settings.DevicesBackupSnapshot{
		Groups: []settings.DeviceGroupBackupItem{
			{Name: "Root"},
			{Name: "Mid", ParentName: &rootName},
			{Name: "Leaf", ParentName: &midName},
		},
		Devices: []settings.DeviceBackupItem{
			{GroupName: strPtrCopy("Leaf"), Device: dev},
		},
	}

	// Switch to keyB for restore onto existing device with preserved credentials
	devices.SetCredentialCipher(cipherB)
	existingSSH, _ := cipherB.Encrypt("keep-existing-ssh")

	db, mock, cleanup := newSettingsGormDBWithSQLMock(t)
	defer cleanup()
	svc := settings.NewService(db, nil, config.Config{}, zap.NewNop())

	mock.ExpectBegin()
	// Preload existing device_groups (empty)
	mock.ExpectQuery(`SELECT \* FROM "device_groups"`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "description", "parent_id", "is_active"}))
	// Create 3 groups -> IDs 101, 102, 103
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO "device_groups"`)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(101))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO "device_groups"`)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(102))
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO "device_groups"`)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(103))

	// Existing device lookup by IP -> found ID 505 with keyB password
	mock.ExpectQuery(`SELECT \* FROM "devices" WHERE ip_address = \$1`).
		WithArgs("10.1.1.10", sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "ip_address", "ssh_password", "tags"}).
			AddRow(505, "Old-Name", "10.1.1.10", existingSSH, `{}`))

	// Save existing device
	mock.ExpectExec(`UPDATE "devices" SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	created, updated, groups, credSkipped, ipToNewID, err := restoreDevicesSnapshot(svc, context.Background(), snap)
	if err != nil {
		t.Fatalf("restoreDevicesSnapshot: %v", err)
	}
	if created != 0 || updated != 1 || groups != 3 || credSkipped != 1 {
		t.Fatalf("counts = (created:%d updated:%d groups:%d skipped:%d), want (0,1,3,1)", created, updated, groups, credSkipped)
	}
	if ipToNewID["10.1.1.10"] != 505 {
		t.Fatalf("ipToNewID[10.1.1.10] = %d, want 505", ipToNewID["10.1.1.10"])
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock expectations: %v", err)
	}
}

func TestArchive_NoRecursiveNestingAndUpdatesManifestOnExtract(t *testing.T) {
	backupDir := t.TempDir()
	configsRoot := filepath.Join(backupDir, "device_configs")
	batchDir := filepath.Join(configsRoot, "20261201_010000")
	if err := os.MkdirAll(batchDir, 0o750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	cfgContent := "sysname Core-SW-01\ninterface GigabitEthernet0/0/1\n"
	if err := os.WriteFile(filepath.Join(batchDir, "1_10_0_0_1.cfg"), []byte(cfgContent), 0o600); err != nil {
		t.Fatalf("write cfg: %v", err)
	}
	manifestJSON := `{
		"generated_at": "2026-12-01T01:00:00Z",
		"total_devices": 2,
		"items": [
			{"device_id": 1, "ip_address": "10.0.0.1", "status": "success", "file_path": "1_10_0_0_1.cfg"},
			{"device_id": 2, "ip_address": "10.0.0.2", "status": "failed"}
		]
	}`
	if err := os.WriteFile(filepath.Join(batchDir, "manifest.json"), []byte(manifestJSON), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	payload := map[string]interface{}{
		"settings": map[string]interface{}{"system.timezone": map[string]interface{}{"value": "UTC"}},
	}

	archive1 := filepath.Join(backupDir, "settings_backup_20261201_010001.tar.gz")
	count1, err := writeBackupArchive(archive1, payload, configsRoot, true)
	if err != nil {
		t.Fatalf("writeBackupArchive #1: %v", err)
	}
	if count1 != 2 {
		t.Fatalf("count1 = %d, want 2", count1)
	}

	// Second archive in the same backupDir must NOT nest archive1!
	archive2 := filepath.Join(backupDir, "settings_backup_20261201_010002.tar.gz")
	count2, err := writeBackupArchive(archive2, payload, configsRoot, true)
	if err != nil {
		t.Fatalf("writeBackupArchive #2: %v", err)
	}
	if count2 != count1 {
		t.Fatalf("count2 = %d != count1 = %d", count2, count1)
	}
	for _, entry := range listTarEntryNames(t, archive2) {
		if strings.Contains(entry, "settings_backup_") {
			t.Fatalf("archive2 nested backup file %q", entry)
		}
	}

	// Inspect archive
	_, manifest, isArchive, issues, err := inspectAndReadBackupFile(archive2)
	if err != nil || !isArchive || len(issues) > 0 || manifest == nil || manifest.ConfigFileCount != 2 {
		t.Fatalf("inspectAndReadBackupFile unexpected: isArchive=%v manifest=%+v issues=%v err=%v", isArchive, manifest, issues, err)
	}

	// Extract to clean target dir with updated device ID map
	restoreRoot := filepath.Join(t.TempDir(), "device_configs")
	restoredCount, err := extractDeviceConfigsFromArchive(archive2, restoreRoot, map[string]int{"10.0.0.1": 888})
	if err != nil {
		t.Fatalf("extractDeviceConfigsFromArchive: %v", err)
	}
	if restoredCount != 2 {
		t.Fatalf("restoredCount = %d, want 2", restoredCount)
	}

	gotCfg, err := os.ReadFile(filepath.Join(restoreRoot, "20261201_010000", "1_10_0_0_1.cfg"))
	if err != nil || string(gotCfg) != cfgContent {
		t.Fatalf("restored cfg mismatch: %q, err=%v", string(gotCfg), err)
	}

	gotManifestRaw, err := os.ReadFile(filepath.Join(restoreRoot, "20261201_010000", "manifest.json"))
	if err != nil {
		t.Fatalf("read restored manifest: %v", err)
	}
	var parsed struct {
		Items []struct {
			DeviceID  int    `json:"device_id"`
			IPAddress string `json:"ip_address"`
		} `json:"items"`
	}
	if err := json.Unmarshal(gotManifestRaw, &parsed); err != nil {
		t.Fatalf("unmarshal restored manifest: %v", err)
	}
	if parsed.Items[0].DeviceID != 888 || parsed.Items[1].DeviceID != 2 {
		t.Fatalf("manifest device_ids = %+v, want [888, 2]", parsed.Items)
	}
}

func TestArchive_RejectsMaliciousTarEntries(t *testing.T) {
	cases := []struct {
		name     string
		entry    string
		typeflag byte
	}{
		{name: "path traversal", entry: "../../evil.txt", typeflag: tar.TypeReg},
		{name: "absolute path", entry: "/abs/path.txt", typeflag: tar.TypeReg},
		{name: "backslash path", entry: `device_configs\evil.cfg`, typeflag: tar.TypeReg},
		{name: "symlink", entry: "device_configs/20261201/link.cfg", typeflag: tar.TypeSymlink},
		{name: "disallowed prefix", entry: "other_dir/secret.txt", typeflag: tar.TypeReg},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			archivePath := filepath.Join(t.TempDir(), "malicious.tar.gz")
			writeCustomTarGz(t, archivePath, func(tw *tar.Writer) {
				addTarFile(t, tw, "manifest.json", []byte(`{"format_version":"1.0","include_settings":true}`))
				addTarFile(t, tw, "payload.json", []byte(`{"settings":{}}`))

				body := []byte("pwned")
				hdr := &tar.Header{
					Name:     tc.entry,
					Mode:     0o600,
					Size:     int64(len(body)),
					Typeflag: tc.typeflag,
				}
				if tc.typeflag == tar.TypeSymlink {
					hdr.Size = 0
					hdr.Linkname = "/etc/passwd"
				}
				if err := tw.WriteHeader(hdr); err != nil {
					t.Fatalf("WriteHeader: %v", err)
				}
				if tc.typeflag == tar.TypeReg {
					if _, err := tw.Write(body); err != nil {
						t.Fatalf("Write: %v", err)
					}
				}
			})

			_, _, _, issues, err := inspectAndReadBackupFile(archivePath)
			if err == nil && len(issues) == 0 {
				t.Fatalf("expected inspectAndReadBackupFile to reject %s", tc.name)
			}

			extractRoot := filepath.Join(t.TempDir(), "device_configs")
			if _, err := extractDeviceConfigsFromArchive(archivePath, extractRoot, nil); err == nil {
				t.Fatalf("expected extractDeviceConfigsFromArchive to reject %s", tc.name)
			}
		})
	}
}

func writeCustomTarGz(t *testing.T, path string, fn func(*tar.Writer)) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	fn(tw)
	if err := tw.Close(); err != nil {
		t.Fatalf("tw.Close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gz.Close: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

func addTarFile(t *testing.T, tw *tar.Writer, name string, data []byte) {
	t.Helper()
	hdr := &tar.Header{
		Name:     name,
		Mode:     0o600,
		Size:     int64(len(data)),
		Typeflag: tar.TypeReg,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("WriteHeader(%s): %v", name, err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatalf("Write(%s): %v", name, err)
	}
}

func strPtrCopy(v string) *string {
	return &v
}
