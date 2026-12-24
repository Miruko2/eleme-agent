package main

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/systeminfo"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// Paying is always up to the user. This file only makes sure that they see the
// page it happens on, and notices when it is done.

// awaitsPayment is true on the pages where the user checks the order and pays.
func awaitsPayment(tracker *Tracker) bool {
	return tracker.PageKind == "checkout" || tracker.PageKind == "payment" ||
		tracker.Order != nil && tracker.Order.StatusKey == "pending_payment"
}

// isPaymentPage is true where the user pays: at a payment provider, or on the
// site's own page for choosing one.
func (b *BrowserManager) isPaymentPage(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	kind, _ := ClassifyPage(rawURL)
	return isPaymentHost(host) || kind == "payment" && (b.managedPageURL(rawURL) || parsed.Scheme == "https" && isOfficialPageHost(host))
}

// payWatch follows one payment over many readings.
type payWatch struct {
	asked  bool // the agent is done with the checkout and handed it over
	paying bool // it is the user's turn
}

// step takes one reading. ready says that the user should pay now, and done is
// true once, when the order has been paid.
func (w *payWatch) step(tracker *Tracker) (ready, done bool) {
	order := tracker.Order
	switch {
	case tracker.Stale || tracker.Error != "" || tracker.LoginRequired:
		return false, false
	case awaitsPayment(tracker):
		// The agent may still be choosing coupons on the checkout page.
		ready = w.asked || tracker.PageKind != "checkout"
		w.paying = w.paying || ready
		return ready, false
	case order != nil && !order.finished():
		done = w.paying
		*w = payWatch{}
		return false, done
	case order != nil && tracker.PageKind == "order_detail":
		*w = payWatch{} // cancelled, or an old order
	}
	switch tracker.PageKind {
	case "home", "restaurant", "search", "cart":
		*w = payWatch{} // went back to choosing
	}
	return false, false
}

// pageToShow picks the tab that the user has to see: where they pay, or else
// where they check the order.
func (b *BrowserManager) pageToShow(targets []*target.Info) (id target.ID, tabs int) {
	best := -1
	for _, info := range targets {
		if info.Type != "page" {
			continue
		}
		tabs++
		rank := 0
		switch kind, _ := ClassifyPage(info.URL); kind {
		case "payment":
			rank = 3
		case "checkout":
			rank = 2
		default:
			if b.managedPageURL(info.URL) {
				rank = 1
			}
		}
		if rank > best {
			best, id = rank, info.TargetID
		}
	}
	return id, tabs
}

// onBrowser runs a step on a connection of its own to the browser, without one
// to any page: the user may be at a payment provider.
func (b *BrowserManager) onBrowser(step func(browser context.Context, targets []*target.Info) error) error {
	endpoint := b.readEndpoint()
	if endpoint == "" || waitCDP(endpoint, connectTimeout/6) != nil {
		return errBrowserClosed()
	}
	allocator, allocCancel := chromedp.NewRemoteAllocator(b.baseCtx, endpoint)
	root, rootCancel := chromedp.NewContext(allocator)
	defer releaseConnection(nil, nil, rootCancel, allocCancel)
	return bounded(connectTimeout, func() error {
		targets, err := chromedp.Targets(root)
		if err != nil {
			return err
		}
		return step(cdp.WithExecutor(root, chromedp.FromContext(root).Browser), targets)
	})
}

// ShowWindow brings the dedicated browser window in front of the others. The
// keyboard focus only moves there if focus is set.
func (b *BrowserManager) ShowWindow(focus bool) error {
	return b.onBrowser(func(browser context.Context, targets []*target.Info) error {
		if id, tabs := b.pageToShow(targets); tabs > 1 {
			_ = target.ActivateTarget(id).Do(browser)
		}
		processes, err := systeminfo.GetProcessInfo().Do(browser)
		if err != nil {
			return err
		}
		for _, process := range processes {
			if process.Type == "browser" && b.raiseWindow(uint32(process.ID), focus) {
				return nil
			}
		}
		return &ActionError{Code: "window_not_found", Message: "没能把独立浏览器窗口带到前面，请从任务栏手动切换到它。"}
	})
}

// addressWarning is not empty when the checkout page does not mention the address
// that the user chose.
func (b *BrowserManager) addressWarning(checkout *Tracker) string {
	saved := b.SavedAddressPreference()
	if saved == nil || checkout.PageKind != "checkout" || strings.Contains(normalizeForCompare(checkout.PageText), normalizeForCompare(saved.Title)) {
		return ""
	}
	return "结算页上没有看到用户选的收货地址“" + cleanSavedAlias(saved.Alias, saved.Title) + "”。请先核对这单送到哪里，和用户确认后再付款。"
}

// showLogin brings the window up, without the keyboard focus, when the agent
// cannot go on before the user has signed in there.
func (b *BrowserManager) showLogin(tracker *Tracker) {
	if tracker.LoginRequired {
		_ = b.ShowWindow(false)
	}
}

// HandOverPayment shows the user the page on which they check the order and pay.
func (b *BrowserManager) HandOverPayment(ctx context.Context) (*Tracker, error) {
	tracker, err := b.TrackerExisting(ctx)
	if isPaymentOpen(err) {
		tracker, err = &Tracker{PageKind: "payment", PageLabel: "支付页"}, nil
	}
	if err != nil {
		return nil, err
	}
	if !awaitsPayment(tracker) {
		return nil, &ActionError{Code: "nothing_to_pay", Message: "独立浏览器当前不在结算页或付款页（现在是：" + tracker.PageLabel + "）。请先把订单带到结算页，再请用户付款。"}
	}
	return tracker, b.ShowWindow(false)
}

// OpenOrdersAfterPaying also works while a payment page is open, for someone who
// paid on their phone. That page stays as it is, in its own tab. It takes the
// user's word, because the new tab covers the payment.
func (b *BrowserManager) OpenOrdersAfterPaying(ctx context.Context) error {
	err := b.OpenOrders(ctx)
	if !isPaymentOpen(err) {
		return err
	}
	return b.onBrowser(func(browser context.Context, _ []*target.Info) error {
		if _, err := target.CreateTarget(b.ordersURL).Do(browser); err != nil {
			return err
		}
		for range 20 { // until the new tab counts as an official page
			time.Sleep(150 * time.Millisecond)
			targets, err := target.GetTargets().Do(browser)
			if err != nil {
				return err
			}
			if official, _, _ := b.choosePage(targets); official != "" {
				break
			}
		}
		return nil
	})
}

func isPaymentOpen(err error) bool { return errorCodeOf(err) == "payment_open" }

// errorCodeOf is empty for errors that are no ActionError.
func errorCodeOf(err error) string {
	var actionErr *ActionError
	if errors.As(err, &actionErr) {
		return actionErr.Code
	}
	return ""
}
