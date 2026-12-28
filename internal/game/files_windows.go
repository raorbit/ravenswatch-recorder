package game

import (
	"io"
	"os"

	"golang.org/x/sys/windows"
)

// openShared opens a file for reading while leaving the game free to write, rename or delete it. Windows
// still won't let another file be renamed over it while it is open, so the save, which the game may
// replace that way, is only opened for as long as reading it takes (ReadShared).
func openShared(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

// ReadShared reads a whole file through openShared, up to limit bytes.
func ReadShared(path string, limit int64) ([]byte, error) {
	file, err := openShared(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, limit))
}
