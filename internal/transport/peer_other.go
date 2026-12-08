//go:build !linux

package transport

import (
	"errors"
	"net"
	"os"
)

func ownedByUser(os.FileInfo) bool { return false }

func sameUserPID(*net.UnixConn) (int, error) {
	return 0, errors.New("Unix peer credentials are supported on Linux")
}
