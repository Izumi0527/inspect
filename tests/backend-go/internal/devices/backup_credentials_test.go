package devices_test

import (
	"encoding/json"
	"strings"
	"testing"

	"gorm.io/datatypes"

	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/secrets"
)

func mustTestCipher(t *testing.T, key string) *secrets.Cipher {
	t.Helper()
	cipher, err := secrets.NewCipher(key)
	if err != nil {
		t.Fatalf("NewCipher(%q): %v", key, err)
	}
	return cipher
}

func credStrPtr(v string) *string {
	return &v
}

func buildPlaintextDeviceFixture() devices.Device {
	tagsRaw := `{
		"business_tag": "core-ring",
		"cli_config": {
			"ssh_config": {
				"port": 2222,
				"use_key_auth": true,
				"password": "tag-ssh-password",
				"private_key": "tag-ssh-private-key",
				"key_passphrase": "tag-ssh-passphrase"
			},
			"telnet_config": {
				"port": 23,
				"password": "tag-telnet-password",
				"enable_password": "tag-telnet-enable"
			}
		},
		"snmp_config": {
			"v2c_config": {
				"community": "tag-ro-community",
				"write_community": "tag-rw-community"
			},
			"v3_config": {
				"username": "snmpv3-user",
				"auth_password": "tag-v3-auth-password",
				"priv_password": "tag-v3-priv-password"
			}
		}
	}`
	return devices.Device{
		Name:           "Core-SW-01",
		IPAddress:      "10.0.0.1",
		DeviceType:     "switch",
		Vendor:         "huawei",
		SshPassword:    credStrPtr("top-ssh-secret"),
		TelnetPassword: credStrPtr("top-telnet-secret"),
		EnablePassword: credStrPtr("top-enable-secret"),
		SnmpCommunity:  credStrPtr("top-snmp-secret"),
		Tags:           datatypes.JSON([]byte(tagsRaw)),
	}
}

func assertTagCredentialValue(t *testing.T, root map[string]interface{}, path []string, want string, wantPrefix bool) {
	t.Helper()
	node := root
	for i := 0; i < len(path)-1; i++ {
		next, ok := node[path[i]].(map[string]interface{})
		if !ok {
			t.Fatalf("missing path segment %q in %v", path[i], path)
		}
		node = next
	}
	key := path[len(path)-1]
	got, _ := node[key].(string)
	if wantPrefix {
		if !secrets.IsEncrypted(got) {
			t.Fatalf("path %v = %q, expected enc:v1: prefix", path, got)
		}
		return
	}
	if got != want {
		t.Fatalf("path %v = %q, want %q", path, got, want)
	}
}

func TestEncryptDeviceForBackup_EncryptsAllTopAndTagCredentials(t *testing.T) {
	cipherA := mustTestCipher(t, "master-key-alpha-123456")
	devices.SetCredentialCipher(cipherA)
	t.Cleanup(func() { devices.SetCredentialCipher(nil) })

	src := buildPlaintextDeviceFixture()
	encrypted, err := devices.EncryptDeviceForBackup(src)
	if err != nil {
		t.Fatalf("EncryptDeviceForBackup() error = %v", err)
	}

	// Ensure source was not mutated
	if *src.SshPassword != "top-ssh-secret" {
		t.Fatalf("source SshPassword mutated to %q", *src.SshPassword)
	}

	// Check top-level credentials
	for name, ptr := range map[string]*string{
		"SshPassword":    encrypted.SshPassword,
		"TelnetPassword": encrypted.TelnetPassword,
		"EnablePassword": encrypted.EnablePassword,
		"SnmpCommunity":  encrypted.SnmpCommunity,
	} {
		if ptr == nil || !secrets.IsEncrypted(*ptr) {
			t.Fatalf("%s must be encrypted with enc:v1:, got %v", name, ptr)
		}
	}

	// Check serialized JSON contains no plaintext secrets
	rawBytes, err := json.Marshal(encrypted)
	if err != nil {
		t.Fatalf("json.Marshal(encrypted): %v", err)
	}
	rawText := string(rawBytes)
	plainSecrets := []string{
		"top-ssh-secret", "top-telnet-secret", "top-enable-secret", "top-snmp-secret",
		"tag-ssh-password", "tag-ssh-private-key", "tag-ssh-passphrase",
		"tag-telnet-password", "tag-telnet-enable",
		"tag-ro-community", "tag-rw-community",
		"tag-v3-auth-password", "tag-v3-priv-password",
	}
	for _, secret := range plainSecrets {
		if strings.Contains(rawText, secret) {
			t.Fatalf("encrypted backup JSON leaked plaintext %q", secret)
		}
	}

	var root map[string]interface{}
	if err := json.Unmarshal(encrypted.Tags, &root); err != nil {
		t.Fatalf("unmarshal encrypted.Tags: %v", err)
	}
	if root["business_tag"] != "core-ring" {
		t.Fatalf("non-credential tag lost: %v", root["business_tag"])
	}
	assertTagCredentialValue(t, root, []string{"cli_config", "ssh_config", "password"}, "", true)
	assertTagCredentialValue(t, root, []string{"snmp_config", "v3_config", "priv_password"}, "", true)
}

func TestPrepareDeviceCredentialsForRestore_SameKeyDecryptsToPlaintext(t *testing.T) {
	cipherA := mustTestCipher(t, "master-key-alpha-123456")
	devices.SetCredentialCipher(cipherA)
	t.Cleanup(func() { devices.SetCredentialCipher(nil) })

	encrypted, err := devices.EncryptDeviceForBackup(buildPlaintextDeviceFixture())
	if err != nil {
		t.Fatalf("EncryptDeviceForBackup: %v", err)
	}

	skipped, err := devices.PrepareDeviceCredentialsForRestore(&encrypted, nil)
	if err != nil {
		t.Fatalf("PrepareDeviceCredentialsForRestore: %v", err)
	}
	if skipped {
		t.Fatalf("expected credSkipped=false when using same key")
	}
	if encrypted.SshPassword == nil || *encrypted.SshPassword != "top-ssh-secret" {
		t.Fatalf("SshPassword = %v, want top-ssh-secret", encrypted.SshPassword)
	}
	if encrypted.SnmpCommunity == nil || *encrypted.SnmpCommunity != "top-snmp-secret" {
		t.Fatalf("SnmpCommunity = %v, want top-snmp-secret", encrypted.SnmpCommunity)
	}

	var root map[string]interface{}
	if err := json.Unmarshal(encrypted.Tags, &root); err != nil {
		t.Fatalf("unmarshal tags: %v", err)
	}
	assertTagCredentialValue(t, root, []string{"cli_config", "ssh_config", "password"}, "tag-ssh-password", false)
	assertTagCredentialValue(t, root, []string{"cli_config", "ssh_config", "private_key"}, "tag-ssh-private-key", false)
	assertTagCredentialValue(t, root, []string{"snmp_config", "v3_config", "auth_password"}, "tag-v3-auth-password", false)
	assertTagCredentialValue(t, root, []string{"snmp_config", "v3_config", "priv_password"}, "tag-v3-priv-password", false)
}

func TestPrepareDeviceCredentialsForRestore_DifferentKeyPreservesExistingOrClearsNew(t *testing.T) {
	cipherA := mustTestCipher(t, "master-key-alpha-123456")
	devices.SetCredentialCipher(cipherA)
	encrypted, err := devices.EncryptDeviceForBackup(buildPlaintextDeviceFixture())
	if err != nil {
		t.Fatalf("EncryptDeviceForBackup: %v", err)
	}

	cipherB := mustTestCipher(t, "master-key-beta-654321")
	devices.SetCredentialCipher(cipherB)
	t.Cleanup(func() { devices.SetCredentialCipher(nil) })

	t.Run("existing device retains its valid credentials", func(t *testing.T) {
		incoming := encrypted
		incoming.Name = "Core-SW-01-Renamed"
		existing := devices.Device{
			Name:           "Core-SW-01",
			IPAddress:      "10.0.0.1",
			SshPassword:    credStrPtr("existing-ssh-pass"),
			TelnetPassword: credStrPtr("existing-telnet-pass"),
			EnablePassword: credStrPtr("existing-enable-pass"),
			SnmpCommunity:  credStrPtr("existing-snmp-comm"),
			Tags: datatypes.JSON([]byte(`{
				"cli_config": {
					"ssh_config": {"password": "existing-tag-ssh", "private_key": "existing-key", "key_passphrase": "existing-kp"},
					"telnet_config": {"password": "existing-tag-telnet", "enable_password": "existing-tag-enable"}
				},
				"snmp_config": {
					"v2c_config": {"community": "existing-v2c", "write_community": "existing-v2c-rw"},
					"v3_config": {"auth_password": "existing-v3-auth", "priv_password": "existing-v3-priv"}
				}
			}`)),
		}

		skipped, err := devices.PrepareDeviceCredentialsForRestore(&incoming, &existing)
		if err != nil {
			t.Fatalf("PrepareDeviceCredentialsForRestore error: %v", err)
		}
		if !skipped {
			t.Fatalf("expected credSkipped=true on key mismatch")
		}
		if incoming.Name != "Core-SW-01-Renamed" {
			t.Fatalf("non-credential field Name = %q, want Core-SW-01-Renamed", incoming.Name)
		}
		if incoming.SshPassword == nil || *incoming.SshPassword != "existing-ssh-pass" {
			t.Fatalf("SshPassword = %v, want existing-ssh-pass", incoming.SshPassword)
		}
		if incoming.SnmpCommunity == nil || *incoming.SnmpCommunity != "existing-snmp-comm" {
			t.Fatalf("SnmpCommunity = %v, want existing-snmp-comm", incoming.SnmpCommunity)
		}

		var root map[string]interface{}
		if err := json.Unmarshal(incoming.Tags, &root); err != nil {
			t.Fatalf("unmarshal tags: %v", err)
		}
		if root["business_tag"] != "core-ring" {
			t.Fatalf("non-credential tag business_tag = %v, want core-ring", root["business_tag"])
		}
		assertTagCredentialValue(t, root, []string{"cli_config", "ssh_config", "password"}, "existing-tag-ssh", false)
		assertTagCredentialValue(t, root, []string{"snmp_config", "v3_config", "priv_password"}, "existing-v3-priv", false)
	})

	t.Run("new device clears undecryptable credentials while preserving non-credential tags", func(t *testing.T) {
		incoming := encrypted
		skipped, err := devices.PrepareDeviceCredentialsForRestore(&incoming, nil)
		if err != nil {
			t.Fatalf("PrepareDeviceCredentialsForRestore error: %v", err)
		}
		if !skipped {
			t.Fatalf("expected credSkipped=true on key mismatch")
		}
		if incoming.SshPassword != nil || incoming.TelnetPassword != nil || incoming.EnablePassword != nil || incoming.SnmpCommunity != nil {
			t.Fatalf("expected top-level credentials to be cleared to nil")
		}

		var root map[string]interface{}
		if err := json.Unmarshal(incoming.Tags, &root); err != nil {
			t.Fatalf("unmarshal tags: %v", err)
		}
		if root["business_tag"] != "core-ring" {
			t.Fatalf("non-credential tag business_tag = %v, want core-ring", root["business_tag"])
		}
		if strings.Contains(string(incoming.Tags), "enc:v1:") {
			t.Fatalf("undecryptable ciphertext remained in tags: %s", string(incoming.Tags))
		}
		assertTagCredentialValue(t, root, []string{"cli_config", "ssh_config", "password"}, "", false)
		assertTagCredentialValue(t, root, []string{"snmp_config", "v3_config", "auth_password"}, "", false)
	})
}
