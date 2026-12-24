package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/chromedp"
)

// The official order page does not promise to update itself, so reading its
// text again and again can report an old status forever. While an order is being
// followed the page is therefore reloaded from time to time.
const (
	defaultRefreshEvery     = 20 * time.Second
	defaultRefreshEverySlow = 60 * time.Second
	defaultRefreshIdle      = 30 * time.Second
	defaultRefreshHeld      = 2 * time.Minute
	defaultOpenGrace        = 6 * time.Second
	refreshSettleTimeout    = 8 * time.Second
)

// liveState remembers the last order that was read successfully, to fall back on
// when a reload fails.
type liveState struct {
	mu    sync.Mutex
	order *Tracker
	url   string
}

func (s *liveState) remember(url string, tracker *Tracker) {
	if tracker.Order == nil || (tracker.PageKind != "orders" && tracker.PageKind != "order_detail") {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := *tracker
	s.order, s.url = &copied, url
}

func (s *liveState) last() (*Tracker, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.order == nil {
		return nil, ""
	}
	copied := *s.order
	return &copied, s.url
}

func (s *rawPageState) age() time.Duration {
	return time.Duration(s.AgeMS * float64(time.Millisecond))
}

func (s *rawPageState) idle() time.Duration {
	return time.Duration(s.IdleMS * float64(time.Millisecond))
}

func (s *rawPageState) held() time.Duration {
	return time.Duration(s.HeldMS * float64(time.Millisecond))
}

// isBrowserErrorPage is true for Chrome's own "no internet" page.
func isBrowserErrorPage(url string) bool { return strings.HasPrefix(url, "chrome-error:") }

// unsettled is true for a page that was opened a moment ago and does not show
// what it is yet. The site can pass through its login page without asking for
// anything, and an order stays blank for some seconds.
func (b *BrowserManager) unsettled(state *rawPageState, tracker *Tracker) bool {
	if state.age() >= b.openGrace {
		return false
	}
	return tracker.PageKind == "login" ||
		tracker.PageKind == "order_detail" && tracker.Order == nil && statusHeading(state.TitleHint) == ""
}

// readSettled reads the page, giving one that has only just been opened time to
// show what it is.
func (b *BrowserManager) readSettled(ctx context.Context, launch bool) (*rawPageState, *Tracker, error) {
	state, err := b.readPageStateRetryMode(ctx, launch)
	if err != nil {
		return nil, nil, err
	}
	tracker := b.trackerFromState(state)
	for deadline := time.Now().Add(b.openGrace); b.unsettled(state, tracker) && time.Now().Before(deadline); {
		if err := b.run(ctx, chromedp.Sleep(400*time.Millisecond)); err != nil {
			return nil, nil, err
		}
		fresh, err := b.readPageStateRetryMode(ctx, false)
		if ctx.Err() != nil || isTerminalTrackerErr(err) {
			return nil, nil, err
		}
		if err == nil {
			state, tracker = fresh, b.trackerFromState(fresh)
		}
	}
	return state, tracker, nil
}

// refreshDue decides whether the order page should be reloaded now. The page's
// own age is used, so the desktop app and the MCP server, which share the tab,
// do not reload it twice as often.
func (b *BrowserManager) refreshDue(state *rawPageState, tracker *Tracker) bool {
	if tracker.PageKind != "orders" && tracker.PageKind != "order_detail" {
		return false
	}
	// Never pull the page away from somebody who is typing, paying or tapping.
	if state.idle() < b.refreshIdle {
		return false
	}
	order := tracker.Order
	settled := order != nil && (order.finished() || order.StatusKey == "pending_payment")
	// A map or field that merely kept the focus must not freeze an order that is
	// on its way. Nothing is known about what happens inside an embedded frame,
	// so an unpaid order, where it may be the cashier, is never touched.
	if state.Busy && (order == nil || settled || min(state.held(), state.idle()) < b.refreshHeld) {
		return false
	}
	every := b.refreshEvery
	if settled {
		every = b.refreshEverySlow
	}
	return state.age() >= every
}

func isTerminalTrackerErr(err error) bool {
	var actionErr *ActionError
	return errors.As(err, &actionErr) && (actionErr.Code == "browser_closed" || actionErr.Code == "dialog_open")
}

// LiveTracker reads order progress like Tracker, but first makes sure the page
// content itself is recent.
func (b *BrowserManager) LiveTracker(ctx context.Context) (*Tracker, error) {
	return b.liveTracker(ctx, true)
}

// LiveTrackerExisting reads and refreshes order progress only when the
// dedicated browser is already running, never reopening a closed window.
func (b *BrowserManager) LiveTrackerExisting(ctx context.Context) (*Tracker, error) {
	return b.liveTracker(ctx, false)
}

func (b *BrowserManager) liveTracker(ctx context.Context, launch bool) (*Tracker, error) {
	tracker, err := b.liveTrackerCore(ctx, launch)
	if err != nil {
		return nil, err
	}
	return b.withDialogNotice(tracker), nil
}

func (b *BrowserManager) liveTrackerCore(ctx context.Context, launch bool) (*Tracker, error) {
	state, current, err := b.readSettled(ctx, launch)
	if err != nil {
		return nil, err
	}
	b.live.remember(state.URL, current)

	var reload chromedp.Action
	if isBrowserErrorPage(state.URL) {
		last, url := b.live.last()
		if last == nil {
			return current, nil
		}
		if state.age() < b.refreshEvery/2 {
			return staleTracker(last), nil
		}
		current, reload = last, chromedp.Navigate(url)
	} else if b.refreshDue(state, current) {
		reload = chromedp.Reload()
	} else {
		return current, nil
	}

	if err := b.load(ctx, 0, reload); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if isTerminalTrackerErr(err) {
			return nil, err
		}
	}
	// The order is drawn some time after the page has loaded, often in steps.
	// Wait until two reads agree so a half-drawn page is not taken for news.
	previous := ""
	for deadline := time.Now().Add(refreshSettleTimeout); time.Now().Before(deadline); {
		state, err := b.readPageStateMode(ctx, false)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if isTerminalTrackerErr(err) {
				return nil, err
			}
			break
		}
		if !isBrowserErrorPage(state.URL) {
			fresh := b.trackerFromState(state)
			moved := fresh.PageKind != current.PageKind
			// The map bubble with the rider's distance appears after the status.
			mapPending := current.Order != nil && current.Order.DistanceM > 0 && fresh.Order != nil &&
				fresh.Order.DistanceM == 0 && fresh.Order.StatusKey == current.Order.StatusKey &&
				time.Until(deadline) > refreshSettleTimeout/2
			if (fresh.Order != nil || moved && !b.unsettled(state, fresh)) && fresh.Fingerprint == previous && !mapPending {
				b.live.remember(state.URL, fresh)
				return fresh, nil
			}
			previous = fresh.Fingerprint
		}
		if err := b.run(ctx, chromedp.Sleep(400*time.Millisecond)); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if isTerminalTrackerErr(err) {
				return nil, err
			}
			break
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if current.Order == nil {
		return current, nil
	}
	return staleTracker(current), nil
}

// staleTracker marks an earlier reading as such instead of presenting it as new.
func staleTracker(tracker *Tracker) *Tracker {
	copied := *tracker
	copied.Stale = true
	copied.Notice = "刚才刷新官方页面没有成功，这里显示的是之前读到的进度，不一定是最新状态。程序会继续重试；也可以查看独立浏览器窗口。"
	return &copied
}
