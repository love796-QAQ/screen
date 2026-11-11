//go:build !linux

package updates

import (
	"fmt"
	"os"
)

type componentData struct {
	Data   []byte
	Mode   os.FileMode
	UID    int
	GID    int
	Exists bool
}

func readComponent(root, name string, limit int64) (componentData, error) {
	return componentData{}, fmt.Errorf("component file operations require Linux")
}

func writeComponent(root, name string, data []byte, mode os.FileMode, uid, gid int) error {
	return fmt.Errorf("component file operations require Linux")
}

func removeComponent(root, name string) error {
	return fmt.Errorf("component file operations require Linux")
}
