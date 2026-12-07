//go:build !windows

package slashcmd

import "syscall"

func mkfifoForTest(path string, mode uint32) error {
	return syscall.Mkfifo(path, mode)
}
