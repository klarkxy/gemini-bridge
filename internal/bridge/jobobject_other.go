//go:build !windows

package bridge

type jobObject struct{}

func newJobObject() (*jobObject, error) { return nil, nil }

func (j *jobObject) assign(pid uint32) bool { return false }

func processAlive(pid uint32) bool { return false }

func (j *jobObject) terminate(code uint32) {}

func (j *jobObject) Close() {}
