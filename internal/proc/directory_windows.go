//go:build windows

package proc

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// PrepareLaunchDirectory gives a deep directory a process-owned native spelling.
// The junction changes neither its contents nor ACLs and needs no short names.
func PrepareLaunchDirectory(path string) (string, func(), error) {
	close := func() {}
	if path == "" {
		return path, close, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", close, err
	}
	wide, err := windows.UTF16FromString(abs)
	if err != nil {
		return "", close, err
	}
	if len(wide) < windows.MAX_PATH {
		return path, close, nil
	}
	original, err := os.Stat(abs)
	if err != nil || !original.IsDir() {
		return "", close, fmt.Errorf("launch directory is unavailable: %s", path)
	}
	alias, err := os.MkdirTemp("", "aip-cwd-")
	if err != nil {
		return "", close, err
	}
	close = func() { _ = os.Remove(alias) }
	if err := createDirectoryJunction(alias, abs); err != nil {
		close()
		return "", func() {}, err
	}
	visible, err := os.Stat(alias)
	if err != nil || !os.SameFile(original, visible) {
		close()
		return "", func() {}, fmt.Errorf("launch alias does not identify the requested directory")
	}
	return alias, close, nil
}

// The mount-point wire format follows Go's os directory-junction tests and the
// Windows REPARSE_DATA_BUFFER contract; no shell command interpolates a path.
func createDirectoryJunction(alias, target string) error {
	target = strings.TrimPrefix(target, `\\?\`)
	native := `\??\` + target
	if strings.HasPrefix(target, `\\`) {
		native = `\??\UNC\` + target[2:]
	}
	substitute, err := windows.UTF16FromString(native)
	if err != nil {
		return err
	}
	printName, err := windows.UTF16FromString(target)
	if err != nil {
		return err
	}
	dataLength := 8 + 2*(len(substitute)+len(printName))
	if dataLength+8 > 16384 {
		return fmt.Errorf("native directory junction exceeds Windows buffer size")
	}
	header := struct {
		Tag                      uint32
		Length, Reserved         uint16
		SubOffset, SubLength     uint16
		PrintOffset, PrintLength uint16
	}{windows.IO_REPARSE_TAG_MOUNT_POINT, uint16(dataLength), 0, 0, uint16(2 * (len(substitute) - 1)), uint16(2 * len(substitute)), uint16(2 * (len(printName) - 1))}
	var buffer bytes.Buffer
	_ = binary.Write(&buffer, binary.LittleEndian, header)
	_ = binary.Write(&buffer, binary.LittleEndian, substitute)
	_ = binary.Write(&buffer, binary.LittleEndian, printName)
	name, err := windows.UTF16PtrFromString(alias)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	data := buffer.Bytes()
	var returned uint32
	return windows.DeviceIoControl(handle, windows.FSCTL_SET_REPARSE_POINT, &data[0], uint32(len(data)), nil, 0, &returned, nil)
}
