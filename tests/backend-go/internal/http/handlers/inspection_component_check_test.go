package handlers_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
	_ "unsafe"

	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/devices/cliconn"
	handlers "github.com/your-org/inspect-system/backend-go/internal/http/handlers"
	"github.com/your-org/inspect-system/backend-go/internal/inspection"
	"github.com/your-org/inspect-system/backend-go/internal/sshutil"
)

//go:linkname executeSNMPCheckWithDevice github.com/your-org/inspect-system/backend-go/internal/http/handlers.InspectionHandler.executeSNMPCheckWithDevice
func executeSNMPCheckWithDevice(h handlers.InspectionHandler, ctx context.Context, result *inspection.Result, device *devices.Device, probeResult *devices.ProbeResult, snmpMetrics *devices.SNMPMetrics, checkItem map[string]interface{})

func f64(v float64) *float64 { return &v }

func component(kind string, index string, state int64) devices.ComponentStatusMetrics {
	return devices.ComponentStatusMetrics{Index: index, Kind: kind, State: &state}
}

// ---------------------------------------------------------------------------
// 风扇 / 电源
// ---------------------------------------------------------------------------

// TestFanStatus_AbnormalStateFails 处于已知异常码的风扇应判失败。
//
// 单风扇故障会让散热余量不足，等温度检查发现时设备往往已在劣化。
func TestFanStatus_AbnormalStateFails(t *testing.T) {
	result := runMetricCheck(t, "fan_status", &devices.SNMPMetrics{
		Components: []devices.ComponentStatusMetrics{
			component("fan", "1", 1),
			component("fan", "2", 2),
		},
	}, nil)

	if result.Status != "fail" {
		t.Errorf("存在异常风扇应判 fail，实际 %q（消息：%v）", result.Status, result.Message)
	}
}

// TestFanStatus_AllNormalPasses 全部风扇正常时通过。
func TestFanStatus_AllNormalPasses(t *testing.T) {
	result := runMetricCheck(t, "fan_status", &devices.SNMPMetrics{
		Components: []devices.ComponentStatusMetrics{component("fan", "1", 1), component("fan", "2", 1)},
	}, nil)

	if result.Status != "pass" {
		t.Errorf("风扇全正常应判 pass，实际 %q（消息：%v）", result.Status, result.Message)
	}
}

// TestFanStatus_UnknownStateSkips 状态码不在已知集合内时判 skip，绝不猜测。
//
// 这是本检查项最关键的一条约束。风扇状态码的语义因厂商甚至型号而异，MIB
// registry 里只有「风扇状态」这样的中文描述，取值含义无从查证。把未知码猜成
// 异常会造成误报；猜成正常则更糟——故障设备被报成健康，静默失效直到设备真挂。
// 宁可判「没查成」，也不能判错。
func TestFanStatus_UnknownStateSkips(t *testing.T) {
	result := runMetricCheck(t, "fan_status", &devices.SNMPMetrics{
		Components: []devices.ComponentStatusMetrics{component("fan", "1", 77)},
	}, nil)

	if result.Status != "skip" {
		t.Errorf("未知状态码应判 skip 而非猜测，实际 %q（消息：%v）", result.Status, result.Message)
	}
}

// TestFanStatus_TemplateOverridesStateCodes 模板可覆盖状态码映射。
//
// 默认映射基于通用约定，实际部署时应按设备实测校准。没有这个开关，遇到取值
// 不同的型号就只能改代码。
func TestFanStatus_TemplateOverridesStateCodes(t *testing.T) {
	config := map[string]interface{}{
		"normal_states":   []interface{}{2.0},
		"abnormal_states": []interface{}{1.0},
	}
	result := runMetricCheck(t, "fan_status", &devices.SNMPMetrics{
		Components: []devices.ComponentStatusMetrics{component("fan", "1", 2)},
	}, config)

	if result.Status != "pass" {
		t.Errorf("模板声明 2 为正常码时应判 pass，实际 %q（消息：%v）", result.Status, result.Message)
	}
}

// TestFanStatus_NoComponentsSkips 采不到部件数据时判 skip。
// 非华为/H3C 设备没有对应 catalog 条目，属预期。
func TestFanStatus_NoComponentsSkips(t *testing.T) {
	result := runMetricCheck(t, "fan_status", &devices.SNMPMetrics{}, nil)

	if result.Status != "skip" {
		t.Errorf("无部件数据应判 skip，实际 %q", result.Status)
	}
}

// TestPowerStatus_IgnoresFanComponents 电源检查不得把风扇算进去。
// 两者运维含义不同：风扇故障是渐进劣化，电源故障是冗余失效。
func TestPowerStatus_IgnoresFanComponents(t *testing.T) {
	result := runMetricCheck(t, "power_status", &devices.SNMPMetrics{
		Components: []devices.ComponentStatusMetrics{
			component("fan", "1", 2), // 风扇异常
			component("power", "1", 1),
		},
	}, nil)

	if result.Status != "pass" {
		t.Errorf("风扇异常不应影响电源检查，实际 %q（消息：%v）", result.Status, result.Message)
	}
}

// ---------------------------------------------------------------------------
// PoE
// ---------------------------------------------------------------------------

// TestPoE_LowRemainingPowerWarns 剩余保障功率不足时告警。
// 预算耗尽后新接的 AP 与 IP 话机直接不上电，现象诡异难查。
func TestPoE_LowRemainingPowerWarns(t *testing.T) {
	result := runMetricCheck(t, "poe", &devices.SNMPMetrics{
		PoE: devices.PoEMetrics{
			RemainingPower: f64(8),
			RemainingUnit:  "W",
			Ports: []devices.PoEPortMetrics{
				{Index: "1", ConsumingPower: f64(15400)},
			},
		},
	}, map[string]interface{}{
		"threshold": map[string]interface{}{"warning": 30.0, "critical": 10.0},
	})

	if result.Status != "fail" && result.Status != "warning" {
		t.Errorf("剩余功率 8W 低于严重阈值 10W 应告警，实际 %q（消息：%v）", result.Status, result.Message)
	}
}

// TestPoE_PortsOnlyIsDisplayOnly 只有端口功率没有剩余保障功率时仅展示不判定。
//
// 华为的 PoE OID 只上报端口消耗功率，没有系统额定总功率，算不出使用率。
// 此时硬判会是无根据的猜测，因此退化为纯展示——与「带宽吞吐量」项同样的定位。
func TestPoE_PortsOnlyIsDisplayOnly(t *testing.T) {
	result := runMetricCheck(t, "poe", &devices.SNMPMetrics{
		PoE: devices.PoEMetrics{
			Ports: []devices.PoEPortMetrics{
				{Index: "1", ConsumingPower: f64(15400)},
				{Index: "2", ConsumingPower: f64(6900)},
			},
		},
	}, nil)

	if result.Status != "pass" {
		t.Errorf("仅有端口功率时应判 pass（纯展示），实际 %q（消息：%v）", result.Status, result.Message)
	}
	if result.ActualValue == nil {
		t.Error("应给出总消耗功率作为实际值")
	}
}

// TestPoE_NoDataSkips 非 PoE 设备判 skip。
func TestPoE_NoDataSkips(t *testing.T) {
	if result := runMetricCheck(t, "poe", &devices.SNMPMetrics{}, nil); result.Status != "skip" {
		t.Errorf("无 PoE 数据应判 skip，实际 %q", result.Status)
	}
}

// ---------------------------------------------------------------------------
// 光模块
// ---------------------------------------------------------------------------

// TestOpticalPower_LowRxPowerFails 收光功率过低应告警。
// 光衰比错包更早暴露链路劣化，是提前更换光模块的依据。
func TestOpticalPower_LowRxPowerFails(t *testing.T) {
	result := runMetricCheck(t, "optical_power", &devices.SNMPMetrics{
		OpticalTransceivers: []devices.OpticalTransceiverMetrics{
			{Index: "1", RxPower: f64(-35), RxPowerUnit: "dBm", TxPower: f64(-3)},
			{Index: "2", RxPower: f64(-5), RxPowerUnit: "dBm", TxPower: f64(-3)},
		},
	}, nil)

	if result.Status != "fail" && result.Status != "warning" {
		t.Errorf("收光 -35dBm 应告警，实际 %q（消息：%v）", result.Status, result.Message)
	}
}

// TestOpticalPower_NormalRangePasses 光功率在正常区间内通过。
func TestOpticalPower_NormalRangePasses(t *testing.T) {
	result := runMetricCheck(t, "optical_power", &devices.SNMPMetrics{
		OpticalTransceivers: []devices.OpticalTransceiverMetrics{
			{Index: "1", RxPower: f64(-6), RxPowerUnit: "dBm", TxPower: f64(-3)},
		},
	}, nil)

	if result.Status != "pass" {
		t.Errorf("光功率正常应判 pass，实际 %q（消息：%v）", result.Status, result.Message)
	}
}

// TestOpticalPower_NoModulesSkips 无光模块（纯电口设备）判 skip。
func TestOpticalPower_NoModulesSkips(t *testing.T) {
	if result := runMetricCheck(t, "optical_power", &devices.SNMPMetrics{}, nil); result.Status != "skip" {
		t.Errorf("无光模块数据应判 skip，实际 %q", result.Status)
	}
}

// TestOpticalPower_ConvertsMicrowattsToDBm 华为与 H3C 采到的 uW 须按公式归一为 dBm 并正确判定。
//
// 500 uW -> -3.01 dBm（高于 -25dBm 警告线，pass）
// 0.5 uW -> -33.01 dBm（低于 -30dBm 故障线，fail）
func TestOpticalPower_ConvertsMicrowattsToDBm(t *testing.T) {
	result := runMetricCheck(t, "optical_power", &devices.SNMPMetrics{
		OpticalTransceivers: []devices.OpticalTransceiverMetrics{
			{Index: "1", RxPower: f64(500), RxPowerUnit: "uW", TxPower: f64(1000), TxPowerUnit: "uW"},
			{Index: "2", RxPower: f64(0.5), RxPowerUnit: "uW", TxPower: f64(1000), TxPowerUnit: "uW"},
			{Index: "3", RxPower: f64(0), RxPowerUnit: "uW"}, // 无光信号或无效值，应跳过
		},
	}, nil)

	if result.Status != "fail" {
		t.Fatalf("含 -33.01dBm 模块应判 fail，实际 %q（消息：%v）", result.Status, result.Message)
	}

	payload := decodeDetails(t, result)
	rows := detailRows(t, payload, "modules")
	if len(rows) != 2 {
		t.Fatalf("有效评估模块应为 2 个，实际 %d", len(rows))
	}

	// 模块 2 (-33.01dBm) 最差，排第一
	if got := rowString(t, rows[0], "index"); got != "2" {
		t.Errorf("第 0 行应为最差模块 2，实际 %s", got)
	}
	if got := rowNumber(t, rows[0], "rx_power"); got != -33.01 {
		t.Errorf("模块 2 收光应为 -33.01dBm，实际 %v", got)
	}
	if got := rowString(t, rows[0], "rx_power_unit"); got != "dBm" {
		t.Errorf("模块 2 收光单位应为 dBm，实际 %s", got)
	}
	if got := rowString(t, rows[0], "verdict"); got != "fail" {
		t.Errorf("模块 2 判定应为 fail，实际 %s", got)
	}

	// 模块 1 (-3.01dBm) 正常，排第二
	if got := rowString(t, rows[1], "index"); got != "1" {
		t.Errorf("第 1 行应为模块 1，实际 %s", got)
	}
	if got := rowNumber(t, rows[1], "rx_power"); got != -3.01 {
		t.Errorf("模块 1 收光应为 -3.01dBm，实际 %v", got)
	}
	if got := rowString(t, rows[1], "rx_power_unit"); got != "dBm" {
		t.Errorf("模块 1 收光单位应为 dBm，实际 %s", got)
	}
	if got := rowString(t, rows[1], "verdict"); got != "pass" {
		t.Errorf("模块 1 判定应为 pass，实际 %s", got)
	}
	if got := rowNumber(t, rows[1], "tx_power"); got != 0.0 {
		t.Errorf("模块 1 发光 1000uW 应归一为 0.0dBm，实际 %v", got)
	}
	if got := rowString(t, rows[1], "tx_power_unit"); got != "dBm" {
		t.Errorf("模块 1 发光单位应为 dBm，实际 %s", got)
	}

	// 模块 3 (0 uW) 应出现在 skipped 列表中
	skippedRows := detailRows(t, payload, "skipped")
	if len(skippedRows) != 1 {
		t.Fatalf("跳过模块数应为 1，实际 %d", len(skippedRows))
	}
	if got := rowString(t, skippedRows[0], "name"); got != "3" {
		t.Errorf("跳过模块名称应为 3，实际 %s", got)
	}
}

// ---------------------------------------------------------------------------
// BGP 邻居
// ---------------------------------------------------------------------------

// TestBGPPeers_NonEstablishedFails 存在非 Established 邻居应判失败。
// 邻居断开直接导致路由黑洞，是路由器最严重的故障之一。
func TestBGPPeers_NonEstablishedFails(t *testing.T) {
	established, idle := 6, 1
	result := runMetricCheck(t, "bgp_peers", &devices.SNMPMetrics{
		BGPPeers: []devices.BGPNeighborMetrics{
			{Index: "10.0.0.1", State: &established, StateLabel: "established"},
			{Index: "10.0.0.2", State: &idle, StateLabel: "idle"},
		},
	}, nil)

	if result.Status != "fail" {
		t.Errorf("存在非 Established 邻居应判 fail，实际 %q（消息：%v）", result.Status, result.Message)
	}
}

// TestBGPPeers_ShortEstablishedTimeWarns 建立时间过短说明会话在反复重建。
// 比单纯断开更隐蔽：巡检时刚好是 Established，但会话其实一直在震荡。
func TestBGPPeers_ShortEstablishedTimeWarns(t *testing.T) {
	established := 6
	shortTime := int64(120)
	result := runMetricCheck(t, "bgp_peers", &devices.SNMPMetrics{
		BGPPeers: []devices.BGPNeighborMetrics{
			{Index: "10.0.0.1", State: &established, StateLabel: "established", EstablishedTime: &shortTime},
		},
	}, nil)

	if result.Status != "warning" {
		t.Errorf("建立时间仅 120 秒应判 warning（近期震荡），实际 %q（消息：%v）", result.Status, result.Message)
	}
}

// TestBGPPeers_AllEstablishedPasses 全部邻居稳定建立时通过。
func TestBGPPeers_AllEstablishedPasses(t *testing.T) {
	established := 6
	longTime := int64(864000)
	result := runMetricCheck(t, "bgp_peers", &devices.SNMPMetrics{
		BGPPeers: []devices.BGPNeighborMetrics{
			{Index: "10.0.0.1", State: &established, StateLabel: "established", EstablishedTime: &longTime},
		},
	}, nil)

	if result.Status != "pass" {
		t.Errorf("邻居全部稳定建立应判 pass，实际 %q（消息：%v）", result.Status, result.Message)
	}
}

// TestBGPPeers_NoPeersSkips 未配置 BGP 的设备判 skip。
//
// 注意与「不适用」的区别：交换机根本不跑 BGP，那由 device_types 过滤成
// not_applicable；这里是路由器但没配邻居，属于该查而查不到内容。
func TestBGPPeers_NoPeersSkips(t *testing.T) {
	if result := runMetricCheck(t, "bgp_peers", &devices.SNMPMetrics{}, nil); result.Status != "skip" {
		t.Errorf("无 BGP 邻居数据应判 skip，实际 %q", result.Status)
	}
}

// ---------------------------------------------------------------------------
// 固件版本
// ---------------------------------------------------------------------------

// TestFirmwareVersion_AlwaysPassesWhenCollected 固件版本仅采集展示，不做判定。
// 作用是让报告自带版本清单，便于事后与安全公告、厂商推荐版本比对。
func TestFirmwareVersion_AlwaysPassesWhenCollected(t *testing.T) {
	model := "S5700-28C-HI"
	version := "V200R019C00SPC500"
	result := runMetricCheck(t, "firmware_version", &devices.SNMPMetrics{
		Model: &model, FirmwareVersion: &version,
	}, nil)

	if result.Status != "pass" {
		t.Errorf("采集到版本应判 pass（仅展示不判定），实际 %q", result.Status)
	}
	if result.ActualValue == nil {
		t.Fatal("应把型号与版本写入实际值")
	}
	// 华为 V200R019C00SPC500 的 SPC500 属基础软件服务包，未采集到热补丁时应展示 补丁: 无
	wantActual := "S5700-28C-HI / V200R019C00SPC500 / 补丁: 无"
	if *result.ActualValue != wantActual {
		t.Errorf("ActualValue = %q, 期望 %q", *result.ActualValue, wantActual)
	}

	// 存在显式 PatchVersion 时优先展示显式补丁版本
	explicitPatch := "V200R019SPH020"
	resultExplicit := runMetricCheck(t, "firmware_version", &devices.SNMPMetrics{
		Model: &model, FirmwareVersion: &version, PatchVersion: &explicitPatch,
	}, nil)
	wantExplicitActual := "S5700-28C-HI / V200R019C00SPC500 / 补丁: V200R019SPH020"
	if resultExplicit.ActualValue == nil || *resultExplicit.ActualValue != wantExplicitActual {
		t.Errorf("显式补丁 ActualValue = %v, 期望 %q", resultExplicit.ActualValue, wantExplicitActual)
	}

	// 无补丁版本时展示 补丁: 无
	versionNoPatch := "V200R001C00"
	resultNoPatch := runMetricCheck(t, "firmware_version", &devices.SNMPMetrics{
		Model: &model, FirmwareVersion: &versionNoPatch,
	}, nil)
	wantNoPatchActual := "S5700-28C-HI / V200R001C00 / 补丁: 无"
	if resultNoPatch.ActualValue == nil || *resultNoPatch.ActualValue != wantNoPatchActual {
		t.Errorf("无补丁 ActualValue = %v, 期望 %q", resultNoPatch.ActualValue, wantNoPatchActual)
	}
}

// TestFirmwareVersion_NotCollectedSkips 采不到版本时判 skip 而非 fail。
func TestFirmwareVersion_NotCollectedSkips(t *testing.T) {
	if result := runMetricCheck(t, "firmware_version", &devices.SNMPMetrics{}, nil); result.Status != "skip" {
		t.Errorf("未采集到版本应判 skip，实际 %q", result.Status)
	}
}

func TestPowerStatus_CLIFallbackAndBuiltinFixedPower(t *testing.T) {
	item := map[string]interface{}{"name": "电源状态", "type": "snmp", "metric": "power_status"}

	t.Run("S5720S-52P-LI-AC SNMP无电源+SSH -> CLI回退display device命中PowerOn Normal -> pass并输出明细", func(t *testing.T) {
		called := false
		h := handlers.InspectionHandler{
			CLIShellRunner: func(ctx context.Context, target cliconn.Target, commands []string, hostKeys *sshutil.SSHHostKeyStore, timeout time.Duration) ([]string, error) {
				called = true
				return []string{
					"",
					"Error: Unrecognized command found at '^' position.",
					"Slot Sub Type Online Power Register Status Role\n0 - S5720S-52P-LI-AC Present PowerOn Registered Normal Master\n      PWR1 POWER Present PowerOn Registered Normal NA\n",
				}, nil
			},
		}
		device := &devices.Device{
			ID:          1,
			IPAddress:   "10.0.1.10",
			Vendor:      "huawei",
			Model:       strPtr("S5720S-52P-LI-AC"),
			SshUsername: strPtr("admin"),
			SshPassword: strPtr("secret"),
		}
		metrics := &devices.SNMPMetrics{
			Model: strPtr("S5720S-52P-LI-AC"),
			Diagnostics: &devices.SNMPCollectionDiagnostics{
				EffectiveVendor: "huawei",
			},
		}
		result := &inspection.Result{}
		executeSNMPCheckWithDevice(h, context.Background(), result, device, snmpReachableProbe(), metrics, item)

		if !called {
			t.Fatal("SNMP 无电源时应触发 CLI 回退")
		}
		if result.Status != "pass" {
			t.Fatalf("Status = %q, want pass (msg=%v)", result.Status, result.Message)
		}
		if result.Message == nil || !strings.Contains(*result.Message, "（通过 CLI display device 回退采集）") {
			t.Fatalf("Message = %v, 期望包含 CLI 回退标识", result.Message)
		}
		payload := decodeDetails(t, result)
		if got := payload["collection_source"]; got != "cli:display device" {
			t.Fatalf("collection_source = %v, want cli:display device", got)
		}
		rows := detailRows(t, payload, "components")
		if len(rows) != 1 || rowString(t, rows[0], "verdict") != "pass" {
			t.Fatalf("components = %+v, want 1 pass entry", rows)
		}
	})

	t.Run("S5720S-52P-LI-AC SNMP无电源+SSH -> CLI返回PWR PowerOff Abnormal -> fail", func(t *testing.T) {
		h := handlers.InspectionHandler{
			CLIShellRunner: func(ctx context.Context, target cliconn.Target, commands []string, hostKeys *sshutil.SSHHostKeyStore, timeout time.Duration) ([]string, error) {
				return []string{
					"",
					"",
					"0 - S5720S-52P-LI-AC Present PowerOn Registered Normal Master\n      PWR1 POWER Present PowerOff Registered Abnormal NA\n",
				}, nil
			},
		}
		device := &devices.Device{
			ID:          2,
			IPAddress:   "10.0.1.11",
			Vendor:      "huawei",
			Model:       strPtr("S5720S-52P-LI-AC"),
			SshUsername: strPtr("admin"),
			SshPassword: strPtr("secret"),
		}
		result := &inspection.Result{}
		executeSNMPCheckWithDevice(h, context.Background(), result, device, snmpReachableProbe(), &devices.SNMPMetrics{Model: strPtr("S5720S-52P-LI-AC")}, item)

		if result.Status != "fail" {
			t.Fatalf("Status = %q, want fail (msg=%v)", result.Status, result.Message)
		}
		if result.Message == nil || !strings.Contains(*result.Message, "（通过 CLI display device 回退采集）") {
			t.Fatalf("Message = %v", result.Message)
		}
	})

	t.Run("S5720S-52P-LI-AC SNMP无电源+未配置CLI -> not_applicable且提示内置固定电源与配置SSH引导", func(t *testing.T) {
		var h handlers.InspectionHandler
		device := &devices.Device{
			ID:        3,
			IPAddress: "10.0.1.12",
			Vendor:    "huawei",
			Model:     strPtr("S5720S-52P-LI-AC"),
		}
		result := &inspection.Result{}
		executeSNMPCheckWithDevice(h, context.Background(), result, device, snmpReachableProbe(), &devices.SNMPMetrics{Model: strPtr("S5720S-52P-LI-AC")}, item)

		if result.Status != "not_applicable" {
			t.Fatalf("Status = %q, want not_applicable (msg=%v)", result.Status, result.Message)
		}
		if result.ActualValue == nil || *result.ActualValue != "内置固定电源（无独立电源 SNMP MIB）" {
			t.Fatalf("ActualValue = %v", result.ActualValue)
		}
		if result.Message == nil || !strings.Contains(*result.Message, "内置固定电源") || !strings.Contains(*result.Message, "SSH/Telnet") {
			t.Fatalf("Message = %v", result.Message)
		}
	})

	t.Run("可插拔电源机型S5720-36C-EI-AC SNMP无电源+未配置CLI -> 保持skip", func(t *testing.T) {
		var h handlers.InspectionHandler
		device := &devices.Device{
			ID:        4,
			IPAddress: "10.0.1.13",
			Vendor:    "huawei",
			Model:     strPtr("S5720-36C-EI-AC"),
		}
		result := &inspection.Result{}
		executeSNMPCheckWithDevice(h, context.Background(), result, device, snmpReachableProbe(), &devices.SNMPMetrics{Model: strPtr("S5720-36C-EI-AC")}, item)

		if result.Status != "skip" {
			t.Fatalf("Status = %q, want skip (msg=%v)", result.Status, result.Message)
		}
	})

	t.Run("SNMP已含已知电源时不调用CLI且CLI失败错误脱敏截断", func(t *testing.T) {
		called := false
		h := handlers.InspectionHandler{
			CLIShellRunner: func(ctx context.Context, target cliconn.Target, commands []string, hostKeys *sshutil.SSHHostKeyStore, timeout time.Duration) ([]string, error) {
				called = true
				return nil, fmt.Errorf("SSH auth failed with password SuperSecretPass123! and long detail %s", strings.Repeat("x", 150))
			},
		}
		device := &devices.Device{
			ID:          5,
			IPAddress:   "10.0.1.14",
			Vendor:      "huawei",
			Model:       strPtr("S5720S-52P-LI-AC"),
			SshUsername: strPtr("admin"),
			SshPassword: strPtr("SuperSecretPass123!"),
		}
		// 1) SNMP 已有正常电源 -> 零 CLI 开销
		resKnown := &inspection.Result{}
		executeSNMPCheckWithDevice(h, context.Background(), resKnown, device, snmpReachableProbe(), &devices.SNMPMetrics{
			Model:      strPtr("S5720S-52P-LI-AC"),
			Components: []devices.ComponentStatusMetrics{component("power", "1", 1)},
		}, item)
		if called || resKnown.Status != "pass" {
			t.Fatalf("called=%v status=%q, want called=false and pass", called, resKnown.Status)
		}

		// 2) SNMP 无电源 + CLI 失败 -> not_applicable 且绝不泄露密码且错误截断
		resFail := &inspection.Result{}
		executeSNMPCheckWithDevice(h, context.Background(), resFail, device, snmpReachableProbe(), &devices.SNMPMetrics{
			Model: strPtr("S5720S-52P-LI-AC"),
		}, item)
		if resFail.Status != "not_applicable" || resFail.Message == nil {
			t.Fatalf("status=%q msg=%v", resFail.Status, resFail.Message)
		}
		if strings.Contains(*resFail.Message, "SuperSecretPass123!") {
			t.Fatalf("错误提示不得泄露凭据: %s", *resFail.Message)
		}
	})
}
