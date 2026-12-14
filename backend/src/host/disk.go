package host

import (
	"strings"
	"syscall"

	"github.com/prometheus/client_golang/prometheus"
)

// DefaultMount is the default filesystem reported by the disk collector.
const DefaultMount = "/"

// DiskOptions configures the disk collector.
type DiskOptions struct {
	// Mounts is the filesystem allowlist; defaults to ["/"].
	Mounts []string
	// Statfs defaults to syscall.Statfs.
	Statfs func(path string, buf *syscall.Statfs_t) error
}

// MountsFromEnv returns the mount allowlist from HOST_METRICS_MOUNTS, a comma
// separated list of paths, or ["/"] when it is unset or empty.
func MountsFromEnv(getenv func(string) string) []string {
	raw := strings.TrimSpace(getenv("HOST_METRICS_MOUNTS"))
	if raw == "" {
		return []string{DefaultMount}
	}
	mounts := dedupeStrings(strings.Split(raw, ","))
	if len(mounts) == 0 {
		return []string{DefaultMount}
	}
	return mounts
}

// DiskCollector reports filesystem and inode usage for an allowlist of mounts.
type DiskCollector struct {
	mounts []string
	statfs func(path string, buf *syscall.Statfs_t) error

	usedRatio   *prometheus.Desc
	inodesRatio *prometheus.Desc
	success     *prometheus.Desc
}

// NewDiskCollector builds the disk collector.
func NewDiskCollector(options DiskOptions) *DiskCollector {
	mounts := dedupeStrings(options.Mounts)
	if len(mounts) == 0 {
		mounts = []string{DefaultMount}
	}
	statfs := options.Statfs
	if statfs == nil {
		statfs = syscall.Statfs
	}
	return &DiskCollector{
		mounts: mounts,
		statfs: statfs,
		usedRatio: prometheus.NewDesc(
			"openward_host_disk_used_ratio",
			"Used space ratio for a host filesystem.",
			[]string{"mount"}, nil,
		),
		inodesRatio: prometheus.NewDesc(
			"openward_host_inodes_used_ratio",
			"Used inode ratio for a host filesystem.",
			[]string{"mount"}, nil,
		),
		success: prometheus.NewDesc(
			"openward_host_disk_scrape_success",
			"Whether the last disk scrape succeeded for every configured mount.",
			nil, nil,
		),
	}
}

// Describe implements prometheus.Collector.
func (c *DiskCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.usedRatio
	ch <- c.inodesRatio
	ch <- c.success
}

// Collect implements prometheus.Collector.
func (c *DiskCollector) Collect(ch chan<- prometheus.Metric) {
	success := 1.0
	for _, mount := range c.mounts {
		var stats syscall.Statfs_t
		if err := c.statfs(mount, &stats); err != nil {
			success = 0
			continue
		}
		blockSize := uint64(0)
		if stats.Bsize > 0 {
			blockSize = uint64(stats.Bsize)
		}
		totalBytes := stats.Blocks * blockSize
		usedBlocks := uint64(0)
		if stats.Blocks > stats.Bfree {
			usedBlocks = stats.Blocks - stats.Bfree
		}
		usedBytes := usedBlocks * blockSize
		if totalBytes == 0 {
			success = 0
			continue
		}
		ch <- prometheus.MustNewConstMetric(c.usedRatio, prometheus.GaugeValue, float64(usedBytes)/float64(totalBytes), mount)

		if stats.Files == 0 {
			success = 0
			continue
		}
		usedInodes := uint64(0)
		if stats.Files > stats.Ffree {
			usedInodes = stats.Files - stats.Ffree
		}
		ch <- prometheus.MustNewConstMetric(c.inodesRatio, prometheus.GaugeValue, float64(usedInodes)/float64(stats.Files), mount)
	}
	if success == 0 {
		ch <- prometheus.MustNewConstMetric(c.success, prometheus.GaugeValue, 0)
		return
	}
	ch <- prometheus.MustNewConstMetric(c.success, prometheus.GaugeValue, 1)
}
