package settings_test

import (
	"context"
	"errors"
	"math"
	"testing"
	_ "unsafe"

	"github.com/shirou/gopsutil/v3/disk"

	"github.com/your-org/inspect-system/backend-go/internal/settings"
)

//go:linkname collectDiskMetricsWith github.com/your-org/inspect-system/backend-go/internal/settings.collectDiskMetricsWith
func collectDiskMetricsWith(ctx context.Context, opt settings.DiskCollectOptions) settings.DiskMetrics

func TestCollectDiskMetrics_LinuxFilteringDedupAndSorting(t *testing.T) {
	partitions := []disk.PartitionStat{
		{Device: "/dev/sdb1", Mountpoint: "/var/lib/postgresql", Fstype: "ext4"},
		{Device: "/dev/sdb1", Mountpoint: "/var/lib/postgresql/bind-backup", Fstype: "ext4"},
		{Device: "/dev/sda2", Mountpoint: "/boot", Fstype: "ext4"},
		{Device: "/dev/sda1", Mountpoint: "/mnt/root-bind", Fstype: "ext4"},
		{Device: "/dev/sda1", Mountpoint: "/", Fstype: "ext4"},
		{Device: "/dev/sdc1", Mountpoint: "/data", Fstype: "xfs"},
		{Device: "tmpfs", Mountpoint: "/run", Fstype: "tmpfs"},
		{Device: "/dev/loop0", Mountpoint: "/snap/core/100", Fstype: "squashfs"},
		{Device: "/dev/loop1", Mountpoint: "/mnt/iso", Fstype: "ext4"},
		{Device: "overlay", Mountpoint: "/var/lib/docker/overlay2/abc/merged", Fstype: "overlay"},
	}

	usages := map[string]*disk.UsageStat{
		"/":                   {Path: "/", Total: 1000, Used: 400, Free: 600, UsedPercent: 40.04},
		"/data":               {Path: "/data", Total: 5000, Used: 2500, Free: 2500, UsedPercent: 50.0},
		"/var/lib/postgresql": {Path: "/var/lib/postgresql", Total: 2000, Used: 500, Free: 1500, UsedPercent: 25.0},
	}

	got := collectDiskMetricsWith(context.Background(), settings.DiskCollectOptions{
		GOOS:     "linux",
		RootPath: "/",
		PartitionsFunc: func(_ context.Context, _ bool) ([]disk.PartitionStat, error) {
			return partitions, nil
		},
		UsageFunc: func(_ context.Context, path string) (*disk.UsageStat, error) {
			if stat, ok := usages[path]; ok {
				return stat, nil
			}
			return nil, errors.New("unexpected usage lookup: " + path)
		},
	})

	if len(got.Partitions) != 3 {
		t.Fatalf("expected 3 partitions, got %d: %+v", len(got.Partitions), got.Partitions)
	}

	expectedOrder := []struct {
		mount string
		role  string
		label string
	}{
		{mount: "/", role: "system", label: "系统盘"},
		{mount: "/data", role: "data", label: "数据盘"},
		{mount: "/var/lib/postgresql", role: "data", label: "数据盘"},
	}
	for i, want := range expectedOrder {
		p := got.Partitions[i]
		if p.Mountpoint != want.mount || p.Role != want.role || p.Label != want.label {
			t.Fatalf("partition[%d] = %+v, want mount=%s role=%s label=%s", i, p, want.mount, want.role, want.label)
		}
	}

	if got.Total != 1000 || got.Used != 400 || got.Free != 600 || got.Usage != 40.0 {
		t.Fatalf("top-level disk metrics = %+v, want system disk metrics (1000/400/600/40.0)", got)
	}
}

func TestCollectDiskMetrics_WindowsFilteringAndClassification(t *testing.T) {
	partitions := []disk.PartitionStat{
		{Device: "D:", Mountpoint: "D:", Fstype: "NTFS"},
		{Device: "D:", Mountpoint: `d:\`, Fstype: "NTFS"},
		{Device: "E:", Mountpoint: "E:", Fstype: "CDFS"},
		{Device: "F:", Mountpoint: "F:", Fstype: "NTFS"},
		{Device: "C:", Mountpoint: "C:", Fstype: "NTFS"},
	}

	usages := map[string]*disk.UsageStat{
		"C:": {Path: "C:", Total: 2000, Used: 1000, Free: 1000, UsedPercent: 50.0},
		"D:": {Path: "D:", Total: 4000, Used: 1000, Free: 3000, UsedPercent: 25.0},
		"F:": {Path: "F:", Total: 0, Used: 0, Free: 0, UsedPercent: 0},
	}

	got := collectDiskMetricsWith(context.Background(), settings.DiskCollectOptions{
		GOOS:        "windows",
		SystemDrive: "c:",
		RootPath:    `C:\`,
		PartitionsFunc: func(_ context.Context, _ bool) ([]disk.PartitionStat, error) {
			return partitions, nil
		},
		UsageFunc: func(_ context.Context, path string) (*disk.UsageStat, error) {
			if stat, ok := usages[path]; ok {
				return stat, nil
			}
			return nil, errors.New("unexpected usage lookup: " + path)
		},
	})

	if len(got.Partitions) != 2 {
		t.Fatalf("expected 2 partitions, got %d: %+v", len(got.Partitions), got.Partitions)
	}
	if got.Partitions[0].Mountpoint != "C:" || got.Partitions[0].Role != "system" || got.Partitions[0].Label != "系统盘" {
		t.Fatalf("first partition = %+v, want C: system", got.Partitions[0])
	}
	if got.Partitions[1].Mountpoint != "D:" || got.Partitions[1].Role != "data" || got.Partitions[1].Label != "数据盘" {
		t.Fatalf("second partition = %+v, want D: data", got.Partitions[1])
	}
	if got.Total != 2000 || got.Used != 1000 || got.Free != 1000 || got.Usage != 50.0 {
		t.Fatalf("top-level disk metrics = %+v, want C: metrics", got)
	}
}

func TestCollectDiskMetrics_FallbackAndNumericClamping(t *testing.T) {
	t.Run("Partitions失败时回退到RootPath系统盘并钳制溢出与Usage", func(t *testing.T) {
		got := collectDiskMetricsWith(context.Background(), settings.DiskCollectOptions{
			GOOS:     "linux",
			RootPath: "/",
			PartitionsFunc: func(_ context.Context, _ bool) ([]disk.PartitionStat, error) {
				return nil, errors.New("partitions unavailable")
			},
			UsageFunc: func(_ context.Context, path string) (*disk.UsageStat, error) {
				if path != "/" {
					return nil, errors.New("unexpected path")
				}
				return &disk.UsageStat{
					Path:        "/",
					Fstype:      "ext4",
					Total:       math.MaxUint64,
					Used:        math.MaxUint64 - 1,
					Free:        100,
					UsedPercent: 123.45,
				}, nil
			},
		})

		if len(got.Partitions) != 1 {
			t.Fatalf("expected 1 fallback partition, got %d", len(got.Partitions))
		}
		sys := got.Partitions[0]
		if sys.Mountpoint != "/" || sys.Role != "system" || sys.Label != "系统盘" {
			t.Fatalf("fallback partition = %+v", sys)
		}
		if sys.Total != math.MaxInt64 || sys.Used != math.MaxInt64 || sys.Free != 100 || sys.Usage != 100 {
			t.Fatalf("clamping failed: %+v", sys)
		}
		if got.Total != math.MaxInt64 || got.Usage != 100 {
			t.Fatalf("top-level clamping failed: %+v", got)
		}
	})

	t.Run("Usage负值与-0.0与NaN钳制为正0且同挂载点去重", func(t *testing.T) {
		got := collectDiskMetricsWith(context.Background(), settings.DiskCollectOptions{
			GOOS:     "linux",
			RootPath: "/",
			PartitionsFunc: func(_ context.Context, _ bool) ([]disk.PartitionStat, error) {
				return []disk.PartitionStat{
					{Device: "/dev/sda1", Mountpoint: "/", Fstype: "ext4"},
					{Device: "", Mountpoint: "/data", Fstype: "ext4"},
					{Device: "/dev/sdb1", Mountpoint: "/data", Fstype: "ext4"},
					{Device: "/dev/sdc1", Mountpoint: "/archive", Fstype: "ext4"},
				}, nil
			},
			UsageFunc: func(_ context.Context, path string) (*disk.UsageStat, error) {
				switch path {
				case "/":
					return &disk.UsageStat{Total: 100, Used: 57, Free: 43, UsedPercent: 56.78}, nil
				case "/data":
					return &disk.UsageStat{Total: 100, Used: 0, Free: 100, UsedPercent: math.Copysign(0, -1)}, nil
				case "/archive":
					return &disk.UsageStat{Total: 100, Used: 0, Free: 100, UsedPercent: math.NaN()}, nil
				default:
					return nil, errors.New("unexpected path")
				}
			},
		})

		if len(got.Partitions) != 3 {
			t.Fatalf("expected 3 partitions, got %d", len(got.Partitions))
		}
		if got.Partitions[0].Usage != 56.8 {
			t.Fatalf("expected / usage 56.8, got %v", got.Partitions[0].Usage)
		}
		if got.Partitions[1].Mountpoint != "/archive" || got.Partitions[1].Usage != 0 || math.Signbit(got.Partitions[1].Usage) {
			t.Fatalf("expected /archive usage +0, got %+v", got.Partitions[1])
		}
		if got.Partitions[2].Mountpoint != "/data" || got.Partitions[2].Usage != 0 || math.Signbit(got.Partitions[2].Usage) {
			t.Fatalf("expected /data usage +0, got %+v", got.Partitions[2])
		}
	})
}
