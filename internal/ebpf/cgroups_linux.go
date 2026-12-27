package ebpf

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// findKubepods returns the cgroup that holds all pods of the node. Its name depends on
// the kubelet's settings: kubepods, kubepods.slice or kubelet-kubepods.slice.
func findKubepods(root string) (string, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(root, &st); err != nil {
		return "", fmt.Errorf("cgroup root %s: %w", root, err)
	}
	if st.Type != unix.CGROUP2_SUPER_MAGIC {
		return "", fmt.Errorf("%s is not a cgroup v2 mount; cgroup v1 is not supported", root)
	}
	level := []string{root}
	for range 4 {
		var next []string
		for _, dir := range level {
			for _, d := range subdirs(dir) {
				if name := filepath.Base(d); strings.HasSuffix(strings.TrimSuffix(name, ".slice"), "kubepods") {
					return d, nil
				}
				next = append(next, d)
			}
		}
		level = next
	}
	return "", fmt.Errorf("no kubepods cgroup below %s; is the node's cgroup tree mounted there?", root)
}

func subdirs(dir string) []string {
	entries, _ := os.ReadDir(dir) // a cgroup may vanish at any time
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

// podDirs maps pod UIDs to their cgroups. They are below kubepods, or below its
// burstable and besteffort children.
func podDirs(kubepods string) map[string]string {
	out := map[string]string{}
	level := []string{kubepods}
	for range 2 {
		var next []string
		for _, dir := range level {
			for _, d := range subdirs(dir) {
				name := strings.TrimSuffix(filepath.Base(d), ".slice")
				if i := strings.LastIndex(name, "pod"); i >= 0 && len(name)-i > len("pod")+30 {
					out[strings.ReplaceAll(name[i+len("pod"):], "_", "-")] = d
				} else {
					next = append(next, d)
				}
			}
		}
		level = next
	}
	return out
}

// cgroupID is the number the kernel knows a cgroup by.
func cgroupID(dir string) (uint64, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return 0, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("no inode for %s", dir)
	}
	return st.Ino, nil
}

// findCgroup returns the path of a cgroup inside a pod, or "" if it is gone.
func findCgroup(pod string, id uint64) string {
	found := ""
	_ = filepath.WalkDir(pod, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if got, err := cgroupID(path); err == nil && got == id {
			found = path
			return filepath.SkipAll
		}
		return nil
	})
	return found
}
