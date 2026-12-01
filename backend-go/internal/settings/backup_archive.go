package settings

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxArchiveSingleFileBytes int64 = 32 << 20
	maxArchiveTotalBytes      int64 = 1 << 30
	maxArchiveEntries               = 50000
	archiveFormatVersion            = "1.0"
	archiveManifestFile             = "manifest.json"
	archivePayloadFile              = "payload.json"
	archiveDeviceConfigsDir         = "device_configs"
)

type archiveSourceFile struct {
	tarName string
	srcPath string
	size    int64
	modTime time.Time
}

func writeBackupArchive(archivePath string, payload map[string]interface{}, deviceConfigsRoot string, includeFiles bool) (int, error) {
	payloadBytes, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return 0, err
	}
	if int64(len(payloadBytes)) > maxArchiveSingleFileBytes {
		return 0, fmt.Errorf("备份 payload 大小超过单文件安全限制")
	}
	configFiles, totalBytes, err := collectDeviceConfigFiles(deviceConfigsRoot, includeFiles, int64(len(payloadBytes)))
	if err != nil {
		return 0, err
	}
	manifestBytes, err := json.MarshalIndent(buildArchiveManifest(payload, includeFiles, len(configFiles)), "", "  ")
	if err != nil {
		return 0, err
	}
	if totalBytes+int64(len(manifestBytes)) > maxArchiveTotalBytes {
		return 0, fmt.Errorf("归档总大小超过 1GB 安全限制")
	}
	err = writeTempFile0600(archivePath, func(tmp *os.File) error {
		gz := gzip.NewWriter(tmp)
		tw := tar.NewWriter(gz)
		now := time.Now().UTC()
		if err := writeTarStreamEntry(tw, archiveManifestFile, int64(len(manifestBytes)), now, bytes.NewReader(manifestBytes)); err != nil {
			return err
		}
		if err := writeTarStreamEntry(tw, archivePayloadFile, int64(len(payloadBytes)), now, bytes.NewReader(payloadBytes)); err != nil {
			return err
		}
		for _, item := range configFiles {
			if err := writeTarDiskEntry(tw, item); err != nil {
				return err
			}
		}
		if err := tw.Close(); err != nil {
			return err
		}
		return gz.Close()
	})
	return len(configFiles), err
}

func writeTarDiskEntry(tw *tar.Writer, item archiveSourceFile) error {
	file, err := os.Open(item.srcPath)
	if err != nil {
		return err
	}
	defer file.Close()
	return writeTarStreamEntry(tw, item.tarName, item.size, item.modTime, io.LimitReader(file, item.size))
}

func writeTarStreamEntry(tw *tar.Writer, name string, size int64, modTime time.Time, r io.Reader) error {
	hdr := &tar.Header{Name: name, Mode: 0o600, Size: size, ModTime: modTime, Typeflag: tar.TypeReg}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	if written, err := io.Copy(tw, r); err != nil {
		return err
	} else if written != size {
		return fmt.Errorf("归档写入文件 %s 大小不一致", name)
	}
	return nil
}

func collectDeviceConfigFiles(root string, includeFiles bool, initialBytes int64) ([]archiveSourceFile, int64, error) {
	if !includeFiles || strings.TrimSpace(root) == "" {
		return nil, initialBytes, nil
	}
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return nil, initialBytes, nil
	} else if err != nil {
		return nil, initialBytes, err
	}
	var files []archiveSourceFile
	totalBytes, entryCount := initialBytes, 2
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.Type()&os.ModeSymlink != 0 || d.IsDir() || strings.HasPrefix(d.Name(), "settings_backup_") {
			return walkErr
		}
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return err
		}
		entryCount++
		totalBytes += info.Size()
		if info.Size() > maxArchiveSingleFileBytes || entryCount > maxArchiveEntries || totalBytes > maxArchiveTotalBytes {
			return fmt.Errorf("设备配置文件超出归档安全限制")
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		tarName := archiveDeviceConfigsDir + "/" + filepath.ToSlash(rel)
		if err := validateArchiveEntryPath(tarName); err != nil {
			return err
		}
		files = append(files, archiveSourceFile{tarName: tarName, srcPath: path, size: info.Size(), modTime: info.ModTime()})
		return nil
	})
	return files, totalBytes, err
}

func inspectAndReadBackupFile(backupFilePath string) (map[string]interface{}, *BackupArchiveManifest, bool, []string, error) {
	issues := make([]string, 0)
	if !isTarGzBackup(backupFilePath) {
		payload, err := readJSONFile(backupFilePath)
		if err != nil {
			return nil, nil, false, append(issues, "备份文件解析失败"), err
		}
		if _, ok := payload["settings"]; !ok {
			issues = append(issues, "备份数据缺少 settings")
		}
		return payload, nil, false, issues, nil
	}
	var manifest *BackupArchiveManifest
	var payload map[string]interface{}
	err := walkTarGzEntries(backupFilePath, func(name string, data []byte) error {
		if name == archiveManifestFile {
			var m BackupArchiveManifest
			if json.Unmarshal(data, &m) != nil {
				issues = append(issues, "归档 manifest.json 解析失败")
			} else {
				manifest = &m
			}
		} else if name == archivePayloadFile {
			var p map[string]interface{}
			if json.Unmarshal(data, &p) != nil {
				issues = append(issues, "归档 payload.json 解析失败")
			} else {
				payload = p
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, true, append(issues, err.Error()), err
	}
	if manifest == nil {
		issues = append(issues, "归档缺少 manifest.json")
	}
	if payload == nil {
		issues = append(issues, "归档缺少 payload.json")
	} else if _, ok := payload["settings"]; !ok {
		issues = append(issues, "备份数据缺少 settings")
	}
	return payload, manifest, true, issues, nil
}

func extractDeviceConfigsFromArchive(archivePath, targetDeviceConfigsRoot string, ipToNewID map[string]int) (int, error) {
	_, _, isArchive, issues, err := inspectAndReadBackupFile(archivePath)
	if err != nil {
		return 0, err
	}
	if !isArchive {
		return 0, ValidationError{Message: "存量 JSON 备份不包含网络设备配置文件"}
	}
	if len(issues) > 0 {
		return 0, fmt.Errorf("归档校验失败: %s", strings.Join(issues, "；"))
	}
	absTargetRoot, err := filepath.Abs(targetDeviceConfigsRoot)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(absTargetRoot, 0o750); err != nil {
		return 0, err
	}
	restoredFiles := 0
	err = walkTarGzEntries(archivePath, func(name string, data []byte) error {
		if !strings.HasPrefix(name, archiveDeviceConfigsDir+"/") {
			return nil
		}
		relSlash := strings.TrimPrefix(name, archiveDeviceConfigsDir+"/")
		destPath, pathErr := resolveSafeSubPath(absTargetRoot, relSlash)
		if pathErr != nil {
			return pathErr
		}
		if filepath.Base(relSlash) == archiveManifestFile && len(ipToNewID) > 0 {
			data = rewriteDeviceConfigManifestIDs(data, ipToNewID)
		}
		if writeErr := writeTempFile0600(destPath, func(tmp *os.File) error { _, wErr := tmp.Write(data); return wErr }); writeErr != nil {
			return writeErr
		}
		restoredFiles++
		return nil
	})
	return restoredFiles, err
}

func walkTarGzEntries(archivePath string, onEntry func(name string, data []byte) error) error {
	file, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("备份文件打开失败: %w", err)
	}
	defer file.Close()
	gzReader, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("备份压缩包解压失败: %w", err)
	}
	defer gzReader.Close()

	tr := tar.NewReader(gzReader)
	var totalBytes int64
	for entryCount := 1; ; entryCount++ {
		hdr, nextErr := tr.Next()
		if nextErr == io.EOF {
			return nil
		}
		if nextErr != nil {
			return fmt.Errorf("归档读取失败: %w", nextErr)
		}
		if err := validateArchiveHeader(hdr, entryCount, totalBytes); err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxArchiveSingleFileBytes+1))
		if err != nil {
			return err
		}
		totalBytes += int64(len(data))
		if int64(len(data)) > maxArchiveSingleFileBytes || totalBytes > maxArchiveTotalBytes {
			return fmt.Errorf("归档解压内容超出安全大小限制")
		}
		if err := onEntry(hdr.Name, data); err != nil {
			return err
		}
	}
}

func validateArchiveHeader(hdr *tar.Header, entryCount int, totalBytes int64) error {
	if entryCount > maxArchiveEntries {
		return fmt.Errorf("归档条目数超过 %d 安全限制", maxArchiveEntries)
	}
	if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA && hdr.Typeflag != tar.TypeDir {
		return fmt.Errorf("归档包含非法链接或特殊文件: %s", hdr.Name)
	}
	if err := validateArchiveEntryPath(hdr.Name); err != nil {
		return err
	}
	if hdr.Typeflag == tar.TypeDir {
		clean := strings.TrimSuffix(hdr.Name, "/")
		if clean != archiveDeviceConfigsDir && !strings.HasPrefix(clean, archiveDeviceConfigsDir+"/") {
			return fmt.Errorf("归档包含非法目录路径: %s", hdr.Name)
		}
		return nil
	}
	if hdr.Name != archiveManifestFile && hdr.Name != archivePayloadFile && !strings.HasPrefix(hdr.Name, archiveDeviceConfigsDir+"/") {
		return fmt.Errorf("归档包含非允许路径条目: %s", hdr.Name)
	}
	if hdr.Size < 0 || hdr.Size > maxArchiveSingleFileBytes || totalBytes+hdr.Size > maxArchiveTotalBytes {
		return fmt.Errorf("归档条目 %s 大小超出安全限制", hdr.Name)
	}
	return nil
}

func validateArchiveEntryPath(name string) error {
	if name == "" || strings.ContainsRune(name, '\x00') || strings.Contains(name, "\\") || strings.HasPrefix(name, "/") || (len(name) >= 2 && name[1] == ':') {
		return fmt.Errorf("归档路径非法: %s", name)
	}
	for _, seg := range strings.Split(strings.TrimSuffix(name, "/"), "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("归档路径包含非法段: %s", name)
		}
	}
	return nil
}
