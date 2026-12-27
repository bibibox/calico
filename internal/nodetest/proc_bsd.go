//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package nodetest

import "golang.org/x/sys/unix"

func waitNoReap(pid int) bool {
	kq, err := unix.Kqueue()
	if err != nil {
		return false
	}
	defer unix.Close(kq)

	ev := unix.Kevent_t{
		Ident:  uint64(pid),
		Filter: unix.EVFILT_PROC,
		Flags:  unix.EV_ADD | unix.EV_ONESHOT,
		Fflags: unix.NOTE_EXIT,
	}
	for {
		_, err := unix.Kevent(kq, []unix.Kevent_t{ev}, nil, nil)
		if err == unix.EINTR {
			continue
		}
		if err == unix.ESRCH {
			// Process already exited / zombie before kevent registration.
			return true
		}
		if err != nil {
			return false
		}
		break
	}

	events := make([]unix.Kevent_t, 1)
	for {
		n, err := unix.Kevent(kq, nil, events, nil)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return false
		}
		if n > 0 && events[0].Flags&unix.EV_ERROR != 0 {
			return false
		}
		return n > 0
	}
}
