package taskmanager_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"web-utils/taskmanager"
)

func TestTaskManagerGroupsEmpty(t *testing.T) {
	tm := newTestManager(t)
	for _, group := range []string{"", "missing"} {
		if tasks := tm.Groups(group); len(tasks) != 0 {
			t.Errorf("empty manager Groups(%q) = %v, want no tasks", group, tasks)
		}
	}
}

func TestTaskManagerGroups(t *testing.T) {
	tm := newTestManager(t)
	var tasks []*taskmanager.TaskMeta
	for _, group := range []string{"a", "a", "b", ""} {
		task := taskmanager.NewTask(func(context.Context) error { return nil }, group)
		if got := task.Group(); got != group {
			t.Fatalf("Group() = %q, want %q", got, group)
		}
		if err := tm.Go(task); err != nil {
			t.Fatal(err)
		}
		if err := waitForTask(t, task); err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, task)
	}
	tests := []struct {
		name  string
		group string
		want  []int
	}{
		{"all_including_ungrouped", "", []int{0, 1, 2, 3}},
		{"multiple_matches", "a", []int{0, 1}},
		{"single_match", "b", []int{2}},
		{"missing_group", "missing", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tm.Groups(tt.group)
			if len(got) != len(tt.want) {
				t.Fatalf("Groups(%q) returned %d tasks, want %d", tt.group, len(got), len(tt.want))
			}
			for _, index := range tt.want {
				task := tasks[index]
				if got[task.ID()] != task {
					t.Errorf("Groups(%q) is missing task %s from group %q", tt.group, task.ID(), task.Group())
				}
			}
		})
	}
}

func TestTaskManagerGroupsReturnsSnapshot(t *testing.T) {
	for _, group := range []string{"", "a"} {
		name := "all"
		if group != "" {
			name = "filtered"
		}
		t.Run(name, func(t *testing.T) {
			tm := newTestManager(t)
			first := taskmanager.NewTask(func(context.Context) error { return nil }, "a")
			if err := tm.Go(first); err != nil {
				t.Fatal(err)
			}
			if err := waitForTask(t, first); err != nil {
				t.Fatal(err)
			}
			result := tm.Groups(group)
			delete(result, first.ID())
			result["foreign"] = first
			if tm.GetTask(first.ID()) != first || tm.GetTask("foreign") != nil {
				t.Fatal("editing returned map changed the manager's registry")
			}
			if current := tm.Groups(group); len(current) != 1 || current[first.ID()] != first {
				t.Fatalf("editing returned map changed later Groups(%q): %v", group, current)
			}

			snapshot := tm.Groups(group)
			second := taskmanager.NewTask(func(context.Context) error { return nil }, "a")
			if err := tm.Go(second); err != nil {
				t.Fatal(err)
			}
			if err := waitForTask(t, second); err != nil {
				t.Fatal(err)
			}
			if err := tm.RemoveTask(first.ID()); err != nil {
				t.Fatal(err)
			}
			if len(snapshot) != 1 || snapshot[first.ID()] != first {
				t.Fatal("later submissions or removals changed an existing snapshot")
			}
			if current := tm.Groups(group); len(current) != 1 || current[second.ID()] != second {
				t.Fatalf("Groups(%q) did not reflect submissions and removals: %v", group, current)
			}
		})
	}
}

func TestTaskManagerGroupsConcurrentSnapshots(t *testing.T) {
	tm := newTestManager(t)
	ctx := testContext(t)
	var seeds []*taskmanager.TaskMeta
	for _, group := range []string{"a", "b", ""} {
		task := taskmanager.NewTask(func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}, group)
		if err := tm.Go(task); err != nil {
			t.Fatal(err)
		}
		seeds = append(seeds, task)
	}
	observerCtx, stopObserver := context.WithCancel(ctx)
	defer stopObserver()
	observed := make(chan struct{}, 1)
	observerDone := make(chan error, 1)
	observe := func() error {
		for {
			select {
			case <-observerCtx.Done():
				return nil
			default:
			}
			for _, group := range []string{"", "a", "b", "missing"} {
				snapshot := tm.Groups(group)
				for id, task := range snapshot {
					if got := task.ID(); got != id {
						return fmt.Errorf("snapshot key %q differs from task ID %q", id, got)
					}
					if got := task.Group(); group != "" && got != group {
						return fmt.Errorf("Groups(%q) included task from group %q", group, got)
					}
					delete(snapshot, id)
				}
				// Edits to caller-owned maps must not affect concurrent registry writes.
				snapshot["foreign"] = seeds[0]
				if tm.GetTask("foreign") != nil {
					return errors.New("returned map aliases the manager's registry")
				}
			}
			select {
			case observed <- struct{}{}:
			default:
			}
		}
	}
	go func() { observerDone <- observe() }()
	select {
	case <-observed:
	case err := <-observerDone:
		t.Fatalf("snapshot observer stopped before workers started: %v", err)
	case <-ctx.Done():
		t.Fatal("snapshot observer did not start")
	}

	const workers = 96
	start := make(chan struct{})
	results := make(chan error, workers)
	for i := 0; i < workers; i++ {
		group := []string{"a", "b", ""}[i%3]
		go func(group string) {
			<-start
			task := taskmanager.NewTask(func(context.Context) error { return nil }, group)
			if err := tm.Go(task); err != nil {
				results <- err
				return
			}
			if err := task.Wait(ctx); err != nil {
				results <- err
				return
			}
			results <- tm.RemoveTask(task.ID())
		}(group)
	}
	close(start)
	for i := 0; i < workers; i++ {
		select {
		case err := <-results:
			if err != nil {
				t.Error(err)
			}
		case <-ctx.Done():
			t.Fatal("group lifecycle workers did not finish")
		}
	}
	stopObserver()
	select {
	case err := <-observerDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("snapshot observer did not stop")
	}
	if tasks := tm.Groups(""); len(tasks) != len(seeds) {
		t.Fatalf("remaining tasks = %d, want %d seed tasks", len(tasks), len(seeds))
	}
	for _, task := range seeds {
		if tm.GetTask(task.ID()) != task {
			t.Fatal("editing snapshots removed a running seed task")
		}
	}
	tm.CancelAllTask()
	for _, task := range seeds {
		if err := waitForTask(t, task); !errors.Is(err, context.Canceled) {
			t.Fatalf("seed task Wait() = %v, want context.Canceled", err)
		}
		if err := tm.RemoveTask(task.ID()); err != nil {
			t.Fatal(err)
		}
	}
	for _, group := range []string{"", "a", "b", "missing"} {
		if tasks := tm.Groups(group); len(tasks) != 0 {
			t.Errorf("tasks remaining in group %q: %v", group, tasks)
		}
	}
}
