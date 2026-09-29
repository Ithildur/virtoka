package panel

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestPeriodicWorkerShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		passes := 0
		worker := periodicWorker("slow", time.Minute, func(ctx context.Context) {
			passes++
			if ctx.Err() != nil {
				t.Fatal("started another pass after cancellation")
			}
			if passes == 2 {
				if time.Since(start) != time.Minute {
					t.Fatal("expected an immediate pass followed by the first tick")
				}
				time.Sleep(2 * time.Minute)
				cancel()
			}
		})
		if err := worker.run(ctx); !errors.Is(err, context.Canceled) || passes != 2 {
			t.Fatalf("stopped after %d passes: %v", passes, err)
		}
	})
}
