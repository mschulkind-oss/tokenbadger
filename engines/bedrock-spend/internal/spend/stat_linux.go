package spend

import "syscall"

func statChangeTime(stat *syscall.Stat_t) int64 { return stat.Ctim.Sec*1e9 + stat.Ctim.Nsec }
