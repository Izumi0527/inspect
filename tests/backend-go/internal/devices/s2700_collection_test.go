package devices_test

import (
	"context"
	"errors"
	"math"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	_ "unsafe"

	"github.com/gosnmp/gosnmp"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/your-org/inspect-system/backend-go/internal/devices"
	"github.com/your-org/inspect-system/backend-go/internal/snmpmib"
)

//go:linkname newResilientSNMPClientWithContext github.com/your-org/inspect-system/backend-go/internal/devices.newResilientSNMPClientWithContext
func newResilientSNMPClientWithContext(ctx context.Context, target *gosnmp.GoSNMP) collectorSNMPClient

type testSNMPWalkBackend interface {
	Get(oids []string) (*gosnmp.SnmpPacket, error)
	BulkWalkAll(oid string) ([]gosnmp.SnmpPDU, error)
	WalkAll(oid string) ([]gosnmp.SnmpPDU, error)
	SNMPVersion() gosnmp.SnmpVersion
}

//go:linkname newResilientSNMPClientWithBackend github.com/your-org/inspect-system/backend-go/internal/devices.newResilientSNMPClientWithBackend
func newResilientSNMPClientWithBackend(ctx context.Context, backend testSNMPWalkBackend) collectorSNMPClient

//go:linkname collectWalkMemSizeFree github.com/your-org/inspect-system/backend-go/internal/devices.collectWalkMemSizeFree
func collectWalkMemSizeFree(client collectorSNMPClient, oids []string) (*float64, *int64, *int64)

//go:linkname collectCPUWithDeviceContext github.com/your-org/inspect-system/backend-go/internal/devices.(*SNMPCollector).collectCPUWithDeviceContext
func collectCPUWithDeviceContext(
	collector *devices.SNMPCollector,
	target collectorSNMPClient,
	metrics *devices.SNMPMetrics,
	registry *snmpmib.Registry,
	vendor string,
	sysObjectID string,
	sysDescr string,
	diag *devices.SNMPCollectionDiagnostics,
)

// s2700ContextAwareFakeClient 在基础 fakeCollectorSNMPClient 上补充 ContextErr() 语义与可选阶段超时模拟。
type s2700ContextAwareFakeClient struct {
	*fakeCollectorSNMPClient
	bulkWalkErrors map[string]error
	ctxErr         error
	onBulkWalk     func(oid string)
}

func (c *s2700ContextAwareFakeClient) ContextErr() error {
	return c.ctxErr
}

func (c *s2700ContextAwareFakeClient) BulkWalkAll(oid string) ([]gosnmp.SnmpPDU, error) {
	if c.onBulkWalk != nil {
		c.onBulkWalk(oid)
	}
	if err, ok := c.bulkWalkErrors[oid]; ok {
		c.bulkWalkCalls = append(c.bulkWalkCalls, oid)
		return nil, err
	}
	return c.fakeCollectorSNMPClient.BulkWalkAll(oid)
}

func TestS2700_CollectMetricsWithClient_CoreFirstAndContextStopLoss(t *testing.T) {
	registry, err := snmpmib.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry() error = %v", err)
	}

	core, logs := observer.New(zapcore.WarnLevel)
	collector := devices.NewSNMPCollectorWithRegistry(zap.New(core), registry)

	sysObjOID := registry.Common.System.SysObjectID.OID
	sysDescrOID := registry.Common.Probe.SysDescr.OID
	sysUptimeOID := registry.Common.System.SysUptime.OID
	slotCPUOID := "1.3.6.1.4.1.2011.2.23.1.18.4.3.1.4"
	lswMemTotalOID := "1.3.6.1.4.1.2011.6.1.2.1.1.2"
	lswMemFreeOID := "1.3.6.1.4.1.2011.6.1.2.1.1.3"
	ifDescrOID := registry.Common.Interfaces.IfDescr.OID
	ifSpeedOID := registry.Common.Interfaces.IfSpeed.OID
	ifOperOID := registry.Common.Interfaces.IfOperStatus.OID
	entSoftRevOID := registry.Common.System.EntPhysicalSoftwareRev.OID

	sysDescrText := "VRP (R) software, Version 5.70 (S2700 V100R006C05)\nCopyright (C) 2003-2013 HUAWEI TECH CO., LTD\nQuidway S2700-9TP-SI-AC Routing Switch"

	client := &s2700ContextAwareFakeClient{
		fakeCollectorSNMPClient: &fakeCollectorSNMPClient{
			getPackets: map[string]*gosnmp.SnmpPacket{
				sysObjOID: {
					Variables: []gosnmp.SnmpPDU{
						{Name: sysObjOID, Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.2011.2.23.120"},
					},
				},
				sysDescrOID: {
					Variables: []gosnmp.SnmpPDU{
						{Name: sysDescrOID, Type: gosnmp.OctetString, Value: []byte(sysDescrText)},
					},
				},
				sysUptimeOID: {
					Variables: []gosnmp.SnmpPDU{
						{Name: sysUptimeOID, Type: gosnmp.TimeTicks, Value: uint32(8640000)},
					},
				},
			},
			bulkWalkPackets: map[string][]gosnmp.SnmpPDU{
				slotCPUOID: {
					walkPDU(slotCPUOID, 1, 24, gosnmp.Integer),
				},
				lswMemTotalOID: {
					walkPDU(lswMemTotalOID, 1, 134217728, gosnmp.Integer),
				},
				lswMemFreeOID: {
					walkPDU(lswMemFreeOID, 1, 67108864, gosnmp.Integer),
				},
				ifDescrOID: {
					walkPDU(ifDescrOID, 2, []byte("Ethernet0/0/1"), gosnmp.OctetString),
					walkPDU(ifDescrOID, 3, []byte("GigabitEthernet0/0/1"), gosnmp.OctetString),
				},
				ifSpeedOID: {
					walkPDU(ifSpeedOID, 2, uint64(100_000_000), gosnmp.Gauge32),
					walkPDU(ifSpeedOID, 3, uint64(1_000_000_000), gosnmp.Gauge32),
				},
				ifOperOID: {
					walkPDU(ifOperOID, 2, 1, gosnmp.Integer),
					walkPDU(ifOperOID, 3, 1, gosnmp.Integer),
				},
			},
		},
		bulkWalkErrors: map[string]error{
			// 可选私有 MIB 在老设备 V100R006 上报错，验证核心采集不会被阻断
			"1.3.6.1.4.1.2011.5.25.177.1.1.2": errors.New("noSuchName"), // BGP
			"1.3.6.1.4.1.2011.5.25.31.1.1.3":  errors.New("noSuchName"), // Optical
			"1.3.6.1.4.1.2011.5.25.195.1":     errors.New("noSuchName"), // PoE
		},
	}

	// 在身份与设备类型识别完成后模拟上下文超时，验证核心指标已全部落袋，且后续可选扩展阶段立即止损跳过。
	client.onBulkWalk = func(oid string) {
		if oid == entSoftRevOID {
			client.ctxErr = context.DeadlineExceeded
		}
	}

	metrics, err := collectMetricsWithClient(collector, client, "192.168.10.27", "huawei", registry, time.Now())
	if err != nil {
		t.Fatalf("collectMetricsWithClient() error = %v", err)
	}

	if metrics.Uptime == nil || *metrics.Uptime != 86400 {
		t.Fatalf("Uptime = %v, want 86400", metrics.Uptime)
	}
	if metrics.CPUUsage == nil || *metrics.CPUUsage != 24 {
		t.Fatalf("CPUUsage = %v, want 24", metrics.CPUUsage)
	}
	if metrics.MemoryUsage == nil || *metrics.MemoryUsage != 50 {
		t.Fatalf("MemoryUsage = %v, want 50", metrics.MemoryUsage)
	}
	if len(metrics.Interfaces) != 2 {
		t.Fatalf("len(Interfaces) = %d, want 2: %+v", len(metrics.Interfaces), metrics.Interfaces)
	}
	if metrics.Model == nil || *metrics.Model != "S2700-9TP-SI-AC" {
		t.Fatalf("Model = %v, want S2700-9TP-SI-AC", metrics.Model)
	}
	if metrics.FirmwareVersion == nil || *metrics.FirmwareVersion != "V100R006C05" {
		t.Fatalf("FirmwareVersion = %v, want V100R006C05", metrics.FirmwareVersion)
	}
	if metrics.DetectedType == nil || *metrics.DetectedType != "switch" {
		t.Fatalf("DetectedType = %v, want switch", metrics.DetectedType)
	}

	// 验证上下文超时后直接跳出扩展阶段，未再请求 HOST-RESOURCES-MIB / BGP / Optical 等 OID
	hostStorageOID := registry.Common.HostResources.StorageEntry.OID
	for _, called := range client.bulkWalkCalls {
		if called == hostStorageOID || strings.HasPrefix(called, "1.3.6.1.4.1.2011.5.25.177") {
			t.Fatalf("optional stage OID %s should have been skipped after context expiration", called)
		}
	}

	warnLogs := logs.FilterMessage("SNMP collection context expired, skipping optional stages").All()
	if len(warnLogs) != 1 {
		t.Fatalf("expected 1 context expired warn log, got %d", len(warnLogs))
	}
	fields := warnLogs[0].ContextMap()
	if fields["ip"] != "192.168.10.27" || fields["stage"] != "host_storage" {
		t.Fatalf("unexpected warn log fields: %+v", fields)
	}
}

func TestS2700_HuaweiLSWSlotCPUFallback(t *testing.T) {
	registry, err := snmpmib.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry() error = %v", err)
	}
	collector := devices.NewSNMPCollectorWithRegistry(zap.NewNop(), registry)
	slotCPUOID := "1.3.6.1.4.1.2011.2.23.1.18.4.3.1.4"

	client := &fakeCollectorSNMPClient{
		bulkWalkPackets: map[string][]gosnmp.SnmpPDU{
			slotCPUOID: {
				walkPDU(slotCPUOID, 1, 0, gosnmp.Integer),
				walkPDU(slotCPUOID, 2, 18, gosnmp.Integer),
				walkPDU(slotCPUOID, 3, 26, gosnmp.Integer),
			},
		},
	}

	metrics := &devices.SNMPMetrics{}
	diag := &devices.SNMPCollectionDiagnostics{}
	collectCPUWithDeviceContext(
		collector,
		client,
		metrics,
		registry,
		"huawei",
		".1.3.6.1.4.1.2011.2.23.120",
		"VRP (R) software, Version 5.70 (S2700 V100R006C05)",
		diag,
	)

	if metrics.CPUUsage == nil || *metrics.CPUUsage != 22 {
		t.Fatalf("CPUUsage = %v, want 22 (avg_non_zero of 18 and 26)", metrics.CPUUsage)
	}
}

func TestResilientSNMPClient_ForceWalkAllSessionMemory(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket error = %v", err)
	}
	defer pc.Close()

	var bulkCount atomic.Int32
	var getNextCount atomic.Int32

	decoder := &gosnmp.GoSNMP{Version: gosnmp.Version2c, Community: "public"}
	stopCh := make(chan struct{})
	defer close(stopCh)

	go func() {
		buf := make([]byte, 4096)
		for {
			_ = pc.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			n, addr, readErr := pc.ReadFrom(buf)
			if readErr != nil {
				select {
				case <-stopCh:
					return
				default:
					if ne, ok := readErr.(net.Error); ok && ne.Timeout() {
						continue
					}
					return
				}
			}

			req, decErr := decoder.SnmpDecodePacket(buf[:n])
			if decErr != nil {
				continue
			}

			resp := &gosnmp.SnmpPacket{
				Version:   req.Version,
				Community: req.Community,
				RequestID: req.RequestID,
				PDUType:   gosnmp.GetResponse,
			}

			switch req.PDUType {
			case gosnmp.GetBulkRequest:
				bulkCount.Add(1)
				// 返回无法解码的畸形响应包（非超时），使 gosnmp.BulkWalkAll 立即返回协议解码错误并触发降级
				_, _ = pc.WriteTo([]byte{0x30, 0x03, 0x02, 0x01, 0x00}, addr)
				continue
			case gosnmp.GetNextRequest:
				getNextCount.Add(1)
				if len(req.Variables) > 0 {
					reqOID := strings.TrimPrefix(req.Variables[0].Name, ".")
					switch reqOID {
					case "1.3.6.1.2.1.2.2.1.2":
						resp.Variables = []gosnmp.SnmpPDU{
							{Name: ".1.3.6.1.2.1.2.2.1.2.1", Type: gosnmp.OctetString, Value: []byte("Ethernet0/0/1")},
						}
					case "1.3.6.1.2.1.2.2.1.8":
						resp.Variables = []gosnmp.SnmpPDU{
							{Name: ".1.3.6.1.2.1.2.2.1.8.1", Type: gosnmp.Integer, Value: 1},
						}
					default:
						// 超出目标子树以结束 WalkAll
						resp.Variables = []gosnmp.SnmpPDU{
							{Name: ".1.3.6.1.2.1.2.2.2.0", Type: gosnmp.Null, Value: nil},
						}
					}
				}
			}

			rawResp, marshalErr := resp.MarshalMsg()
			if marshalErr == nil {
				_, _ = pc.WriteTo(rawResp, addr)
			}
		}
	}()

	udpAddr := pc.LocalAddr().(*net.UDPAddr)
	target := &gosnmp.GoSNMP{
		Target:         "127.0.0.1",
		Port:           uint16(udpAddr.Port),
		Version:        gosnmp.Version2c,
		Community:      "public",
		Timeout:        time.Second,
		Retries:        0,
		MaxRepetitions: 10,
	}
	if err := target.Connect(); err != nil {
		t.Fatalf("target.Connect() error = %v", err)
	}
	defer target.Conn.Close()

	client := newResilientSNMPClientWithContext(context.Background(), target)

	pdus1, err := client.BulkWalkAll("1.3.6.1.2.1.2.2.1.2")
	if err != nil {
		t.Fatalf("first BulkWalkAll() error = %v", err)
	}
	if len(pdus1) != 1 {
		t.Fatalf("first BulkWalkAll() len = %d, want 1", len(pdus1))
	}
	if bulkCount.Load() != 1 {
		t.Fatalf("after first walk, GetBulkRequest count = %d, want 1", bulkCount.Load())
	}
	firstNextCalls := getNextCount.Load()
	if firstNextCalls == 0 {
		t.Fatal("expected WalkAll fallback to issue GetNextRequest")
	}

	// 第二次调用应直接走 WalkAll，绝不再发 GetBulkRequest
	pdus2, err := client.BulkWalkAll("1.3.6.1.2.1.2.2.1.8")
	if err != nil {
		t.Fatalf("second BulkWalkAll() error = %v", err)
	}
	if len(pdus2) != 1 {
		t.Fatalf("second BulkWalkAll() len = %d, want 1", len(pdus2))
	}
	if bulkCount.Load() != 1 {
		t.Fatalf("second walk should remember forceWalkAll and skip GetBulkRequest; got bulkCount=%d, want 1", bulkCount.Load())
	}
	if getNextCount.Load() <= firstNextCalls {
		t.Fatalf("expected second walk to use GetNextRequest directly; before=%d after=%d", firstNextCalls, getNextCount.Load())
	}
}

type fakeSNMPWalkBackend struct {
	version       gosnmp.SnmpVersion
	bulkResults   map[string][]gosnmp.SnmpPDU
	bulkErrors    map[string]error
	walkResults   map[string][]gosnmp.SnmpPDU
	walkErrors    map[string]error
	bulkWalkCalls []string
	walkAllCalls  []string
}

func (f *fakeSNMPWalkBackend) Get(oids []string) (*gosnmp.SnmpPacket, error) {
	return &gosnmp.SnmpPacket{}, nil
}

func (f *fakeSNMPWalkBackend) BulkWalkAll(oid string) ([]gosnmp.SnmpPDU, error) {
	f.bulkWalkCalls = append(f.bulkWalkCalls, oid)
	if err, ok := f.bulkErrors[oid]; ok {
		return nil, err
	}
	return f.bulkResults[oid], nil
}

func (f *fakeSNMPWalkBackend) WalkAll(oid string) ([]gosnmp.SnmpPDU, error) {
	f.walkAllCalls = append(f.walkAllCalls, oid)
	if err, ok := f.walkErrors[oid]; ok {
		return nil, err
	}
	return f.walkResults[oid], nil
}

func (f *fakeSNMPWalkBackend) SNMPVersion() gosnmp.SnmpVersion {
	return f.version
}

func TestResilientSNMPClient_SilentEmptyBulkWalkProbeAndBulkVerified(t *testing.T) {
	t.Run("BulkWalkAll 静默返回 ([], nil) 时 WalkAll 探测成功并锁定 forceWalkAll", func(t *testing.T) {
		backend := &fakeSNMPWalkBackend{
			version: gosnmp.Version2c,
			bulkResults: map[string][]gosnmp.SnmpPDU{
				"1.3.6.1.2.1.2.2.1.2": {},
				"1.3.6.1.2.1.2.2.1.8": {walkPDU("1.3.6.1.2.1.2.2.1.8", 1, 1, gosnmp.Integer)},
			},
			walkResults: map[string][]gosnmp.SnmpPDU{
				"1.3.6.1.2.1.2.2.1.2": {walkPDU("1.3.6.1.2.1.2.2.1.2", 1, []byte("Ethernet0/0/1"), gosnmp.OctetString)},
				"1.3.6.1.2.1.2.2.1.8": {walkPDU("1.3.6.1.2.1.2.2.1.8", 1, 1, gosnmp.Integer)},
			},
		}

		client := newResilientSNMPClientWithBackend(context.Background(), backend)

		pdus1, err := client.BulkWalkAll("1.3.6.1.2.1.2.2.1.2")
		if err != nil {
			t.Fatalf("first BulkWalkAll() error = %v", err)
		}
		if len(pdus1) != 1 {
			t.Fatalf("first BulkWalkAll() len = %d, want 1", len(pdus1))
		}
		if len(backend.bulkWalkCalls) != 1 || len(backend.walkAllCalls) != 1 {
			t.Fatalf("after first walk: bulkCalls=%v walkCalls=%v", backend.bulkWalkCalls, backend.walkAllCalls)
		}

		// 已锁定 forceWalkAll = true，后续 walk 不得再调用 BulkWalkAll
		pdus2, err := client.BulkWalkAll("1.3.6.1.2.1.2.2.1.8")
		if err != nil {
			t.Fatalf("second BulkWalkAll() error = %v", err)
		}
		if len(pdus2) != 1 {
			t.Fatalf("second BulkWalkAll() len = %d, want 1", len(pdus2))
		}
		if len(backend.bulkWalkCalls) != 1 {
			t.Fatalf("bulkWalkCalls = %v, want only 1 call after forceWalkAll locked", backend.bulkWalkCalls)
		}
		if len(backend.walkAllCalls) != 2 {
			t.Fatalf("walkAllCalls = %v, want 2 calls", backend.walkAllCalls)
		}
	})

	t.Run("正常设备首次 BulkWalkAll 有数据后置 bulkVerified=true，后续空表不再额外探测 WalkAll", func(t *testing.T) {
		backend := &fakeSNMPWalkBackend{
			version: gosnmp.Version2c,
			bulkResults: map[string][]gosnmp.SnmpPDU{
				"1.3.6.1.2.1.2.2.1.2": {walkPDU("1.3.6.1.2.1.2.2.1.2", 1, []byte("GigabitEthernet0/0/1"), gosnmp.OctetString)},
				"1.3.6.1.4.1.2011.5.25": {},
			},
			walkResults: map[string][]gosnmp.SnmpPDU{
				"1.3.6.1.4.1.2011.5.25": {walkPDU("1.3.6.1.4.1.2011.5.25", 1, 1, gosnmp.Integer)},
			},
		}

		client := newResilientSNMPClientWithBackend(context.Background(), backend)

		pdus1, err := client.BulkWalkAll("1.3.6.1.2.1.2.2.1.2")
		if err != nil || len(pdus1) != 1 {
			t.Fatalf("first BulkWalkAll() = (%d, %v), want (1, nil)", len(pdus1), err)
		}

		pdus2, err := client.BulkWalkAll("1.3.6.1.4.1.2011.5.25")
		if err != nil {
			t.Fatalf("second BulkWalkAll() error = %v", err)
		}
		if len(pdus2) != 0 {
			t.Fatalf("second BulkWalkAll() len = %d, want 0", len(pdus2))
		}
		if len(backend.walkAllCalls) != 0 {
			t.Fatalf("bulkVerified=true 后空表不应触发 WalkAll，实际 walkAllCalls=%v", backend.walkAllCalls)
		}
		if len(backend.bulkWalkCalls) != 2 {
			t.Fatalf("bulkWalkCalls = %v, want 2 calls", backend.bulkWalkCalls)
		}
	})
}

func TestS2700_CollectWalkMemSizeFree_IndexAligned(t *testing.T) {
	sizeOID := "1.3.6.1.4.1.2011.6.1.2.1.1.2"
	freeOID := "1.3.6.1.4.1.2011.6.1.2.1.1.3"

	t.Run("过滤缺失 size、free > size 与 size <= 0 异常槽位，按有效槽位精准算率", func(t *testing.T) {
		client := &fakeCollectorSNMPClient{
			bulkWalkPackets: map[string][]gosnmp.SnmpPDU{
				sizeOID: {
					walkPDU(sizeOID, 1, 1000, gosnmp.Integer), // 有效槽位 1: used 750
					walkPDU(sizeOID, 2, 2000, gosnmp.Integer), // 有效槽位 2: used 1250
					walkPDU(sizeOID, 3, 500, gosnmp.Integer),  // 异常槽位 3: free(900) > size(500)
					walkPDU(sizeOID, 4, 0, gosnmp.Integer),    // 异常槽位 4: size == 0
					// 槽位 5 缺失 size
				},
				freeOID: {
					walkPDU(freeOID, 1, 250, gosnmp.Integer),
					walkPDU(freeOID, 2, 750, gosnmp.Integer),
					walkPDU(freeOID, 3, 900, gosnmp.Integer),
					walkPDU(freeOID, 4, 0, gosnmp.Integer),
					walkPDU(freeOID, 5, 4000, gosnmp.Integer), // 缺失 size 的槽位 5
				},
			},
		}

		usage, total, used := collectWalkMemSizeFree(client, []string{sizeOID, freeOID})
		if usage == nil || total == nil || used == nil {
			t.Fatalf("expected non-nil memory metrics, got usage=%v total=%v used=%v", usage, total, used)
		}
		if *total != 3000 || *used != 2000 {
			t.Fatalf("total=%d used=%d, want total=3000 used=2000", *total, *used)
		}
		wantUsage := (float64(2000) / float64(3000)) * 100
		if math.Abs(*usage-wantUsage) > 1e-6 {
			t.Fatalf("usage=%v, want %v", *usage, wantUsage)
		}
	})

	t.Run("索引完全错位或无有效行时返回 nil", func(t *testing.T) {
		client := &fakeCollectorSNMPClient{
			bulkWalkPackets: map[string][]gosnmp.SnmpPDU{
				sizeOID: {
					walkPDU(sizeOID, 1, 1000, gosnmp.Integer),
					walkPDU(sizeOID, 3, 500, gosnmp.Integer),
				},
				freeOID: {
					walkPDU(freeOID, 2, 500, gosnmp.Integer),
					walkPDU(freeOID, 3, 800, gosnmp.Integer),
				},
			},
		}

		usage, total, used := collectWalkMemSizeFree(client, []string{sizeOID, freeOID})
		if usage != nil || total != nil || used != nil {
			t.Fatalf("expected (nil, nil, nil) when no valid aligned rows, got (%v, %v, %v)", usage, total, used)
		}
	})

	t.Run("防 int64 溢出", func(t *testing.T) {
		client := &fakeCollectorSNMPClient{
			bulkWalkPackets: map[string][]gosnmp.SnmpPDU{
				sizeOID: {
					walkPDU(sizeOID, 1, int64(math.MaxInt64), gosnmp.Counter64),
					walkPDU(sizeOID, 2, int64(1024), gosnmp.Integer),
				},
				freeOID: {
					walkPDU(freeOID, 1, int64(100), gosnmp.Integer),
					walkPDU(freeOID, 2, int64(512), gosnmp.Integer),
				},
			},
		}

		usage, total, used := collectWalkMemSizeFree(client, []string{sizeOID, freeOID})
		if usage != nil || total != nil || used != nil {
			t.Fatalf("expected (nil, nil, nil) on int64 overflow, got (%v, %v, %v)", usage, total, used)
		}
	})
}

func TestS2700_CollectMetricsWithClient_IdentityBeforeInterfacesAndInterfaceSecondaryStopLoss(t *testing.T) {
	registry, err := snmpmib.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry() error = %v", err)
	}
	collector := devices.NewSNMPCollectorWithRegistry(zap.NewNop(), registry)

	sysObjOID := registry.Common.System.SysObjectID.OID
	sysDescrOID := registry.Common.Probe.SysDescr.OID
	sysUptimeOID := registry.Common.System.SysUptime.OID
	entModelOID := registry.Common.System.EntPhysicalModelName.OID
	entSoftRevOID := registry.Common.System.EntPhysicalSoftwareRev.OID
	ifDescrOID := registry.Common.Interfaces.IfDescr.OID
	ifHighSpeedOID := registry.Common.Interfaces.IfHighSpeed.OID
	ifOperOID := registry.Common.Interfaces.IfOperStatus.OID
	ifAdminOID := registry.Common.Interfaces.IfAdminStatus.OID
	ifHCInOID := registry.Common.Interfaces.IfHCInOctets.OID
	ifHCOutOID := registry.Common.Interfaces.IfHCOutOctets.OID
	ifAliasOID := registry.Common.Interfaces.IfAlias.OID
	ifInErrorsOID := registry.Common.Interfaces.IfInErrors.OID
	dot3DuplexOID := registry.Common.Ethernet.Dot3DuplexStatus.OID

	sysDescrText := "VRP (R) software, Version 5.70 (S2700 V100R006C05)"

	client := &s2700ContextAwareFakeClient{
		fakeCollectorSNMPClient: &fakeCollectorSNMPClient{
			getPackets: map[string]*gosnmp.SnmpPacket{
				sysObjOID: {
					Variables: []gosnmp.SnmpPDU{
						{Name: sysObjOID, Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.2011.2.23.120"},
					},
				},
				sysDescrOID: {
					Variables: []gosnmp.SnmpPDU{
						{Name: sysDescrOID, Type: gosnmp.OctetString, Value: []byte(sysDescrText)},
					},
				},
				sysUptimeOID: {
					Variables: []gosnmp.SnmpPDU{
						{Name: sysUptimeOID, Type: gosnmp.TimeTicks, Value: uint32(360000)},
					},
				},
			},
			bulkWalkPackets: map[string][]gosnmp.SnmpPDU{
				entModelOID: {
					walkPDU(entModelOID, 1, []byte("S2700-26TP-SI-AC"), gosnmp.OctetString),
				},
				entSoftRevOID: {
					walkPDU(entSoftRevOID, 1, []byte("V100R006C05"), gosnmp.OctetString),
				},
				ifDescrOID: {
					walkPDU(ifDescrOID, 1, []byte("Ethernet0/0/1"), gosnmp.OctetString),
					walkPDU(ifDescrOID, 2, []byte("GigabitEthernet0/0/1"), gosnmp.OctetString),
				},
				ifHighSpeedOID: {
					walkPDU(ifHighSpeedOID, 1, 100, gosnmp.Gauge32),
					walkPDU(ifHighSpeedOID, 2, 1000, gosnmp.Gauge32),
				},
				ifOperOID: {
					walkPDU(ifOperOID, 1, 1, gosnmp.Integer),
					walkPDU(ifOperOID, 2, 2, gosnmp.Integer),
				},
				ifAdminOID: {
					walkPDU(ifAdminOID, 1, 1, gosnmp.Integer),
					walkPDU(ifAdminOID, 2, 1, gosnmp.Integer),
				},
				ifHCInOID: {
					walkPDU(ifHCInOID, 1, uint64(1024), gosnmp.Counter64),
					walkPDU(ifHCInOID, 2, uint64(2048), gosnmp.Counter64),
				},
				ifHCOutOID: {
					walkPDU(ifHCOutOID, 1, uint64(512), gosnmp.Counter64),
					walkPDU(ifHCOutOID, 2, uint64(4096), gosnmp.Counter64),
				},
				ifAliasOID: {
					walkPDU(ifAliasOID, 1, []byte("should-not-be-collected"), gosnmp.OctetString),
				},
				ifInErrorsOID: {
					walkPDU(ifInErrorsOID, 1, uint64(99), gosnmp.Counter32),
				},
			},
		},
	}

	// 核心流量计数器完成后触发 ctx 超时，验证次要列（ifAlias/错包/丢弃/双工）全部跳过，
	// 但核心接口列表完整保留，且 DeviceIdentity 发生在 Interfaces 之前。
	client.onBulkWalk = func(oid string) {
		if oid == ifHCOutOID {
			client.ctxErr = context.DeadlineExceeded
		}
	}

	metrics, err := collectMetricsWithClient(collector, client, "192.168.10.28", "huawei", registry, time.Now())
	if err != nil {
		t.Fatalf("collectMetricsWithClient() error = %v", err)
	}

	if metrics.Model == nil || *metrics.Model != "S2700-26TP-SI-AC" {
		t.Fatalf("Model = %v, want S2700-26TP-SI-AC", metrics.Model)
	}
	if metrics.FirmwareVersion == nil || *metrics.FirmwareVersion != "V100R006C05" {
		t.Fatalf("FirmwareVersion = %v, want V100R006C05", metrics.FirmwareVersion)
	}
	if len(metrics.Interfaces) != 2 {
		t.Fatalf("len(Interfaces) = %d, want 2", len(metrics.Interfaces))
	}

	identityCallIdx := -1
	ifDescrCallIdx := -1
	for i, oid := range client.bulkWalkCalls {
		if oid == entModelOID && identityCallIdx == -1 {
			identityCallIdx = i
		}
		if oid == ifDescrOID && ifDescrCallIdx == -1 {
			ifDescrCallIdx = i
		}
		if oid == ifAliasOID || oid == ifInErrorsOID || oid == dot3DuplexOID {
			t.Fatalf("secondary interface column %s should be skipped after ctx expiration", oid)
		}
	}
	if identityCallIdx == -1 || ifDescrCallIdx == -1 || identityCallIdx >= ifDescrCallIdx {
		t.Fatalf("expected DeviceIdentity (%d) to run before Interfaces (%d); calls=%v",
			identityCallIdx, ifDescrCallIdx, client.bulkWalkCalls)
	}

	for _, iface := range metrics.Interfaces {
		if iface.PortDescription != nil || iface.InErrors != nil {
			t.Fatalf("secondary fields should be nil after ctx stop-loss, got %+v", iface)
		}
		if iface.IsUp == nil || iface.AdminUp == nil || iface.Speed == nil || iface.InOctets == nil || iface.OutOctets == nil {
			t.Fatalf("core interface fields should be preserved, got %+v", iface)
		}
	}
}
