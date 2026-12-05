package settings

import (
	"context"
	"math"
	"os"
	"runtime"
	"sort"
	"strings"

	"github.com/shirou/gopsutil/v3/disk"
)

const (
	diskRoleSystem, diskRoleData   = "system", "data"
	diskLabelSystem, diskLabelData = "系统盘", "数据盘"
)

// DiskCollectOptions 为磁盘采集提供可注入的平台与底层探针依赖，便于单测隔离。
type DiskCollectOptions struct {
	GOOS           string
	SystemDrive    string
	RootPath       string
	PartitionsFunc func(ctx context.Context, all bool) ([]disk.PartitionStat, error)
	UsageFunc      func(ctx context.Context, path string) (*disk.UsageStat, error)
}

var ignoredLinuxFSTypes = map[string]struct{}{
	"tmpfs": {}, "devtmpfs": {}, "devpts": {}, "sysfs": {}, "proc": {}, "cgroup": {}, "cgroup2": {},
	"squashfs": {}, "overlay": {}, "overlayfs": {}, "autofs": {}, "mqueue": {}, "hugetlbfs": {},
	"debugfs": {}, "tracefs": {}, "fusectl": {}, "configfs": {}, "pstore": {}, "securityfs": {},
	"efivarfs": {}, "bpf": {}, "ramfs": {}, "rpc_pipefs": {}, "nsfs": {}, "fuse.lxcfs": {}, "iso9660": {}, "udf": {},
}

var ignoredLinuxMountPrefixes = []string{"/boot", "/efi", "/snap", "/run", "/dev", "/proc", "/sys", "/var/lib/docker", "/var/lib/containerd", "/var/lib/kubelet"}

func collectDiskMetrics(ctx context.Context) DiskMetrics {
	return collectDiskMetricsWith(ctx, DiskCollectOptions{})
}

func collectDiskMetricsWith(ctx context.Context, opt DiskCollectOptions) DiskMetrics {
	opt = normalizeDiskCollectOptions(opt)
	partitions, hasSystem := collectFilteredPartitions(ctx, opt)
	if !hasSystem {
		if stat, err := opt.UsageFunc(ctx, opt.RootPath); err == nil && stat != nil && stat.Total > 0 {
			part := toDiskPartition(disk.PartitionStat{Mountpoint: opt.RootPath, Fstype: stat.Fstype}, stat, opt)
			part.Role, part.Label = diskRoleSystem, diskLabelSystem
			partitions = append([]DiskPartitionMetrics{part}, partitions...)
		}
	}
	sort.SliceStable(partitions, func(i, j int) bool {
		if partitions[i].Role != partitions[j].Role {
			return partitions[i].Role == diskRoleSystem
		}
		return partitions[i].Mountpoint < partitions[j].Mountpoint
	})
	metrics := DiskMetrics{Partitions: partitions}
	for _, p := range partitions {
		if p.Role == diskRoleSystem {
			metrics.Total, metrics.Used, metrics.Free, metrics.Usage = p.Total, p.Used, p.Free, p.Usage
			break
		}
	}
	return metrics
}

func normalizeDiskCollectOptions(opt DiskCollectOptions) DiskCollectOptions {
	if opt.GOOS == "" {
		opt.GOOS = runtime.GOOS
	}
	if opt.SystemDrive == "" {
		if opt.SystemDrive = os.Getenv("SystemDrive"); opt.SystemDrive == "" {
			opt.SystemDrive = "C:"
		}
	}
	if opt.RootPath == "" {
		if opt.GOOS == "windows" {
			opt.RootPath = strings.TrimRight(opt.SystemDrive, "\\/") + "\\"
		} else {
			opt.RootPath = rootPath()
		}
	}
	if opt.PartitionsFunc == nil {
		opt.PartitionsFunc = disk.PartitionsWithContext
	}
	if opt.UsageFunc == nil {
		opt.UsageFunc = disk.UsageWithContext
	}
	return opt
}

func collectFilteredPartitions(ctx context.Context, opt DiskCollectOptions) ([]DiskPartitionMetrics, bool) {
	raw, err := opt.PartitionsFunc(ctx, false)
	if err != nil {
		return nil, false
	}
	candidates := filterAndDedupPartitions(raw, opt)
	result := make([]DiskPartitionMetrics, 0, len(candidates))
	hasSystem := false
	for _, p := range candidates {
		stat, err := opt.UsageFunc(ctx, p.Mountpoint)
		if err != nil || stat == nil || stat.Total == 0 {
			continue
		}
		item := toDiskPartition(p, stat, opt)
		if item.Role == diskRoleSystem {
			hasSystem = true
		}
		result = append(result, item)
	}
	return result, hasSystem
}

func filterAndDedupPartitions(raw []disk.PartitionStat, opt DiskCollectOptions) []disk.PartitionStat {
	out := make([]disk.PartitionStat, 0, len(raw))
	if opt.GOOS == "windows" {
		for _, p := range raw {
			if fs := strings.ToLower(strings.TrimSpace(p.Fstype)); strings.TrimSpace(p.Mountpoint) != "" && fs != "cdfs" && fs != "udf" {
				out = append(out, p)
			}
		}
		return dedupByMountpoint(out, true)
	}
	indexByDevice := make(map[string]int, len(raw))
	for _, p := range raw {
		if isIgnoredLinuxPartition(p) {
			continue
		}
		if p.Device == "" {
			out = append(out, p)
			continue
		}
		if idx, exists := indexByDevice[p.Device]; !exists {
			indexByDevice[p.Device] = len(out)
			out = append(out, p)
		} else if preferMountpoint(p.Mountpoint, out[idx].Mountpoint) {
			out[idx] = p
		}
	}
	return dedupByMountpoint(out, false)
}

func dedupByMountpoint(list []disk.PartitionStat, isWindows bool) []disk.PartitionStat {
	seen := make(map[string]struct{}, len(list))
	out := make([]disk.PartitionStat, 0, len(list))
	for _, p := range list {
		key := strings.TrimRight(p.Mountpoint, "/")
		if isWindows {
			key = strings.TrimRight(strings.ToUpper(strings.TrimSpace(p.Mountpoint)), "\\/")
		} else if p.Mountpoint == "/" {
			key = "/"
		}
		if _, ok := seen[key]; !ok && key != "" {
			seen[key] = struct{}{}
			out = append(out, p)
		}
	}
	return out
}

func isIgnoredLinuxPartition(p disk.PartitionStat) bool {
	if p.Mountpoint == "" || strings.HasPrefix(p.Device, "/dev/loop") {
		return true
	}
	if _, ignored := ignoredLinuxFSTypes[strings.ToLower(strings.TrimSpace(p.Fstype))]; ignored {
		return true
	}
	for _, prefix := range ignoredLinuxMountPrefixes {
		if p.Mountpoint == prefix || strings.HasPrefix(p.Mountpoint, prefix+"/") {
			return true
		}
	}
	return false
}

func preferMountpoint(candidate, current string) bool {
	if candidate == "/" || current == "/" {
		return candidate == "/"
	}
	return len(candidate) < len(current) || (len(candidate) == len(current) && candidate < current)
}

func classifyPartition(mountpoint string, opt DiskCollectOptions) (string, string) {
	isSystem := mountpoint == "/"
	if opt.GOOS == "windows" {
		norm := func(s string) string { return strings.TrimRight(strings.ToUpper(strings.TrimSpace(s)), "\\/") }
		isSystem = norm(mountpoint) == norm(opt.SystemDrive)
	}
	if isSystem {
		return diskRoleSystem, diskLabelSystem
	}
	return diskRoleData, diskLabelData
}

func toDiskPartition(p disk.PartitionStat, stat *disk.UsageStat, opt DiskCollectOptions) DiskPartitionMetrics {
	role, label := classifyPartition(p.Mountpoint, opt)
	return DiskPartitionMetrics{
		Mountpoint: p.Mountpoint, Device: p.Device, FSType: p.Fstype,
		Role: role, Label: label,
		Total: clampUint64ToInt64(stat.Total), Used: clampUint64ToInt64(stat.Used),
		Free: clampUint64ToInt64(stat.Free), Usage: clampDiskUsage(stat.UsedPercent),
	}
}

func clampUint64ToInt64(v uint64) int64 {
	if v > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(v)
}

func clampDiskUsage(u float64) float64 {
	if math.IsNaN(u) || math.IsInf(u, -1) || u <= 0 {
		return 0
	}
	if math.IsInf(u, 1) || u > 100 {
		return 100
	}
	return roundFloat(u, 1)
}
