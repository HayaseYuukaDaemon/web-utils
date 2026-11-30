package taskmanager

import "errors"

var ErrTaskDone = errors.New("task done")
var ErrTaskNotDone = errors.New("task not done")
var ErrTaskNotFound = errors.New("task not found")
var ErrNotRegistered = errors.New("task not registered to manager")
var ErrInvalidTask = errors.New("invalid task")
var ErrTaskDuplicate = errors.New("task duplicate")
