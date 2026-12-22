package Taskerpool

import (
	"errors"
	"testing"
	"time"
)

type testWorker struct {
	err error
}

func (worker *testWorker) PerformTask(Task) error {
	return worker.err
}

func TestPushRollsBackFullQueueMarker(t *testing.T) {
	queue := InitQueue(1, nil)
	if err := queue.Push(Task{ID: "first"}); err != nil {
		t.Fatal(err)
	}
	if err := queue.Push(Task{ID: "second"}); err == nil {
		t.Fatal("expected full queue error")
	}
	queue.Mux.RLock()
	_, marked := queue.InQueue["second"]
	queue.Mux.RUnlock()
	if marked {
		t.Fatal("failed task remained marked in queue")
	}
	queue.Stop()
}

func TestWorkerFailureIsVisibleBeforeCompletion(t *testing.T) {
	done := make(chan bool, 1)
	queue := InitQueue(1, done)
	defer queue.Stop()
	want := errors.New("deploy failed")
	queue.StartWorkers(&testWorker{err: want})
	if err := queue.Push(Task{ID: "task"}); err != nil {
		t.Fatal(err)
	}

	select {
	case <-done:
		if errs := queue.Errors(); len(errs) != 1 || !errors.Is(errs[0], want) {
			t.Fatalf("completion lost worker failure: %v", errs)
		}
	case <-time.After(time.Second):
		t.Fatal("missing completion")
	}
	queue.Stop()
	if err := queue.Push(Task{ID: "after-stop"}); err == nil {
		t.Fatal("expected stopped queue error")
	}
}
