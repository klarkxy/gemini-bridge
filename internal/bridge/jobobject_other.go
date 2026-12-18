//go:build !windows

package bridge

type jobObject struct{}

func newJobObject() *jobObject { return nil }

func (j *jobObject) assign(pid uint32) bool { return false }

func (j *jobObject) terminate(code uint32) {}

func (j *jobObject) Close() {}
