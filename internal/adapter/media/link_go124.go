//go:build !go1.25 && !linux

package media

import (
	"os"
	"path/filepath"
)

// Go 1.24 lacks Root.Link. The configured storage directory and its ancestors
// must be writable only by trusted users.
func linkObject(dir *os.Root, stage, object string) error {
	return os.Link(filepath.Join(dir.Name(), stage), filepath.Join(dir.Name(), object))
}
