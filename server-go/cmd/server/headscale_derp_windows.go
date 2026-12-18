package main

import (
	"errors"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func publishDERPMap(source, destination string, replace bool) error {
	for attempt := 0; ; attempt++ {
		err := renameDERPMapWindows(source, destination, replace)
		if attempt == 7 || !(errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
			errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)) {
			return err
		}
		// A reader or filesystem filter may briefly hold a handle that
		// prevents replacement. Preserve the published map while retrying.
		time.Sleep(20 * time.Millisecond << attempt)
	}
}

func renameDERPMapWindows(source, destination string, replace bool) error {
	sourceName, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	targetName, err := windows.UTF16FromString(destination)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(sourceName, windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return err
	}
	type renameInfo struct {
		flags      uint32
		root       windows.Handle
		nameLength uint32
		name       [1]uint16
	}
	nameLength := (len(targetName) - 1) * 2
	size := int(unsafe.Offsetof(renameInfo{}.name)) + nameLength
	buffer := make([]byte, max(size, int(unsafe.Sizeof(renameInfo{}))))
	info := (*renameInfo)(unsafe.Pointer(&buffer[0]))
	if replace {
		info.flags = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS
	}
	info.nameLength = uint32(nameLength)
	copy(unsafe.Slice(&info.name[0], len(targetName)-1), targetName[:len(targetName)-1])
	// POSIX rename semantics let existing readers finish using the old file.
	err = windows.SetFileInformationByHandle(handle, windows.FileRenameInfoEx, &buffer[0], uint32(size))
	windows.CloseHandle(handle)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) || errors.Is(err, windows.ERROR_NOT_SUPPORTED) {
		if !replace {
			return os.Link(source, destination)
		}
		return os.Rename(source, destination)
	}
	return err
}
