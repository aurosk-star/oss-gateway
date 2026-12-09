//go:build !go1.25 && linux

package media

import (
	"os"

	"golang.org/x/sys/unix"
)

func linkObject(dir *os.Root, stage, object string) error {
	file, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer file.Close()
	fd := int(file.Fd())
	if err := unix.Linkat(fd, stage, fd, object, 0); err != nil {
		return &os.LinkError{Op: "link", Old: stage, New: object, Err: err}
	}
	return nil
}
