package calico

import (
	"context"
	"log"
	"net/http"
	httppprof "net/http/pprof"
	"os"
	"runtime/pprof"
	"time"
)

// A panic with Super.mu held, which both runTickSafely and net/http recover from, or a deadlock leaves a Hub that is
// up and answers nothing: no service manager restarts that. So it restarts itself.
const (
	lockWatchEvery = 10 * time.Second
	lockWatchTries = 12 // looks in a row the lock may be missed
	// Compacting the database takes its one connection, and whoever wants that with the lock held waits: a look
	// meanwhile counts for this much less. It still counts, as the maintenance itself may be what waits for the lock.
	lockWatchMaint = 15
)

// watchLock calls stuck once sp.mu could not be had for tries looks in a row, every apart. It counts looks rather
// than time: a computer that was frozen meanwhile has used up one or two, not all.
func (sp *Super) watchLock(ctx context.Context, every time.Duration, tries int, stuck func()) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	var got chan struct{} // closed once the lock asked for last was had
	for missed := 0; ; {
		if got == nil {
			got = make(chan struct{})
			go func(got chan struct{}) {
				sp.mu.Lock()
				sp.mu.Unlock()
				close(got)
			}(got)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		select {
		case <-got:
			got, missed = nil, 0
		default:
			step := lockWatchMaint
			if sp.dbMaintRunning.Load() {
				step = 1
			}
			if missed += step; missed >= tries*lockWatchMaint {
				stuck()
				return
			}
		}
	}
}

// restartStuck logs what every goroutine does and starts the Hub again in place, as an update does: not every install
// has a service manager. What changed since the last flush (2 s) is lost.
func restartStuck() {
	time.AfterFunc(10*time.Second, func() { os.Exit(1) }) // the log may be what is stuck
	log.Print("hub stuck: its main lock is held for good; restarting. Every goroutine:")
	_ = pprof.Lookup("goroutine").WriteTo(os.Stderr, 2)
	exe, err := executablePath()
	if err != nil {
		os.Exit(1)
	}
	execUpdated(exe)
}

// debugProfile serves Go's profiles of the running Hub: profile?seconds=10 (CPU), heap, goroutine?debug=2. The
// command line net/http/pprof also has stays out: it may hold the token.
func debugProfile(w http.ResponseWriter, r *http.Request) {
	if name := r.PathValue("name"); name != "profile" {
		httppprof.Handler(name).ServeHTTP(w, r)
		return
	}
	httppprof.Profile(w, r)
}
