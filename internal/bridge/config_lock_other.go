//go:build !windows

package bridge

import "time"

type configLock struct{}

func AcquireConfigLock(configPath string, timeout time.Duration) (*configLock, error) {
	return &configLock{}, nil
}

func (l *configLock) Release() {}
