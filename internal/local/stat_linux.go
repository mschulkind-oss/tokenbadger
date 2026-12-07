//go:build linux

package local

import "syscall"

func statCtime(s *syscall.Stat_t) (int64, int64) {
	return s.Ctim.Sec, s.Ctim.Nsec
}
