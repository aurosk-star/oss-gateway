//go:build go1.25

package media

import "os"

func linkObject(dir *os.Root, stage, object string) error {
	return dir.Link(stage, object)
}
