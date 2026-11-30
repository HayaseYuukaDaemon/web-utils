package taskmanager_test

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"web-utils/taskmanager"
)

func TestTaskWaitConcurrent(t *testing.T) {
	tm := newTestManager(t)
	release := make(chan struct{})
	task := taskmanager.NewTask(func(ctx context.Context) error {
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}, "")
	if err := tm.Go(task); err != nil {
		t.Fatal(err)
	}
	const waiters = 32
	ctx := testContext(t)
	ready := make(chan struct{}, waiters)
	results := make(chan error, waiters)
	for i := 0; i < waiters; i++ {
		go func() {
			ready <- struct{}{}
			results <- task.Wait(ctx)
		}()
	}
	for i := 0; i < waiters; i++ {
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal("waiters did not start")
		}
	}
	close(release)
	for i := 0; i < waiters; i++ {
		select {
		case err := <-results:
			if err != nil {
				t.Errorf("waiter returned %v, want nil", err)
			}
		case <-ctx.Done():
			t.Fatal("concurrent waiters did not finish")
		}
	}
}

func TestTaskWaitReturnsTaskError(t *testing.T) {
	tm := newTestManager(t)
	want := errors.New("task failed")
	task := taskmanager.NewTask(func(context.Context) error { return want }, "")
	if err := tm.Go(task); err != nil {
		t.Fatal(err)
	}
	if err := waitForTask(t, task); !errors.Is(err, want) {
		t.Fatalf("Wait() = %v, want %v", err, want)
	}
	if err := task.Error(); !errors.Is(err, want) {
		t.Fatalf("Error() = %v, want %v", err, want)
	}
}

func TestTaskWaitCallerContext(t *testing.T) {
	for _, name := range []string{"canceled", "deadline_exceeded"} {
		t.Run(name, func(t *testing.T) {
			tm := newTestManager(t)
			task := taskmanager.NewTask(func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			}, "")
			if err := tm.Go(task); err != nil {
				t.Fatal(err)
			}
			var ctx context.Context
			var cancel context.CancelFunc
			var want error
			if name == "canceled" {
				ctx, cancel = context.WithCancel(context.Background())
				cancel()
				want = context.Canceled
			} else {
				ctx, cancel = context.WithTimeout(context.Background(), 10*time.Millisecond)
				want = context.DeadlineExceeded
			}
			defer cancel()
			if err := task.Wait(ctx); !errors.Is(err, want) {
				t.Fatalf("Wait() = %v, want %v", err, want)
			}
			if err := task.Error(); err != nil {
				t.Fatalf("canceling a waiter changed the task result: %v", err)
			}
			tm.CancelAllTask()
			if err := waitForTask(t, task); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled task Wait() = %v, want context.Canceled", err)
			}
		})
	}
}

func TestTaskCompletesWithoutWaiter(t *testing.T) {
	tm := newTestManager(t)
	task := taskmanager.NewTask(func(context.Context) error { return nil }, "")
	if err := tm.Go(task); err != nil {
		t.Fatal(err)
	}
	ctx := testContext(t)
	results := make(chan error, 1)
	// Poll the public result without calling Wait or receiving from done. A
	// blocking completion send would otherwise be accidentally unblocked here.
	go func() {
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			if err := task.Error(); err != nil {
				results <- err
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	select {
	case err := <-results:
		if !errors.Is(err, taskmanager.ErrTaskDone) {
			t.Fatalf("Error() = %v, want ErrTaskDone", err)
		}
	case <-ctx.Done():
		t.Fatal("task did not finish without a waiter")
	}
	if err := waitForTask(t, task); err != nil {
		t.Fatalf("waiting after completion = %v, want nil", err)
	}
}

func TestTaskObserveDuringRegistration(t *testing.T) {
	observers := []struct {
		name    string
		observe func(*taskmanager.TaskMeta, context.Context)
	}{
		{"Group", func(task *taskmanager.TaskMeta, _ context.Context) { _ = task.Group() }},
		{"ID", func(task *taskmanager.TaskMeta, _ context.Context) { _ = task.ID() }},
		{"Error", func(task *taskmanager.TaskMeta, _ context.Context) { _ = task.Error() }},
		{"Wait", func(task *taskmanager.TaskMeta, ctx context.Context) { _ = task.Wait(ctx) }},
	}
	for _, observer := range observers {
		t.Run(observer.name, func(t *testing.T) {
			tm := newTestManager(t)
			ctx, cancel := context.WithCancel(context.Background())
			cancel() // Wait must return even while the task is running.
			timeout := testContext(t)
			for i := 0; i < 50; i++ {
				task := taskmanager.NewTask(func(context.Context) error { return nil }, "")
				started := make(chan struct{})
				stop := make(chan struct{})
				finished := make(chan struct{})
				go func() {
					defer close(finished)
					observer.observe(task, ctx)
					close(started)
					for {
						select {
						case <-stop:
							return
						case <-timeout.Done():
							return
						default:
						}
						observer.observe(task, ctx)
						runtime.Gosched()
					}
				}()
				select {
				case <-started:
				case <-timeout.Done():
					t.Fatal("observer did not start")
				}
				err := tm.Go(task)
				close(stop)
				select {
				case <-finished:
				case <-timeout.Done():
					t.Fatal("observer did not stop")
				}
				if err != nil {
					t.Fatal(err)
				}
				if err := waitForTask(t, task); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestTaskCancellationWaitsForFunctionExit(t *testing.T) {
	tm := newTestManager(t)
	cancelObserved := make(chan struct{})
	release := make(chan struct{})
	task := taskmanager.NewTask(func(ctx context.Context) error {
		<-ctx.Done()
		close(cancelObserved)
		<-release
		return ctx.Err()
	}, "")
	if err := tm.Go(task); err != nil {
		t.Fatal(err)
	}
	defer func() {
		close(release)
		if err := waitForTask(t, task); !errors.Is(err, context.Canceled) {
			t.Errorf("Wait() after function exit = %v, want context.Canceled", err)
		}
	}()
	tm.CancelAllTask()
	ctx := testContext(t)
	select {
	case <-cancelObserved:
	case <-ctx.Done():
		t.Fatal("task did not observe cancellation")
	}
	if err := task.Error(); err != nil {
		t.Fatalf("unfinished task Error() = %v, want nil", err)
	}
	if err := tm.RemoveTask(task.ID()); !errors.Is(err, taskmanager.ErrTaskNotDone) {
		t.Fatalf("unfinished task RemoveTask() = %v, want ErrTaskNotDone", err)
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := task.Wait(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unfinished task Wait() = %v, want context.DeadlineExceeded", err)
	}
}
