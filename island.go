package main

import (
	"math"
	"strings"
)

// The island has a compact form (a capsule lying across the screen), an
// expanded one, a vertical capsule at the left or right edge of the screen, and
// a small handle for when it is put away. The last two name their edge.
const (
	windowModeIslandSide   = "island-side"
	windowModeIslandTucked = "island-tucked"

	edgeLeft  = "left"
	edgeRight = "right"
	edgeTop   = "top"
)

// Sizes and distances in logical pixels. The window is a little larger than
// what is drawn, to leave room for the shadow.
const (
	islandSideWidth  = 84
	islandSideHeight = 256
	islandHandleLong = 120
	islandHandleSlim = 12

	islandMarginX = 16
	islandMarginY = 12

	snapDistance = 8  // the capsule touches an edge
	leaveEdge    = 40 // the vertical capsule was pulled away from its edge
	pushedOut    = 20 // it was pushed over the edge
)

// box is a rectangle on the screen in physical pixels.
type box struct{ X, Y, W, H int }

func (b box) right() int  { return b.X + b.W }
func (b box) bottom() int { return b.Y + b.H }

// within moves a box into another one.
func (b box) within(outer box) box {
	b.X = max(outer.X, min(b.X, outer.right()-b.W))
	b.Y = max(outer.Y, min(b.Y, outer.bottom()-b.H))
	return b
}

// holds is true if the middle of a box is inside this one.
func (b box) holds(other box) bool {
	x, y := other.X+other.W/2, other.Y+other.H/2
	return x >= b.X && x < b.right() && y >= b.Y && y < b.bottom()
}

func scaled(logical int, scale float64) int { return int(math.Round(float64(logical) * scale)) }

func isIslandMode(mode string) bool { return strings.HasPrefix(mode, windowModeIsland) }

func isTucked(mode string) bool { return strings.HasPrefix(mode, windowModeIslandTucked) }

// islandState remembers how the island was left. home is where its compact or
// vertical form belongs, which the expanded form and the handle return to.
type islandState struct {
	dock   string // edge the vertical capsule is at, "" for the horizontal one
	home   box
	placed box // where the window was put last, to notice that it was dragged
}

// resolve turns a requested form into the exact one, with its edge.
func (s *islandState) resolve(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case windowModeIsland, windowModeIslandSide:
		if s.dock != "" {
			return windowModeIslandSide + "-" + s.dock
		}
		return windowModeIsland
	case windowModeIslandExpanded:
		return windowModeIslandExpanded
	case windowModeIslandTucked:
		if s.dock != "" {
			return windowModeIslandTucked + "-" + s.dock
		}
		return windowModeIslandTucked + "-" + edgeTop
	default:
		return windowModeDashboard
	}
}

// start gives the island its first place on a screen: the top centre, or the
// middle of the edge it was left at.
func (s *islandState) start(work box, scale float64) {
	if s.dock != "" {
		s.home = box{W: scaled(islandSideWidth, scale), H: scaled(islandSideHeight, scale)}
		s.home.Y = work.Y + (work.H-s.home.H)/2
		return
	}
	s.home = box{Y: work.Y + scaled(islandMarginY, scale), W: scaled(islandWidth, scale), H: scaled(islandCompactHeight, scale)}
	s.home.X = work.X + (work.W-s.home.W)/2
}

// place returns the window rectangle for a resolved form.
func (s *islandState) place(mode string, work box, scale float64) box {
	to := s.home
	switch mode {
	case windowModeIslandExpanded:
		to.W, to.H = scaled(islandWidth, scale), scaled(islandExpandedHeight, scale)
	case windowModeIslandTucked + "-" + edgeTop:
		to.W, to.H = scaled(islandHandleLong, scale), scaled(islandHandleSlim, scale)
		to.X, to.Y = s.home.X+(s.home.W-to.W)/2, work.Y
	case windowModeIslandTucked + "-" + edgeLeft, windowModeIslandTucked + "-" + edgeRight:
		to.W, to.H = scaled(islandHandleSlim, scale), scaled(islandHandleLong, scale)
		to.Y = s.home.Y + (s.home.H-to.H)/2
	}
	switch s.dock {
	case edgeLeft:
		to.X = work.X
	case edgeRight:
		to.X = work.right() - to.W
	}
	to = to.within(work)
	s.placed = to
	return to
}

// drop decides what becomes of the island where the user let go of it. At the
// left or right edge it stands up, pushed over the top or its own edge it is put
// away, and anywhere else it lies down.
func (s *islandState) drop(mode string, win, work box, scale float64) (string, bool) {
	if abs(win.X-s.placed.X) <= 3 && abs(win.Y-s.placed.Y) <= 3 {
		return mode, false // clicked, not dragged
	}
	near := func(distance int) string {
		margin := scaled(islandMarginX, scale)
		if mode == windowModeIslandSide+"-"+s.dock {
			margin = scaled(islandMarginY, scale)
		}
		switch {
		case win.X+margin <= work.X+scaled(distance, scale):
			return edgeLeft
		case win.right()-margin >= work.right()-scaled(distance, scale):
			return edgeRight
		}
		return ""
	}
	compact := func() box {
		return box{win.X, win.Y, scaled(islandWidth, scale), scaled(islandCompactHeight, scale)}
	}
	stand := func(edge string) string {
		s.dock = edge
		s.home = box{win.X, win.Y, scaled(islandSideWidth, scale), scaled(islandSideHeight, scale)}.within(work)
		return s.resolve(windowModeIsland)
	}

	switch mode {
	case windowModeIsland, windowModeIslandExpanded:
		if mode == windowModeIsland && win.Y+scaled(islandMarginY, scale) < work.Y-scaled(snapDistance, scale) {
			s.home.X, s.home.Y = win.X, work.Y // comes back where the handle is
			s.home = s.home.within(work)
			return s.resolve(windowModeIslandTucked), true
		}
		edge := near(snapDistance)
		if edge == "" {
			s.dock, s.home = "", compact().within(work)
		} else {
			stand(edge)
		}
		return s.resolve(mode), true
	case windowModeIslandSide + "-" + edgeLeft, windowModeIslandSide + "-" + edgeRight:
		if edge := near(-pushedOut); edge != "" {
			stand(edge)
			return s.resolve(windowModeIslandTucked), true
		}
		if edge := near(leaveEdge); edge != "" {
			return stand(edge), true
		}
		lying := compact()
		lying.X = win.X + (win.W-lying.W)/2
		s.dock, s.home = "", lying.within(work)
		return s.resolve(windowModeIsland), true
	}
	return mode, true
}

func abs(n int) int { return max(n, -n) }
