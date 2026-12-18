//go:build !windows

package main

import "os"

func publishDERPMap(source, destination string, replace bool) error {
	if !replace {
		// An administrator may have populated the path since it was read.
		return os.Link(source, destination)
	}
	return os.Rename(source, destination)
}
