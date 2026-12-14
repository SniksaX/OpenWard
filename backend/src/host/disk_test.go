package host

import (
	"errors"
	"strings"
	"syscall"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestMountsFromEnv(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want []string
	}{
		{name: "unset", raw: "", want: []string{"/"}},
		{name: "single", raw: "/data", want: []string{"/data"}},
		{name: "list with spaces and empties", raw: " /, /data ,, /var ", want: []string{"/", "/data", "/var"}},
		{name: "duplicates removed", raw: "/,/data,/,/data", want: []string{"/", "/data"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := MountsFromEnv(func(key string) string {
				if key == "HOST_METRICS_MOUNTS" {
					return tc.raw
				}
				return ""
			})
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("MountsFromEnv() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDiskCollector(t *testing.T) {
	stats := map[string]syscall.Statfs_t{
		"/": {
			Blocks: 100, Bfree: 40, Bsize: 4096,
			Files: 50, Ffree: 20,
		},
		"/data": {
			Blocks: 200, Bfree: 150, Bsize: 4096,
			Files: 100, Ffree: 90,
		},
	}
	collector := NewDiskCollector(DiskOptions{
		Mounts: []string{"/", "/data"},
		Statfs: func(path string, buf *syscall.Statfs_t) error {
			value, ok := stats[path]
			if !ok {
				return errors.New("no such mount")
			}
			*buf = value
			return nil
		},
	})

	expected := `# HELP openward_host_disk_scrape_success Whether the last disk scrape succeeded for every configured mount.
# TYPE openward_host_disk_scrape_success gauge
openward_host_disk_scrape_success 1
# HELP openward_host_disk_used_ratio Used space ratio for a host filesystem.
# TYPE openward_host_disk_used_ratio gauge
openward_host_disk_used_ratio{mount="/"} 0.6
openward_host_disk_used_ratio{mount="/data"} 0.25
# HELP openward_host_inodes_used_ratio Used inode ratio for a host filesystem.
# TYPE openward_host_inodes_used_ratio gauge
openward_host_inodes_used_ratio{mount="/"} 0.6
openward_host_inodes_used_ratio{mount="/data"} 0.1
`
	if err := testutil.CollectAndCompare(collector, strings.NewReader(expected)); err != nil {
		t.Fatalf("unexpected metrics:\n%v", err)
	}
}

func TestDiskCollectorFailure(t *testing.T) {
	collector := NewDiskCollector(DiskOptions{
		Mounts: []string{"/missing"},
		Statfs: func(path string, buf *syscall.Statfs_t) error {
			return errors.New("no such mount")
		},
	})
	expected := `# HELP openward_host_disk_scrape_success Whether the last disk scrape succeeded for every configured mount.
# TYPE openward_host_disk_scrape_success gauge
openward_host_disk_scrape_success 0
`
	if err := testutil.CollectAndCompare(collector, strings.NewReader(expected)); err != nil {
		t.Fatalf("unexpected metrics:\n%v", err)
	}
}

func TestDiskCollectorZeroSizeFails(t *testing.T) {
	collector := NewDiskCollector(DiskOptions{
		Mounts: []string{"/zero"},
		Statfs: func(path string, buf *syscall.Statfs_t) error {
			*buf = syscall.Statfs_t{}
			return nil
		},
	})
	expected := `# HELP openward_host_disk_scrape_success Whether the last disk scrape succeeded for every configured mount.
# TYPE openward_host_disk_scrape_success gauge
openward_host_disk_scrape_success 0
`
	if err := testutil.CollectAndCompare(collector, strings.NewReader(expected)); err != nil {
		t.Fatalf("unexpected metrics:\n%v", err)
	}
}
