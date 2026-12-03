package snmpmib_test

import (
	"testing"

	"github.com/your-org/inspect-system/backend-go/internal/snmpmib"
)

func TestDefaultRegistry_QianxinVendorAliasesAndContext(t *testing.T) {
	registry, err := snmpmib.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry error: %v", err)
	}

	vendor, ok := registry.Vendors["qianxin"]
	if !ok {
		t.Fatal("vendors.qianxin missing from registry")
	}
	if vendor.DisplayName != "Qianxin" {
		t.Fatalf("DisplayName = %q, want Qianxin", vendor.DisplayName)
	}

	aliases := []string{
		"qianxin", "qi-anxin", "qianxin_nsg", "legendsec",
		"secgate", "secgatensg", "secgate_nsg", "nsg",
		"奇安信", "网神", "奇安信网神",
	}
	for _, alias := range aliases {
		if got := registry.ResolveVendor(alias); got != "qianxin" {
			t.Fatalf("ResolveVendor(%q) = %q, want qianxin", alias, got)
		}
	}

	cases := []struct {
		name        string
		vendor      string
		sysObjectID string
		sysDescr    string
		want        string
	}{
		{
			name:        "enterprise_prefix_32328_exact",
			vendor:      "other",
			sysObjectID: ".1.3.6.1.4.1.32328.6.1",
			want:        "qianxin",
		},
		{
			name:        "enterprise_prefix_boundary_323280_no_match",
			vendor:      "other",
			sysObjectID: ".1.3.6.1.4.1.323280.1.1",
			want:        "other",
		},
		{
			name:     "sysdescr_legendsec",
			vendor:   "",
			sysDescr: "Legendsec SecGate NSG5000 Firewall",
			want:     "qianxin",
		},
		{
			name:     "sysdescr_secgate",
			vendor:   "unknown",
			sysDescr: "SecGate 3600 Security Gateway",
			want:     "qianxin",
		},
		{
			name:     "sysdescr_qianxin",
			vendor:   "",
			sysDescr: "Qianxin NSG-7000 Security Appliance",
			want:     "qianxin",
		},
		{
			name:     "sysdescr_nsg_head_token",
			vendor:   "",
			sysDescr: "NSG-5000 Security Gateway v3.6",
			want:     "qianxin",
		},
		{
			name:     "sysdescr_nsg_space_prefix_token",
			vendor:   "",
			sysDescr: "Next-Gen Firewall NSG3000",
			want:     "qianxin",
		},
		{
			name:     "sysdescr_hyphen_suffix_nsg_should_not_match",
			vendor:   "",
			sysDescr: "Linux my-nsg 5.15.0 x86_64",
			want:     "",
		},
		{
			name:     "sysdescr_embedded_nsg_word_should_not_match",
			vendor:   "",
			sysDescr: "Generic transg router",
			want:     "",
		},
		{
			name:     "explicit_third_party_vendor_not_overridden",
			vendor:   "cisco",
			sysDescr: "Cisco NSG-test lab device",
			want:     "cisco",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := registry.ResolveVendorByContext(tc.vendor, tc.sysObjectID, tc.sysDescr)
			if got != tc.want {
				t.Fatalf("ResolveVendorByContext(%q, %q, %q) = %q, want %q",
					tc.vendor, tc.sysObjectID, tc.sysDescr, got, tc.want)
			}
		})
	}
}

func TestDefaultRegistry_QianxinMetricsCandidatesOrderAndOIDs(t *testing.T) {
	registry, err := snmpmib.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry error: %v", err)
	}

	cpu := registry.MetricCandidates("cpu_usage", "qianxin")
	if len(cpu) < 4 {
		t.Fatalf("len(cpu) = %d, want >= 4", len(cpu))
	}
	if cpu[0].ID != "qianxin_nsg_cpu_usage" || cpu[0].Method != "get" || cpu[0].Strategy != "get_percent" ||
		len(cpu[0].OIDs) != 1 || cpu[0].OIDs[0] != "1.3.6.1.4.1.32328.6.1.10.1.2.0" {
		t.Fatalf("cpu[0] = %+v", cpu[0])
	}
	if cpu[1].ID != "qianxin_nsg_cpu_core_usage" || cpu[1].Method != "bulkwalk" || cpu[1].Strategy != "walk_percent" ||
		cpu[1].Aggregate != "avg_all" || len(cpu[1].OIDs) != 1 || cpu[1].OIDs[0] != "1.3.6.1.4.1.32328.6.1.10.1.4.1.3" {
		t.Fatalf("cpu[1] = %+v", cpu[1])
	}
	if len(cpu[2].Vendors) == 0 || cpu[2].Vendors[0] != "*" {
		t.Fatalf("cpu[2] expected wildcard fallback after qianxin, got %+v", cpu[2])
	}

	mem := registry.MetricCandidates("memory_usage", "qianxin")
	if len(mem) < 4 {
		t.Fatalf("len(mem) = %d, want >= 4", len(mem))
	}
	if mem[0].ID != "qianxin_nsg_memory" || mem[0].Method != "get" || mem[0].Strategy != "get_percent_with_size_mb" ||
		len(mem[0].OIDs) != 2 || mem[0].OIDs[0] != "1.3.6.1.4.1.32328.6.1.10.3.2.0" || mem[0].OIDs[1] != "1.3.6.1.4.1.32328.6.1.10.3.1.0" {
		t.Fatalf("mem[0] = %+v", mem[0])
	}
	if mem[1].ID != "qianxin_nsg_memory_usage_only" || mem[1].Method != "get" || mem[1].Strategy != "get_percent" ||
		len(mem[1].OIDs) != 1 || mem[1].OIDs[0] != "1.3.6.1.4.1.32328.6.1.10.3.2.0" {
		t.Fatalf("mem[1] = %+v", mem[1])
	}
	if len(mem[2].Vendors) == 0 || mem[2].Vendors[0] != "*" {
		t.Fatalf("mem[2] expected wildcard fallback after qianxin, got %+v", mem[2])
	}

	temp := registry.MetricCandidates("temperature", "qianxin")
	if len(temp) != 2 {
		t.Fatalf("len(temp) = %d, want 2", len(temp))
	}
	if temp[0].ID != "qianxin_nsg_system_temperature" || temp[0].Method != "get" || temp[0].Strategy != "get_celsius" ||
		len(temp[0].OIDs) != 1 || temp[0].OIDs[0] != "1.3.6.1.4.1.32328.6.1.8.0" {
		t.Fatalf("temp[0] = %+v", temp[0])
	}
	if temp[1].ID != "qianxin_nsg_cpu_temperature" || temp[1].Method != "bulkwalk" || temp[1].Strategy != "walk_max_celsius" ||
		len(temp[1].OIDs) != 1 || temp[1].OIDs[0] != "1.3.6.1.4.1.32328.6.1.10.1.3.1.3" {
		t.Fatalf("temp[1] = %+v", temp[1])
	}
}

func TestDefaultRegistry_QianxinCatalogCategories(t *testing.T) {
	registry, err := snmpmib.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry error: %v", err)
	}

	expected := map[string]map[string]string{
		"identity": {
			"qianxin_nsg_device_type":      "1.3.6.1.4.1.32328.6.1.2.0",
			"qianxin_nsg_device_serial":    "1.3.6.1.4.1.32328.6.1.4.0",
			"qianxin_nsg_hardware_model":   "1.3.6.1.4.1.32328.6.1.5.0",
			"qianxin_nsg_hardware_version": "1.3.6.1.4.1.32328.6.1.6.0",
			"qianxin_nsg_software_version": "1.3.6.1.4.1.32328.6.1.7.0",
		},
		"environment": {
			"qianxin_nsg_fan_speed":   "1.3.6.1.4.1.32328.6.1.10.5.1.1.3",
			"qianxin_nsg_power_state": "1.3.6.1.4.1.32328.6.1.10.6.2.0",
			"qianxin_nsg_power_curr":  "1.3.6.1.4.1.32328.6.1.10.6.3.0",
		},
		"disk": {
			"qianxin_nsg_cf_disk_capacity":   "1.3.6.1.4.1.32328.6.1.10.2.1.0",
			"qianxin_nsg_cf_disk_usage":      "1.3.6.1.4.1.32328.6.1.10.2.2.0",
			"qianxin_nsg_hard_disk_capacity": "1.3.6.1.4.1.32328.6.1.10.2.3.0",
			"qianxin_nsg_hard_disk_usage":    "1.3.6.1.4.1.32328.6.1.10.2.4.0",
		},
		"session": {
			"qianxin_nsg_session_max":         "1.3.6.1.4.1.32328.6.2.1.1.0",
			"qianxin_nsg_session_current":     "1.3.6.1.4.1.32328.6.2.1.2.0",
			"qianxin_nsg_session_create":      "1.3.6.1.4.1.32328.6.2.1.3.0",
			"qianxin_nsg_nat_port_pool_usage": "1.3.6.1.4.1.32328.6.1.10.4.1.0",
		},
		"ha": {
			"qianxin_nsg_ha_state":               "1.3.6.1.4.1.32328.6.11.1.0",
			"qianxin_nsg_ha_group_mng_state":     "1.3.6.1.4.1.32328.6.11.9.1.1.2",
			"qianxin_nsg_ha_group_forward_state": "1.3.6.1.4.1.32328.6.11.9.1.1.3",
		},
	}

	for category, wantEntries := range expected {
		entries := registry.CatalogEntries("nsg", category)
		if len(entries) != len(wantEntries) {
			t.Fatalf("CatalogEntries(nsg, %q) len = %d, want %d", category, len(entries), len(wantEntries))
		}
		gotMap := make(map[string]string, len(entries))
		for _, entry := range entries {
			gotMap[entry.ID] = entry.OID
		}
		for id, wantOID := range wantEntries {
			if gotOID := gotMap[id]; gotOID != wantOID {
				t.Fatalf("catalog.qianxin.%s[%q] oid = %q, want %q", category, id, gotOID, wantOID)
			}
		}
	}
}
