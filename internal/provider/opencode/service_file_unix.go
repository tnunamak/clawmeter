//go:build unix

package opencode

import "syscall"

func init() {
	serviceFileReadFlags = syscall.O_NONBLOCK
}
