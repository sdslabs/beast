package Taskerpool

import (
	"fmt"
	"sync"
	"testing"
)

func TestErrorHistoryBoundsAndCopy(t *testing.T) {
	queue := InitQueue(0, nil)
	defer queue.Stop()
	queue.RecordError(nil)
	if len(queue.Errors()) != 0 {
		t.Fatal("nil errors must be ignored")
	}
	for i := 0; i < maxRecordedErrors+17; i++ {
		queue.RecordError(fmt.Errorf("failure %d", i))
	}
	errs := queue.Errors()
	if len(errs) != maxRecordedErrors || cap(queue.errors) > 2*maxRecordedErrors {
		t.Fatalf("unbounded error history: len=%d cap=%d", len(errs), cap(queue.errors))
	}
	if errs[0].Error() != "failure 17" || errs[len(errs)-1].Error() != fmt.Sprintf("failure %d", maxRecordedErrors+16) {
		t.Fatalf("history did not retain newest failures: %v ... %v", errs[0], errs[len(errs)-1])
	}
	errs[0] = nil
	if queue.Errors()[0] == nil {
		t.Fatal("Errors returned internal storage")
	}
}

func TestErrorHistoryConcurrentSnapshots(t *testing.T) {
	queue := InitQueue(1, nil)
	defer queue.Stop()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < maxRecordedErrors; j++ {
				queue.RecordError(fmt.Errorf("failure %d", j))
				errs := queue.Errors()
				if len(errs) > maxRecordedErrors {
					t.Errorf("snapshot exceeds bound: %d", len(errs))
				}
				if len(errs) > 0 {
					errs[0] = nil
				}
			}
		}()
	}
	wg.Wait()
	for _, err := range queue.Errors() {
		if err == nil {
			t.Fatal("snapshot mutation leaked into history")
		}
	}
}
