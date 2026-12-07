//go:build !windows

package workspace

import (
	"fmt"
	"os"
	"reflect"
)

func downloadRevisionPlatformIdentity(file *os.File, info os.FileInfo) string {
	var identity string
	sys := reflect.ValueOf(info.Sys())
	if sys.Kind() == reflect.Pointer && !sys.IsNil() {
		sys = sys.Elem()
	}
	if sys.Kind() == reflect.Struct {
		for _, key := range []string{"Dev", "Ino", "Ctim", "Ctimespec", "Ctime", "Ctimensec"} {
			if field := sys.FieldByName(key); field.IsValid() && field.CanInterface() {
				identity += fmt.Sprintf(":%s=%v", key, field.Interface())
			}
		}
	}
	return identity
}
