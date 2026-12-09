package monitoring

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/snmpmib"
)

const (
	liveSNMPWalkTimeout     = 20 * time.Second
	liveSNMPPerPDUTimeout   = 5 * time.Second
	liveSNMPTableCacheTTL   = 60 * time.Second
	maxLiveSNMPCacheEntries = 64
	maxSNMPTableRows        = 10000
)

var (
	errSNMPRowLimitReached = errors.New("snmp table row limit reached")
	vlanIfNameExtractRe    = regexp.MustCompile(`(?i)^vlan(?:-?interface|if)?\s*0*(\d+)$`)
)

// SNMPTableWalkFn 定义按 OID 列表执行实时 SNMP 子树遍历的函数签名（便于测试注入桩函数）。
type SNMPTableWalkFn func(ctx context.Context, creds devices.SNMPTargetCredentials, oids []string) (map[string][]gosnmp.SnmpPDU, error)

type liveTableCacheEntry struct {
	payload   any
	expiresAt time.Time
	touchedAt time.Time
}

type liveTableInflight struct {
	done chan struct{}
	val  any
	err  error
}

type liveSNMPTableCache struct {
	mu       sync.Mutex
	entries  map[string]liveTableCacheEntry
	inflight map[string]*liveTableInflight
	now      func() time.Time
}

func newLiveSNMPTableCache() *liveSNMPTableCache {
	return &liveSNMPTableCache{
		entries:  make(map[string]liveTableCacheEntry),
		inflight: make(map[string]*liveTableInflight),
		now:      func() time.Time { return time.Now().UTC() },
	}
}

func (c *liveSNMPTableCache) get(key string) (any, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	now := c.now()
	if now.After(entry.expiresAt) {
		delete(c.entries, key)
		return nil, false
	}
	entry.touchedAt = now
	c.entries[key] = entry
	return entry.payload, true
}

func (c *liveSNMPTableCache) set(key string, payload any) {
	if c == nil || payload == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for k, existing := range c.entries {
		if now.After(existing.expiresAt) {
			delete(c.entries, k)
		}
	}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= maxLiveSNMPCacheEntries {
		oldestKey := ""
		var oldestAt time.Time
		for k, existing := range c.entries {
			if oldestKey == "" || existing.touchedAt.Before(oldestAt) {
				oldestKey = k
				oldestAt = existing.touchedAt
			}
		}
		if oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = liveTableCacheEntry{
		payload:   payload,
		expiresAt: now.Add(liveSNMPTableCacheTTL),
		touchedAt: now,
	}
}

// doOrJoin 对同一缓存 key 的并发查询做 singleflight 合并，避免频繁点击造成设备侧 SNMP 风暴。
func (c *liveSNMPTableCache) doOrJoin(key string, fn func() (any, error)) (res any, err error) {
	if c == nil {
		return fn()
	}
	c.mu.Lock()
	if call, active := c.inflight[key]; active {
		c.mu.Unlock()
		<-call.done
		return call.val, call.err
	}
	call := &liveTableInflight{done: make(chan struct{})}
	c.inflight[key] = call
	c.mu.Unlock()

	defer func() {
		if r := recover(); r != nil {
			call.val = nil
			call.err = fmt.Errorf("snmp live walk panic: %v", r)
			res = nil
			err = call.err
		}
		c.mu.Lock()
		delete(c.inflight, key)
		close(call.done)
		c.mu.Unlock()
	}()

	call.val, call.err = fn()
	return call.val, call.err
}

func defaultSNMPTableWalk(ctx context.Context, creds devices.SNMPTargetCredentials, oids []string) (map[string][]gosnmp.SnmpPDU, error) {
	if _, err := ValidateCollectTargetIP(creds.Target); err != nil {
		return nil, err
	}
	target, err := creds.NewGoSNMPClient(liveSNMPPerPDUTimeout)
	if err != nil {
		return nil, err
	}

	walkCtx, cancel := context.WithTimeout(ctx, liveSNMPWalkTimeout)
	defer cancel()
	target.Context = walkCtx

	if err := target.Connect(); err != nil {
		return nil, err
	}
	defer func() {
		if target.Conn != nil {
			_ = target.Conn.Close()
		}
	}()

	results := make(map[string][]gosnmp.SnmpPDU, len(oids))
	forceWalkAll := target.Version == gosnmp.Version1
	bulkVerified := false

	for _, rawOID := range oids {
		oid := snmpmib.NormalizeOID(rawOID)
		if oid == "" {
			continue
		}
		if walkCtx.Err() != nil {
			return results, walkCtx.Err()
		}
		pdus, usedWalk, walkErr := walkSingleOIDBounded(target, oid, forceWalkAll, bulkVerified)
		if walkErr != nil {
			if len(results) == 0 {
				return nil, walkErr
			}
			continue
		}
		if usedWalk {
			forceWalkAll = true
		} else if len(pdus) > 0 {
			bulkVerified = true
		}
		results[oid] = pdus
	}
	return results, nil
}

func walkSingleOIDBounded(target *gosnmp.GoSNMP, oid string, forceWalkAll bool, bulkVerified bool) ([]gosnmp.SnmpPDU, bool, error) {
	runWalk := func(useGetNext bool) ([]gosnmp.SnmpPDU, error) {
		collected := make([]gosnmp.SnmpPDU, 0, 64)
		cb := func(pdu gosnmp.SnmpPDU) error {
			collected = append(collected, pdu)
			if len(collected) > maxSNMPTableRows {
				return errSNMPRowLimitReached
			}
			return nil
		}
		var err error
		if useGetNext {
			err = target.Walk(oid, cb)
		} else {
			err = target.BulkWalk(oid, cb)
		}
		if errors.Is(err, errSNMPRowLimitReached) {
			return collected, nil
		}
		return collected, err
	}

	if forceWalkAll {
		pdus, err := runWalk(true)
		return pdus, true, err
	}

	pdus, err := runWalk(false)
	if err == nil {
		if len(pdus) == 0 && !bulkVerified {
			walkPDUs, walkErr := runWalk(true)
			if walkErr == nil && len(walkPDUs) > 0 {
				return walkPDUs, true, nil
			}
		}
		return pdus, false, nil
	}
	if isLiveSNMPNonFallbackError(err) {
		return nil, false, err
	}
	walkPDUs, walkErr := runWalk(true)
	if walkErr == nil {
		return walkPDUs, true, nil
	}
	return nil, false, err
}

func isLiveSNMPNonFallbackError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	lower := strings.ToLower(err.Error())
	for _, token := range []string{
		"timeout", "timed out", "connection refused", "network is unreachable",
		"no route to host", "authentication", "unknown user", "usm", "decryption",
		"wrong digest", "authorization",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

// classifyLiveSNMPError 将底层网络/SNMP 错误映射为安全白名单错误码与中文提示，绝不透出任何团体字或密钥。
func classifyLiveSNMPError(err error) (string, string) {
	if err == nil {
		return "", ""
	}
	if errors.Is(err, ErrForbiddenTargetIP) || errors.Is(err, ErrInvalidTargetIP) {
		return "forbidden_target", "设备 IP 属于禁止直连的地址段或格式非法"
	}
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lower, "community not configured"),
		strings.Contains(lower, "v3 username"),
		strings.Contains(lower, "auth passphrase"),
		strings.Contains(lower, "priv passphrase"),
		strings.Contains(lower, "unsupported snmp version"),
		strings.Contains(lower, "device ip required"):
		return "credential_missing", "设备尚未配置完整的只读 SNMP 凭据，请先在设备管理中补全配置"
	case strings.Contains(lower, "authentication"),
		strings.Contains(lower, "unknown user"),
		strings.Contains(lower, "usm"),
		strings.Contains(lower, "decryption"),
		strings.Contains(lower, "wrong digest"),
		strings.Contains(lower, "authorization"):
		return "auth_failed", "SNMP 认证或团体字校验失败，请核对设备凭据与 SNMP 版本配置"
	case errors.Is(err, context.DeadlineExceeded),
		errors.Is(err, context.Canceled),
		os.IsTimeout(err),
		strings.Contains(lower, "timeout"),
		strings.Contains(lower, "timed out"),
		strings.Contains(lower, "deadline exceeded"):
		return "timeout", "SNMP 采集响应超时，请检查网络时延、ACL 放行或设备负载"
	case strings.Contains(lower, "connection refused"),
		strings.Contains(lower, "unreachable"),
		strings.Contains(lower, "no route"):
		return "unreachable", "目标设备 SNMP 端口不可达，请检查设备在线状态或防火墙策略"
	default:
		return "snmp_error", "SNMP 表数据读取失败，请确认设备已启用相关 MIB 视图权限"
	}
}

func formatMACBytes(b []byte) string {
	if len(b) != 6 {
		return ""
	}
	return fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X", b[0], b[1], b[2], b[3], b[4], b[5])
}

func normalizeMACText(raw string) string {
	cleaned := strings.NewReplacer(":", "", "-", "", ".", "", " ", "").Replace(strings.TrimSpace(raw))
	if len(cleaned) != 12 {
		return ""
	}
	decoded, err := hex.DecodeString(cleaned)
	if err != nil || len(decoded) != 6 {
		return ""
	}
	return formatMACBytes(decoded)
}

func parseMACFromPDU(pdu gosnmp.SnmpPDU) string {
	switch val := pdu.Value.(type) {
	case []byte:
		if len(val) == 6 {
			return formatMACBytes(val)
		}
		if len(val) > 6 {
			if norm := normalizeMACText(string(val)); norm != "" {
				return norm
			}
		}
	case string:
		if norm := normalizeMACText(val); norm != "" {
			return norm
		}
		if len(val) == 6 {
			return formatMACBytes([]byte(val))
		}
	}
	return ""
}

func parseIPFromPDU(pdu gosnmp.SnmpPDU) string {
	switch val := pdu.Value.(type) {
	case []byte:
		if len(val) == 4 || len(val) == 16 {
			return net.IP(val).String()
		}
		if ip := net.ParseIP(strings.TrimSpace(strings.TrimRight(string(val), "\x00"))); ip != nil {
			return ip.String()
		}
	case string:
		if ip := net.ParseIP(strings.TrimSpace(strings.TrimRight(val, "\x00"))); ip != nil {
			return ip.String()
		}
	}
	return ""
}

func parseStringFromPDU(pdu gosnmp.SnmpPDU) string {
	switch val := pdu.Value.(type) {
	case []byte:
		return strings.TrimSpace(strings.TrimRight(string(val), "\x00"))
	case string:
		return strings.TrimSpace(strings.TrimRight(val, "\x00"))
	default:
		if val == nil {
			return ""
		}
		return strings.TrimSpace(fmt.Sprintf("%v", val))
	}
}

func parseIntFromPDU(pdu gosnmp.SnmpPDU) (int, bool) {
	switch pdu.Type {
	case gosnmp.NoSuchObject, gosnmp.NoSuchInstance, gosnmp.EndOfMibView, gosnmp.Null:
		return 0, false
	}
	switch v := pdu.Value.(type) {
	case int:
		return v, true
	case int32:
		return int(v), true
	case int64:
		return int(v), true
	case uint:
		return int(v), true
	case uint32:
		return int(v), true
	case uint64:
		if v > math.MaxInt {
			return 0, false
		}
		return int(v), true
	default:
		big := gosnmp.ToBigInt(pdu.Value)
		if big != nil && big.IsInt64() {
			return int(big.Int64()), true
		}
		return 0, false
	}
}

func parseOIDDecimalMAC(parts []string) (string, bool) {
	if len(parts) != 6 {
		return "", false
	}
	var out [6]byte
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || n > 255 {
			return "", false
		}
		out[i] = byte(n)
	}
	return formatMACBytes(out[:]), true
}

func extractOIDIndexSuffix(oid, baseOID string) ([]string, bool) {
	normOID := snmpmib.NormalizeOID(oid)
	normBase := snmpmib.NormalizeOID(baseOID)
	prefix := normBase + "."
	if !strings.HasPrefix(normOID, prefix) {
		return nil, false
	}
	suffix := strings.TrimPrefix(normOID, prefix)
	if suffix == "" {
		return nil, false
	}
	return strings.Split(suffix, "."), true
}

func extractVLANFromInterfaceName(name string) int {
	m := vlanIfNameExtractRe.FindStringSubmatch(strings.TrimSpace(name))
	if len(m) != 2 {
		return 0
	}
	vlan, err := strconv.Atoi(m[1])
	if err != nil || vlan <= 0 || vlan > 4094 {
		return 0
	}
	return vlan
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
