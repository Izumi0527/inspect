package devices_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
	_ "unsafe"

	"github.com/gosnmp/gosnmp"
	"go.uber.org/zap"

	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/snmpmib"
)

//go:linkname numericPDUValue github.com/your-org/inspect-system/backend-go/internal/devices.numericPDUValue
func numericPDUValue(variable gosnmp.SnmpPDU) (float64, bool)

//go:linkname numericPDUInt64 github.com/your-org/inspect-system/backend-go/internal/devices.numericPDUInt64
func numericPDUInt64(variable gosnmp.SnmpPDU) (int64, bool)

//go:linkname componentKindFromCatalogID github.com/your-org/inspect-system/backend-go/internal/devices.componentKindFromCatalogID
func componentKindFromCatalogID(id string) string

//go:linkname parseNSGPowerStateString github.com/your-org/inspect-system/backend-go/internal/devices.parseNSGPowerStateString
func parseNSGPowerStateString(raw string) (int64, bool)

//go:linkname collectPercentFromParts github.com/your-org/inspect-system/backend-go/internal/devices.collectPercentFromParts
func collectPercentFromParts(client collectorSNMPClient, oids []string) *float64

//go:linkname collectGetUsedFreeBytes github.com/your-org/inspect-system/backend-go/internal/devices.collectGetUsedFreeBytes
func collectGetUsedFreeBytes(client collectorSNMPClient, oids []string) (*float64, *int64, *int64)

//go:linkname collectGetTotalAvailKB github.com/your-org/inspect-system/backend-go/internal/devices.collectGetTotalAvailKB
func collectGetTotalAvailKB(client collectorSNMPClient, oids []string) (*float64, *int64, *int64)

//go:linkname enrichQianxinComponentNames github.com/your-org/inspect-system/backend-go/internal/devices.enrichQianxinComponentNames
func enrichQianxinComponentNames(client collectorSNMPClient, components []devices.ComponentStatusMetrics, registry *snmpmib.Registry)

func TestClassifyDeviceType_QianxinNSGFirewall(t *testing.T) {
	cases := []struct {
		name     string
		sysDescr string
		model    string
		lldpCaps []byte
		want     string
	}{
		{
			name:     "NSG 型号与 bridge 能力位仍归防火墙",
			sysDescr: "Legendsec SecGate NSG5000",
			model:    "NSG-5000",
			lldpCaps: []byte{0x20},
			want:     "firewall",
		},
		{
			name:     "SecGate 关键字",
			sysDescr: "SecGate 3600 Security Gateway",
			want:     "firewall",
		},
		{
			name:     "Qianxin 关键字",
			sysDescr: "Qianxin Firewall Appliance",
			want:     "firewall",
		},
		{
			name:  "纯型号 NSG3000",
			model: "NSG3000",
			want:  "firewall",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyDeviceType(tc.sysDescr, tc.model, 0, tc.lldpCaps); got != tc.want {
				t.Fatalf("classifyDeviceType() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestQianxinNSG_CPU_Memory_Temperature(t *testing.T) {
	registry, err := snmpmib.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry() error = %v", err)
	}

	t.Run("CPU 标量优先，缺失时回退多核均值", func(t *testing.T) {
		cpuOID := "1.3.6.1.4.1.32328.6.1.10.1.2.0"
		coreOID := "1.3.6.1.4.1.32328.6.1.10.1.4.1.3"
		candidates := registry.MetricCandidates("cpu_usage", "qianxin")

		scalarClient := &fakeCollectorSNMPClient{
			getPackets: map[string]*gosnmp.SnmpPacket{
				cpuOID: {Variables: []gosnmp.SnmpPDU{{Name: cpuOID, Type: gosnmp.Integer, Value: 37}}},
			},
		}
		if got := collectCPUFromCandidates(scalarClient, candidates, zap.NewNop()); got == nil || *got != 37 {
			t.Fatalf("scalar cpu = %v, want 37", got)
		}

		coreClient := &fakeCollectorSNMPClient{
			bulkWalkPackets: map[string][]gosnmp.SnmpPDU{
				coreOID: {
					{Name: coreOID + ".1", Type: gosnmp.Integer, Value: 10},
					{Name: coreOID + ".2", Type: gosnmp.Integer, Value: 30},
				},
			},
		}
		if got := collectCPUFromCandidates(coreClient, candidates, zap.NewNop()); got == nil || *got != 20 {
			t.Fatalf("core avg_all cpu = %v, want 20", got)
		}
	})

	t.Run("内存 MB 单位换算与仅百分比回退", func(t *testing.T) {
		usageOID := "1.3.6.1.4.1.32328.6.1.10.3.2.0"
		sizeOID := "1.3.6.1.4.1.32328.6.1.10.3.1.0"
		candidates := registry.MetricCandidates("memory_usage", "qianxin")

		fullClient := &fakeCollectorSNMPClient{
			getPackets: map[string]*gosnmp.SnmpPacket{
				usageOID + "," + sizeOID: {
					Variables: []gosnmp.SnmpPDU{
						{Name: usageOID, Type: gosnmp.Integer, Value: 50},
						{Name: sizeOID, Type: gosnmp.Integer, Value: 4096},
					},
				},
			},
		}
		usage, total, used := collectMemoryFromCandidates(fullClient, candidates, zap.NewNop())
		wantTotal := int64(4096) * 1024 * 1024
		wantUsed := wantTotal / 2
		if usage == nil || *usage != 50 || total == nil || *total != wantTotal || used == nil || *used != wantUsed {
			t.Fatalf("got usage=%v total=%v used=%v, want 50 / %d / %d", usage, total, used, wantTotal, wantUsed)
		}

		usageOnlyClient := &fakeCollectorSNMPClient{
			getPackets: map[string]*gosnmp.SnmpPacket{
				usageOID: {
					Variables: []gosnmp.SnmpPDU{
						{Name: usageOID, Type: gosnmp.Integer, Value: 62},
					},
				},
			},
		}
		usage, total, used = collectMemoryFromCandidates(usageOnlyClient, candidates, zap.NewNop())
		if usage == nil || *usage != 62 || total != nil || used != nil {
			t.Fatalf("usage-only got usage=%v total=%v used=%v, want 62 / nil / nil", usage, total, used)
		}

		// 超大异常 memoryCapacity 溢出防护：应安全丢弃容量并回退到仅使用率，不得出现负数或回绕
		maxMB := uint64(math.MaxInt64) / (1024 * 1024)
		for _, badCap := range []uint64{maxMB + 10, math.MaxUint64} {
			overflowClient := &fakeCollectorSNMPClient{
				getPackets: map[string]*gosnmp.SnmpPacket{
					usageOID + "," + sizeOID: {
						Variables: []gosnmp.SnmpPDU{
							{Name: usageOID, Type: gosnmp.Gauge32, Value: uint(55)},
							{Name: sizeOID, Type: gosnmp.Counter64, Value: badCap},
						},
					},
					usageOID: {
						Variables: []gosnmp.SnmpPDU{
							{Name: usageOID, Type: gosnmp.Gauge32, Value: uint(55)},
						},
					},
				},
			}
			usage, total, used = collectMemoryFromCandidates(overflowClient, candidates, zap.NewNop())
			if usage == nil || *usage != 55 || total != nil || used != nil {
				t.Fatalf("badCap=%d got usage=%v total=%v used=%v, want 55 / nil / nil", badCap, usage, total, used)
			}
		}

		// 最大可表 MB 边界 + 100% 使用率：不得因浮点舍入导致 used 溢出成负数
		boundaryClient := &fakeCollectorSNMPClient{
			getPackets: map[string]*gosnmp.SnmpPacket{
				usageOID + "," + sizeOID: {
					Variables: []gosnmp.SnmpPDU{
						{Name: usageOID, Type: gosnmp.Gauge32, Value: uint(100)},
						{Name: sizeOID, Type: gosnmp.Counter64, Value: maxMB},
					},
				},
			},
		}
		usage, total, used = collectMemoryFromCandidates(boundaryClient, candidates, zap.NewNop())
		wantBoundaryTotal := int64(maxMB) * 1024 * 1024
		if usage == nil || *usage != 100 || total == nil || *total != wantBoundaryTotal || used == nil || *used != wantBoundaryTotal || *used < 0 {
			t.Fatalf("boundary got usage=%v total=%v used=%v, want 100 / %d / %d", usage, total, used, wantBoundaryTotal, wantBoundaryTotal)
		}
	})

	t.Run("温度标量 get_celsius 校验与多核 walk 回退", func(t *testing.T) {
		sysTempOID := "1.3.6.1.4.1.32328.6.1.8.0"
		cpuTempOID := "1.3.6.1.4.1.32328.6.1.10.1.3.1.3"
		candidates := registry.MetricCandidates("temperature", "qianxin")

		scalarClient := &fakeCollectorSNMPClient{
			getPackets: map[string]*gosnmp.SnmpPacket{
				sysTempOID: {Variables: []gosnmp.SnmpPDU{{Name: sysTempOID, Type: gosnmp.Integer, Value: 44}}},
			},
		}
		if got := collectTemperatureFromCandidates(scalarClient, candidates); got == nil || *got != 44 {
			t.Fatalf("scalar temperature = %v, want 44", got)
		}

		// 异常温度（<=0 或 >=150）应被拦截并回退到 CPU 核心温度 walk
		fallbackClient := &fakeCollectorSNMPClient{
			getPackets: map[string]*gosnmp.SnmpPacket{
				sysTempOID: {Variables: []gosnmp.SnmpPDU{{Name: sysTempOID, Type: gosnmp.Integer, Value: 200}}},
			},
			bulkWalkPackets: map[string][]gosnmp.SnmpPDU{
				cpuTempOID: {
					{Name: cpuTempOID + ".1", Type: gosnmp.Integer, Value: 41},
					{Name: cpuTempOID + ".2", Type: gosnmp.Integer, Value: 53},
				},
			},
		}
		if got := collectTemperatureFromCandidates(fallbackClient, candidates); got == nil || *got != 53 {
			t.Fatalf("fallback temperature = %v, want 53", got)
		}
	})
}

func TestQianxinNSG_IdentityAndSerialFallback(t *testing.T) {
	registry, err := snmpmib.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry() error = %v", err)
	}
	collector := devices.NewSNMPCollectorWithRegistry(zap.NewNop(), registry)

	const (
		serialOID  = "1.3.6.1.4.1.32328.6.1.4.0"
		modelOID   = "1.3.6.1.4.1.32328.6.1.5.0"
		versionOID = "1.3.6.1.4.1.32328.6.1.7.0"
	)

	t.Run("ENTITY-MIB 为空时回退读取奇安信 NSG 标量身份与序列号", func(t *testing.T) {
		client := &fakeCollectorSNMPClient{
			getPackets: map[string]*gosnmp.SnmpPacket{
				modelOID:   {Variables: []gosnmp.SnmpPDU{{Name: modelOID, Type: gosnmp.OctetString, Value: []byte("NSG-5000-TE")}}},
				versionOID: {Variables: []gosnmp.SnmpPDU{{Name: versionOID, Type: gosnmp.OctetString, Value: []byte("Version V3.6.9.10")}}},
				serialOID:  {Variables: []gosnmp.SnmpPDU{{Name: serialOID, Type: gosnmp.OctetString, Value: []byte("NSG5000SN20260001")}}},
			},
		}
		metrics := &devices.SNMPMetrics{}
		catalog := newEntityCatalog(client, registry)
		collectDeviceIdentityWithDeviceContext(
			collector, client, metrics, registry,
			"other", "Legendsec SecGate NSG5000", true, ".1.3.6.1.4.1.32328.6.1", true, catalog,
		)
		if metrics.Model == nil || *metrics.Model != "NSG-5000-TE" {
			t.Fatalf("Model = %v, want NSG-5000-TE", metrics.Model)
		}
		if metrics.FirmwareVersion == nil || *metrics.FirmwareVersion != "V3.6.9.10" {
			t.Fatalf("FirmwareVersion = %v, want V3.6.9.10", metrics.FirmwareVersion)
		}
		if metrics.SerialNumber == nil || *metrics.SerialNumber != "NSG5000SN20260001" {
			t.Fatalf("SerialNumber = %v, want NSG5000SN20260001", metrics.SerialNumber)
		}
	})

	t.Run("过滤占位符型号版本与非法序列号", func(t *testing.T) {
		client := &fakeCollectorSNMPClient{
			getPackets: map[string]*gosnmp.SnmpPacket{
				modelOID:   {Variables: []gosnmp.SnmpPDU{{Name: modelOID, Type: gosnmp.OctetString, Value: []byte("unknown")}}},
				versionOID: {Variables: []gosnmp.SnmpPDU{{Name: versionOID, Type: gosnmp.OctetString, Value: []byte("N/A")}}},
				serialOID:  {Variables: []gosnmp.SnmpPDU{{Name: serialOID, Type: gosnmp.OctetString, Value: []byte("00000000")}}},
			},
		}
		metrics := &devices.SNMPMetrics{}
		catalog := newEntityCatalog(client, registry)
		collectDeviceIdentityWithDeviceContext(
			collector, client, metrics, registry,
			"qianxin", "", true, ".1.3.6.1.4.1.32328.6.1", true, catalog,
		)
		if metrics.Model != nil {
			t.Fatalf("Model = %q, want nil for placeholder", *metrics.Model)
		}
		if metrics.FirmwareVersion != nil {
			t.Fatalf("FirmwareVersion = %q, want nil for placeholder", *metrics.FirmwareVersion)
		}
		if metrics.SerialNumber != nil {
			t.Fatalf("SerialNumber = %q, want nil for invalid serial", *metrics.SerialNumber)
		}
	})

	t.Run("标准 ENTITY-MIB 已有值时不覆盖", func(t *testing.T) {
		entModelOID := registry.Common.System.EntPhysicalModelName.OID
		entVerOID := registry.Common.System.EntPhysicalSoftwareRev.OID
		entSNOID := registry.Common.System.EntPhysicalSerialNum.OID
		client := &fakeCollectorSNMPClient{
			bulkWalkPackets: map[string][]gosnmp.SnmpPDU{
				entModelOID: {walkPDU(entModelOID, 1, []byte("NSG-7000"), gosnmp.OctetString)},
				entVerOID:   {walkPDU(entVerOID, 1, []byte("V3.7.0"), gosnmp.OctetString)},
				entSNOID:    {walkPDU(entSNOID, 1, []byte("ENTITYSN998877"), gosnmp.OctetString)},
			},
			getPackets: map[string]*gosnmp.SnmpPacket{
				modelOID:   {Variables: []gosnmp.SnmpPDU{{Name: modelOID, Type: gosnmp.OctetString, Value: []byte("FALLBACK-MODEL")}}},
				versionOID: {Variables: []gosnmp.SnmpPDU{{Name: versionOID, Type: gosnmp.OctetString, Value: []byte("FALLBACK-VER")}}},
				serialOID:  {Variables: []gosnmp.SnmpPDU{{Name: serialOID, Type: gosnmp.OctetString, Value: []byte("FALLBACKSN123")}}},
			},
		}
		metrics := &devices.SNMPMetrics{}
		catalog := newEntityCatalog(client, registry)
		collectDeviceIdentityWithDeviceContext(
			collector, client, metrics, registry,
			"qianxin", "", true, ".1.3.6.1.4.1.32328.6.1", true, catalog,
		)
		if metrics.Model == nil || *metrics.Model != "NSG-7000" {
			t.Fatalf("Model = %v, want NSG-7000", metrics.Model)
		}
		if metrics.FirmwareVersion == nil || *metrics.FirmwareVersion != "V3.7.0" {
			t.Fatalf("FirmwareVersion = %v, want V3.7.0", metrics.FirmwareVersion)
		}
		if metrics.SerialNumber == nil || *metrics.SerialNumber != "ENTITYSN998877" {
			t.Fatalf("SerialNumber = %v, want ENTITYSN998877", metrics.SerialNumber)
		}
	})

	t.Run("ENTITY-MIB 与私有硬件型号/软件版本均返回 NoSuchObject 时从 sysDescr 兜底填充", func(t *testing.T) {
		entModelOID := registry.Common.System.EntPhysicalModelName.OID
		entVerOID := registry.Common.System.EntPhysicalSoftwareRev.OID
		entSNOID := registry.Common.System.EntPhysicalSerialNum.OID
		client := &fakeCollectorSNMPClient{
			bulkWalkPackets: map[string][]gosnmp.SnmpPDU{
				entModelOID: {{Name: entModelOID + ".1", Type: gosnmp.NoSuchObject, Value: nil}},
				entVerOID:   {{Name: entVerOID + ".1", Type: gosnmp.NoSuchObject, Value: nil}},
				entSNOID:    {{Name: entSNOID + ".1", Type: gosnmp.NoSuchObject, Value: nil}},
			},
			getPackets: map[string]*gosnmp.SnmpPacket{
				modelOID:   {Variables: []gosnmp.SnmpPDU{{Name: modelOID, Type: gosnmp.NoSuchObject, Value: nil}}},
				versionOID: {Variables: []gosnmp.SnmpPDU{{Name: versionOID, Type: gosnmp.NoSuchObject, Value: nil}}},
				serialOID:  {Variables: []gosnmp.SnmpPDU{{Name: serialOID, Type: gosnmp.NoSuchObject, Value: nil}}},
			},
		}
		metrics := &devices.SNMPMetrics{}
		catalog := newEntityCatalog(client, registry)
		collectDeviceIdentityWithDeviceContext(
			collector, client, metrics, registry,
			"qianxin", "NSG7500 Version:V3.6.6.0(-6.1.14.168375)", true, ".1.3.6.1.4.1.32328.6.1", true, catalog,
		)
		if metrics.Model == nil || *metrics.Model != "NSG7500" {
			t.Fatalf("Model = %v, want NSG7500", metrics.Model)
		}
		if metrics.FirmwareVersion == nil || *metrics.FirmwareVersion != "V3.6.6.0" {
			t.Fatalf("FirmwareVersion = %v, want V3.6.6.0", metrics.FirmwareVersion)
		}
	})
}

func TestQianxinNSG_Components_FanAndPowerState(t *testing.T) {
	registry, err := snmpmib.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry() error = %v", err)
	}
	collector := devices.NewSNMPCollectorWithRegistry(zap.NewNop(), registry)

	const (
		fanOID   = "1.3.6.1.4.1.32328.6.1.10.5.1.1.3"
		powerOID = "1.3.6.1.4.1.32328.6.1.10.6.2.0"
	)

	t.Run("风扇转速与字符串电源状态映射", func(t *testing.T) {
		normalPowerCases := []string{"ok", "Normal", "UP", "on", "online", "good", "active", "working", "running", "healthy", "1", "正常"}
		for _, raw := range normalPowerCases {
			client := &fakeCollectorSNMPClient{
				bulkWalkPackets: map[string][]gosnmp.SnmpPDU{
					fanOID: {
						walkPDU(fanOID, 1, 4500, gosnmp.Integer),
						walkPDU(fanOID, 2, 0, gosnmp.Integer),
					},
				},
				getPackets: map[string]*gosnmp.SnmpPacket{
					powerOID: {Variables: []gosnmp.SnmpPDU{{Name: powerOID, Type: gosnmp.OctetString, Value: []byte(raw)}}},
				},
			}
			metrics := &devices.SNMPMetrics{}
			collectComponentsWithDeviceContext(
				collector, client, metrics, registry,
				"qianxin", ".1.3.6.1.4.1.32328.6.1", "SecGate NSG5000", newEntityCatalog(client, registry), nil,
			)
			if len(metrics.Components) != 3 {
				t.Fatalf("power=%q components len = %d, want 3 (%+v)", raw, len(metrics.Components), metrics.Components)
			}
			var gotFan1, gotFan2, gotPower *devices.ComponentStatusMetrics
			for i := range metrics.Components {
				c := &metrics.Components[i]
				switch {
				case c.Kind == "fan" && c.Index == "1":
					gotFan1 = c
				case c.Kind == "fan" && c.Index == "2":
					gotFan2 = c
				case c.Kind == "power":
					gotPower = c
				}
			}
			if gotFan1 == nil || gotFan1.StatusLevel != "normal" || gotFan1.StatusLabel != "正常" {
				t.Fatalf("fan1 = %+v", gotFan1)
			}
			if gotFan2 == nil || gotFan2.StatusLevel != "critical" || gotFan2.StatusLabel != "异常" {
				t.Fatalf("fan2 = %+v", gotFan2)
			}
			if gotPower == nil || gotPower.State == nil || *gotPower.State != 1 || gotPower.StatusLevel != "normal" || gotPower.StatusLabel != "正常" {
				t.Fatalf("power(%q) = %+v", raw, gotPower)
			}
		}

		faultPowerCases := []string{"fault", "fail", "failed", "error", "down", "off", "offline", "abnormal", "alarm", "bad", "0", "异常", "故障"}
		for _, raw := range faultPowerCases {
			client := &fakeCollectorSNMPClient{
				getPackets: map[string]*gosnmp.SnmpPacket{
					powerOID: {Variables: []gosnmp.SnmpPDU{{Name: powerOID, Type: gosnmp.OctetString, Value: []byte(raw)}}},
				},
			}
			metrics := &devices.SNMPMetrics{}
			collectComponentsWithDeviceContext(
				collector, client, metrics, registry,
				"qianxin", ".1.3.6.1.4.1.32328.6.1", "SecGate NSG5000", newEntityCatalog(client, registry), nil,
			)
			if len(metrics.Components) != 1 || metrics.Components[0].State == nil || *metrics.Components[0].State != 2 ||
				metrics.Components[0].StatusLevel != "critical" || metrics.Components[0].StatusLabel != "异常" {
				t.Fatalf("fault power(%q) = %+v", raw, metrics.Components)
			}
		}
	})

	t.Run("无法识别的电源状态字符串跳过不误报", func(t *testing.T) {
		for _, raw := range []string{"standby", "unknown", "not ok", "n/a", ""} {
			client := &fakeCollectorSNMPClient{
				getPackets: map[string]*gosnmp.SnmpPacket{
					powerOID: {Variables: []gosnmp.SnmpPDU{{Name: powerOID, Type: gosnmp.OctetString, Value: []byte(raw)}}},
				},
			}
			metrics := &devices.SNMPMetrics{}
			collectComponentsWithDeviceContext(
				collector, client, metrics, registry,
				"qianxin", ".1.3.6.1.4.1.32328.6.1", "SecGate NSG5000", newEntityCatalog(client, registry), nil,
			)
			if len(metrics.Components) != 0 {
				t.Fatalf("unrecognized power(%q) should be skipped, got %+v", raw, metrics.Components)
			}
		}
	})
}

func TestQianxinNSG_CollectMetricsWithClient_EndToEnd(t *testing.T) {
	registry, err := snmpmib.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry() error = %v", err)
	}
	collector := devices.NewSNMPCollectorWithRegistry(zap.NewNop(), registry)

	sysDescrOID := registry.Common.Probe.SysDescr.OID
	sysObjOID := registry.Common.System.SysObjectID.OID
	sysNameOID := registry.Common.System.SysName.OID
	sysUptimeOID := registry.Common.System.SysUptime.OID
	cpuOID := "1.3.6.1.4.1.32328.6.1.10.1.2.0"
	memUsageOID := "1.3.6.1.4.1.32328.6.1.10.3.2.0"
	memSizeOID := "1.3.6.1.4.1.32328.6.1.10.3.1.0"
	tempOID := "1.3.6.1.4.1.32328.6.1.8.0"
	serialOID := "1.3.6.1.4.1.32328.6.1.4.0"
	modelOID := "1.3.6.1.4.1.32328.6.1.5.0"
	versionOID := "1.3.6.1.4.1.32328.6.1.7.0"
	fanOID := "1.3.6.1.4.1.32328.6.1.10.5.1.1.3"
	powerOID := "1.3.6.1.4.1.32328.6.1.10.6.2.0"

	client := &fakeCollectorSNMPClient{
		getPackets: map[string]*gosnmp.SnmpPacket{
			sysDescrOID:  {Variables: []gosnmp.SnmpPDU{{Name: sysDescrOID, Type: gosnmp.OctetString, Value: []byte("Legendsec SecGate NSG5000")}}},
			sysObjOID:    {Variables: []gosnmp.SnmpPDU{{Name: sysObjOID, Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.32328.6.1"}}},
			sysNameOID:   {Variables: []gosnmp.SnmpPDU{{Name: sysNameOID, Type: gosnmp.OctetString, Value: []byte("FW-EDGE-01")}}},
			sysUptimeOID: {Variables: []gosnmp.SnmpPDU{{Name: sysUptimeOID, Type: gosnmp.TimeTicks, Value: uint32(1234500)}}},
			cpuOID:       {Variables: []gosnmp.SnmpPDU{{Name: cpuOID, Type: gosnmp.Integer, Value: 28}}},
			memUsageOID + "," + memSizeOID: {
				Variables: []gosnmp.SnmpPDU{
					{Name: memUsageOID, Type: gosnmp.Integer, Value: 40},
					{Name: memSizeOID, Type: gosnmp.Integer, Value: 8192},
				},
			},
			tempOID:    {Variables: []gosnmp.SnmpPDU{{Name: tempOID, Type: gosnmp.Integer, Value: 42}}},
			modelOID:   {Variables: []gosnmp.SnmpPDU{{Name: modelOID, Type: gosnmp.OctetString, Value: []byte("NSG-5000")}}},
			versionOID: {Variables: []gosnmp.SnmpPDU{{Name: versionOID, Type: gosnmp.OctetString, Value: []byte("V3.6.8")}}},
			serialOID:  {Variables: []gosnmp.SnmpPDU{{Name: serialOID, Type: gosnmp.OctetString, Value: []byte("QXNSG20268899")}}},
			powerOID:   {Variables: []gosnmp.SnmpPDU{{Name: powerOID, Type: gosnmp.OctetString, Value: []byte("normal")}}},
		},
		bulkWalkPackets: map[string][]gosnmp.SnmpPDU{
			fanOID: {walkPDU(fanOID, 1, 3800, gosnmp.Integer)},
		},
	}

	metrics, err := collectMetricsWithClient(collector, client, "10.0.0.1", "other", registry, time.Now())
	if err != nil {
		t.Fatalf("collectMetricsWithClient() error = %v", err)
	}
	if metrics.CPUUsage == nil || *metrics.CPUUsage != 28 {
		t.Fatalf("CPUUsage = %v, want 28", metrics.CPUUsage)
	}
	if metrics.MemoryUsage == nil || *metrics.MemoryUsage != 40 {
		t.Fatalf("MemoryUsage = %v, want 40", metrics.MemoryUsage)
	}
	if metrics.MemoryTotal == nil || *metrics.MemoryTotal != int64(8192)*1024*1024 {
		t.Fatalf("MemoryTotal = %v, want %d", metrics.MemoryTotal, int64(8192)*1024*1024)
	}
	if metrics.Temperature == nil || *metrics.Temperature != 42 {
		t.Fatalf("Temperature = %v, want 42", metrics.Temperature)
	}
	if metrics.Model == nil || *metrics.Model != "NSG-5000" {
		t.Fatalf("Model = %v, want NSG-5000", metrics.Model)
	}
	if metrics.FirmwareVersion == nil || *metrics.FirmwareVersion != "V3.6.8" {
		t.Fatalf("FirmwareVersion = %v, want V3.6.8", metrics.FirmwareVersion)
	}
	if metrics.SerialNumber == nil || *metrics.SerialNumber != "QXNSG20268899" {
		t.Fatalf("SerialNumber = %v, want QXNSG20268899", metrics.SerialNumber)
	}
	if metrics.DetectedType == nil || *metrics.DetectedType != "firewall" {
		t.Fatalf("DetectedType = %v, want firewall", metrics.DetectedType)
	}
	if len(metrics.Components) != 2 {
		t.Fatalf("Components = %+v, want 2 components (fan + power)", metrics.Components)
	}
}

type ctxAwareQianxinClient struct {
	*fakeCollectorSNMPClient
	ctxErr error
}

func (c *ctxAwareQianxinClient) ContextErr() error {
	return c.ctxErr
}

type errGetQianxinClient struct {
	*fakeCollectorSNMPClient
	errOID string
}

func (c *errGetQianxinClient) Get(oids []string) (*gosnmp.SnmpPacket, error) {
	for _, oid := range oids {
		if oid == c.errOID {
			return nil, errors.New("snmp get timeout")
		}
	}
	return c.fakeCollectorSNMPClient.Get(oids)
}

func TestQianxinNSG_MemoryLevelUsageFallback(t *testing.T) {
	registry, err := snmpmib.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry() error = %v", err)
	}
	candidates := registry.MetricCandidates("memory_usage", "qianxin")
	levelOID := "1.3.6.1.4.1.32328.6.1.10.3.5.1.3"
	client := &fakeCollectorSNMPClient{
		bulkWalkPackets: map[string][]gosnmp.SnmpPDU{
			levelOID: {
				walkPDU(levelOID, 0, 20, gosnmp.Gauge32),
				walkPDU(levelOID, 1, 40, gosnmp.Gauge32),
			},
		},
	}
	usage, total, used := collectMemoryFromCandidates(client, candidates, zap.NewNop())
	if usage == nil || *usage != 30 || total != nil || used != nil {
		t.Fatalf("memoryLevelUsage got usage=%v total=%v used=%v, want 30 / nil / nil", usage, total, used)
	}
}

func TestQianxinNSG_OctetStringNumericParsingAndPowerState(t *testing.T) {
	validCases := []struct {
		raw  string
		want float64
	}{
		{"37%", 37},
		{"37%\x00", 37},
		{"-5%", -5},
		{"45.5 ℃", 45.5},
		{"42°C", 42},
		{"41 C", 41},
		{"62", 62},
	}
	for _, tc := range validCases {
		val, ok := numericPDUValue(gosnmp.SnmpPDU{Type: gosnmp.OctetString, Value: []byte(tc.raw)})
		if !ok || val != tc.want {
			t.Fatalf("numericPDUValue(%q) = (%v, %v), want (%v, true)", tc.raw, val, ok, tc.want)
		}
	}

	invalidCases := []string{
		"not-a-number", "NaN", "-NaN", "Inf", "+Inf", "-Inf",
		"1e308", "100CC", "50%%", "37%%", "1_0", "0x10", "",
		strings.Repeat("9", 33), "1000000000000001",
	}
	for _, raw := range invalidCases {
		if val, ok := numericPDUValue(gosnmp.SnmpPDU{Type: gosnmp.OctetString, Value: []byte(raw)}); ok {
			t.Fatalf("numericPDUValue(%q) = (%v, true), want false", raw, val)
		}
	}

	// 下游防 NaN 与整数溢出保护
	partsOIDs := []string{"1.3.6.1.4.1.2021.11.9.0", "1.3.6.1.4.1.2021.11.10.0", "1.3.6.1.4.1.2021.11.11.0"}
	negPartsClient := &fakeCollectorSNMPClient{
		getPackets: map[string]*gosnmp.SnmpPacket{
			strings.Join(partsOIDs, ","): {
				Variables: []gosnmp.SnmpPDU{
					{Name: partsOIDs[0], Type: gosnmp.OctetString, Value: []byte("-5%")},
					{Name: partsOIDs[1], Type: gosnmp.Integer, Value: 10},
					{Name: partsOIDs[2], Type: gosnmp.Integer, Value: 90},
				},
			},
		},
	}
	if got := collectPercentFromParts(negPartsClient, partsOIDs); got != nil {
		t.Fatalf("collectPercentFromParts(negative) = %v, want nil", *got)
	}

	usedFreeOIDs := []string{"1.3.6.1.4.1.99999.1.1.0", "1.3.6.1.4.1.99999.1.2.0"}
	usedFreeOverflow := &fakeCollectorSNMPClient{
		getPackets: map[string]*gosnmp.SnmpPacket{
			strings.Join(usedFreeOIDs, ","): {
				Variables: []gosnmp.SnmpPDU{
					{Name: usedFreeOIDs[0], Type: gosnmp.Counter64, Value: uint64(math.MaxInt64/2 + 1024)},
					{Name: usedFreeOIDs[1], Type: gosnmp.Integer, Value: 1024},
				},
			},
		},
	}
	if u, tot, used := collectGetUsedFreeBytes(usedFreeOverflow, usedFreeOIDs); u != nil || tot != nil || used != nil {
		t.Fatalf("collectGetUsedFreeBytes(overflow) = (%v,%v,%v), want all nil", u, tot, used)
	}

	kbOIDs := []string{"1.3.6.1.4.1.2021.4.5.0", "1.3.6.1.4.1.2021.4.6.0"}
	kbOverflow := &fakeCollectorSNMPClient{
		getPackets: map[string]*gosnmp.SnmpPacket{
			strings.Join(kbOIDs, ","): {
				Variables: []gosnmp.SnmpPDU{
					{Name: kbOIDs[0], Type: gosnmp.Counter64, Value: uint64(math.MaxInt64/1024 + 100)},
					{Name: kbOIDs[1], Type: gosnmp.Integer, Value: 1024},
				},
			},
		},
	}
	if u, tot, used := collectGetTotalAvailKB(kbOverflow, kbOIDs); u != nil || tot != nil || used != nil {
		t.Fatalf("collectGetTotalAvailKB(overflow) = (%v,%v,%v), want all nil", u, tot, used)
	}

	// numericPDUInt64 不可解析 OctetString，确保 power_state "0" 仍走 parseNSGPowerStateString -> 2
	if _, ok := numericPDUInt64(gosnmp.SnmpPDU{Type: gosnmp.OctetString, Value: []byte("0")}); ok {
		t.Fatal("numericPDUInt64 should not parse OctetString")
	}
	if state, ok := parseNSGPowerStateString("0"); !ok || state != 2 {
		t.Fatalf("parseNSGPowerStateString(\"0\") = (%d, %v), want (2, true)", state, ok)
	}
	for _, norm := range []string{"working", "running", "healthy"} {
		if state, ok := parseNSGPowerStateString(norm); !ok || state != 1 {
			t.Fatalf("parseNSGPowerStateString(%q) = (%d, %v), want (1, true)", norm, state, ok)
		}
	}
	for _, fault := range []string{"alarm", "bad"} {
		if state, ok := parseNSGPowerStateString(fault); !ok || state != 2 {
			t.Fatalf("parseNSGPowerStateString(%q) = (%d, %v), want (2, true)", fault, state, ok)
		}
	}
}

func TestQianxinNSG_SysNameDeviceNameFallbackBeforeOptionalStages(t *testing.T) {
	registry, err := snmpmib.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry() error = %v", err)
	}
	collector := devices.NewSNMPCollectorWithRegistry(zap.NewNop(), registry)

	sysDescrOID := registry.Common.Probe.SysDescr.OID
	sysObjOID := registry.Common.System.SysObjectID.OID
	sysNameOID := registry.Common.System.SysName.OID
	deviceNameOID := "1.3.6.1.4.1.32328.6.1.3.0"

	t.Run("optionalStages 前完成 deviceName 回退", func(t *testing.T) {
		client := &ctxAwareQianxinClient{
			fakeCollectorSNMPClient: &fakeCollectorSNMPClient{
				getPackets: map[string]*gosnmp.SnmpPacket{
					sysDescrOID:   {Variables: []gosnmp.SnmpPDU{{Name: sysDescrOID, Type: gosnmp.OctetString, Value: []byte("Legendsec SecGate NSG5000")}}},
					sysObjOID:     {Variables: []gosnmp.SnmpPDU{{Name: sysObjOID, Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.32328.6.1"}}},
					deviceNameOID: {Variables: []gosnmp.SnmpPDU{{Name: deviceNameOID, Type: gosnmp.OctetString, Value: []byte("  NSG-CORE-GW  ")}}},
				},
			},
			// optionalStages 前即中止，验证 SysName 在可选阶段前已就绪
			ctxErr: context.DeadlineExceeded,
		}

		metrics, err := collectMetricsWithClient(collector, client, "10.0.0.2", "other", registry, time.Now())
		if err != nil {
			t.Fatalf("collectMetricsWithClient() error = %v", err)
		}
		if metrics.SysName == nil || *metrics.SysName != "NSG-CORE-GW" {
			t.Fatalf("SysName = %v, want NSG-CORE-GW", metrics.SysName)
		}
	})

	t.Run("UTF-8 中文网关名保留且控制字符清洗", func(t *testing.T) {
		client := &ctxAwareQianxinClient{
			fakeCollectorSNMPClient: &fakeCollectorSNMPClient{
				getPackets: map[string]*gosnmp.SnmpPacket{
					sysDescrOID:   {Variables: []gosnmp.SnmpPDU{{Name: sysDescrOID, Type: gosnmp.OctetString, Value: []byte("SecGate NSG5000")}}},
					sysObjOID:     {Variables: []gosnmp.SnmpPDU{{Name: sysObjOID, Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.32328.6.1"}}},
					deviceNameOID: {Variables: []gosnmp.SnmpPDU{{Name: deviceNameOID, Type: gosnmp.OctetString, Value: []byte("\x00\x0718F核心防火墙\n\r")}}},
				},
			},
			ctxErr: context.DeadlineExceeded,
		}
		metrics, err := collectMetricsWithClient(collector, client, "10.0.0.21", "qianxin", registry, time.Now())
		if err != nil {
			t.Fatalf("collectMetricsWithClient() error = %v", err)
		}
		if metrics.SysName == nil || *metrics.SysName != "18F核心防火墙" {
			t.Fatalf("SysName = %v, want 18F核心防火墙", metrics.SysName)
		}
	})

	t.Run("占位符过滤与全流程不重复请求 sysName.0", func(t *testing.T) {
		for _, placeholder := range []string{"unknown", "N/A"} {
			fake := &fakeCollectorSNMPClient{
				getPackets: map[string]*gosnmp.SnmpPacket{
					sysDescrOID:   {Variables: []gosnmp.SnmpPDU{{Name: sysDescrOID, Type: gosnmp.OctetString, Value: []byte("SecGate NSG5000")}}},
					sysObjOID:     {Variables: []gosnmp.SnmpPDU{{Name: sysObjOID, Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.32328.6.1"}}},
					sysNameOID:    {Variables: []gosnmp.SnmpPDU{{Name: sysNameOID, Type: gosnmp.OctetString, Value: []byte(placeholder)}}},
					deviceNameOID: {Variables: []gosnmp.SnmpPDU{{Name: deviceNameOID, Type: gosnmp.OctetString, Value: []byte(placeholder)}}},
				},
			}
			metrics, err := collectMetricsWithClient(collector, fake, "10.0.0.22", "qianxin", registry, time.Now())
			if err != nil {
				t.Fatalf("collectMetricsWithClient(%q) error = %v", placeholder, err)
			}
			if metrics.SysName != nil {
				t.Fatalf("SysName(%q) = %q, want nil", placeholder, *metrics.SysName)
			}
			sysNameGets := 0
			for _, call := range fake.getCalls {
				if len(call) == 1 && call[0] == sysNameOID {
					sysNameGets++
				}
			}
			if sysNameGets != 1 {
				t.Fatalf("sysName.0 Get count = %d, want 1 (no duplicate in neighbors)", sysNameGets)
			}
		}
	})
}

func TestQianxinNSG_PrivateDiskFallback(t *testing.T) {
	registry, err := snmpmib.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry() error = %v", err)
	}
	collector := devices.NewSNMPCollectorWithRegistry(zap.NewNop(), registry)

	sysDescrOID := registry.Common.Probe.SysDescr.OID
	sysObjOID := registry.Common.System.SysObjectID.OID
	cfCapOID := "1.3.6.1.4.1.32328.6.1.10.2.1.0"
	cfUsageOID := "1.3.6.1.4.1.32328.6.1.10.2.2.0"
	hdCapOID := "1.3.6.1.4.1.32328.6.1.10.2.3.0"
	hdUsageOID := "1.3.6.1.4.1.32328.6.1.10.2.4.0"

	t.Run("正常换算 CFDisk 与 HardDisk", func(t *testing.T) {
		client := &fakeCollectorSNMPClient{
			getPackets: map[string]*gosnmp.SnmpPacket{
				sysDescrOID: {Variables: []gosnmp.SnmpPDU{{Name: sysDescrOID, Type: gosnmp.OctetString, Value: []byte("SecGate NSG5000")}}},
				sysObjOID:   {Variables: []gosnmp.SnmpPDU{{Name: sysObjOID, Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.32328.6.1"}}},
				cfCapOID:    {Variables: []gosnmp.SnmpPDU{{Name: cfCapOID, Type: gosnmp.Gauge32, Value: uint(1024)}}},
				cfUsageOID:  {Variables: []gosnmp.SnmpPDU{{Name: cfUsageOID, Type: gosnmp.Gauge32, Value: uint(25)}}},
				hdCapOID:    {Variables: []gosnmp.SnmpPDU{{Name: hdCapOID, Type: gosnmp.Gauge32, Value: uint(2048)}}},
				hdUsageOID:  {Variables: []gosnmp.SnmpPDU{{Name: hdUsageOID, Type: gosnmp.Gauge32, Value: uint(50)}}},
			},
		}
		metrics, err := collectMetricsWithClient(collector, client, "10.0.0.3", "qianxin", registry, time.Now())
		if err != nil {
			t.Fatalf("collectMetricsWithClient() error = %v", err)
		}
		if len(metrics.Disks) != 2 {
			t.Fatalf("Disks len = %d, want 2 (%+v)", len(metrics.Disks), metrics.Disks)
		}
		wantCF := int64(1024) * 1024 * 1024
		wantHD := int64(2048) * 1024 * 1024
		if metrics.Disks[0].Mount != "CFDisk" || metrics.Disks[0].TotalBytes != wantCF || metrics.Disks[0].UsedBytes != wantCF/4 {
			t.Fatalf("Disks[0] = %+v", metrics.Disks[0])
		}
		if metrics.Disks[1].Mount != "HardDisk" || metrics.Disks[1].TotalBytes != wantHD || metrics.Disks[1].UsedBytes != wantHD/2 {
			t.Fatalf("Disks[1] = %+v", metrics.Disks[1])
		}
	})

	t.Run("单盘缺失与容量溢出防护互不阻断", func(t *testing.T) {
		overflowCap := uint64(math.MaxInt64)/(1024*1024) + 10
		client := &fakeCollectorSNMPClient{
			getPackets: map[string]*gosnmp.SnmpPacket{
				sysDescrOID: {Variables: []gosnmp.SnmpPDU{{Name: sysDescrOID, Type: gosnmp.OctetString, Value: []byte("SecGate NSG5000")}}},
				sysObjOID:   {Variables: []gosnmp.SnmpPDU{{Name: sysObjOID, Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.32328.6.1"}}},
				cfCapOID:    {Variables: []gosnmp.SnmpPDU{{Name: cfCapOID, Type: gosnmp.Counter64, Value: overflowCap}}},
				cfUsageOID:  {Variables: []gosnmp.SnmpPDU{{Name: cfUsageOID, Type: gosnmp.Gauge32, Value: uint(40)}}},
				hdCapOID:    {Variables: []gosnmp.SnmpPDU{{Name: hdCapOID, Type: gosnmp.Gauge32, Value: uint(512)}}},
				hdUsageOID:  {Variables: []gosnmp.SnmpPDU{{Name: hdUsageOID, Type: gosnmp.OctetString, Value: []byte("50%")}}},
			},
		}
		metrics, err := collectMetricsWithClient(collector, client, "10.0.0.4", "qianxin", registry, time.Now())
		if err != nil {
			t.Fatalf("collectMetricsWithClient() error = %v", err)
		}
		if len(metrics.Disks) != 1 || metrics.Disks[0].Mount != "HardDisk" {
			t.Fatalf("Disks = %+v, want only HardDisk", metrics.Disks)
		}

		errClient := &errGetQianxinClient{
			errOID: cfCapOID,
			fakeCollectorSNMPClient: &fakeCollectorSNMPClient{
				getPackets: map[string]*gosnmp.SnmpPacket{
					sysDescrOID: {Variables: []gosnmp.SnmpPDU{{Name: sysDescrOID, Type: gosnmp.OctetString, Value: []byte("SecGate NSG5000")}}},
					sysObjOID:   {Variables: []gosnmp.SnmpPDU{{Name: sysObjOID, Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.32328.6.1"}}},
					hdCapOID:    {Variables: []gosnmp.SnmpPDU{{Name: hdCapOID, Type: gosnmp.Gauge32, Value: uint(512)}}},
					hdUsageOID:  {Variables: []gosnmp.SnmpPDU{{Name: hdUsageOID, Type: gosnmp.Gauge32, Value: uint(25)}}},
				},
			},
		}
		metrics2, err := collectMetricsWithClient(collector, errClient, "10.0.0.5", "qianxin", registry, time.Now())
		if err != nil {
			t.Fatalf("collectMetricsWithClient(errClient) error = %v", err)
		}
		if len(metrics2.Disks) != 1 || metrics2.Disks[0].Mount != "HardDisk" {
			t.Fatalf("errClient Disks = %+v, want only HardDisk", metrics2.Disks)
		}
	})

	t.Run("capMB==0 与 usage>100 边界丢弃", func(t *testing.T) {
		client := &fakeCollectorSNMPClient{
			getPackets: map[string]*gosnmp.SnmpPacket{
				sysDescrOID: {Variables: []gosnmp.SnmpPDU{{Name: sysDescrOID, Type: gosnmp.OctetString, Value: []byte("SecGate NSG5000")}}},
				sysObjOID:   {Variables: []gosnmp.SnmpPDU{{Name: sysObjOID, Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.32328.6.1"}}},
				cfCapOID:    {Variables: []gosnmp.SnmpPDU{{Name: cfCapOID, Type: gosnmp.Gauge32, Value: uint(0)}}},
				cfUsageOID:  {Variables: []gosnmp.SnmpPDU{{Name: cfUsageOID, Type: gosnmp.Gauge32, Value: uint(50)}}},
				hdCapOID:    {Variables: []gosnmp.SnmpPDU{{Name: hdCapOID, Type: gosnmp.Gauge32, Value: uint(1024)}}},
				hdUsageOID:  {Variables: []gosnmp.SnmpPDU{{Name: hdUsageOID, Type: gosnmp.Gauge32, Value: uint(101)}}},
			},
		}
		metrics, err := collectMetricsWithClient(collector, client, "10.0.0.6", "qianxin", registry, time.Now())
		if err != nil {
			t.Fatalf("collectMetricsWithClient() error = %v", err)
		}
		if len(metrics.Disks) != 0 {
			t.Fatalf("Disks = %+v, want empty for capMB==0 and usage>100", metrics.Disks)
		}
	})
}

func TestQianxinNSG_ComponentNameEnrichmentAndDescGuard(t *testing.T) {
	if got := componentKindFromCatalogID("qianxin_nsg_fan_desc"); got != "" {
		t.Fatalf("componentKindFromCatalogID(qianxin_nsg_fan_desc) = %q, want empty", got)
	}
	if got := componentKindFromCatalogID("qianxin_nsg_power_name"); got != "" {
		t.Fatalf("componentKindFromCatalogID(qianxin_nsg_power_name) = %q, want empty", got)
	}

	registry, err := snmpmib.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry() error = %v", err)
	}
	collector := devices.NewSNMPCollectorWithRegistry(zap.NewNop(), registry)

	fanOID := "1.3.6.1.4.1.32328.6.1.10.5.1.1.3"
	fanDescOID := "1.3.6.1.4.1.32328.6.1.10.5.1.1.2"
	powerOID := "1.3.6.1.4.1.32328.6.1.10.6.2.0"
	powerNameOID := "1.3.6.1.4.1.32328.6.1.10.6.1.0"

	client := &fakeCollectorSNMPClient{
		bulkWalkPackets: map[string][]gosnmp.SnmpPDU{
			fanOID: {walkPDU(fanOID, 1, 4200, gosnmp.Integer)},
			fanDescOID: {
				walkPDU(fanDescOID, 1, []byte("System Fan 1"), gosnmp.OctetString),
				walkPDU(fanDescOID, 99, []byte("Ignored Extra Desc"), gosnmp.OctetString),
			},
		},
		getPackets: map[string]*gosnmp.SnmpPacket{
			powerOID:     {Variables: []gosnmp.SnmpPDU{{Name: powerOID, Type: gosnmp.OctetString, Value: []byte("working")}}},
			powerNameOID: {Variables: []gosnmp.SnmpPDU{{Name: powerNameOID, Type: gosnmp.OctetString, Value: []byte("PSU-Main")}}},
		},
	}

	metrics := &devices.SNMPMetrics{}
	collectComponentsWithDeviceContext(
		collector, client, metrics, registry,
		"qianxin", ".1.3.6.1.4.1.32328.6.1", "SecGate NSG5000", newEntityCatalog(client, registry), nil,
	)
	if len(metrics.Components) != 2 {
		t.Fatalf("Components len = %d, want 2 (%+v)", len(metrics.Components), metrics.Components)
	}
	var fanName, powerName string
	for _, c := range metrics.Components {
		if c.Kind == "fan" {
			fanName = c.Name
		} else if c.Kind == "power" {
			powerName = c.Name
		}
	}
	if fanName != "System Fan 1" {
		t.Fatalf("fan.Name = %q, want System Fan 1", fanName)
	}
	if powerName != "PSU-Main" {
		t.Fatalf("power.Name = %q, want PSU-Main", powerName)
	}

	// 已有非占位符组件名不被覆盖，且不会发起多余查询
	existingClient := &fakeCollectorSNMPClient{
		bulkWalkPackets: map[string][]gosnmp.SnmpPDU{
			fanDescOID: {walkPDU(fanDescOID, 1, []byte("Should Not Overwrite Fan"), gosnmp.OctetString)},
		},
		getPackets: map[string]*gosnmp.SnmpPacket{
			powerNameOID: {Variables: []gosnmp.SnmpPDU{{Name: powerNameOID, Type: gosnmp.OctetString, Value: []byte("Should Not Overwrite Power")}}},
		},
	}
	existing := []devices.ComponentStatusMetrics{
		{Index: "1", Kind: "fan", Name: "Chassis Fan A"},
		{Index: "0", Kind: "power", Name: "PSU-Existing"},
	}
	enrichQianxinComponentNames(existingClient, existing, registry)
	if existing[0].Name != "Chassis Fan A" || existing[1].Name != "PSU-Existing" {
		t.Fatalf("existing component names overwritten: %+v", existing)
	}
	if len(existingClient.bulkWalkCalls) != 0 || len(existingClient.getCalls) != 0 {
		t.Fatalf("unexpected SNMP calls when names already present: walk=%v get=%v",
			existingClient.bulkWalkCalls, existingClient.getCalls)
	}
}
