//go:build windows

package bridge

import "os"

func osStat(name string) (os.FileInfo, error) { return os.Stat(name) }
