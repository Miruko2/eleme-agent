package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func reading(key string, stage, metres int, ref string) *Tracker {
	return &Tracker{PageKind: "order_detail", Order: &OrderProgress{StatusKey: key, Stage: stage, DistanceM: metres, OrderRef: ref}}
}

func TestOrderWatchReportsEachEventOnce(t *testing.T) {
	stale := reading("delivering", 4, 300, "A")
	stale.Stale = true
	steps := []struct {
		name    string
		tracker *Tracker
		want    string
	}{
		{"an old order is on screen", reading("delivered", 5, 0, "OLD"), ""},
		{"rider passes by before pickup", reading("picking_up", 2, 400, "A"), ""},
		{"still far", reading("delivering", 4, 2500, "A"), ""},
		{"exactly on the limit", reading("delivering", 4, 1000, "A"), eventNear},
		{"reading that is not current", stale, ""},
		{"page without an order", &Tracker{PageKind: "home"}, ""},
		{"near after the limit", reading("delivering", 4, 900, "A"), ""},
		{"nearer", reading("delivering", 4, 300, "A"), ""},
		{"away and near again", reading("arriving", 4, 950, "A"), ""},
		{"looking at an older order", reading("delivered", 5, 0, "OLD"), ""},
		{"delivered", reading("delivered", 5, 0, "A"), "delivered"},
		{"still delivered", reading("delivered", 5, 0, "A"), ""},
		{"next order", reading("delivering", 4, 200, "B"), eventNear},
		{"next order cancelled", reading("cancelled", -1, 0, "B"), "cancelled"},
	}
	var watch orderWatch
	for _, step := range steps {
		if got := watch.step(step.tracker, 1000); got != step.want {
			t.Errorf("%s: event %q, want %q", step.name, got, step.want)
		}
	}
	var off orderWatch
	if got := off.step(reading("delivering", 4, 10, "A"), 0); got != "" {
		t.Errorf("distance alert is off but got %q", got)
	}
}

func TestDashboardNotifications(t *testing.T) {
	prefs := NewPreferencesStore(filepath.Join(t.TempDir(), "preferences.json"))
	if _, err := prefs.SaveDefault(SavedAddress{ID: "addr_0123456789abcdef", Title: "示例花园"}, true); err != nil {
		t.Fatal(err)
	}
	var sent []string
	app := &App{browser: &BrowserManager{prefs: prefs}, notify: func(title, body string) error {
		sent = append(sent, title+"/"+body)
		return nil
	}}
	if app.SetAlertDistance(-1) == nil || app.SetAlertDistance(99999) == nil {
		t.Error("nonsense distances were accepted")
	}
	if err := app.SetAlertDistance(1000); err != nil {
		t.Fatal(err)
	}
	saved, err := prefs.Load()
	if err != nil || saved.AlertM != 1000 || saved.Default == nil {
		t.Errorf("preferences after change: %+v err=%v", saved, err)
	}
	for _, text := range []string{"第三方骑士正在送货\n距你\n2.5km", "第三方骑士正在送货\n距你\n850m", "第三方骑士正在送货\n距你\n400m", "订单已送达", "订单已送达"} {
		app.alert(&Tracker{PageKind: "order_detail", Order: ParseOrderProgress(text, "")})
	}
	if len(sent) != 2 || !strings.Contains(sent[0], "850m") || !strings.HasPrefix(sent[1], "外卖已送达") {
		t.Errorf("notifications = %q", sent)
	}
}

func TestDashboardNotificationRetriesAfterFailure(t *testing.T) {
	prefs := NewPreferencesStore(filepath.Join(t.TempDir(), "preferences.json"))
	app := &App{browser: &BrowserManager{prefs: prefs}}
	attempts := 0
	app.notify = func(string, string) error {
		attempts++
		if attempts == 1 {
			return errors.New("notification service unavailable")
		}
		return nil
	}
	if err := app.SetAlertDistance(500); err != nil {
		t.Fatal(err)
	}
	tracker := &Tracker{PageKind: "order_detail", Order: ParseOrderProgress("第三方骑士正在送货\n距你\n500m", "")}
	app.alert(tracker)
	app.alert(tracker)
	app.alert(tracker)
	if attempts != 2 {
		t.Fatalf("notification attempts = %d, want one retry and no duplicate after success", attempts)
	}
}

func TestDashboardNotificationRetrySurvivesDeliveryTransition(t *testing.T) {
	prefs := NewPreferencesStore(filepath.Join(t.TempDir(), "preferences.json"))
	app := &App{browser: &BrowserManager{prefs: prefs}}
	var sent []string
	attempts := 0
	app.notify = func(title, _ string) error {
		attempts++
		if attempts == 1 {
			return errors.New("notification service unavailable")
		}
		sent = append(sent, title)
		return nil
	}
	if err := app.SetAlertDistance(500); err != nil {
		t.Fatal(err)
	}
	app.alert(reading("delivering", 4, 500, "A"))
	app.alert(reading("delivered", 5, 0, "A"))
	app.alert(reading("delivered", 5, 0, "A"))
	if attempts != 3 || len(sent) != 2 || sent[0] != "骑手快到了" || sent[1] != "外卖已送达" {
		t.Fatalf("attempts=%d sent=%q, want retry of near and one delivery notice", attempts, sent)
	}
}

func TestDashboardNotificationCommitsQuietOrderSwitch(t *testing.T) {
	prefs := NewPreferencesStore(filepath.Join(t.TempDir(), "preferences.json"))
	app := &App{browser: &BrowserManager{prefs: prefs}}
	var sent []string
	app.notify = func(title, _ string) error {
		sent = append(sent, title)
		return nil
	}
	app.alert(reading("delivering", 4, 2500, "A"))
	app.alert(reading("delivering", 4, 2500, "B"))
	app.alert(reading("delivered", 5, 0, "B"))
	if len(sent) != 1 || sent[0] != "外卖已送达" {
		t.Fatalf("notifications after quiet order switch = %q, want delivery notice", sent)
	}
}

func TestLostSightIsReportedOncePerGap(t *testing.T) {
	stale := reading("delivering", 4, 2500, "A")
	stale.Stale = true
	good := reading("delivering", 4, 2500, "A")
	gaps := map[string]*Tracker{
		"browser closed":   {PageKind: "error", Error: "x"},
		"login expired":    {PageKind: "login", LoginRequired: true},
		"other page":       {PageKind: "restaurant"},
		"unknown status":   {PageKind: "order_detail"},
		"reloads fail":     stale,
		"some older order": reading("delivered", 5, 0, "OLD"),
	}
	start := time.Now()
	for name, gap := range gaps {
		var watch orderWatch
		var sight sightWatch
		at := func(seconds int, tracker *Tracker) bool {
			watch.step(tracker, 500)
			return sight.step(watch.active, tracker, start.Add(time.Duration(seconds)*time.Second))
		}
		if at(0, gap) || at(600, gap) {
			t.Errorf("%s: reported although no order was being followed", name)
		}
		at(700, good)
		if at(705, gap) || at(760, gap) {
			t.Errorf("%s: a short gap was reported", name)
		}
		if !at(766, gap) || at(900, gap) {
			t.Errorf("%s: want exactly one report per gap", name)
		}
		at(905, good)
		if at(910, gap) || !at(975, gap) {
			t.Errorf("%s: the next gap was not reported", name)
		}
		if _, body := blindText(gap); body == "" || strings.Contains(body, "x。") {
			t.Errorf("%s: body = %q", name, body)
		}
	}

	// Leaving the order page to pay is not a gap, and neither is a finished order.
	for _, last := range []*Tracker{reading("pending_payment", 0, 0, "A"), reading("delivered", 5, 0, "A")} {
		var watch orderWatch
		var sight sightWatch
		for i, tracker := range []*Tracker{reading("submitted", 0, 0, "A"), last, {PageKind: "payment"}, {PageKind: "payment"}} {
			watch.step(tracker, 500)
			if sight.step(watch.active, tracker, start.Add(time.Duration(i)*time.Hour)) {
				t.Errorf("after %s: leaving the page was reported", last.Order.StatusKey)
			}
		}
	}
}

func TestLostSightNotification(t *testing.T) {
	prefs := NewPreferencesStore(filepath.Join(t.TempDir(), "preferences.json"))
	app := &App{browser: &BrowserManager{prefs: prefs}, alertM: 500}
	var sent []string
	broken := false
	app.notify = func(title, _ string) error {
		if broken {
			return errors.New("notification service unavailable")
		}
		sent = append(sent, title)
		return nil
	}
	lost := func() *Tracker { return &Tracker{PageKind: "error", Error: "x"} }
	app.alert(reading("delivering", 4, 2500, "A"))
	app.alert(lost())
	app.sight.since = app.sight.since.Add(-blindPatience)
	app.alert(lost())
	app.alert(lost())
	app.alert(reading("delivering", 4, 400, "A"))
	if strings.Join(sent, "|") != "暂时看不到骑手进度|骑手快到了" {
		t.Fatalf("notifications = %q", sent)
	}

	// A report that could not be sent shows on screen, and is dropped once the
	// order is back.
	broken = true
	app.alert(lost())
	app.sight.since = app.sight.since.Add(-blindPatience)
	failed := lost()
	app.alert(failed)
	if failed.AlertProblem == "" {
		t.Error("the failed notification is not shown")
	}
	broken = false
	app.alert(reading("delivering", 4, 300, "A"))
	if len(sent) != 2 {
		t.Errorf("an outdated report was sent: %q", sent)
	}
}

// The list and the map bubble are built like the real pages: the head of a card
// leads to the restaurant, and the bubble sits in a container without a size.
func orderCard(name, status, item, headTo, bodyTo string) string {
	return `<div class="ol-card"><div class="ol-card-head" onclick="location.href='` + headTo + `'"><div class="ol-card-head-name">` + name +
		`</div><div class="ol-card-head-status">` + status + `</div></div><div class="ol-card-template-background" onclick="location.href='` + bodyTo +
		`'"><div>` + item + `</div><div>¥</div><div>31.8</div><div>共1件</div></div><div>再买一单</div></div>`
}

func orderDetail(status, distance string) string {
	bubble := ""
	if distance != "" {
		bubble = `<div>` + status + `</div><div>距你</div><div>` + distance + `</div>`
	}
	return `<div style="height:200px"><div style="position:absolute;width:0;height:0"><div style="position:absolute;width:200px">` + bubble +
		`</div></div></div><div class="order-detail-status__title">` + status + `</div><div>预计</div><div>19:25-19:40</div><div>订单号</div><div>1000000000000008972</div>`
}

func TestThirdPartyOrderOnRenderedPage(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	ctx := context.Background()
	const list, detail, shop = "/order-list/index", "/order-detail/index", "/takeout-index/index"
	longItem := strings.Repeat("名字特别长的示例套餐", 9)
	delivered := orderCard("示例超市", "已送达", "牛奶", site.url(shop), site.url(detail)+"?old")
	site.set(shop, "店铺菜单")
	site.set(detail, `<div id=root></div><template id=late>`+orderDetail("第三方骑士正在送货", "2.5km")+`</template><script>setTimeout(function(){root.append(late.content)},2500)</script>`)
	site.set(list, delivered+orderCard("示例汉堡", "第三方骑士正在取货", longItem, site.url(shop), site.url(detail)+"?current"))
	b.mustOpen(t, site.url(list))
	tracker, err := b.Tracker(ctx)
	if err != nil || tracker.Order == nil || tracker.Order.StatusKey != "picking_up" {
		t.Fatalf("list: %+v err=%v", tracker, err)
	}
	if opened, err := b.FocusActiveOrder(ctx); err != nil || !opened {
		t.Fatalf("opened=%v err=%v at %s", opened, err, b.eval(t, "location.href"))
	}
	if ready, err := b.Tracker(ctx); err != nil || ready.Order == nil {
		t.Errorf("returned before the order was drawn: %+v err=%v", ready, err)
	}
	if got := b.eval(t, "location.search"); got != "?current" {
		t.Errorf("opened the wrong order: %q", got)
	}
	far, err := b.Tracker(ctx)
	if err != nil || far.Order == nil || far.Order.DistanceM != 2500 || far.Order.ETA != "预计 19:25-19:40" {
		t.Fatalf("detail: %+v err=%v", far.Order, err)
	}
	if far.PageText != "" {
		t.Errorf("the page text is repeated next to the parsed order: %q", far.PageText)
	}
	site.set(detail, orderDetail("第三方骑士正在送货", "1.4km"))
	b.mustOpen(t, site.url(detail))
	if closer, err := b.Tracker(ctx); err != nil || closer.Order.DistanceM != 1400 || closer.Fingerprint != far.Fingerprint {
		t.Errorf("a new distance alone must not look like progress: %+v err=%v", closer, err)
	}

	// Order-list cards showing an ETA window ("预计18:15-18:30送达") are active
	// orders and must be focused into detail, where modifier wordings such as
	// "骑士正在按序送货" are parsed as delivering.
	site.set(detail, orderDetail("骑士正在按序送货", "600m"))
	site.set(list, orderCard("示例包子铺", "预计18:15-18:30送达", "共9件", site.url(shop), site.url(detail)+"?eta")+delivered)
	b.mustOpen(t, site.url(list))
	if etaList, err := b.Tracker(ctx); err != nil || etaList.Order == nil || etaList.Order.StatusKey != "in_progress" || etaList.Order.ETA != "预计18:15-18:30送达" {
		t.Errorf("ETA list status: %+v err=%v", etaList, err)
	}
	if opened, err := b.FocusActiveOrder(ctx); err != nil || !opened {
		t.Fatalf("ETA list order was not opened: opened=%v err=%v", opened, err)
	}
	if seq, err := b.Tracker(ctx); err != nil || seq.Order == nil || seq.Order.StatusKey != "delivering" || seq.Order.RawStatus != "骑士正在按序送货" || seq.Order.DistanceM != 600 {
		t.Errorf("sequential delivery detail: %+v err=%v", seq, err)
	}

	// New wording must not be reported as "nothing in progress".
	site.set(list, orderCard("示例汉堡", "骑手乘坐飞船", "套餐", site.url(shop), site.url(detail))+delivered)
	b.mustOpen(t, site.url(list))
	if unknown, err := b.Tracker(ctx); err != nil || unknown.Order != nil || !strings.Contains(unknown.Notice, "骑手乘坐飞船") {
		t.Errorf("unknown status: %+v err=%v", unknown, err)
	}
	// A card that leads elsewhere is not reported as opened, and the list returns.
	site.set(list, orderCard("示例汉堡", "配送中", "套餐", site.url(shop), site.url(shop)))
	b.mustOpen(t, site.url(list))
	opened, err := b.FocusActiveOrder(ctx)
	if tracker, _ := b.Tracker(ctx); err != nil || opened || tracker.PageKind != "orders" {
		t.Errorf("wrong page: opened=%v kind=%s err=%v", opened, tracker.PageKind, err)
	}
}

const waitEvery = 200 * time.Millisecond

func startWaiting(t *testing.T) (*fakeSite, *BrowserManager) {
	site, b := startFake(t)
	b.refreshEvery, b.refreshEverySlow, b.refreshIdle = 700*time.Millisecond, 700*time.Millisecond, 0
	return site, b
}

func TestWaitUntilRiderIsNear(t *testing.T) {
	t.Parallel()
	site, b := startWaiting(t)
	ctx := context.Background()
	const list, detail = "/order-list/index", "/order-detail/index"
	site.set(list, orderCard("示例汉堡", "第三方骑士正在送货", "套餐", site.url("/index/index"), site.url(detail)))
	site.set(detail, orderDetail("第三方骑士正在送货", "2.5km"))
	b.mustOpen(t, site.url(list))

	readings := 0
	reason, tracker, err := b.WaitForOrder(ctx, 1000, 30*time.Second, waitEvery, func() {
		if readings++; readings == 1 {
			site.set(detail, orderDetail("第三方骑士正在送货", "900m"))
		}
	})
	if err != nil || reason != eventNear || tracker.Order.DistanceM != 900 || readings == 0 {
		t.Fatalf("near: %q %+v err=%v after %d readings", reason, tracker, err, readings)
	}
	if reason, _, err = b.WaitForOrder(ctx, 0, time.Second, waitEvery, nil); err != nil || reason != eventTimeout {
		t.Errorf("timeout: %q err=%v", reason, err)
	}
}

// Going back to the order list used to end the distance alert without a word.
func TestDistanceAlertSurvivesTheOrderList(t *testing.T) {
	t.Parallel()
	site, b := startWaiting(t)
	ctx := context.Background()
	const list, detail = "/order-list/index", "/order-detail/index"
	site.set(list, orderCard("示例汉堡", "骑手正在送货", "套餐", site.url("/index/index"), site.url(detail)))
	site.set(detail, orderDetail("骑手正在送货", "2.5km"))
	var sent []string
	app := &App{browser: b, alertM: 500, notify: func(title, _ string) error { sent = append(sent, title); return nil }}
	var focus orderFocus
	poll := func() *Tracker {
		tracker := app.pollTracker(ctx, false, &focus)
		app.alert(tracker)
		return tracker
	}
	b.mustOpen(t, site.url(list))
	if first := poll(); first.PageKind != "order_detail" || first.Order == nil || first.Order.DistanceM != 2500 {
		t.Fatalf("the order was not opened: %+v", first)
	}

	// Somebody who just went back to the list is left alone for a while.
	b.refreshIdle = 2 * time.Second
	if err := b.OpenOrders(ctx); err != nil {
		t.Fatal(err)
	}
	site.set(detail, orderDetail("骑手正在送货", "400m"))
	if still := poll(); still.PageKind != "orders" {
		t.Errorf("the list was taken away at once: %+v", still)
	}
	for deadline := time.Now().Add(20 * time.Second); len(sent) == 0 && time.Now().Before(deadline); time.Sleep(waitEvery) {
		poll()
	}
	if len(sent) != 1 || sent[0] != "骑手快到了" {
		t.Errorf("notifications = %q", sent)
	}
	if opened, err := b.FocusActiveOrder(ctx); err != nil || !opened {
		t.Errorf("an order that is already open: opened=%v err=%v", opened, err)
	}
}

// A map that keeps the focus used to stop the page from ever being reloaded.
func TestFocusedFrameDoesNotFreezeTracking(t *testing.T) {
	t.Parallel()
	site, b := startWaiting(t)
	ctx := context.Background()
	const detail, frame = "/order-detail/index", `<iframe srcdoc="<button>map</button>"></iframe>`
	for _, tc := range []struct {
		status string
		held   time.Duration
		want   int
	}{{"骑手正在送货", time.Second, 400}, {"骑手正在送货", time.Hour, 2500}, {"待支付", time.Second, 2500}} {
		b.refreshHeld = tc.held
		site.set(detail, orderDetail(tc.status, "2.5km")+frame)
		b.mustOpen(t, site.url(detail))
		b.eval(t, "(document.querySelector('iframe').focus(),1)")
		site.set(detail, orderDetail(tc.status, "400m")+frame)
		metres := 0
		for deadline := time.Now().Add(4 * time.Second); metres != 400 && time.Now().Before(deadline); time.Sleep(waitEvery) {
			tracker, err := b.LiveTracker(ctx)
			if err != nil || tracker.Order == nil {
				t.Fatalf("%s: %+v err=%v", tc.status, tracker, err)
			}
			metres = tracker.Order.DistanceM
		}
		if metres != tc.want {
			t.Errorf("%s, focus tolerated for %s: %d m, want %d", tc.status, tc.held, metres, tc.want)
		}
	}
}

func TestWaitUntilDelivered(t *testing.T) {
	t.Parallel()
	site, b := startWaiting(t)
	ctx := context.Background()
	const detail = "/order-detail/index"
	site.set(detail, orderDetail("第三方骑士正在送货", ""))
	b.mustOpen(t, site.url(detail))
	reason, tracker, err := b.WaitForOrder(ctx, 0, 30*time.Second, waitEvery, func() { site.set(detail, orderDetail("订单已送达", "")) })
	if err != nil || reason != "delivered" {
		t.Fatalf("delivered: %q %+v err=%v", reason, tracker, err)
	}
	if brief := briefOrder(reason, tracker); brief.Status != "订单已送达" || brief.Notice != "" {
		t.Errorf("brief = %+v", brief)
	}
	// Waiting for an order that is already over returns at once.
	started := time.Now()
	if reason, _, err = b.WaitForOrder(ctx, 0, 30*time.Second, waitEvery, nil); err != nil || reason != "delivered" || time.Since(started) > 5*time.Second {
		t.Errorf("finished order: %q err=%v after %s", reason, err, time.Since(started))
	}
	// Chrome may still be running without any window at this point.
	quitChrome(b)
	if _, _, err = b.WaitForOrder(ctx, 0, 30*time.Second, waitEvery, nil); errorCode(err) != "browser_closed" {
		t.Errorf("closed window: %v", err)
	}
}
