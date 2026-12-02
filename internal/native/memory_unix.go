//go:build darwin || linux

package native

import (
	"fmt"
	"syscall"
)

func Alloc(n int) ([]byte, error) {
	return syscall.Mmap(-1, 0, n, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_PRIVATE|syscall.MAP_ANON)
}
func Free(b []byte) error {
	if len(b) == 0 {
		return nil
	}
	return syscall.Munmap(b)
}
func Protect(b []byte, exec, write bool) error {
	if exec && write {
		return fmt.Errorf("writable executable memory is forbidden")
	}
	if len(b) == 0 {
		return nil
	}
	p := syscall.PROT_READ
	if exec {
		p |= syscall.PROT_EXEC
	}
	if write {
		p |= syscall.PROT_WRITE
	}
	return syscall.Mprotect(b, p)
}
