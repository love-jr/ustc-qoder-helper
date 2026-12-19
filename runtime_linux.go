package main

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Docker creates absent bind mounts as root. Only initialize /data itself,
// and drop privileges before loading keys or accepting requests.
func initData(dir string) error {
	if os.Geteuid() != 0 || filepath.Clean(dir) != "/data" {
		return nil
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("/data 必须是专用目录")
	}
	st := info.Sys().(*syscall.Stat_t)
	if st.Uid != 1000 || st.Gid != 1000 {
		if err = os.Chown(dir, 1000, 1000); err != nil {
			return err
		}
	}
	if info.Mode().Perm() != 0700 {
		if err = os.Chmod(dir, 0700); err != nil {
			return err
		}
	}
	if err = syscall.Setgroups(nil); err != nil {
		return err
	}
	if err = syscall.Setgid(1000); err != nil {
		return err
	}
	return syscall.Setuid(1000)
}
