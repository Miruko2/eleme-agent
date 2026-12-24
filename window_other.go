//go:build !windows

package main

// Placing windows by hand is only implemented for Windows. Elsewhere the island
// keeps its horizontal form, and the browser tab is only activated.

func ownFrame() (win, work box, scale float64, ok bool) { return box{}, box{}, 0, false }

func floatOwnWindow(box) {}

func ordinaryWindow(bool) {}

func mouseHeld() bool { return false }

func raiseBrowser(uint32, bool) bool { return false }
