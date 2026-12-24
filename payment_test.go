package main

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/target"
)

func TestPaymentIsFollowed(t *testing.T) {
	page := func(kind string) *Tracker { return &Tracker{PageKind: kind, LoggedIn: true} }
	order := func(kind, status string, stage int) *Tracker {
		return &Tracker{PageKind: kind, Order: &OrderProgress{StatusKey: status, Stage: stage}}
	}
	unpaid, placed := order("order_detail", "pending_payment", 0), order("order_detail", "submitted", 0)
	type reading struct {
		tracker     *Tracker
		ready, done bool
	}
	for _, c := range []struct {
		name  string
		asked bool
		steps []reading
	}{
		{"handed over at the checkout", true, []reading{
			{page("checkout"), true, false}, {page("payment"), true, false}, {placed, false, true}, {placed, false, false},
		}},
		{"the agent is still at the checkout", false, []reading{
			{page("checkout"), false, false}, {page("cart"), false, false}, {placed, false, false},
		}},
		{"paid without a handover", false, []reading{
			{page("checkout"), false, false}, {page("payment"), true, false}, {page("orders"), false, false}, {placed, false, true},
		}},
		{"paid on the phone", true, []reading{
			{page("checkout"), true, false}, {unpaid, true, false}, {order("orders", "preparing", 1), false, true},
		}},
		{"a lost connection in between", true, []reading{
			{page("checkout"), true, false}, {&Tracker{PageKind: "error", Error: "x"}, false, false},
			{&Tracker{PageKind: "payment", Stale: true}, false, false}, {placed, false, true},
		}},
		{"went back to the shop", true, []reading{
			{page("checkout"), true, false}, {page("restaurant"), false, false}, {page("checkout"), false, false}, {placed, false, false},
		}},
		{"never paid", true, []reading{
			{unpaid, true, false}, {order("order_detail", "cancelled", -1), false, false}, {placed, false, false},
		}},
		{"an old order in the list", true, []reading{
			{page("checkout"), true, false}, {order("orders", "delivered", 5), false, false}, {placed, false, true},
		}},
		{"an order that was already on its way", false, []reading{
			{placed, false, false}, {order("order_detail", "delivered", 5), false, false},
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			watch := payWatch{asked: c.asked}
			for i, step := range c.steps {
				if ready, done := watch.step(step.tracker); ready != step.ready || done != step.done {
					t.Errorf("reading %d (%s): ready %v, done %v, want %v, %v", i, step.tracker.PageKind, ready, done, step.ready, step.done)
				}
			}
		})
	}
}

func TestPageToShow(t *testing.T) {
	b := &BrowserManager{}
	const home, checkout, cashier = "https://h5.ele.me/", "https://h5.ele.me/checkout/index", "https://wx.tenpay.com/cgi-bin/mmpayweb-bin/checkmweb"
	for _, c := range []struct {
		urls []string
		want target.ID
		tabs int
	}{
		{[]string{"about:blank", home, cashier}, cashier, 3},
		{[]string{home, checkout, "about:blank"}, checkout, 3},
		{[]string{"about:blank", home}, home, 2},
		{nil, "", 0},
	} {
		targets := []*target.Info{{TargetID: "worker", Type: "service_worker", URL: cashier}}
		for _, url := range c.urls {
			targets = append(targets, &target.Info{TargetID: target.ID(url), Type: "page", URL: url})
		}
		if id, tabs := b.pageToShow(targets); id != c.want || tabs != c.tabs {
			t.Errorf("%v: %q of %d, want %q of %d", c.urls, id, tabs, c.want, c.tabs)
		}
	}
}

func TestAskPaymentFlags(t *testing.T) {
	var calls [][]string
	d := newDashboardLauncher(false)
	d.disabled = false
	d.start = func(args []string) error {
		calls = append(calls, args)
		return nil
	}
	if err := d.AskPayment(); err != nil || d.EnsureOnce(true) {
		t.Fatalf("AskPayment err=%v, or the window was started twice", err)
	}
	want := []string{dashboardFlagFromMCP, dashboardFlagAutoTrack, dashboardFlagPayment}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0], want) {
		t.Fatalf("flags %v, want %v", calls, want)
	}
	// It must not ask for the focus: the browser window is the one to look at.
	if _, _, focus, _ := parseDashboardFlags(want); focus {
		t.Fatal("the desktop window would cover the browser")
	}
	d.disabled = true
	if err := d.AskPayment(); errorCode(err) != "dashboard_disabled" {
		t.Fatalf("disabled: %v", err)
	}
}

func TestPaymentIsHandedOver(t *testing.T) {
	t.Parallel()
	site, b := startFake(t, "--host-resolver-rules=MAP *.alipay.com 127.0.0.1")
	ctx := context.Background()
	const checkout = "/ele-checkout-tb/index"
	submit := `<div>确认订单</div><button onclick="document.title='SUBMITTED'">提交订单</button>`
	site.set(checkout, submit)
	provider := strings.Replace(site.url("/cashier/index"), "127.0.0.1", "cashier.alipay.com", 1)
	site.set("/cashier/index", "<div>输入支付密码</div>")

	other := fakeManager(site, filepath.Dir(b.portFile))
	defer other.Close()
	var raised []uint32
	focused, works := false, true
	other.raiseWindow = func(pid uint32, focus bool) bool {
		raised, focused = append(raised, pid), focus
		return works
	}
	browser := uint32(b.chrome.Process.Pid)

	if _, err := other.HandOverPayment(ctx); errorCode(err) != "nothing_to_pay" || len(raised) != 0 {
		t.Errorf("handing over the home page: %v, raised %v", err, raised)
	}
	b.mustOpen(t, site.url(checkout))
	if tracker, err := other.HandOverPayment(ctx); err != nil || tracker.PageKind != "checkout" || !slices.Equal(raised, []uint32{browser}) || focused {
		t.Errorf("handing over the checkout: %+v err=%v, raised %v (browser %d), focus %v", tracker, err, raised, browser, focused)
	}
	if title := b.eval(t, "document.title"); strings.Contains(title, "SUBMITTED") {
		t.Error("handing over submitted the order")
	}
	works = false
	if tracker, err := other.HandOverPayment(ctx); tracker == nil || errorCode(err) != "window_not_found" {
		t.Errorf("a window that stays behind: %+v err=%v", tracker, err)
	}
	works = true

	// At the payment provider the page is out of bounds, but not its window.
	if _, err := other.Observe(ctx, 0, 0); err != nil {
		t.Fatal(err) // connected before the user goes on to pay, as in a real order
	}
	b.mustOpen(t, provider)
	if tracker, err := other.HandOverPayment(ctx); err != nil || tracker.PageKind != "payment" || len(raised) != 3 {
		t.Errorf("handing over the payment page: %+v err=%v, raised %v", tracker, err, raised)
	}
	if err := other.ShowWindow(true); err != nil || !focused {
		t.Errorf("showing the window on a click: err=%v focus=%v", err, focused)
	}
	if tabs := pageTabs(t, b); len(tabs) != 1 || tabs[0] != provider {
		t.Errorf("tabs after showing the payment: %v", tabs)
	}

	// The agent stays away, the user may look at the orders after paying elsewhere.
	for name, leave := range map[string]func(context.Context) error{"orders": other.OpenOrders, "home": other.OpenEleme, "back": other.GoBack} {
		if err := leave(ctx); errorCode(err) != "payment_open" {
			t.Errorf("the agent leaving the payment (%s): %v", name, err)
		}
	}
	if err := other.OpenOrdersAfterPaying(ctx); err != nil {
		t.Fatal(err)
	}
	if tracker, err := other.Tracker(ctx); err != nil || tracker.PageKind != "orders" {
		t.Errorf("orders after paying elsewhere: %+v err=%v", tracker, err)
	}
	if tabs := pageTabs(t, b); len(tabs) != 2 || !slices.Contains(tabs, provider) {
		t.Errorf("the payment page must stay open: %v", tabs)
	}
}
