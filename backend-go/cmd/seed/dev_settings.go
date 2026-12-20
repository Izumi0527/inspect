package main

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/your-org/inspect-system/backend-go/internal/settings"
)

const (
	devPasswordExpireSettingKey   = "security.password.password_expire_days"
	devPasswordExpireSettingValue = "0"
	defaultPasswordExpireValue    = "90"
)

// resolveForcePasswordChange 决定初始化管理员时是否启用首登强制改密。
// 若命令行显式传入 --force-password-change，则以显式值为最高优先级；
// 否则按环境区分：生产（DEBUG=false）默认 true，开发环境（DEBUG=true）默认 false。
func resolveForcePasswordChange(flagValue bool, flagExplicit bool, debug bool) bool {
	if flagExplicit {
		return flagValue
	}
	return !debug
}

func shouldSeedDevPasswordExpiry(debug bool) bool {
	return debug
}

func buildDevPasswordExpirySetting(now time.Time) settings.SystemSetting {
	value := devPasswordExpireSettingValue
	defaultValue := defaultPasswordExpireValue
	description := "开发环境默认关闭密码过期（0 表示永不过期），可在安全设置中手动调整"
	return settings.SystemSetting{
		Key:          devPasswordExpireSettingKey,
		Value:        &value,
		Category:     "security",
		Level:        "system",
		Description:  &description,
		DataType:     "integer",
		DefaultValue: &defaultValue,
		CreatedAt:    &now,
		UpdatedAt:    &now,
	}
}

// ensureDevSecuritySettings 仅在 DEBUG=true 的开发环境下幂等写入密码永不过期默认值。
// 生产环境（DEBUG=false）绝不触碰 system_settings，且已存在配置项不会被覆盖。
func ensureDevSecuritySettings(ctx context.Context, dbConn *gorm.DB, debug bool) (bool, error) {
	if !shouldSeedDevPasswordExpiry(debug) {
		return false, nil
	}
	if dbConn == nil {
		return false, fmt.Errorf("database connection is nil")
	}

	row := buildDevPasswordExpirySetting(time.Now().UTC())
	tx := dbConn.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "key"}},
			DoNothing: true,
		}).
		Create(&row)
	if tx.Error != nil {
		return false, tx.Error
	}
	return tx.RowsAffected > 0, nil
}
