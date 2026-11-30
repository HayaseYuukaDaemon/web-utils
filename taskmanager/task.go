package taskmanager

import (
	"context"
	"sync"
)

type TaskMeta struct {
	f func(ctx context.Context) error

	groupID string
	taskID  string
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.RWMutex
	err     error
	done    chan struct{}
}

// f 不得直接或间接调用 runtime.Goexit()，否则任务无法记录结果和通知完成。
func NewTask(f func(ctx context.Context) error, groupID string) *TaskMeta {
	return &TaskMeta{groupID: groupID, f: f}
}

func (m *TaskMeta) Group() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.groupID
}

func (m *TaskMeta) ID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.taskID
}

func (m *TaskMeta) Error() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.taskID == "" {
		return ErrNotRegistered
	}
	return m.err
}

func (m *TaskMeta) Wait(ctx context.Context) error {
	m.mu.RLock()
	if m.taskID == "" {
		m.mu.RUnlock()
		return ErrNotRegistered
	}
	m.mu.RUnlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-m.done:
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.err == ErrTaskDone {
		return nil
	}
	return m.err
}
