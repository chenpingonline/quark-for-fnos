package main

import (
	"net"
	"os"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// During emulation /proc/PID/exe may name the emulator. The kernel still
// identifies the process that opened the private listening socket.
func socketPeerMatches(path, rawPID string) bool {
	pid, err := strconv.Atoi(rawPID)
	if err != nil || pid <= 1 {
		return false
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return false
	}
	defer conn.Close()
	raw, err := conn.(*net.UnixConn).SyscallConn()
	if err != nil {
		return false
	}
	matches := false
	err = raw.Control(func(fd uintptr) {
		cred, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		matches = err == nil && int(cred.Pid) == pid && cred.Uid == uint32(os.Geteuid())
	})
	return err == nil && matches
}
