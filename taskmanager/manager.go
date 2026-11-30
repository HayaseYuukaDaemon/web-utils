package taskmanager

import (
	"context"
	"maps"
	"sync"
	"uuid"
)

type TaskManager struct {
	tasks      map[string]*TaskMeta
	mainCtx    context.Context
	mainCancel context.CancelFunc
	mu         sync.RWMutex
}

func NewTaskManager(ctx context.Context, cancel context.CancelFunc) *TaskManager {
	return &TaskManager{tasks: map[string]*TaskMeta{}, mainCtx: ctx, mainCancel: cancel}
}

func (tm *TaskManager) Go(meta *TaskMeta) error {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if tm.mainCtx.Err() != nil {
		return tm.mainCtx.Err()
	}
	if meta == nil || meta.f == nil {
		return ErrInvalidTask
	}
	meta.mu.Lock()
	defer meta.mu.Unlock()
	if meta.taskID != "" {
		return ErrTaskDuplicate
	}
	meta.taskID = uuid.New().String()
	meta.ctx, meta.cancel = context.WithCancel(tm.mainCtx)
	meta.done = make(chan struct{})
	if _, ok := tm.tasks[meta.taskID]; ok {
		panic("doomsday")
	}
	tm.tasks[meta.taskID] = meta
	go func() {
		err := meta.f(meta.ctx)
		meta.mu.Lock()
		defer meta.mu.Unlock()
		defer meta.cancel()
		if err != nil {
			meta.err = err
		} else {
			meta.err = ErrTaskDone
		}
		close(meta.done)
	}()
	return nil
}

// 空 ID 直接返回所有 task
// 同时承担 List 语义
func (tm *TaskManager) Groups(groupID string) (filtered map[string]*TaskMeta) {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	if groupID == "" {
		filtered = maps.Clone(tm.tasks)
		return
	}
	filtered = make(map[string]*TaskMeta)
	for id, task := range tm.tasks {
		if task.groupID == groupID {
			filtered[id] = task
		}
	}
	return
}

func (tm *TaskManager) GetTask(taskID string) (task *TaskMeta) {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	task, _ = tm.tasks[taskID]
	return
}

func (tm *TaskManager) CancelAllTask() {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	tm.mainCancel()
}

func (tm *TaskManager) RemoveTask(taskID string) error {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	meta, ok := tm.tasks[taskID]
	if !ok {
		return ErrTaskNotFound
	}
	meta.mu.RLock()
	if meta.err == nil {
		meta.mu.RUnlock()
		return ErrTaskNotDone
	}
	meta.mu.RUnlock()
	delete(tm.tasks, taskID)
	return nil
}
