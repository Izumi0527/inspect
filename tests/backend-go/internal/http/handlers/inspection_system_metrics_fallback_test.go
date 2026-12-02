package handlers_test

import (
	"context"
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

//go:linkname executeCheckItems github.com/your-org/inspect-system/backend-go/internal/http/handlers.InspectionHandler.executeCheckItems
func executeCheckItems(
	h handlers.InspectionHandler,
	execCtx context.Context,
	baseCtx context.Context,
	inspectionID int,
	device *devices.Device,
	probeResult *devices.ProbeResult,
	checkItems []map[string]interface{},
	retryAttempts int,
	onResult func(result inspection.Result, completed int, total int) error,
) []inspection.Result

func TestS2700_SystemMetricsCLIFallbackSingleSessionAndNoTempNotApplicable(t *testing.T) {
	cliCalls := 0
	var capturedCommands []string

	h := handlers.InspectionHandler{
		SNMPCollector: &fakeInspectionSNMPCollector{
			metrics: &devices.SNMPMetrics{
				Model: strPtr("S2700-9TP-SI-AC"),
				Diagnostics: &devices.SNMPCollectionDiagnostics{
					EffectiveVendor: "huawei",
				},
			},
		},
		CLIShellRunner: func(ctx context.Context, target cliconn.Target, commands []string, hostKeys *sshutil.SSHHostKeyStore, timeout time.Duration) ([]string, error) {
			cliCalls++
			capturedCommands = append([]string(nil), commands...)
			return []string{
				"",
				"CPU Usage            : 14%     Max: 42%\r\n",
				"System Total Memory Is: 134217728 bytes\r\nTotal Memory Used Is: 53687091 bytes\r\nMemory Using Percentage Is: 40%\r\n",
				"Error: Unrecognized command found at '^' position.\r\n",
				"Error: Unrecognized command found at '^' position.\r\n",
			}, nil
		},
	}

	device := &devices.Device{
		ID:          101,
		IPAddress:   "10.0.10.27",
		Vendor:      "huawei",
		Model:       strPtr("S2700-9TP-SI-AC"),
		SshUsername: strPtr("admin"),
		SshPassword: strPtr("secret"),
	}
	items := []map[string]interface{}{
		{"name": "CPU 使用率", "type": "snmp", "metric": "cpu"},
		{"name": "内存使用率", "type": "snmp", "metric": "memory"},
		{"name": "设备温度", "type": "snmp", "metric": "temperature"},
	}

	results := executeCheckItems(h, context.Background(), context.Background(), 1, device, snmpReachableProbe(), items, 0, nil)
	if len(results) != 3 {
		t.Fatalf("len(results) = %d, want 3", len(results))
	}
	if cliCalls != 1 {
		t.Fatalf("cliCalls = %d, want 1 (single CLI session for all missing metrics)", cliCalls)
	}
	if len(capturedCommands) != 5 {
		t.Fatalf("capturedCommands = %v, want 5 commands", capturedCommands)
	}

	cpuRes := results[0]
	if cpuRes.Status != "pass" || cpuRes.ActualValue == nil || *cpuRes.ActualValue != "14.0%" {
		t.Fatalf("cpu result = (status=%q, actual=%v), want pass / 14.0%%", cpuRes.Status, cpuRes.ActualValue)
	}
	cpuPayload := decodeDetails(t, &cpuRes)
	if cpuPayload["source"] != "cli_fallback" {
		t.Fatalf("cpu details source = %v, want cli_fallback", cpuPayload["source"])
	}

	memRes := results[1]
	if memRes.Status != "pass" || memRes.ActualValue == nil || !strings.HasPrefix(*memRes.ActualValue, "40.0%") {
		t.Fatalf("mem result = (status=%q, actual=%v), want pass / 40.0%%...", memRes.Status, memRes.ActualValue)
	}
	memPayload := decodeDetails(t, &memRes)
	if memPayload["source"] != "cli_fallback" {
		t.Fatalf("mem details source = %v, want cli_fallback", memPayload["source"])
	}

	tempRes := results[2]
	if tempRes.Status != "not_applicable" {
		t.Fatalf("temp status = %q, want not_applicable (msg=%v)", tempRes.Status, tempRes.Message)
	}
	if tempRes.ActualValue == nil || *tempRes.ActualValue != "不适用（无温度传感器）" {
		t.Fatalf("temp actual = %v, want 不适用（无温度传感器）", tempRes.ActualValue)
	}
	tempPayload := decodeDetails(t, &tempRes)
	if tempPayload["reason"] != "no_temperature_sensor" {
		t.Fatalf("temp details reason = %v, want no_temperature_sensor", tempPayload["reason"])
	}
}

func TestTemperatureMetric_HuaweiSensorModelBehavior(t *testing.T) {
	item := map[string]interface{}{"name": "设备温度", "type": "snmp", "metric": "temperature"}

	t.Run("S2700-9TP-SI-AC 未配置 CLI 且无温度数据 -> not_applicable", func(t *testing.T) {
		var h handlers.InspectionHandler
		device := &devices.Device{ID: 201, IPAddress: "10.0.10.28", Vendor: "huawei", Model: strPtr("S2700-9TP-SI-AC")}
		result := &inspection.Result{}
		executeSNMPCheckWithDevice(h, context.Background(), result, device, snmpReachableProbe(), &devices.SNMPMetrics{Model: strPtr("S2700-9TP-SI-AC")}, item)
		if result.Status != "not_applicable" {
			t.Fatalf("status = %q, want not_applicable", result.Status)
		}
		if result.ActualValue == nil || *result.ActualValue != "不适用（无温度传感器）" {
			t.Fatalf("actual = %v, want 不适用（无温度传感器）", result.ActualValue)
		}
	})

	t.Run("S2700-9TP-EI-AC 带传感器机型无温度数据 -> 保持 skip", func(t *testing.T) {
		var h handlers.InspectionHandler
		device := &devices.Device{ID: 202, IPAddress: "10.0.10.29", Vendor: "huawei", Model: strPtr("S2700-9TP-EI-AC")}
		result := &inspection.Result{}
		executeSNMPCheckWithDevice(h, context.Background(), result, device, snmpReachableProbe(), &devices.SNMPMetrics{Model: strPtr("S2700-9TP-EI-AC")}, item)
		if result.Status != "skip" {
			t.Fatalf("status = %q, want skip", result.Status)
		}
	})

	t.Run("S5720-36C-EI-AC CLI 回退采集温度成功 -> pass 且注明 cli_fallback", func(t *testing.T) {
		h := handlers.InspectionHandler{
			CLIShellRunner: func(ctx context.Context, target cliconn.Target, commands []string, hostKeys *sshutil.SSHHostKeyStore, timeout time.Duration) ([]string, error) {
				return []string{
					"",
					"Slot 0:\r\nPCB         Sensor    Status      Temp(C)  LowerLimit(C)  UpperLimit(C)\r\nBASE        1         Normal      41       0              75\r\n",
					"",
				}, nil
			},
		}
		device := &devices.Device{
			ID: 203, IPAddress: "10.0.10.30", Vendor: "huawei", Model: strPtr("S5720-36C-EI-AC"),
			SshUsername: strPtr("admin"), SshPassword: strPtr("secret"),
		}
		result := &inspection.Result{}
		executeSNMPCheckWithDevice(h, context.Background(), result, device, snmpReachableProbe(), &devices.SNMPMetrics{Model: strPtr("S5720-36C-EI-AC")}, item)
		if result.Status != "pass" || result.ActualValue == nil || *result.ActualValue != "41.0°C" {
			t.Fatalf("result = (status=%q, actual=%v), want pass / 41.0°C", result.Status, result.ActualValue)
		}
		payload := decodeDetails(t, result)
		if payload["source"] != "cli_fallback" {
			t.Fatalf("details source = %v, want cli_fallback", payload["source"])
		}
	})
}
