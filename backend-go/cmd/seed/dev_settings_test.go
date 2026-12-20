package main

import (
	"context"
	"testing"
	"time"
)

func TestResolveForcePasswordChange(t *testing.T) {
	tests := []struct {
		name         string
		flagValue    bool
		flagExplicit bool
		debug        bool
		want         bool
	}{
		{
			name:         "生产未显式传参保持强制改密",
			flagValue:    true,
			flagExplicit: false,
			debug:        false,
			want:         true,
		},
		{
			name:         "开发未显式传参默认不强制改密",
			flagValue:    true,
			flagExplicit: false,
			debug:        true,
			want:         false,
		},
		{
			name:         "开发显式传 true 优先保留强制改密",
			flagValue:    true,
			flagExplicit: true,
			debug:        true,
			want:         true,
		},
		{
			name:         "生产显式传 false 遵循显式参数",
			flagValue:    false,
			flagExplicit: true,
			debug:        false,
			want:         false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveForcePasswordChange(tc.flagValue, tc.flagExplicit, tc.debug)
			if got != tc.want {
				t.Fatalf("resolveForcePasswordChange(%v, %v, %v) = %v, want %v",
					tc.flagValue, tc.flagExplicit, tc.debug, got, tc.want)
			}
		})
	}
}

func TestShouldSeedDevPasswordExpiry(t *testing.T) {
	if shouldSeedDevPasswordExpiry(false) {
		t.Fatalf("生产模式（debug=false）不应写入开发环境密码永不过期配置")
	}
	if !shouldSeedDevPasswordExpiry(true) {
		t.Fatalf("开发模式（debug=true）应允许幂等写入密码永不过期配置")
	}
}

func TestBuildDevPasswordExpirySetting(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	got := buildDevPasswordExpirySetting(now)

	if got.Key != devPasswordExpireSettingKey {
		t.Fatalf("Key = %q, want %q", got.Key, devPasswordExpireSettingKey)
	}
	if got.Value == nil || *got.Value != "0" {
		t.Fatalf("Value = %v, want \"0\"", got.Value)
	}
	if got.Category != "security" {
		t.Fatalf("Category = %q, want \"security\"", got.Category)
	}
	if got.Level != "system" {
		t.Fatalf("Level = %q, want \"system\"", got.Level)
	}
	if got.DataType != "integer" {
		t.Fatalf("DataType = %q, want \"integer\"", got.DataType)
	}
	if got.DefaultValue == nil || *got.DefaultValue != "90" {
		t.Fatalf("DefaultValue = %v, want \"90\"", got.DefaultValue)
	}
	if got.Description == nil || *got.Description == "" {
		t.Fatalf("Description 不应为空")
	}
	if got.CreatedAt == nil || !got.CreatedAt.Equal(now) {
		t.Fatalf("CreatedAt = %v, want %v", got.CreatedAt, now)
	}
	if got.UpdatedAt == nil || !got.UpdatedAt.Equal(now) {
		t.Fatalf("UpdatedAt = %v, want %v", got.UpdatedAt, now)
	}
}

func TestEnsureDevSecuritySettings(t *testing.T) {
	t.Run("生产模式跳过数据库操作", func(t *testing.T) {
		seeded, err := ensureDevSecuritySettings(context.Background(), nil, false)
		if err != nil {
			t.Fatalf("生产模式不应报错: %v", err)
		}
		if seeded {
			t.Fatalf("生产模式 seeded 应为 false")
		}
	})

	t.Run("开发模式数据库连接为空时报错", func(t *testing.T) {
		seeded, err := ensureDevSecuritySettings(context.Background(), nil, true)
		if err == nil {
			t.Fatalf("开发模式数据库连接为空时应返回错误")
		}
		if seeded {
			t.Fatalf("报错时 seeded 应为 false")
		}
	})
}
