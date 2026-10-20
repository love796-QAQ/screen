package main

import (
	"golang.org/x/sys/unix"
	"net"
	"os"
)

func desktopSocketPair() (net.Conn, *os.File, error) {
	fd, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	parent, child := os.NewFile(uintptr(fd[0]), "desktop-parent"), os.NewFile(uintptr(fd[1]), "desktop-child")
	conn, err := net.FileConn(parent)
	parent.Close()
	if err != nil {
		child.Close()
		return nil, nil, err
	}
	return conn, child, nil
}
