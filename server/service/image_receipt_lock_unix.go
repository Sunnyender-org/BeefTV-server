//go:build !windows

package service

import (
	"golang.org/x/sys/unix"
	"os"
)

func lockImageReceiptFile(file *os.File) error { return unix.Flock(int(file.Fd()), unix.LOCK_EX) }
func unlockImageReceiptFile(file *os.File)     { _ = unix.Flock(int(file.Fd()), unix.LOCK_UN) }

func imageReceiptPersistentSpoolSupported() bool { return true }
