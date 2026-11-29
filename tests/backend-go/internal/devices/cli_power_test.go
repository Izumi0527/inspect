package devices_test

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"gorm.io/datatypes"

	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/devices/cliconn"
	"github.com/your-org/inspect-system/backend-go/internal/sshutil"
)

func TestParseHuaweiDisplayPower(t *testing.T) {
	t.Run("带 Slot 与无 Slot 标准表及全状态映射", func(t *testing.T) {
		output := `
<HUAWEI>display power
---------------------------------------------------------------------------
Slot PowerID  Online   Mode    State      Current(A)  Voltage(V)  Power(W)
---------------------------------------------------------------------------
0    PWR1     Present  AC      Supply     0.52        53.80       28.00
0    PWR2     Absent   --      --         --          --          --
0    PWR3     Present  AC      Sleep      0.00        12.00       0.00
0    PWR4     Present  DC      NotSupply  0.00        0.00        0.00
`
		got := devices.ParseHuaweiDisplayPower(output)
		if len(got) != 4 {
			t.Fatalf("len(got) = %d, want 4: %+v", len(got), got)
		}

		assertComp := func(idx int, wantIndex, wantName string, wantState int64, wantLabel, wantLevel string) {
			t.Helper()
			c := got[idx]
			if c.Kind != "power" || c.Index != wantIndex || c.Name != wantName {
				t.Fatalf("[%d] identity = (%q, %q, %q), want (power, %q, %q)", idx, c.Kind, c.Index, c.Name, wantIndex, wantName)
			}
			if c.State == nil || *c.State != wantState || c.StatusLabel != wantLabel || c.StatusLevel != wantLevel {
				t.Fatalf("[%d] status = (%v, %q, %q), want (%d, %q, %q)", idx, c.State, c.StatusLabel, c.StatusLevel, wantState, wantLabel, wantLevel)
			}
		}

		assertComp(0, "0.PWR1", "槽位 0 · PWR1", 1, "正常供电", "normal")
		assertComp(1, "0.PWR2", "槽位 0 · PWR2", 4, "未安装", "unknown")
		assertComp(2, "0.PWR3", "槽位 0 · PWR3", 3, "休眠/备用", "warning")
		assertComp(3, "0.PWR4", "槽位 0 · PWR4", 2, "未供电/异常", "critical")
	})

	t.Run("无 Slot 简表与数字 PowerID 兼容并跳过报错行", func(t *testing.T) {
		output := `
display power
      ^
Error: Unrecognized command found at '^' position.
Wrong parameter found at '^' position.
-----------------------------------------------------
PowerID   Online    Mode   State
-----------------------------------------------------
PWR1      Present   AC     Supply
1         Present   AC     Normal
2         Present   AC     Abnormal
3         Present   AC     Standby
4         NotPresent --    --
`
		got := devices.ParseHuaweiDisplayPower(output)
		if len(got) != 5 {
			t.Fatalf("len(got) = %d, want 5: %+v", len(got), got)
		}
		if got[0].Index != "PWR1" || *got[0].State != 1 || got[0].StatusLevel != "normal" {
			t.Fatalf("got[0] = %+v", got[0])
		}
		if got[1].Index != "1" || got[1].Name != "电源 1" || *got[1].State != 1 {
			t.Fatalf("got[1] = %+v", got[1])
		}
		if got[2].StatusLevel != "critical" || *got[2].State != 2 {
			t.Fatalf("got[2] = %+v", got[2])
		}
		if got[3].StatusLevel != "warning" || *got[3].State != 3 {
			t.Fatalf("got[3] = %+v", got[3])
		}
		if got[4].StatusLevel != "unknown" || *got[4].State != 4 {
			t.Fatalf("got[4] = %+v", got[4])
		}
	})

	t.Run("仅报错输出时返回空", func(t *testing.T) {
		output := `
display power
^
Error: Unrecognized command found at '^' position.
`
		if got := devices.ParseHuaweiDisplayPower(output); len(got) != 0 {
			t.Fatalf("期望返回空切片，实际 %+v", got)
		}
	})
}

func TestParseHuaweiDisplayDevicePower(t *testing.T) {
	t.Run("优先级1：独立 PWR 子行与缩进继承 Slot", func(t *testing.T) {
		output := `
S5720-36C-EI-AC's Device status:
Slot  Sub  Type               Online    Power      Register     Status   Role
--------------------------------------------------------------------------------------
0     -    S5720-36C-EI-AC    Present   PowerOn    Registered   Normal   Master
      PWR1 POWER              Present   PowerOn    Registered   Normal   NA
      PWR2 POWER              Absent    PowerOff   Unregistered NA       NA
1     PWR1 PAC600S12-CB       Present   PowerOff   Registered   Abnormal NA
      FAN1 FAN                Present   PowerOn    Registered   Normal   NA
`
		got := devices.ParseHuaweiDisplayDevicePower(output)
		if len(got) != 3 {
			t.Fatalf("len(got) = %d, want 3 (should not include main slot row or FAN): %+v", len(got), got)
		}
		if got[0].Index != "0.PWR1" || got[0].Name != "槽位 0 · PWR1" || *got[0].State != 1 || got[0].StatusLevel != "normal" {
			t.Fatalf("got[0] = %+v", got[0])
		}
		if got[1].Index != "0.PWR2" || got[1].Name != "槽位 0 · PWR2" || *got[1].State != 4 || got[1].StatusLevel != "unknown" {
			t.Fatalf("got[1] = %+v", got[1])
		}
		if got[2].Index != "1.PWR1" || got[2].Name != "槽位 1 · PWR1" || *got[2].State != 2 || got[2].StatusLevel != "critical" {
			t.Fatalf("got[2] = %+v", got[2])
		}
	})

	t.Run("优先级2：S5720S-52P-LI-AC 等固定内置电源主槽位行", func(t *testing.T) {
		output := `
<S5720S-52P-LI-AC>display device
S5720S-52P-LI-AC's Device status:
Slot  Sub  Type               Online    Power      Register     Status   Role
--------------------------------------------------------------------------------------
0     -    S5720S-52P-LI-AC   Present   PowerOn    Registered   Normal   Master
1     -    S5720-28P-PWR-LI-AC Present  PowerOff   Registered   Abnormal Standby
`
		got := devices.ParseHuaweiDisplayDevicePower(output)
		if len(got) != 2 {
			t.Fatalf("len(got) = %d, want 2: %+v", len(got), got)
		}
		if got[0].Index != "slot-0-builtin" || got[0].Name != "槽位 0 · 内置电源" || *got[0].State != 1 || got[0].StatusLevel != "normal" {
			t.Fatalf("got[0] = %+v", got[0])
		}
		if got[1].Index != "slot-1-builtin" || got[1].Name != "槽位 1 · 内置电源" || *got[1].State != 2 || got[1].StatusLevel != "critical" {
			t.Fatalf("got[1] = %+v", got[1])
		}
	})

	t.Run("可插拔机型 S5720-36C-EI-AC 无 PWR 子行时不生成 slot-0-builtin", func(t *testing.T) {
		output := `
<S5720-36C-EI-AC>display device
Slot  Sub  Type               Online    Power      Register     Status   Role
--------------------------------------------------------------------------------------
0     -    S5720-36C-EI-AC    Present   PowerOn    Registered   Normal   Master
`
		if got := devices.ParseHuaweiDisplayDevicePower(output); len(got) != 0 {
			t.Fatalf("可插拔机型无 PWR 子行时不应误生 builtin 电源，实际 %+v", got)
		}
	})

	t.Run("报错回显不产生误判", func(t *testing.T) {
		output := `
Error: Wrong parameter found at '^' position.
^
`
		if got := devices.ParseHuaweiDisplayDevicePower(output); len(got) != 0 {
			t.Fatalf("got = %+v, want empty", got)
		}
	})
}

func TestParseH3CDisplayPower(t *testing.T) {
	output := `
<H3C>display power
Slot 1:
 PowerID State     Mode      Current(A)  Voltage(V)  Power(W)
 ------------------------------------------------------------
 1       Normal    AC        1.20        12.00       14.40
 2       Fault     AC        0.00        0.00        0.00
 3       Absent    --        --          --          --
 4       Active    DC        2.00        12.00       24.00
Chassis 2:
 PowerID State     Mode      Current(A)  Voltage(V)  Power(W)
 ------------------------------------------------------------
 1       Standby   AC        0.00        12.00       0.00
 2       NotSupply AC        0.00        0.00        0.00
`
	got := devices.ParseH3CDisplayPower(output)
	if len(got) != 6 {
		t.Fatalf("len(got) = %d, want 6: %+v", len(got), got)
	}
	if *got[0].State != 1 || got[0].StatusLevel != "normal" {
		t.Fatalf("got[0] = %+v", got[0])
	}
	if *got[1].State != 2 || got[1].StatusLevel != "critical" {
		t.Fatalf("got[1] = %+v", got[1])
	}
	if *got[2].State != 4 || got[2].StatusLevel != "unknown" {
		t.Fatalf("got[2] = %+v", got[2])
	}
	if *got[3].State != 1 || got[3].StatusLevel != "normal" {
		t.Fatalf("got[3] = %+v", got[3])
	}
	if got[4].Index != "2.1" || *got[4].State != 3 || got[4].StatusLevel != "warning" {
		t.Fatalf("Chassis 2 Standby got[4] = %+v", got[4])
	}
	if got[5].Index != "2.2" || *got[5].State != 2 || got[5].StatusLevel != "critical" {
		t.Fatalf("Chassis 2 NotSupply got[5] = %+v", got[5])
	}
}

func TestIsHuaweiBuiltinFixedPowerModel(t *testing.T) {
	cases := []struct {
		vendor string
		model  string
		want   bool
	}{
		{"huawei", "S5720S-52P-LI-AC", true},
		{"Huawei", "S5720-28P-LI-AC", true},
		{"futurematrix", "S5720-12TP-LI-AC", true},
		{"FutureMatrix", "S5700S-28P-LI-AC", true},
		{"huawei", "S5700-24TP-LI-AC", true},
		{"huawei", "S5735S-L24T4S-A1", true},
		{"huawei", "S5735-L48T4S-A", true},
		{"huawei", "S2700-9TP-LI-AC", true},
		{"huawei", "S2720-28TP-PWR-LI-AC", true},
		{"huawei", "S2750-20TP-LI-AC", true},
		{"huawei", "S3700-28TP-LI-AC", true},
		{"huawei", "S300-24T4S", true},
		{"huawei", "Huawei S5720S-52P-LI-AC", true},
		// 排除可插拔电源 / 框式机型
		{"huawei", "S5720-36C-EI-AC", false},
		{"huawei", "S5720-28X-SI-AC", false},
		{"huawei", "S5720-52X-HI-AC", false},
		{"huawei", "S5736-S24T4XC", false},
		{"futurematrix", "S5736-S24T4XC", false},
		{"huawei", "S5731-S24T4X", false},
		{"huawei", "S5732-H24S6Q", false},
		{"huawei", "S6720-30C-EI-24S-AC", false},
		{"huawei", "S6730-H24X6C", false},
		{"huawei", "S7706", false},
		{"huawei", "S9706", false},
		{"huawei", "S12708", false},
		// 非华为家族不命中
		{"h3c", "S5720S-52P-LI-AC", false},
		{"cisco", "S5720S-52P-LI-AC", false},
		{"huawei", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.vendor+"_"+tc.model, func(t *testing.T) {
			if got := devices.IsHuaweiBuiltinFixedPowerModel(tc.vendor, tc.model); got != tc.want {
				t.Fatalf("IsHuaweiBuiltinFixedPowerModel(%q, %q) = %v, want %v", tc.vendor, tc.model, got, tc.want)
			}
		})
	}
}

func TestBuildDeviceCLITarget(t *testing.T) {
	if _, ok := devices.BuildDeviceCLITarget(nil); ok {
		t.Fatal("nil device 应返回 false")
	}
	if _, ok := devices.BuildDeviceCLITarget(&devices.Device{IPAddress: "  "}); ok {
		t.Fatal("空 IP 应返回 false")
	}
	if _, ok := devices.BuildDeviceCLITarget(&devices.Device{
		IPAddress:   "10.0.0.1",
		CliProtocol: strPtr("none"),
		SshUsername: strPtr("admin"),
	}); ok {
		t.Fatal("cli_protocol=none 应返回 false")
	}
	if _, ok := devices.BuildDeviceCLITarget(&devices.Device{
		IPAddress:      "10.0.0.1",
		CliProtocol:    strPtr("ssh"),
		TelnetUsername: strPtr("telnet_user"),
	}); ok {
		t.Fatal("显式 ssh 但缺少 SshUsername 不得回退 telnet")
	}

	rawTags, _ := json.Marshal(map[string]interface{}{
		"cli_config": map[string]interface{}{
			"ssh_config": map[string]interface{}{
				"use_key_auth":   true,
				"private_key":    "FAKE_PRIVATE_KEY",
				"key_passphrase": "pass",
			},
		},
	})
	sshTarget, ok := devices.BuildDeviceCLITarget(&devices.Device{
		ID:          42,
		IPAddress:   "10.0.0.2",
		SshUsername: strPtr("ops"),
		SshPassword: strPtr("pw"),
		Tags:        datatypes.JSON(rawTags),
	})
	if !ok {
		t.Fatal("有 SshUsername 时应推断 ssh")
	}
	if sshTarget.Protocol != "ssh" || sshTarget.Port != 22 || sshTarget.DeviceID != 42 ||
		sshTarget.PrivateKey != "FAKE_PRIVATE_KEY" || sshTarget.KeyPassphrase != "pass" {
		t.Fatalf("sshTarget = %+v", sshTarget)
	}

	telnetTarget, ok := devices.BuildDeviceCLITarget(&devices.Device{
		ID:             43,
		IPAddress:      "10.0.0.3",
		TelnetUsername: strPtr("tuser"),
		TelnetPassword: strPtr("tpw"),
		EnablePassword: strPtr("epw"),
		TelnetPort:     intPtr(2323),
	})
	if !ok {
		t.Fatal("空 SshUsername 且有 TelnetUsername 时应推断 telnet")
	}
	if telnetTarget.Protocol != "telnet" || telnetTarget.Port != 2323 ||
		telnetTarget.EnablePassword != "epw" || telnetTarget.Password != "tpw" {
		t.Fatalf("telnetTarget = %+v", telnetTarget)
	}
}

func TestCollectPowerComponentsViaCLI(t *testing.T) {
	dev := &devices.Device{
		ID:          10,
		IPAddress:   "10.0.0.10",
		Vendor:      "huawei",
		SshUsername: strPtr("admin"),
		SshPassword: strPtr("pw"),
	}

	t.Run("华为优先使用 display power，display power 报错时回退 display device", func(t *testing.T) {
		var gotCmds []string
		runner := func(ctx context.Context, target cliconn.Target, commands []string, hostKeys *sshutil.SSHHostKeyStore, timeout time.Duration) ([]string, error) {
			gotCmds = append([]string(nil), commands...)
			return []string{
				"",
				"Error: Unrecognized command found at '^' position.",
				"0 - S5720S-52P-LI-AC Present PowerOn Registered Normal Master\n",
			}, nil
		}

		comps, source, err := devices.CollectPowerComponentsViaCLI(context.Background(), dev, "futurematrix", nil, runner, 5*time.Second)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(gotCmds) != 3 || gotCmds[0] != "screen-length 0 temporary" || gotCmds[1] != "display power" || gotCmds[2] != "display device" {
			t.Fatalf("commands = %v", gotCmds)
		}
		if source != "display device" || len(comps) != 1 || comps[0].Index != "slot-0-builtin" {
			t.Fatalf("source=%q comps=%+v", source, comps)
		}
	})

	t.Run("display power 有效时优先返回 display power", func(t *testing.T) {
		runner := func(ctx context.Context, target cliconn.Target, commands []string, hostKeys *sshutil.SSHHostKeyStore, timeout time.Duration) ([]string, error) {
			return []string{
				"",
				"0 PWR1 Present AC Supply 1.0 12.0 12.0\n",
				"0 - S5720-36C-EI-AC Present PowerOn Registered Normal Master\n",
			}, nil
		}
		comps, source, err := devices.CollectPowerComponentsViaCLI(context.Background(), dev, "huawei", nil, runner, 5*time.Second)
		if err != nil || source != "display power" || len(comps) != 1 || comps[0].Index != "0.PWR1" {
			t.Fatalf("err=%v source=%q comps=%+v", err, source, comps)
		}
	})

	t.Run("H3C 白名单命令与解析", func(t *testing.T) {
		var gotCmds []string
		runner := func(ctx context.Context, target cliconn.Target, commands []string, hostKeys *sshutil.SSHHostKeyStore, timeout time.Duration) ([]string, error) {
			gotCmds = append([]string(nil), commands...)
			return []string{"", "1 Normal AC 1.0 12.0 12.0\n"}, nil
		}
		comps, source, err := devices.CollectPowerComponentsViaCLI(context.Background(), dev, "h3c", nil, runner, 5*time.Second)
		if err != nil || source != "display power" || len(comps) != 1 || *comps[0].State != 1 {
			t.Fatalf("err=%v source=%q comps=%+v", err, source, comps)
		}
		if len(gotCmds) != 2 || gotCmds[0] != "screen-length disable" || gotCmds[1] != "display power" {
			t.Fatalf("h3c commands = %v", gotCmds)
		}
	})

	t.Run("未支持厂商不调用 runner 直接返回空", func(t *testing.T) {
		called := false
		runner := func(ctx context.Context, target cliconn.Target, commands []string, hostKeys *sshutil.SSHHostKeyStore, timeout time.Duration) ([]string, error) {
			called = true
			return nil, nil
		}
		comps, source, err := devices.CollectPowerComponentsViaCLI(context.Background(), dev, "cisco", nil, runner, 5*time.Second)
		if called || err != nil || source != "" || len(comps) != 0 {
			t.Fatalf("called=%v err=%v source=%q comps=%+v", called, err, source, comps)
		}
	})
}

func TestRunShellCommands_SSHAndTelnet(t *testing.T) {
	t.Run("不支持的协议返回明确 error", func(t *testing.T) {
		_, err := cliconn.RunShellCommands(context.Background(), cliconn.Target{Protocol: "rdp"}, []string{"display power"}, nil, time.Second)
		if err == nil {
			t.Fatal("不支持协议应报错")
		}
	})

	t.Run("SSH PTY+Shell 顺序切分并发送 quit", func(t *testing.T) {
		var sawQuit bool
		var mu sync.Mutex
		addr, cleanup := startFakeSSHServer(t, true, func(cmd string) string {
			switch cmd {
			case "screen-length 0 temporary":
				return "Info: The configuration takes effect on the current user terminal interface.\r\n"
			case "display power":
				return "PWR1 Present AC Supply\r\n"
			default:
				return ""
			}
		}, &sawQuit, &mu)
		defer cleanup()

		host, portStr, _ := net.SplitHostPort(addr)
		port, _ := strconv.Atoi(portStr)
		outputs, err := cliconn.RunShellCommands(context.Background(), cliconn.Target{
			Protocol: "ssh",
			Host:     host,
			Port:     port,
			Username: "admin",
			Password: "secret",
		}, []string{"screen-length 0 temporary", "display power"}, nil, 5*time.Second)
		if err != nil {
			t.Fatalf("RunShellCommands(ssh) error = %v", err)
		}
		if len(outputs) != 2 || !strings.Contains(outputs[1], "PWR1 Present AC Supply") {
			t.Fatalf("outputs = %#v", outputs)
		}
		mu.Lock()
		quitted := sawQuit
		mu.Unlock()
		if !quitted {
			t.Fatal("SSH shell 结束前应发送 quit")
		}
	})

	t.Run("SSH PTY 拒绝时回退 CombinedOutput 并容错跳过 screen-length", func(t *testing.T) {
		var mu sync.Mutex
		var unused bool
		addr, cleanup := startFakeSSHServer(t, false, func(cmd string) string {
			if cmd == "display device" {
				return "0 - S5720S-52P-LI-AC Present PowerOn Registered Normal Master\n"
			}
			return ""
		}, &unused, &mu)
		defer cleanup()

		host, portStr, _ := net.SplitHostPort(addr)
		port, _ := strconv.Atoi(portStr)
		outputs, err := cliconn.RunShellCommands(context.Background(), cliconn.Target{
			Protocol: "ssh",
			Host:     host,
			Port:     port,
			Username: "admin",
			Password: "secret",
		}, []string{"screen-length 0 temporary", "display device"}, nil, 5*time.Second)
		if err != nil {
			t.Fatalf("fallback RunShellCommands error = %v", err)
		}
		if len(outputs) != 2 || !strings.Contains(outputs[1], "S5720S-52P-LI-AC") {
			t.Fatalf("outputs = %#v", outputs)
		}
	})

	t.Run("Telnet IAC 剥离、标记切分与 quit", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()

		var sawQuit bool
		var mu sync.Mutex
		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			// 发送带 Telnet IAC 协商序列的登录提示
			_, _ = conn.Write([]byte{0xFF, 0xFD, 0x01})
			_, _ = conn.Write([]byte("Username:"))
			r := bufio.NewReader(conn)
			_, _ = r.ReadString('\n')
			_, _ = conn.Write([]byte("Password:"))
			_, _ = r.ReadString('\n')
			_, _ = conn.Write([]byte("\r\n<HUAWEI>"))
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					return
				}
				trimmed := strings.TrimSpace(line)
				switch {
				case trimmed == "quit":
					mu.Lock()
					sawQuit = true
					mu.Unlock()
					return
				case strings.HasPrefix(trimmed, "echo "):
					_, _ = conn.Write([]byte(trimmed + "\r\n<HUAWEI>"))
				case trimmed == "display power":
					_, _ = conn.Write([]byte{0xFF, 0xFB, 0x03})
					_, _ = conn.Write([]byte("0 PWR1 Present AC Supply\r\n"))
				}
			}
		}()

		host, portStr, _ := net.SplitHostPort(ln.Addr().String())
		port, _ := strconv.Atoi(portStr)
		outputs, err := cliconn.RunShellCommands(context.Background(), cliconn.Target{
			Protocol: "telnet",
			Host:     host,
			Port:     port,
			Username: "admin",
			Password: "secret",
		}, []string{"screen-length 0 temporary", "display power"}, nil, 5*time.Second)
		if err != nil {
			t.Fatalf("RunShellCommands(telnet) error = %v", err)
		}
		if len(outputs) != 2 || !strings.Contains(outputs[1], "0 PWR1 Present AC Supply") {
			t.Fatalf("telnet outputs = %#v", outputs)
		}
		mu.Lock()
		quitted := sawQuit
		mu.Unlock()
		if !quitted {
			t.Fatal("Telnet 结束前应发送 quit")
		}
	})

	t.Run("256KB 输出上限拦截防 OOM", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()

		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = conn.Write([]byte("Username:"))
			r := bufio.NewReader(conn)
			_, _ = r.ReadString('\n')
			_, _ = conn.Write([]byte("Password:"))
			_, _ = r.ReadString('\n')
			_, _ = conn.Write([]byte("<HUAWEI>"))
			_, _ = r.ReadString('\n')
			flood := strings.Repeat("A", 300*1024)
			_, _ = conn.Write([]byte(flood))
			_, _ = io.Copy(io.Discard, r)
		}()

		host, portStr, _ := net.SplitHostPort(ln.Addr().String())
		port, _ := strconv.Atoi(portStr)
		_, err = cliconn.RunShellCommands(context.Background(), cliconn.Target{
			Protocol: "telnet",
			Host:     host,
			Port:     port,
			Username: "admin",
			Password: "secret",
		}, []string{"display power"}, nil, 3*time.Second)
		if err == nil || !strings.Contains(err.Error(), "上限") {
			t.Fatalf("超过 256KB 应返回上限错误，实际: %v", err)
		}
	})

	t.Run("慢响应 SSH 命令（60ms 延迟）完整返回不被提前截断", func(t *testing.T) {
		var sawQuit bool
		var mu sync.Mutex
		addr, cleanup := startFakeSSHServer(t, true, func(cmd string) string {
			switch cmd {
			case "screen-length 0 temporary":
				return "Info: ok\r\n<HUAWEI>"
			case "display power":
				time.Sleep(60 * time.Millisecond)
				return "0 PWR1 Present AC Supply\r\n<HUAWEI>"
			default:
				return ""
			}
		}, &sawQuit, &mu)
		defer cleanup()

		host, portStr, _ := net.SplitHostPort(addr)
		port, _ := strconv.Atoi(portStr)
		outputs, err := cliconn.RunShellCommands(context.Background(), cliconn.Target{
			Protocol: "ssh",
			Host:     host,
			Port:     port,
			Username: "admin",
			Password: "secret",
		}, []string{"screen-length 0 temporary", "display power"}, nil, 5*time.Second)
		if err != nil {
			t.Fatalf("RunShellCommands(slow ssh) error = %v", err)
		}
		if len(outputs) != 2 || !strings.Contains(outputs[1], "0 PWR1 Present AC Supply") {
			t.Fatalf("慢响应输出被截断: %#v", outputs)
		}
	})

	t.Run("ssh.ECHO=0 无回显模式（echo 不回显 marker）1s 内完成不挂起", func(t *testing.T) {
		var sawQuit bool
		var mu sync.Mutex
		addr, cleanup := startFakeSSHServer(t, true, func(cmd string) string {
			switch {
			case cmd == "screen-length 0 temporary":
				return "\r\n<HUAWEI>"
			case cmd == "display power":
				return "0 PWR1 Present AC Supply\r\n<HUAWEI>"
			case strings.HasPrefix(cmd, "echo "):
				return "\r\nError: Unrecognized command\r\n<HUAWEI>"
			default:
				return ""
			}
		}, &sawQuit, &mu)
		defer cleanup()

		host, portStr, _ := net.SplitHostPort(addr)
		port, _ := strconv.Atoi(portStr)
		start := time.Now()
		outputs, err := cliconn.RunShellCommands(context.Background(), cliconn.Target{
			Protocol: "ssh",
			Host:     host,
			Port:     port,
			Username: "admin",
			Password: "secret",
		}, []string{"screen-length 0 temporary", "display power"}, nil, 5*time.Second)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("RunShellCommands(no-echo) error = %v", err)
		}
		if elapsed >= time.Second {
			t.Fatalf("无回显模式耗时 %v >= 1s，可能存在挂起", elapsed)
		}
		if len(outputs) != 2 || !strings.Contains(outputs[1], "0 PWR1 Present AC Supply") {
			t.Fatalf("无回显模式 outputs = %#v", outputs)
		}
	})

	t.Run("Telnet 用户名或密码含 CR/LF 被 telnetLogin 拒绝", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				_ = conn.Close()
			}
		}()

		host, portStr, _ := net.SplitHostPort(ln.Addr().String())
		port, _ := strconv.Atoi(portStr)

		for _, tc := range []struct {
			name string
			user string
			pass string
		}{
			{"用户名含换行", "admin\r\ndisplay version", "secret"},
			{"密码含换行", "admin", "secret\nquit"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := cliconn.RunShellCommands(context.Background(), cliconn.Target{
					Protocol: "telnet",
					Host:     host,
					Port:     port,
					Username: tc.user,
					Password: tc.pass,
				}, []string{"display power"}, nil, 2*time.Second)
				if err == nil || !strings.Contains(err.Error(), "非法控制字符") {
					t.Fatalf("含 CR/LF 凭据应被拒绝，实际 err=%v", err)
				}
			})
		}
	})
}

func startFakeSSHServer(
	t *testing.T,
	allowPTY bool,
	onCmd func(cmd string) string,
	sawQuit *bool,
	mu *sync.Mutex,
) (string, func()) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "admin" && string(pass) == "secret" {
				return nil, nil
			}
			return nil, fmt.Errorf("unauthorized")
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleFakeSSHConn(conn, cfg, allowPTY, onCmd, sawQuit, mu)
		}
	}()

	return ln.Addr().String(), func() {
		_ = ln.Close()
		wg.Wait()
	}
}

func handleFakeSSHConn(
	conn net.Conn,
	cfg *ssh.ServerConfig,
	allowPTY bool,
	onCmd func(cmd string) string,
	sawQuit *bool,
	mu *sync.Mutex,
) {
	defer conn.Close()
	_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)

	for newCh := range chans {
		if newCh.ChannelType() != "session" {
			_ = newCh.Reject(ssh.UnknownChannelType, "unknown")
			continue
		}
		ch, requests, err := newCh.Accept()
		if err != nil {
			continue
		}
		go func(channel ssh.Channel, in <-chan *ssh.Request) {
			defer channel.Close()
			for req := range in {
				switch req.Type {
				case "pty-req":
					_ = req.Reply(allowPTY, nil)
				case "shell":
					_ = req.Reply(allowPTY, nil)
					if allowPTY {
						_, _ = io.WriteString(channel, "<HUAWEI>")
						r := bufio.NewReader(channel)
						for {
							line, err := r.ReadString('\n')
							if err != nil {
								return
							}
							trimmed := strings.TrimSpace(line)
							if trimmed == "quit" {
								mu.Lock()
								*sawQuit = true
								mu.Unlock()
								return
							}
							if out := onCmd(trimmed); out != "" {
								_, _ = io.WriteString(channel, out)
								continue
							}
							if strings.HasPrefix(trimmed, "echo ") {
								_, _ = io.WriteString(channel, trimmed+"\r\n<HUAWEI>")
								continue
							}
						}
					}
				case "exec":
					if len(req.Payload) < 4 {
						_ = req.Reply(false, nil)
						return
					}
					cmdLen := int(req.Payload[0])<<24 | int(req.Payload[1])<<16 | int(req.Payload[2])<<8 | int(req.Payload[3])
					cmd := ""
					if len(req.Payload) >= 4+cmdLen {
						cmd = string(req.Payload[4 : 4+cmdLen])
					}
					_ = req.Reply(true, nil)
					if strings.HasPrefix(cmd, "screen-length") {
						_, _ = channel.SendRequest("exit-status", false, []byte{0, 0, 0, 1})
						return
					}
					_, _ = io.WriteString(channel, onCmd(cmd))
					_, _ = channel.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
					return
				default:
					_ = req.Reply(false, nil)
				}
			}
		}(ch, requests)
	}
}
