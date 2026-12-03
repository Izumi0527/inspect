package devices_test

import (
	"math"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
	"go.uber.org/zap"

	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/snmpmib"
)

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
		normalPowerCases := []string{"ok", "Normal", "UP", "on", "online", "good", "active", "1", "正常"}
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

		faultPowerCases := []string{"fault", "fail", "failed", "error", "down", "off", "offline", "abnormal", "0", "异常", "故障"}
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
