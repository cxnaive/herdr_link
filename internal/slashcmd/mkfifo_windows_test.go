//go:build windows

package slashcmd

import "errors"

func mkfifoForTest(path string, mode uint32) error {
	return errors.New("mkfifo unsupported on windows")
}
