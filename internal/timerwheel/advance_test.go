package timerwheel

import (
	"fmt"
	"math/rand"
	"reflect"
	"testing"
	"time"
)

// Compare the fast path with the existing tick path, including all four levels,
// timer stop/reuse, callbacks that rearm themselves, and advances split in chunks.
func TestAdvanceMatchesTicks(t *testing.T) {
	for _, size := range []uint32{16, 1024} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			fast, _ := NewTimerWEx(time.Millisecond, size, 2, 4)
			slow, _ := NewTimerWEx(time.Millisecond, size, 2, 4)
			var got, want []string
			setup := func(w *Wheel, trace *[]string) {
				rng := rand.New(rand.NewSource(42))
				timers := make([]Timer, 80)
				for i := range timers {
					i := i
					delay := time.Duration(rng.Intn(200000)) * time.Millisecond
					var callback TimerCallback
					fires := 0
					callback = func(any, any) {
						*trace = append(*trace, fmt.Sprintf("%d@%d", i, w.ticks[0]))
						fires++
						if fires < 3 {
							if err := w.Start(&timers[i], delay/2+time.Millisecond, Event{Callback: callback}); err != nil {
								t.Fatal(err)
							}
						}
					}
					if err := w.Start(&timers[i], delay, Event{Callback: callback}); err != nil {
						t.Fatal(err)
					}
					if i%7 == 0 {
						w.Stop(&timers[i])
					}
				}
			}
			setup(fast, &got)
			setup(slow, &want)
			for _, n := range []uint64{1, 15, 64, 1024, 65536, 500000} {
				fast.Advance(n)
				for i := uint64(0); i < n; i++ {
					slow.OnTick()
				}
				if !reflect.DeepEqual(got, want) || fast.ticks != slow.ticks || fast.ActiveTimers() != slow.ActiveTimers() {
					t.Fatalf("advance %d: fast %v; slow %v; cursors %v/%v", n, got, want, fast.ticks, slow.ticks)
				}
			}
		})
	}
}

func TestAdvanceEmptyYearThenStart(t *testing.T) {
	w, _ := New(100*time.Millisecond, 1024)
	w.Advance(uint64(366 * 24 * time.Hour / (100 * time.Millisecond)))
	fired := false
	var timer Timer
	if err := w.Start(&timer, time.Second, Event{Callback: func(any, any) { fired = true }}); err != nil {
		t.Fatal(err)
	}
	w.Advance(10)
	if fired {
		t.Fatal("timer fired early after idle advance")
	}
	w.Advance(1)
	if !fired {
		t.Fatal("timer did not fire after idle advance")
	}
}
