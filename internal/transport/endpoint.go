package transport

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

type endpoint struct {
	pid  int
	path string
}

func socketDirectory(create bool) (string, error) {
	if runtime.GOOS != "linux" {
		return "", errors.New("live discovery is supported on Linux")
	}
	dir := os.Getenv("GOREMOTE_RUNTIME_DIR")
	if dir == "" {
		if base := os.Getenv("XDG_RUNTIME_DIR"); base != "" {
			if err := checkPrivateDirectory(base); err != nil {
				return "", fmt.Errorf("XDG_RUNTIME_DIR: %w", err)
			}
			dir = filepath.Join(base, "goremote")
		} else {
			dir = filepath.Join("/tmp", fmt.Sprintf("goremote-%d", os.Geteuid()))
		}
	}
	if !filepath.IsAbs(dir) || dir != filepath.Clean(dir) {
		return "", fmt.Errorf("socket directory %q must be a clean absolute path", dir)
	}
	if create {
		parent := filepath.Dir(dir)
		real, err := filepath.EvalSymlinks(parent)
		if err != nil {
			return "", err
		}
		if real != parent {
			return "", fmt.Errorf("socket directory %q must not traverse a symlink", dir)
		}
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("create socket directory: %w", err)
		}
	}
	return dir, checkPrivateDirectory(dir)
}

func checkPrivateDirectory(dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("socket directory %q must be absolute", dir)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || !ownedByUser(info) || info.Mode().Perm() != 0o700 {
		return fmt.Errorf("socket directory %q must be a user-owned directory with mode 0700", dir)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	if real != filepath.Clean(dir) {
		return fmt.Errorf("socket directory %q must not traverse a symlink", dir)
	}
	return nil
}

func endpoints() ([]endpoint, error) {
	dir, err := socketDirectory(false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var found []endpoint
	for _, entry := range entries {
		base, socket := strings.CutSuffix(entry.Name(), ".sock")
		pidText, nonce, valid := strings.Cut(base, "-")
		pid, err := strconv.Atoi(pidText)
		if !socket || !valid || err != nil || pid <= 0 || strconv.Itoa(pid) != pidText || len(nonce) != 16 {
			continue
		}
		if _, err := hex.DecodeString(nonce); err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0o600 || !ownedByUser(info) {
			continue
		}
		found = append(found, endpoint{pid: pid, path: filepath.Join(dir, entry.Name())})
	}
	slices.SortStableFunc(found, func(a, b endpoint) int { return a.pid - b.pid })
	return found, nil
}
