package main

import (
	"path/filepath"
	"testing"
)

func TestIslandForms(t *testing.T) {
	var island islandState
	for _, c := range []struct{ dock, mode, want string }{
		{"", "island", "island"}, {"", " Island-Expanded ", "island-expanded"},
		{"", "island-tucked", "island-tucked-top"}, {"", "bogus", "dashboard"},
		{edgeLeft, "island", "island-side-left"}, {edgeRight, "island-side", "island-side-right"},
		{edgeRight, "island-expanded", "island-expanded"}, {edgeRight, "island-tucked", "island-tucked-right"},
		{edgeLeft, "dashboard", "dashboard"},
	} {
		island.dock = c.dock
		if got := island.resolve(c.mode); got != c.want {
			t.Errorf("resolve(%q) at %q = %q, want %q", c.mode, c.dock, got, c.want)
		}
	}
	for mode, saved := range map[string]string{
		"island-side-left": "island", "island-tucked-top": "island", "island-expanded": "island", "dashboard": "dashboard", "": "dashboard",
	} {
		if got := normalizeSavedWindowMode(mode); got != saved {
			t.Errorf("%q is remembered as %q, want %q", mode, got, saved)
		}
	}
}

// Every step is one drag, on screens of different scale and place. Moves are in
// logical pixels, relative to where the island was.
func TestDraggingTheIsland(t *testing.T) {
	screens := []struct {
		name  string
		work  box
		scale float64
	}{
		{"100%", box{0, 0, 1920, 1040}, 1},
		{"150%", box{0, 0, 2880, 1728}, 1.5},
		{"second screen, taskbar on top", box{-2560, 48, 2560, 1392}, 1.25},
	}
	for _, screen := range screens {
		t.Run(screen.name, func(t *testing.T) {
			work, px := screen.work, func(n int) int { return scaled(n, screen.scale) }
			var island islandState
			island.start(work, screen.scale)
			mode := windowModeIsland
			now := island.place(mode, work, screen.scale)
			if now.X != work.X+(work.W-px(islandWidth))/2 || now.Y != work.Y+px(islandMarginY) {
				t.Fatalf("first place: %+v", now)
			}
			// drag moves the window by the mouse, or to an edge with "left" and so on
			drag := func(what string, x, y int, want string, moves bool) {
				t.Helper()
				win := now
				win.X, win.Y = win.X+px(x), win.Y+px(y)
				got, moved := island.drop(mode, win, work, screen.scale)
				if got != want || moved != moves {
					t.Fatalf("%s: %q (moved %v), want %q (%v)", what, got, moved, want, moves)
				}
				mode = got
				if moved {
					now = island.place(mode, work, screen.scale)
				}
				if now.within(work) != now {
					t.Fatalf("%s: %+v is off the screen", what, now)
				}
			}
			toLeft, toRight := func() int { return int(float64(work.X-now.X)/screen.scale) - islandMarginX }, func() int {
				return int(float64(work.right()-now.right())/screen.scale) + islandMarginX
			}

			drag("a click", 0, 0, "island", false)
			drag("a move", -100, 200, "island", true)
			if now.W != px(islandWidth) || now.H != px(islandCompactHeight) {
				t.Fatalf("size after a move: %+v", now)
			}
			drag("to the right edge", toRight(), 40, "island-side-right", true)
			if now.right() != work.right() || now.W != px(islandSideWidth) || now.H != px(islandSideHeight) {
				t.Fatalf("standing at the right edge: %+v", now)
			}
			drag("a wobble at the edge", -20, 100, "island-side-right", true)
			if now.right() != work.right() {
				t.Fatalf("did not go back to the edge: %+v", now)
			}
			height := now.Y
			drag("over the right edge", 40, 0, "island-tucked-right", true)
			if now.right() != work.right() || now.W != px(islandHandleSlim) || now.H != px(islandHandleLong) {
				t.Fatalf("handle at the right edge: %+v", now)
			}
			mode = island.resolve(windowModeIsland) // the handle was clicked
			now = island.place(mode, work, screen.scale)
			if mode != "island-side-right" || now.Y != height {
				t.Fatalf("back from the handle: %q %+v, want the height %d", mode, now, height)
			}
			drag("away from the edge", -500, 0, "island", true)
			if now.W != px(islandWidth) || island.dock != "" {
				t.Fatalf("lying down again: %+v at %q", now, island.dock)
			}
			drag("to the left edge", toLeft()-30, 0, "island-side-left", true)
			if now.X != work.X {
				t.Fatalf("standing at the left edge: %+v", now)
			}

			// The expanded form opens beside the edge and returns to it.
			mode = windowModeIslandExpanded
			now = island.place(mode, work, screen.scale)
			if now.X != work.X || now.W != px(islandWidth) || now.H != px(islandExpandedHeight) {
				t.Fatalf("expanded at the left edge: %+v", now)
			}
			drag("the expanded form away", 700, 0, "island-expanded", true)
			if got := island.resolve(windowModeIsland); got != "island" {
				t.Fatalf("collapses to %q after leaving the edge", got)
			}
			mode = windowModeIsland
			now = island.place(mode, work, screen.scale)
			x := now.X
			drag("over the top", 0, int(float64(work.Y-now.Y)/screen.scale)-40, "island-tucked-top", true)
			if now.Y != work.Y || now.W != px(islandHandleLong) || now.H != px(islandHandleSlim) {
				t.Fatalf("handle at the top: %+v", now)
			}
			back := island.place(island.resolve(windowModeIsland), work, screen.scale)
			if abs(back.X-x) > 1 || back.Y != work.Y {
				t.Fatalf("back from the top: %+v, want x %d", back, x)
			}
		})
	}
}

func TestIslandEdgeIsRemembered(t *testing.T) {
	store := NewPreferencesStore(filepath.Join(t.TempDir(), "preferences.json"))
	for _, step := range []error{store.SaveAlertDistance(500), store.SaveIslandDock(edgeRight), store.SaveWindowMode("island-side-right")} {
		if step != nil {
			t.Fatal(step)
		}
	}
	prefs, err := store.Load()
	if err != nil || prefs.IslandDock != edgeRight || prefs.WindowMode != windowModeIsland || prefs.AlertM != 500 {
		t.Fatalf("remembered %+v, err=%v", prefs, err)
	}
	if err := store.SaveIslandDock(""); err != nil {
		t.Fatal(err)
	}
	if prefs, _ = store.Load(); prefs.IslandDock != "" {
		t.Fatalf("still at an edge: %+v", prefs)
	}
}
