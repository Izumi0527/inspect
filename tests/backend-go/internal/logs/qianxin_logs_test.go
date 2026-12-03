package logs_test

import (
	"testing"
	_ "unsafe"

	_ "github.com/your-org/inspect-system/backend-go/internal/logs"
)

//go:linkname normalizeLogVendor github.com/your-org/inspect-system/backend-go/internal/logs.normalizeLogVendor
func normalizeLogVendor(vendor string) string

func TestNormalizeLogVendor_QianxinAliases(t *testing.T) {
	aliases := []string{
		"qianxin", "qi-anxin", "qianxin_nsg", "legendsec",
		"secgate", "secgatensg", "secgate_nsg", "nsg",
		"奇安信", "网神", "奇安信网神", "QianXin",
	}
	for _, alias := range aliases {
		if got := normalizeLogVendor(alias); got != "qianxin" {
			t.Fatalf("normalizeLogVendor(%q) = %q, want qianxin", alias, got)
		}
	}
}
