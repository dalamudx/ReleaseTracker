package runtimeprobe

import (
	"io"
	"os"
	"path/filepath"
	"syscall"
)

const kubeCADirEnv = "RELEASETRACKER_KUBE_CA_DIR"

// The operator mounts a CA-only directory read-only. os.Root confines even projected-volume symlinks.
func readMountedCA(dir, name string) ([]byte, error) {
	if !filepath.IsAbs(dir) || filepath.Dir(filepath.Clean(dir)) == filepath.Clean(dir) {
		return nil, ErrUnsupportedKubeAuth
	}
	if filepath.IsAbs(name) {
		var err error
		name, err = filepath.Rel(dir, name)
		if err != nil {
			return nil, ErrUnsupportedKubeAuth
		}
	}
	if !filepath.IsLocal(name) || name == "." {
		return nil, ErrUnsupportedKubeAuth
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return nil, ErrAuth
	}
	defer root.Close()
	f, e := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, ErrAuth
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() {
		return nil, ErrAuth
	}
	const max = 1 << 20
	b, e := io.ReadAll(io.LimitReader(f, max+1))
	if e != nil || len(b) == 0 || len(b) > max {
		return nil, ErrAuth
	}
	return b, nil
}
