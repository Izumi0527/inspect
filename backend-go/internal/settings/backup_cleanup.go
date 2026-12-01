package settings

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
)

// PurgeExpiredBackups 删除满足 auto_delete = true 且 expires_at < now 的已完成/失败备份记录及磁盘文件。
// 磁盘删除强制经过 ResolveBackupPath 校验，防止越界删除。
func (s *Service) PurgeExpiredBackups(ctx context.Context) (deletedCount int, freedBytes int64, err error) {
	if !s.isReady() {
		return 0, 0, fmt.Errorf("database not initialized")
	}

	now := time.Now().UTC()
	var expired []SystemBackup
	if err := s.db.WithContext(ctx).
		Where("auto_delete = ? AND expires_at IS NOT NULL AND expires_at < ? AND status IN ?",
			true, now, []string{"completed", "failed", "cancelled"}).
		Find(&expired).Error; err != nil {
		return 0, 0, err
	}

	for _, rec := range expired {
		freed, removeErr := removeExpiredBackupFile(rec)
		if removeErr != nil {
			return deletedCount, freedBytes, removeErr
		}
		if err := s.db.WithContext(ctx).Where("id = ?", rec.ID).Delete(&SystemBackup{}).Error; err != nil {
			return deletedCount, freedBytes, err
		}
		deletedCount++
		freedBytes += freed
	}

	return deletedCount, freedBytes, nil
}

func removeExpiredBackupFile(rec SystemBackup) (int64, error) {
	if rec.FilePath == nil || strings.TrimSpace(*rec.FilePath) == "" {
		return 0, nil
	}
	safePath, err := ResolveBackupPath(*rec.FilePath)
	if err != nil {
		return 0, nil
	}
	info, statErr := os.Stat(safePath)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			return 0, nil
		}
		return 0, statErr
	}
	size := info.Size()
	if err := os.Remove(safePath); err != nil && !os.IsNotExist(err) {
		return 0, err
	}
	return size, nil
}
