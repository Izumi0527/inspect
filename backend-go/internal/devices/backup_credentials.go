package devices

import (
	"encoding/json"
	"fmt"

	"gorm.io/datatypes"

	"github.com/your-org/inspect-system/backend-go/internal/secrets"
)

// EncryptDeviceForBackup 返回凭据（顶层 4 列 + Tags 内 9 路径）均已加密为 enc:v1:... 的副本。
// 当 credentialCipher == nil 时原样返回深拷贝后的设备对象，避免明文之外的状态被共享篡改。
func EncryptDeviceForBackup(src Device) (Device, error) {
	dst := cloneDeviceCredentialsCopy(src)
	if credentialCipher == nil {
		return dst, nil
	}

	for _, field := range dst.deviceCredentialFields() {
		if *field == nil {
			continue
		}
		enc, err := credentialCipher.Encrypt(**field)
		if err != nil {
			return Device{}, err
		}
		*field = &enc
	}

	encTags, err := transformTagsCredentials(dst.Tags, credentialCipher.Encrypt)
	if err != nil {
		return Device{}, err
	}
	dst.Tags = encTags
	return dst, nil
}

// PrepareDeviceCredentialsForRestore 校验并解密待恢复设备的凭据为明文（供后续 BeforeSave 重加密）。
// 跨实例密钥不同导致某些字段无法解密时，不返回致命错误：置 credSkipped = true，
// 若 existing != nil 则保留 existing 对应凭据（顶层列与 Tags 路径），否则置空该不可解密凭据。
func PrepareDeviceCredentialsForRestore(incoming *Device, existing *Device) (credSkipped bool, err error) {
	if incoming == nil {
		return false, fmt.Errorf("incoming device is nil")
	}

	if restoreTopLevelCredentials(incoming, existing) {
		credSkipped = true
	}

	tagsSkipped, err := restoreTagsCredentials(incoming, existing)
	if err != nil {
		return credSkipped, err
	}
	if tagsSkipped {
		credSkipped = true
	}
	return credSkipped, nil
}

func cloneDeviceCredentialsCopy(src Device) Device {
	dst := src
	for _, field := range dst.deviceCredentialFields() {
		if *field != nil {
			copied := **field
			*field = &copied
		}
	}
	if len(src.Tags) > 0 {
		dst.Tags = append(datatypes.JSON(nil), src.Tags...)
	}
	return dst
}

func decryptCredentialForRestore(val string) (string, error) {
	if val == "" {
		return "", nil
	}
	if credentialCipher == nil {
		if secrets.IsEncrypted(val) {
			return "", fmt.Errorf("credential cipher not configured")
		}
		return val, nil
	}
	return credentialCipher.Decrypt(val)
}

func restoreTopLevelCredentials(incoming *Device, existing *Device) bool {
	inFields := incoming.deviceCredentialFields()
	var exFields []**string
	if existing != nil {
		exFields = existing.deviceCredentialFields()
	}

	skipped := false
	for idx, inField := range inFields {
		if *inField == nil || **inField == "" {
			continue
		}
		dec, err := decryptCredentialForRestore(**inField)
		if err == nil {
			*inField = &dec
			continue
		}
		skipped = true
		if exFields != nil && *exFields[idx] != nil {
			copied := **exFields[idx]
			*inField = &copied
		} else {
			*inField = nil
		}
	}
	return skipped
}

func restoreTagsCredentials(incoming *Device, existing *Device) (bool, error) {
	if len(incoming.Tags) == 0 {
		return false, nil
	}

	var inRoot map[string]interface{}
	if err := json.Unmarshal(incoming.Tags, &inRoot); err != nil {
		// 非对象 JSON 原样保留，避免阻断其余非凭据属性入库。
		return false, nil
	}

	var exRoot map[string]interface{}
	if existing != nil && len(existing.Tags) > 0 {
		_ = json.Unmarshal(existing.Tags, &exRoot)
	}

	skipped := false
	changed := false
	for _, path := range tagsCredentialPaths {
		if applyRestoreTagPath(inRoot, exRoot, path, existing != nil, &changed) {
			skipped = true
		}
	}

	if !changed {
		return skipped, nil
	}
	encoded, err := json.Marshal(inRoot)
	if err != nil {
		return skipped, err
	}
	incoming.Tags = datatypes.JSON(encoded)
	return skipped, nil
}

func applyRestoreTagPath(
	inRoot map[string]interface{},
	exRoot map[string]interface{},
	path []string,
	hasExisting bool,
	changed *bool,
) bool {
	inNode := navigateTagPath(inRoot, path)
	if inNode == nil {
		return false
	}
	key := path[len(path)-1]
	val, ok := inNode[key].(string)
	if !ok || val == "" {
		return false
	}

	dec, err := decryptCredentialForRestore(val)
	if err == nil {
		if dec != val {
			inNode[key] = dec
			*changed = true
		}
		return false
	}

	*changed = true
	if hasExisting && exRoot != nil {
		if exNode := navigateTagPath(exRoot, path); exNode != nil {
			if exVal, ok := exNode[key].(string); ok && exVal != "" {
				inNode[key] = exVal
				return true
			}
		}
	}
	inNode[key] = ""
	return true
}
