package taskmanager_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"web-utils/taskmanager"
)

const testTimeout = 5 * time.Second

func newTestManager(t *testing.T) *taskmanager.TaskManager {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return taskmanager.NewTaskManager(ctx, cancel)
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	t.Cleanup(cancel)
	return ctx
}

func waitForTask(t *testing.T, task *taskmanager.TaskMeta) error {
	t.Helper()
	ctx := testContext(t)
	err := task.Wait(ctx)
	if ctx.Err() != nil {
		t.Fatalf("task did not finish before test timeout: %v", ctx.Err())
	}
	return err
}

func TestTaskManagerLifecycle(t *testing.T) {
	tm := newTestManager(t)
	release := make(chan struct{})
	task := taskmanager.NewTask(func(ctx context.Context) error {
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}, "group")
	if group := task.Group(); group != "group" {
		t.Fatalf("Group() = %q, want group", group)
	}
	if id := task.ID(); id != "" {
		t.Fatalf("unregistered task ID = %q, want empty", id)
	}
	if err := task.Error(); !errors.Is(err, taskmanager.ErrNotRegistered) {
		t.Fatalf("unregistered Error() = %v, want ErrNotRegistered", err)
	}
	if err := task.Wait(testContext(t)); !errors.Is(err, taskmanager.ErrNotRegistered) {
		t.Fatalf("unregistered Wait() = %v, want ErrNotRegistered", err)
	}
	if err := tm.Go(task); err != nil {
		t.Fatal(err)
	}
	id := task.ID()
	if id == "" || tm.GetTask(id) != task {
		t.Fatal("submitted task is missing from manager")
	}
	if tasks := tm.Groups(""); len(tasks) != 1 || tasks[id] != task {
		t.Fatalf("Groups(\"\") = %v, want task %s", tasks, id)
	}
	if err := task.Error(); err != nil {
		t.Fatalf("running Error() = %v, want nil", err)
	}
	if err := tm.Go(task); !errors.Is(err, taskmanager.ErrTaskDuplicate) {
		t.Fatalf("duplicate Go() = %v, want ErrTaskDuplicate", err)
	}
	if err := tm.RemoveTask(id); !errors.Is(err, taskmanager.ErrTaskNotDone) {
		t.Fatalf("running RemoveTask() = %v, want ErrTaskNotDone", err)
	}
	close(release)
	if err := waitForTask(t, task); err != nil {
		t.Fatalf("successful Wait() = %v, want nil", err)
	}
	if err := task.Error(); !errors.Is(err, taskmanager.ErrTaskDone) {
		t.Fatalf("completed Error() = %v, want ErrTaskDone", err)
	}
	if err := tm.RemoveTask(id); err != nil {
		t.Fatal(err)
	}
	if tm.GetTask(id) != nil || len(tm.Groups("")) != 0 {
		t.Fatal("removed task is still registered")
	}
	if err := tm.RemoveTask(id); !errors.Is(err, taskmanager.ErrTaskNotFound) {
		t.Fatalf("missing RemoveTask() = %v, want ErrTaskNotFound", err)
	}
	if err := tm.Go(task); !errors.Is(err, taskmanager.ErrTaskDuplicate) {
		t.Fatalf("resubmitting removed task = %v, want ErrTaskDuplicate", err)
	}
}

func TestTaskManagerRejectsInvalidTask(t *testing.T) {
	tests := []struct {
		name string
		task *taskmanager.TaskMeta
	}{
		{"nil", nil},
		{"zero_value", &taskmanager.TaskMeta{}},
		{"nil_function", taskmanager.NewTask(nil, "")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tm := newTestManager(t)
			if err := tm.Go(tt.task); !errors.Is(err, taskmanager.ErrInvalidTask) {
				t.Fatalf("Go() = %v, want ErrInvalidTask", err)
			}
			if tasks := tm.Groups(""); len(tasks) != 0 {
				t.Fatalf("invalid submission registered tasks: %v", tasks)
			}
			if tt.task != nil && tt.task.ID() != "" {
				t.Fatal("rejected task received an ID")
			}
		})
	}
}

func TestTaskManagerRejectsSubmissionAfterCancel(t *testing.T) {
	for _, name := range []string{"fresh_task", "nil_task"} {
		t.Run(name, func(t *testing.T) {
			tm := newTestManager(t)
			tm.CancelAllTask()
			var task *taskmanager.TaskMeta
			if name == "fresh_task" {
				task = taskmanager.NewTask(func(context.Context) error { return nil }, "")
			}
			if err := tm.Go(task); !errors.Is(err, context.Canceled) {
				t.Fatalf("Go() after cancel = %v, want context.Canceled", err)
			}
			if len(tm.Groups("")) != 0 {
				t.Fatal("submission after cancel registered a task")
			}
			if task != nil && task.ID() != "" {
				t.Fatal("rejected task received an ID")
			}
		})
	}
}

func TestTaskManagerConcurrentManagersRejectDuplicate(t *testing.T) {
	first, second := newTestManager(t), newTestManager(t)
	task := taskmanager.NewTask(func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}, "")
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, tm := range []*taskmanager.TaskManager{first, second} {
		go func(tm *taskmanager.TaskManager) {
			<-start
			results <- tm.Go(task)
		}(tm)
	}
	close(start)
	ctx := testContext(t)
	successes, duplicates := 0, 0
	for i := 0; i < 2; i++ {
		select {
		case err := <-results:
			switch {
			case err == nil:
				successes++
			case errors.Is(err, taskmanager.ErrTaskDuplicate):
				duplicates++
			default:
				t.Fatalf("unexpected submission result: %v", err)
			}
		case <-ctx.Done():
			t.Fatal("concurrent submissions did not finish")
		}
	}
	if successes != 1 || duplicates != 1 {
		t.Fatalf("successes=%d, duplicates=%d; want one of each", successes, duplicates)
	}
	if count := len(first.Groups("")) + len(second.Groups("")); count != 1 {
		t.Fatalf("registered task count = %d, want 1", count)
	}
	first.CancelAllTask()
	second.CancelAllTask()
	if err := waitForTask(t, task); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled task Wait() = %v, want context.Canceled", err)
	}
}

func TestTaskManagerParentCancellation(t *testing.T) {
	parent, parentCancel := context.WithCancel(context.Background())
	defer parentCancel()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	tm := taskmanager.NewTaskManager(ctx, cancel)
	task := taskmanager.NewTask(func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}, "")
	if err := tm.Go(task); err != nil {
		t.Fatal(err)
	}
	parentCancel()
	if err := waitForTask(t, task); !errors.Is(err, context.Canceled) {
		t.Fatalf("Wait() after parent cancellation = %v, want context.Canceled", err)
	}
	newTask := taskmanager.NewTask(func(context.Context) error { return nil }, "")
	if err := tm.Go(newTask); !errors.Is(err, context.Canceled) {
		t.Fatalf("Go() after parent cancellation = %v, want context.Canceled", err)
	}
	if newTask.ID() != "" {
		t.Fatal("rejected task received an ID")
	}
}

func TestTaskManagerConcurrentLifecycleAndCancel(t *testing.T) {
	tm := newTestManager(t)
	ctx := testContext(t)
	observerCtx, stopObserver := context.WithCancel(ctx)
	defer stopObserver()
	observerDone := make(chan struct{})
	observerErrors := make(chan error, 1)
	go func() {
		defer close(observerDone)
		for {
			select {
			case <-observerCtx.Done():
				return
			default:
			}
			for id := range tm.Groups("") {
				task := tm.GetTask(id)
				if task == nil {
					continue // Another goroutine may have removed it after Groups.
				}
				if got := task.ID(); got != id {
					observerErrors <- fmt.Errorf("GetTask(%q).ID() = %q", id, got)
					return
				}
				_ = task.Error()
				if err := tm.RemoveTask(id); err != nil &&
					!errors.Is(err, taskmanager.ErrTaskNotFound) && !errors.Is(err, taskmanager.ErrTaskNotDone) {
					observerErrors <- fmt.Errorf("observer RemoveTask(): %w", err)
					return
				}
			}
		}
	}()

	const workers = 128
	start := make(chan struct{})
	admitted := make(chan struct{}, 1)
	results := make(chan error, workers)
	worker := func() error {
		<-start
		task := taskmanager.NewTask(func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}, "")
		err := tm.Go(task)
		if errors.Is(err, context.Canceled) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("worker Go(): %w", err)
		}
		select {
		case admitted <- struct{}{}:
		default:
		}
		if err := task.Wait(ctx); !errors.Is(err, context.Canceled) {
			return fmt.Errorf("worker Wait() = %v, want context.Canceled", err)
		}
		if err := tm.RemoveTask(task.ID()); err != nil && !errors.Is(err, taskmanager.ErrTaskNotFound) {
			return fmt.Errorf("worker RemoveTask(): %w", err)
		}
		return nil
	}
	for i := 0; i < workers; i++ {
		go func() { results <- worker() }()
	}
	cancelDone := make(chan struct{})
	go func() {
		defer close(cancelDone)
		// Ensure at least one task is running when cancellation races submissions.
		select {
		case <-admitted:
			tm.CancelAllTask()
		case <-ctx.Done():
		}
	}()
	close(start)
	for i := 0; i < workers; i++ {
		select {
		case err := <-results:
			if err != nil {
				t.Error(err)
			}
		case <-ctx.Done():
			t.Fatal("concurrent lifecycle workers did not finish")
		}
	}
	select {
	case <-cancelDone:
	case <-ctx.Done():
		t.Fatal("concurrent cancellation did not finish")
	}
	stopObserver()
	select {
	case <-observerDone:
	case <-ctx.Done():
		t.Fatal("lifecycle observer did not stop")
	}
	select {
	case err := <-observerErrors:
		t.Error(err)
	default:
	}
	if tasks := tm.Groups(""); len(tasks) != 0 {
		t.Fatalf("tasks remaining after workers finished: %v", tasks)
	}
}

func TestTaskManagerTaskCanUseManager(t *testing.T) {
	tm := newTestManager(t)
	parent := taskmanager.NewTask(func(ctx context.Context) error {
		child := taskmanager.NewTask(func(context.Context) error { return nil }, "")
		if err := tm.Go(child); err != nil {
			return err
		}
		if tm.GetTask(child.ID()) != child {
			return errors.New("child task is missing from manager")
		}
		if err := child.Wait(ctx); err != nil {
			return err
		}
		if err := tm.RemoveTask(child.ID()); err != nil {
			return err
		}
		tm.CancelAllTask()
		return nil
	}, "")
	if err := tm.Go(parent); err != nil {
		t.Fatal(err)
	}
	if err := waitForTask(t, parent); err != nil {
		t.Fatalf("parent task failed: %v", err)
	}
	if tasks := tm.Groups(""); len(tasks) != 1 || tasks[parent.ID()] != parent {
		t.Fatalf("Groups(\"\") after child removal = %v, want parent task %s", tasks, parent.ID())
	}
}
