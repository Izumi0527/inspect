package devices_test

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/devices/cliconn"
	"github.com/your-org/inspect-system/backend-go/internal/sshutil"
)

func TestParseHuaweiDisplayCPUUsage(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   float64
		wantOK bool
	}{
		{
			name:   "VRP 5.70 S2700 标准输出",
			output: "CPU Usage Statistics as follows:\r\n============================================================\r\nCPU Usage            : 12%     Max: 45%\r\nCPU utilization for five seconds: 12%: one minute: 10%: five minutes: 9%.\r\n",
			want:   12,
			wantOK: true,
		},
		{
			name:   "VRP 5.x 仅 five seconds 行",
			output: "CPU utilization for five seconds: 18.5%: one minute: 15%: five minutes: 14%\r\n",
			want:   18.5,
			wantOK: true,
		},
		{
			name:   "VRP 表格汇总行",
			output: "CpuName   5sec   1min   5min   Max\r\nMPU        23%    20%    19%   45%\r\n",
			want:   23,
			wantOK: true,
		},
		{
			name:   "0% 空载有效",
			output: "CPU Usage            : 0%     Max: 5%\r\n",
			want:   0,
			wantOK: true,
		},
		{
			name:   "超范围 >100 拒绝",
			output: "CPU Usage            : 150%\r\n",
			wantOK: false,
		},
		{
			name:   "负值拒绝",
			output: "CPU Usage            : -3%\r\n",
			wantOK: false,
		},
		{
			name:   "命令不支持报错拒绝",
			output: "Error: Unrecognized command found at '^' position.\r\n",
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := devices.ParseHuaweiDisplayCPUUsage(tc.output)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (got=%v)", ok, tc.wantOK, got)
			}
			if tc.wantOK && (got == nil || math.Abs(*got-tc.want) > 1e-6) {
				t.Fatalf("cpu = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseHuaweiDisplayMemoryUsage(t *testing.T) {
	cases := []struct {
		name      string
		output    string
		wantOK    bool
		wantUsage float64
		wantTotal int64
		wantUsed  int64
	}{
		{
			name:      "VRP 5.70 S2700 bytes 格式",
			output:    "Memory Utilization Statistics at 2026-01-01 12:00:00+08:00\r\n System Total Memory Is: 134217728 bytes\r\n Total Memory Used Is: 56623104 bytes\r\n Memory Using Percentage Is: 42%\r\n",
			wantOK:    true,
			wantUsage: 42,
			wantTotal: 134217728,
			wantUsed:  56623104,
		},
		{
			name:      "Mbytes 单位换算",
			output:    " System Total Memory Is: 128 Mbytes\r\n Total Memory Used Is: 54 Mbytes\r\n Memory Using Percentage Is: 42%\r\n",
			wantOK:    true,
			wantUsage: 42,
			wantTotal: 128 * 1024 * 1024,
			wantUsed:  54 * 1024 * 1024,
		},
		{
			name:      "Kbytes/KB 单位并从容量推导使用率",
			output:    "Total Memory: 1024 KB\r\nUsed Memory: 256 KB\r\n",
			wantOK:    true,
			wantUsage: 25,
			wantTotal: 1024 * 1024,
			wantUsed:  256 * 1024,
		},
		{
			name:      "仅含百分比",
			output:    "Memory Using Percentage Is: 37%\r\n",
			wantOK:    true,
			wantUsage: 37,
		},
		{
			name:   "used > total 一致性校验失败",
			output: " System Total Memory Is: 100 MB\r\n Total Memory Used Is: 120 MB\r\n Memory Using Percentage Is: 80%\r\n",
			wantOK: false,
		},
		{
			name:   "usage > 100 拒绝",
			output: "Memory Using Percentage Is: 105%\r\n",
			wantOK: false,
		},
		{
			name:   "空输出拒绝",
			output: "",
			wantOK: false,
		},
		{
			name:   "Total/Used 百分比行不误解析为字节数",
			output: "Total: 100%\r\nUsed: 42%\r\n",
			wantOK: false,
		},
		{
			name:      "超大 GB 不溢出为负数",
			output:    "System Total Memory Is: 8589934592 GB\r\nMemory Using Percentage Is: 15%\r\n",
			wantOK:    true,
			wantUsage: 15,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			usage, total, used, ok := devices.ParseHuaweiDisplayMemoryUsage(tc.output)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			if usage == nil || math.Abs(*usage-tc.wantUsage) > 1e-6 {
				t.Fatalf("usage = %v, want %v", usage, tc.wantUsage)
			}
			if tc.wantTotal > 0 && (total == nil || *total != tc.wantTotal) {
				t.Fatalf("total = %v, want %d", total, tc.wantTotal)
			}
			if tc.wantTotal == 0 && total != nil {
				t.Fatalf("total = %d, want nil", *total)
			}
			if tc.wantUsed > 0 && (used == nil || *used != tc.wantUsed) {
				t.Fatalf("used = %v, want %d", used, tc.wantUsed)
			}
			if tc.wantUsed == 0 && used != nil {
				t.Fatalf("used = %d, want nil", *used)
			}
		})
	}
}

func TestParseHuaweiDisplayTemperature(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   float64
		wantOK bool
	}{
		{
			name:   "display environment 表格取最大值且不误取上限阈值",
			output: "Environment Information:\r\nSlot 0:\r\nPCB         Sensor    Status      Temp(C)  LowerLimit(C)  UpperLimit(C)\r\nBASE        1         Normal      38       0              75\r\nBASE        2         Normal      43       0              80\r\n",
			want:   43,
			wantOK: true,
		},
		{
			name:   "display temperature all 表格",
			output: "-----------------------------------------------------------------------------\r\nSlot    Card    Sensor  Status       Current(C)   Lower(C)   Upper(C)   Fatal(C)\r\n-----------------------------------------------------------------------------\r\n0       -       1       Normal       35           0          70         80\r\n0       -       2       Normal       46           0          70         80\r\n",
			want:   46,
			wantOK: true,
		},
		{
			name:   "键值对温度格式",
			output: "Current Temperature : 41 C\r\nUpper Limit : 75 C\r\n",
			want:   41,
			wantOK: true,
		},
		{
			name:   "无传感器或占位符过滤",
			output: "Slot    Card    Sensor  Status       Current(C)   Lower(C)   Upper(C)   Fatal(C)\r\n0       -       1       Absent       --           0          70         80\r\n",
			wantOK: false,
		},
		{
			name:   "异常超限 >=150 过滤",
			output: "Current Temperature : 255 C\r\n",
			wantOK: false,
		},
		{
			name:   "命令不支持报错",
			output: "Error: Unrecognized command found at '^' position.\r\n",
			wantOK: false,
		},
		{
			name:   "display environment 含温度表及后续风扇/电源表不误采",
			output: "Slot 0:\r\nPCB         Sensor    Status      Temp(C)  LowerLimit(C)  UpperLimit(C)\r\nBASE        1         Normal      42       0              75\r\n\r\nFan Information:\r\nFanID   Slot   Status   Speed(%)\r\n1       0      Normal   95\r\n\r\nPower Information:\r\nSlot    Status   Voltage(V)\r\n1       Normal   54\r\n",
			want:   42,
			wantOK: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := devices.ParseHuaweiDisplayTemperature(tc.output)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (got=%v)", ok, tc.wantOK, got)
			}
			if tc.wantOK && (got == nil || math.Abs(*got-tc.want) > 1e-6) {
				t.Fatalf("temp = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestIsHuaweiNoTemperatureSensorModel(t *testing.T) {
	cases := []struct {
		vendor string
		model  string
		want   bool
	}{
		{"huawei", "S2700-9TP-SI-AC", true},
		{"huawei", "Quidway S2700-9TP-SI-AC", true},
		{"quidway", "S2700-26TP-SI-AC", true},
		{"huawei", "S2700-18TP-SI", true},
		{"huawei", "S1700-24-AC", true},
		{"huawei", "S1700-52GFR-2P-AC", true},
		{"huawei", "S2700-9TP-EI-AC", false},
		{"huawei", "S2700-26TP-EI-AC", false},
		{"huawei", "S5700-28C-HI", false},
		{"huawei", "S5700-28P-SI-AC", false},
		{"huawei", "S5720-36C-EI-AC", false},
		{"cisco", "S2700-9TP-SI-AC", false},
		{"huawei", "", false},
	}

	for _, tc := range cases {
		if got := devices.IsHuaweiNoTemperatureSensorModel(tc.vendor, tc.model); got != tc.want {
			t.Errorf("IsHuaweiNoTemperatureSensorModel(%q, %q) = %v, want %v", tc.vendor, tc.model, got, tc.want)
		}
	}
}

func TestCollectSystemMetricsViaCLIWithRunner_SingleSession(t *testing.T) {
	var gotCmds []string
	runner := func(ctx context.Context, target cliconn.Target, commands []string, hostKeys *sshutil.SSHHostKeyStore, timeout time.Duration) ([]string, error) {
		gotCmds = append([]string(nil), commands...)
		return []string{
			"",
			"CPU Usage            : 15%     Max: 40%\r\n",
			"System Total Memory Is: 134217728 bytes\r\nTotal Memory Used Is: 67108864 bytes\r\nMemory Using Percentage Is: 50%\r\n",
			"Error: Unrecognized command found at '^' position.\r\n",
			"",
		}, nil
	}
	res, err := devices.CollectSystemMetricsViaCLIWithRunner(
		context.Background(), cliconn.Target{Protocol: "ssh", Host: "10.0.0.1", Port: 22, Username: "admin"},
		"huawei", true, true, true, nil, runner, 5*time.Second,
	)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(gotCmds) != 5 || gotCmds[0] != "screen-length 0 temporary" || gotCmds[1] != "display cpu-usage" || gotCmds[2] != "display memory-usage" {
		t.Fatalf("unexpected commands: %v", gotCmds)
	}
	if res == nil || res.CPUUsage == nil || *res.CPUUsage != 15 || res.MemoryUsage == nil || *res.MemoryUsage != 50 || res.Temperature != nil {
		t.Fatalf("unexpected metrics: %+v", res)
	}
	if res.Sources["cpu"] != "display cpu-usage" || res.Sources["memory"] != "display memory-usage" {
		t.Fatalf("unexpected sources: %+v", res.Sources)
	}
}
