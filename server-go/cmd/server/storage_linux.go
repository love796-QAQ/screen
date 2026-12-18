package main

import "syscall"

func managementStorage() map[string]uint64 {
	var fs syscall.Statfs_t
	if syscall.Statfs(updateStore(), &fs) != nil {
		return nil
	}
	return map[string]uint64{"available": fs.Bavail * uint64(fs.Bsize), "total": fs.Blocks * uint64(fs.Bsize)}
}
