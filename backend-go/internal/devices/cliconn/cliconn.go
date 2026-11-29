// Package cliconn 提供设备 CLI（SSH/Telnet）连接测试能力。
// 仅验证"能连上并完成登录认证"，不执行任何业务命令，供编辑设备弹窗的"测试连接"使用。
package cliconn

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/your-org/inspect-system/backend-go/internal/sshutil"
)

// Target CLI 连接测试目标参数（取自编辑弹窗当前填写值，不依赖已保存设备）。
type Target struct {
	// DeviceID 台账设备 ID；>0 时对该连接做 TOFU 主机密钥校验（编辑已存在设备），
	// 0 表示无设备上下文（新增设备的连接测试），跳过校验。
	DeviceID       int
	Protocol       string // "ssh" | "telnet"
	Host           string
	Port           int
	Username       string
	Password       string
	EnablePassword string // telnet 特权密码（可选）
	PrivateKey     string // SSH 私钥内容（可选，密钥认证；与 Password 可并存，私钥优先尝试）
	KeyPassphrase  string // SSH 私钥口令（可选，仅配合 PrivateKey 使用）
}

// Result 连接测试结果。
type Result struct {
	Success   bool   `json:"success"`
	Message   string `json:"message"`
	LatencyMs int64  `json:"latency_ms"`
}

// TestConnection 按协议验证 SSH/Telnet 登录连通性（仅建立连接并完成认证，不执行业务命令）。
// hostKeys 非 nil 且 target.DeviceID>0 时，SSH 连接走 TOFU 主机密钥校验——
// 与日志采集/配置备份/巡检同一实现，防止凭据被伪装设备收割。
func TestConnection(ctx context.Context, target Target, hostKeys *sshutil.SSHHostKeyStore, timeout time.Duration) Result {
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	start := time.Now()

	var err error
	switch strings.ToLower(strings.TrimSpace(target.Protocol)) {
	case "ssh":
		err = testSSH(ctx, target, hostKeys, timeout)
	case "telnet":
		err = testTelnet(ctx, target, timeout)
	default:
		return Result{Success: false, Message: fmt.Sprintf("不支持的协议: %q", target.Protocol)}
	}

	latency := time.Since(start).Milliseconds()
	if err != nil {
		return Result{Success: false, Message: err.Error(), LatencyMs: latency}
	}
	return Result{Success: true, Message: "连接成功", LatencyMs: latency}
}

// dialSSHClient 建立到目标的 SSH 客户端连接（含老旧网络设备算法兼容，
// 认证方式由已配置凭据决定：私钥优先、密码兜底，见 sshutil.BuildAuthMethods；
// 主机密钥校验见 sshutil.HostKeyCallbackFor）。
// 调用方负责 Close 返回的 client（其 Close 会一并关闭底层 TCP 连接）。
func dialSSHClient(ctx context.Context, target Target, hostKeys *sshutil.SSHHostKeyStore, timeout time.Duration) (*ssh.Client, error) {
	auth, err := sshutil.BuildAuthMethods(target.Password, target.PrivateKey, target.KeyPassphrase)
	if err != nil {
		return nil, err
	}
	config := &ssh.ClientConfig{
		// 兼容华为/H3C 等老旧网络设备的密钥交换/加密/MAC 算法（Go 默认禁用部分旧算法）
		Config:          sshutil.LegacyAlgorithms(),
		User:            target.Username,
		Auth:            auth,
		HostKeyCallback: sshutil.HostKeyCallbackFor(hostKeys, target.DeviceID, nil),
		Timeout:         timeout,
	}
	address := net.JoinHostPort(target.Host, strconv.Itoa(target.Port))

	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("TCP 连接失败: %v", err)
	}
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()

	clientConn, chans, reqs, err := ssh.NewClientConn(conn, address, config)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("SSH 认证失败: %v", err)
	}
	return ssh.NewClient(clientConn, chans, reqs), nil
}

func testSSH(ctx context.Context, target Target, hostKeys *sshutil.SSHHostKeyStore, timeout time.Duration) error {
	client, err := dialSSHClient(ctx, target, hostKeys, timeout)
	if err != nil {
		return err
	}
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return fmt.Errorf("SSH 会话建立失败: %v", err)
	}
	_ = session.Close()
	return nil
}

// RunCommand 建立 SSH 连接并执行单条命令，返回合并输出（stdout+stderr）。
// 仅供巡检按检查项配置采集只读命令输出使用；复用 LegacyAlgorithms 兼容老旧网络设备，
// hostKeys 与 target.DeviceID 提供时同走 TOFU 主机密钥校验。
func RunCommand(ctx context.Context, target Target, command string, hostKeys *sshutil.SSHHostKeyStore, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if strings.ToLower(strings.TrimSpace(target.Protocol)) != "ssh" {
		return "", fmt.Errorf("仅支持通过 SSH 执行命令，当前协议: %q", target.Protocol)
	}

	client, err := dialSSHClient(ctx, target, hostKeys, timeout)
	if err != nil {
		return "", err
	}
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return "", fmt.Errorf("SSH 会话建立失败: %v", err)
	}
	defer session.Close()

	out, err := session.CombinedOutput(command)
	if err != nil {
		return string(out), fmt.Errorf("命令执行失败: %v", err)
	}
	return string(out), nil
}

func testTelnet(ctx context.Context, target Target, timeout time.Duration) error {
	address := fmt.Sprintf("%s:%d", target.Host, target.Port)
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("TCP 连接失败: %v", err)
	}
	defer conn.Close()

	done := make(chan error, 1)
	go func() { done <- telnetLogin(conn, target, timeout) }()

	select {
	case <-ctx.Done():
		return fmt.Errorf("连接超时")
	case e := <-done:
		return e
	}
}

func hasControlBreak(s string) bool {
	return strings.ContainsAny(s, "\r\n\x00")
}

// telnetLogin 完成 telnet 登录验证（用户名/密码 → 提示符），不执行业务命令。
func telnetLogin(conn net.Conn, target Target, timeout time.Duration) error {
	if hasControlBreak(target.Username) || hasControlBreak(target.Password) || hasControlBreak(target.EnablePassword) {
		return fmt.Errorf("Telnet 凭据包含非法控制字符")
	}
	readTimeout := min(5*time.Second, timeout)
	buf := make([]byte, 4096)
	deadline := time.Now().Add(timeout)

	readUntil := func(prompts ...string) (string, string, error) {
		var acc strings.Builder
		for {
			if time.Now().After(deadline) {
				return acc.String(), "", fmt.Errorf("等待提示符超时")
			}
			_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
			n, err := conn.Read(buf)
			if n > 0 {
				acc.Write(stripIAC(buf[:n]))
				cur := strings.ToLower(acc.String())
				for _, p := range prompts {
					if strings.Contains(cur, strings.ToLower(p)) {
						return acc.String(), p, nil
					}
				}
			}
			if err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					if time.Now().After(deadline) {
						return acc.String(), "", fmt.Errorf("等待提示符超时")
					}
					continue
				}
				return acc.String(), "", fmt.Errorf("读取失败: %v", err)
			}
		}
	}
	writeLine := func(s string) error {
		_, err := conn.Write([]byte(s + "\r\n"))
		return err
	}

	// 等待登录提示
	_, matched, err := readUntil("username:", "login:", "password:")
	if err != nil {
		return fmt.Errorf("未收到登录提示: %v", err)
	}
	// 先出现用户名提示则发送用户名，再等密码提示
	if strings.Contains(strings.ToLower(matched), "username") || strings.Contains(strings.ToLower(matched), "login") {
		if err := writeLine(target.Username); err != nil {
			return fmt.Errorf("发送用户名失败: %v", err)
		}
		if _, _, err := readUntil("password:"); err != nil {
			return fmt.Errorf("未收到密码提示: %v", err)
		}
	}
	// 发送密码并判断登录结果
	if err := writeLine(target.Password); err != nil {
		return fmt.Errorf("发送密码失败: %v", err)
	}
	out, _, err := readUntil(">", "#", "denied", "failed", "invalid", "incorrect")
	if err != nil {
		return fmt.Errorf("登录验证失败: %v", err)
	}
	low := strings.ToLower(out)
	if strings.Contains(low, "denied") || strings.Contains(low, "failed") ||
		strings.Contains(low, "invalid") || strings.Contains(low, "incorrect") {
		return fmt.Errorf("认证失败：用户名或密码错误")
	}
	return nil
}

// stripIAC 去除 telnet IAC 协议控制序列，避免污染提示符匹配。
func stripIAC(data []byte) []byte {
	out := make([]byte, 0, len(data))
	i := 0
	for i < len(data) {
		if data[i] == 0xFF && i+1 < len(data) {
			switch data[i+1] {
			case 0xFB, 0xFC, 0xFD, 0xFE: // WILL/WONT/DO/DONT
				if i+2 < len(data) {
					i += 3
				} else {
					i += 2
				}
			case 0xFA: // SB 子协商，跳到 SE(0xF0)
				j := i + 2
				for j < len(data)-1 {
					if data[j] == 0xFF && data[j+1] == 0xF0 {
						j += 2
						break
					}
					j++
				}
				i = j
			default:
				i += 2
			}
		} else {
			out = append(out, data[i])
			i++
		}
	}
	return out
}

const (
	maxShellOutputBytes   = 256 * 1024
	shellInitialReadyWait = 250 * time.Millisecond
	shellIdleSettleDelay  = 250 * time.Millisecond
	shellMaxSettleWait    = 1500 * time.Millisecond
	shellNoEchoPromptWait = 800 * time.Millisecond
	shellQuitFlushDelay   = 150 * time.Millisecond
)

type shellStreamConfig struct {
	lineEnding       string
	waitInitialReady bool
	transform        func([]byte) []byte
	setReadDeadline  func()
	closeOnExit      bool
}

// RunShellCommands 通过交互式 SSH（PTY+Shell，失败时按单命令 CombinedOutput 回退）
// 或 Telnet 顺序执行只读命令列表，返回与 commands 等长的各命令输出切片。
// 总输出受 256 KB 硬上限与 ctx/timeout 严格约束，执行完成后发送 quit 正常退出。
func RunShellCommands(ctx context.Context, target Target, commands []string, hostKeys *sshutil.SSHHostKeyStore, timeout time.Duration) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	proto := strings.ToLower(strings.TrimSpace(target.Protocol))
	if proto != "ssh" && proto != "telnet" {
		return nil, fmt.Errorf("不支持的 CLI 协议: %q", target.Protocol)
	}
	if len(commands) == 0 {
		return []string{}, nil
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	switch proto {
	case "ssh":
		return runSSHShellCommands(runCtx, target, commands, hostKeys, timeout)
	case "telnet":
		return runTelnetShellCommands(runCtx, target, commands, timeout)
	default:
		return nil, fmt.Errorf("不支持的 CLI 协议: %q", target.Protocol)
	}
}

func runSSHShellCommands(ctx context.Context, target Target, commands []string, hostKeys *sshutil.SSHHostKeyStore, timeout time.Duration) ([]string, error) {
	client, err := dialSSHClient(ctx, target, hostKeys, timeout)
	if err != nil {
		return nil, err
	}
	defer client.Close()

	stopClose := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stopClose()

	session, err := client.NewSession()
	if err != nil {
		return nil, fmt.Errorf("SSH 会话建立失败: %v", err)
	}

	modes := ssh.TerminalModes{
		ssh.ECHO:          0,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := session.RequestPty("vt100", 80, 200, modes); err != nil {
		_ = session.Close()
		return runSSHCommandsFallback(ctx, client, commands)
	}

	stdin, err := session.StdinPipe()
	if err != nil {
		_ = session.Close()
		return runSSHCommandsFallback(ctx, client, commands)
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		_ = session.Close()
		return runSSHCommandsFallback(ctx, client, commands)
	}
	if err := session.Shell(); err != nil {
		_ = session.Close()
		return runSSHCommandsFallback(ctx, client, commands)
	}
	defer session.Close()

	return runInteractiveShell(ctx, stdin, stdout, commands, shellStreamConfig{
		lineEnding:       "\n",
		waitInitialReady: true,
		closeOnExit:      true,
	})
}

func runSSHCommandsFallback(ctx context.Context, client *ssh.Client, commands []string) ([]string, error) {
	outputs := make([]string, len(commands))
	var lastErr error
	hasBusinessOutput := false
	totalBytes := 0

	for i, cmd := range commands {
		if ctx.Err() != nil {
			return outputs, ctx.Err()
		}
		trimmed := strings.TrimSpace(cmd)
		if trimmed == "" {
			continue
		}

		session, err := client.NewSession()
		if err != nil {
			if isPagerCommand(trimmed) {
				continue
			}
			lastErr = fmt.Errorf("SSH 会话建立失败: %v", err)
			continue
		}

		type cmdResult struct {
			out []byte
			err error
		}
		resCh := make(chan cmdResult, 1)
		go func() {
			out, cerr := session.CombinedOutput(trimmed)
			resCh <- cmdResult{out: out, err: cerr}
		}()

		var res cmdResult
		select {
		case <-ctx.Done():
			_ = session.Close()
			<-resCh
			return outputs, ctx.Err()
		case res = <-resCh:
			_ = session.Close()
		}

		if len(res.out) > 0 {
			remaining := maxShellOutputBytes - totalBytes
			if remaining <= 0 {
				return outputs, fmt.Errorf("CLI 输出超过 %d 字节上限", maxShellOutputBytes)
			}
			if len(res.out) > remaining {
				outputs[i] = string(res.out[:remaining])
				return outputs, fmt.Errorf("CLI 输出超过 %d 字节上限", maxShellOutputBytes)
			}
			outputs[i] = string(res.out)
			totalBytes += len(res.out)
			if !isPagerCommand(trimmed) {
				hasBusinessOutput = true
			}
		}

		if res.err != nil {
			if isPagerCommand(trimmed) {
				continue
			}
			lastErr = fmt.Errorf("命令执行失败: %v", res.err)
		}
	}

	if !hasBusinessOutput && lastErr != nil {
		return outputs, lastErr
	}
	return outputs, nil
}

func runTelnetShellCommands(ctx context.Context, target Target, commands []string, timeout time.Duration) ([]string, error) {
	address := net.JoinHostPort(target.Host, strconv.Itoa(target.Port))
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("TCP 连接失败: %v", err)
	}
	defer conn.Close()

	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()

	loginTimeout := timeout
	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl); rem > 0 && rem < loginTimeout {
			loginTimeout = rem
		}
	}
	if err := telnetLogin(conn, target, loginTimeout); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}

	return runInteractiveShell(ctx, conn, conn, commands, shellStreamConfig{
		lineEnding:       "\r\n",
		waitInitialReady: false,
		transform:        stripIAC,
		setReadDeadline: func() {
			if dl, ok := ctx.Deadline(); ok {
				_ = conn.SetReadDeadline(dl)
			} else {
				_ = conn.SetReadDeadline(time.Now().Add(timeout))
			}
		},
		closeOnExit: false,
	})
}

type shellPhase int

const (
	shellPhaseInit shellPhase = iota
	shellPhaseWaitCmdOutput
	shellPhaseWaitMarker
)

func hasTrailingPaginationPrompt(tail []byte) bool {
	if len(tail) == 0 {
		return false
	}
	trimmed := strings.ToLower(strings.TrimRight(string(tail), " \t"))
	if i := strings.LastIndexAny(trimmed, "\r\n"); i >= 0 {
		trimmed = trimmed[i+1:]
	}
	return strings.Contains(trimmed, "---- more ----") || strings.Contains(trimmed, "--more--")
}

func hasTrailingCLIPrompt(tail []byte) bool {
	if len(tail) == 0 || hasTrailingPaginationPrompt(tail) {
		return false
	}
	raw := string(tail)
	trimmed := strings.TrimRight(raw, " \t")
	if trimmed == "" || strings.HasSuffix(trimmed, "\n") || strings.HasSuffix(trimmed, "\r") {
		return false
	}
	if i := strings.LastIndexAny(trimmed, "\r\n"); i >= 0 {
		trimmed = trimmed[i+1:]
	}
	trimmed = strings.TrimSpace(trimmed)
	if len(trimmed) < 2 || len(trimmed) > 64 {
		return false
	}
	if (strings.HasPrefix(trimmed, "<") && strings.HasSuffix(trimmed, ">") && strings.Count(trimmed, "<") == 1 && strings.Count(trimmed, ">") == 1) ||
		(strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") && strings.Count(trimmed, "[") == 1 && strings.Count(trimmed, "]") == 1) {
		return true
	}
	last := trimmed[len(trimmed)-1]
	if (last == '>' || last == '#') && !strings.ContainsAny(trimmed[:len(trimmed)-1], " \t<>[]") {
		return true
	}
	return false
}

func resetTimer(t *time.Timer, d time.Duration) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
	t.Reset(d)
}

func stopTimer(t *time.Timer) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
}

func runInteractiveShell(ctx context.Context, w io.WriteCloser, r io.Reader, commands []string, cfg shellStreamConfig) ([]string, error) {
	outputs := make([]string, len(commands))
	if len(commands) == 0 {
		return outputs, nil
	}

	readDone := make(chan struct{})
	writerDone := make(chan struct{})
	writeCh := make(chan string, 16)
	defer close(readDone)

	go func() {
		defer close(writerDone)
		if cfg.closeOnExit {
			defer w.Close()
		}
		for {
			select {
			case msg, ok := <-writeCh:
				if !ok {
					return
				}
				if _, err := io.WriteString(w, msg); err != nil {
					return
				}
			case <-readDone:
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	readCh := make(chan []byte)
	readErrCh := make(chan error, 1)
	go func() {
		defer close(readCh)
		buf := make([]byte, 8192)
		for {
			if cfg.setReadDeadline != nil {
				cfg.setReadDeadline()
			}
			n, err := r.Read(buf)
			if n > 0 {
				raw := buf[:n]
				if cfg.transform != nil {
					raw = cfg.transform(raw)
				}
				if len(raw) > 0 {
					chunk := make([]byte, len(raw))
					copy(chunk, raw)
					select {
					case readCh <- chunk:
					case <-readDone:
						return
					}
				}
			}
			if err != nil {
				if err != io.EOF {
					select {
					case readErrCh <- err:
					default:
					}
				}
				return
			}
		}
	}()

	sendLine := func(s string) {
		select {
		case writeCh <- s:
		case <-ctx.Done():
		}
	}

	var output []byte
	cursor := 0
	current := 0
	cmdStartCursor := 0
	moreCursor := 0
	echoStartCursor := 0
	promptSeenSinceCmd := false
	cmdMarker := []byte(nil)

	initTimer := time.NewTimer(shellInitialReadyWait)
	idleTimer := time.NewTimer(shellIdleSettleDelay)
	maxSettleTimer := time.NewTimer(shellMaxSettleWait)
	noEchoTimer := time.NewTimer(shellNoEchoPromptWait)
	defer initTimer.Stop()
	defer idleTimer.Stop()
	defer maxSettleTimer.Stop()
	defer noEchoTimer.Stop()
	stopTimer(idleTimer)
	stopTimer(maxSettleTimer)
	stopTimer(noEchoTimer)

	phase := shellPhaseInit
	sendMarker := func() {
		echoStartCursor = len(output)
		sendLine("echo " + string(cmdMarker) + cfg.lineEnding)
		phase = shellPhaseWaitMarker
		stopTimer(idleTimer)
		stopTimer(maxSettleTimer)
		if promptSeenSinceCmd {
			resetTimer(noEchoTimer, shellNoEchoPromptWait)
		}
	}

	startNextCommand := func() {
		cmdMarker = []byte(newShellCommandMarker(current))
		cmdStartCursor = len(output)
		moreCursor = len(output)
		promptSeenSinceCmd = false
		trimmed := strings.TrimSpace(commands[current])
		if trimmed == "" {
			sendMarker()
			return
		}
		sendLine(trimmed + cfg.lineEnding)
		phase = shellPhaseWaitCmdOutput
		resetTimer(idleTimer, shellIdleSettleDelay)
		resetTimer(maxSettleTimer, shellMaxSettleWait)
	}

	finishCommand := func(endPos int, nextCursor int) (bool, error) {
		if endPos < cursor {
			endPos = cursor
		}
		outputs[current] = string(output[cursor:endPos])
		cursor = nextCursor
		current++
		stopTimer(idleTimer)
		stopTimer(maxSettleTimer)
		stopTimer(noEchoTimer)
		if current >= len(commands) {
			sendLine("quit" + cfg.lineEnding)
			close(writeCh)
			waitQuit := time.NewTimer(shellQuitFlushDelay)
			select {
			case <-writerDone:
				waitQuit.Stop()
			case <-ctx.Done():
				waitQuit.Stop()
			case <-waitQuit.C:
			}
			return true, nil
		}
		startNextCommand()
		return false, nil
	}

	if !cfg.waitInitialReady {
		stopTimer(initTimer)
		startNextCommand()
	}

	for {
		select {
		case <-ctx.Done():
			if current < len(outputs) && cursor < len(output) {
				outputs[current] = string(output[cursor:])
			}
			return outputs, ctx.Err()

		case <-initTimer.C:
			if phase == shellPhaseInit {
				startNextCommand()
			}

		case <-idleTimer.C:
			if phase == shellPhaseWaitCmdOutput {
				sendMarker()
			}

		case <-maxSettleTimer.C:
			if phase == shellPhaseWaitCmdOutput {
				sendMarker()
			}

		case <-noEchoTimer.C:
			if phase == shellPhaseWaitMarker && promptSeenSinceCmd {
				done, err := finishCommand(echoStartCursor, len(output))
				if done {
					return outputs, err
				}
			}

		case chunk, ok := <-readCh:
			if !ok {
				if ctx.Err() != nil {
					if current < len(outputs) && cursor < len(output) {
						outputs[current] = string(output[cursor:])
					}
					return outputs, ctx.Err()
				}
				if current < len(outputs) && cursor < len(output) {
					outputs[current] = string(output[cursor:])
				}
				select {
				case readErr := <-readErrCh:
					if current < len(commands) {
						return outputs, fmt.Errorf("CLI 读取失败: %w", readErr)
					}
				default:
				}
				return outputs, nil
			}

			if len(output)+len(chunk) > maxShellOutputBytes {
				remaining := maxShellOutputBytes - len(output)
				if remaining > 0 {
					output = append(output, chunk[:remaining]...)
				}
				if current < len(outputs) && cursor < len(output) {
					outputs[current] = string(output[cursor:])
				}
				return outputs, fmt.Errorf("CLI 输出超过 %d 字节上限", maxShellOutputBytes)
			}
			output = append(output, chunk...)

			switch phase {
			case shellPhaseInit:
				if hasTrailingCLIPrompt(output) {
					stopTimer(initTimer)
					startNextCommand()
				}
			case shellPhaseWaitCmdOutput:
				resetTimer(idleTimer, shellIdleSettleDelay)
				tail := output[cmdStartCursor:]
				if len(output) > moreCursor && hasTrailingPaginationPrompt(output[moreCursor:]) {
					moreCursor = len(output)
					sendLine(" ")
					continue
				}
				if hasTrailingCLIPrompt(tail) {
					promptSeenSinceCmd = true
					sendMarker()
				}
			case shellPhaseWaitMarker:
				for current < len(commands) && phase == shellPhaseWaitMarker {
					if idx := bytes.Index(output[cursor:], cmdMarker); idx >= 0 {
						done, err := finishCommand(cursor+idx, cursor+idx+len(cmdMarker))
						if done {
							return outputs, err
						}
						continue
					}
					if promptSeenSinceCmd && len(output) > echoStartCursor {
						afterEcho := output[echoStartCursor:]
						if hasTrailingCLIPrompt(afterEcho) {
							done, err := finishCommand(echoStartCursor, len(output))
							if done {
								return outputs, err
							}
						}
					}
					break
				}
			}
		}
	}
}

func isPagerCommand(cmd string) bool {
	lower := strings.ToLower(strings.TrimSpace(cmd))
	return strings.HasPrefix(lower, "screen-length")
}

func newShellCommandMarker(idx int) string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return fmt.Sprintf("__INSPECT_END_%s_%d__", hex.EncodeToString(raw[:]), idx)
	}
	return fmt.Sprintf("__INSPECT_END_%x_%d__", time.Now().UnixNano(), idx)
}
