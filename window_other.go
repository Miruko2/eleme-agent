//go:build !windows

package main

import (
	"os"
	"syscall"
	"time"
)

// Placing windows by hand is only implemented for Windows. Elsewhere the island
// keeps its horizontal form, and the browser tab is only activated.

func ownFrame() (win, work box, scale float64, ok bool) { return box{}, box{}, 0, false }

func floatOwnWindow(box) {}

func ordinaryWindow(bool) {}

func mouseHeld() bool { return false }

func raiseBrowser(uint32, bool) bool { return false }

func waitForProcessExit(pid int, timeout time.Duration) {
	if pid <= 0 {
		return
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		proc, err := os.FindProcess(pid)
		if err != nil || proc.Signal(syscall.Signal(0)) != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
}
