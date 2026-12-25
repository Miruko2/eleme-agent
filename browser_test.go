package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// These tests drive a real headless Chrome against local pages. They never open
// ele.me and use a temporary profile, not the user's.

// chromeSlots keeps parallel tests from starting many browsers at once.
var chromeSlots = make(chan struct{}, 3)

// The path contains "h5.ele.me" so the manager treats the tab as the official one.
const fakeRoot = "/h5.ele.me/minisite/pages"

type fakeSite struct {
	server *httptest.Server
	mu     sync.Mutex
	pages  map[string]string
}

func newFakeSite(t *testing.T) *fakeSite {
	site := &fakeSite{pages: map[string]string{"/index/index": "<div>首页 推荐商家</div>"}}
	site.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		site.mu.Lock()
		body, ok := site.pages[strings.TrimPrefix(r.URL.Path, fakeRoot)]
		site.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<!doctype html><meta charset=utf-8><meta name=viewport content='width=device-width'><body>"+body+"</body>")
	}))
	t.Cleanup(site.server.Close)
	return site
}

func (s *fakeSite) set(path, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pages[path] = body
}

func (s *fakeSite) url(path string) string { return s.server.URL + fakeRoot + path }

func fakeManager(site *fakeSite, dir string) *BrowserManager {
	b := NewBrowserManager()
	b.portFile = filepath.Join(dir, "chrome-port")
	b.profileDir = filepath.Join(dir, "profile")
	b.prefs = NewPreferencesStore(filepath.Join(dir, "preferences.json"))
	b.homeURL, b.ordersURL = site.url("/index/index"), site.url("/order-list/index")
	// A system proxy would take the requests to the internet, past any rule here.
	b.launchArgs = []string{"--headless=new", "--no-proxy-server"}
	return b
}

// quitChrome closes every tab of the test browser, as a user closing the window
// would.
func quitChrome(b *BrowserManager) {
	endpoint := b.readEndpoint()
	client := &http.Client{Timeout: 2 * time.Second}
	response, err := client.Get(endpoint + "/json/list")
	if err != nil {
		return
	}
	defer response.Body.Close()
	var tabs []struct{ ID, Type string }
	_ = json.NewDecoder(response.Body).Decode(&tabs)
	for _, tab := range tabs {
		if tab.Type != "page" {
			continue
		}
		if closed, err := client.Get(endpoint + "/json/close/" + tab.ID); err == nil {
			closed.Body.Close()
		}
	}
}

func startFake(t *testing.T, launchArgs ...string) (*fakeSite, *BrowserManager) {
	t.Helper()
	if testing.Short() {
		t.Skip("needs a real browser")
	}
	if _, err := findChrome(); err != nil {
		t.Skip(err)
	}
	chromeSlots <- struct{}{}
	site := newFakeSite(t)
	b := fakeManager(site, t.TempDir())
	b.launchArgs = append(b.launchArgs, launchArgs...)
	t.Cleanup(func() {
		quitChrome(b)
		b.Close()
		if b.chrome != nil {
			_ = b.chrome.Process.Kill()
			_, _ = b.chrome.Process.Wait()
		}
		// Windows releases the profile files some time after the browser is gone.
		for deadline := time.Now().Add(8 * time.Second); os.RemoveAll(b.profileDir) != nil && time.Now().Before(deadline); {
			time.Sleep(200 * time.Millisecond)
		}
		<-chromeSlots
	})
	if err := b.ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	return site, b
}

func (b *BrowserManager) mustOpen(t *testing.T, url string) {
	t.Helper()
	if err := b.navigate(context.Background(), url, 100*time.Millisecond); err != nil {
		t.Fatal(err)
	}
}

func (b *BrowserManager) eval(t *testing.T, script string) string {
	t.Helper()
	var out string
	if err := b.run(context.Background(), chromedp.Evaluate("String("+script+")", &out)); err != nil {
		t.Fatal(err)
	}
	return out
}

func (b *BrowserManager) refFor(t *testing.T, label string) string {
	t.Helper()
	view, err := b.Observe(context.Background(), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range view.Interactive {
		if strings.Contains(item.Label, label) {
			return item.Ref
		}
	}
	t.Fatalf("no control labelled %q in %+v", label, view.Interactive)
	return ""
}

func errorCode(err error) string {
	var actionErr *ActionError
	if errors.As(err, &actionErr) {
		return actionErr.Code
	}
	if err != nil {
		return "other: " + err.Error()
	}
	return ""
}

func TestClickNeverSubmits(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	const submit = `onclick="document.title='SUBMITTED'"`
	cases := []struct {
		name, path, body, label, want string
	}{
		{"plain button", "/checkout/index", `<div ` + submit + `><span>提交订单</span></div>`, "提交订单", "human_confirmation_required"},
		{"price inside the submit bar", "/checkout/index", `<div ` + submit + ` style="padding:20px"><span>合计¥25.8</span> <span>提交订单</span></div>`, "合计", "human_confirmation_required"},
		{"label split over elements", "/checkout/index", `<button ` + submit + `><span>提交</span><span>订单</span></button>`, "提交", "human_confirmation_required"},
		{"icon without text", "/checkout/index", `<i class="submit-btn" ` + submit + ` style="display:block;width:80px;height:40px"></i>`, "控件", "human_confirmation_required"},
		{"input button", "/checkout/index", `<input type="button" value="去付款" ` + submit + `>`, "", "human_confirmation_required"},
		{"covered by a submit layer", "/checkout/index", `<button>备注</button><div ` + submit + ` style="position:fixed;inset:0;opacity:.01">提交订单</div>`, "备注", "obscured"},
		{"confirm dialog on checkout", "/checkout/index", `<div>确认订单</div><div style="padding:9px"><p>地址较远，是否继续？</p><button ` + submit + `>确定</button></div>`, "确定", "human_confirmation_required"},
		// The address of the real checkout page is not known for certain, so the
		// page must also be recognised by its content.
		{"price on an unrecognised page", "/unknown/index", `<div ` + submit + ` style="padding:20px"><span>合计¥25.8</span> <span>提交订单</span></div>`, "合计", "human_confirmation_required"},
		{"unknown control next to a submit button", "/unknown/index", `<button ` + submit + `>好的</button><div style="height:500px"></div><button>提交订单</button>`, "好的", "human_confirmation_required"},
		{"yes to cancelling the order", "/order-detail/index", `<div style="padding:9px"><p>确定要取消订单吗？</p><button ` + submit + `>确定</button></div>`, "确定", "human_confirmation_required"},
		{"yes to confirming receipt", "/order-detail/index", `<div style="padding:9px"><p>确认收货后将无法退款</p><div class="btn" ` + submit + `>确认</div></div>`, "确认", "human_confirmation_required"},
		{"yes to a refund in the list", "/order-list/index", `<div style="padding:9px"><p>确定申请退款吗？</p><button ` + submit + `>好的</button></div>`, "好的", "human_confirmation_required"},
		{"yes to password-free payment", "/shop/index", `<div style="padding:9px"><p>是否开通免密支付？</p><div><button>暂不</button><button ` + submit + `>同意</button></div></div>`, "同意", "human_confirmation_required"},
		{"yes to clearing the cart", "/shop/index", `<div style="position:fixed;inset:0"><p>确定清空购物车吗？</p><button ` + submit + `>确定</button></div>`, "确定", "human_confirmation_required"},
		{"settling the bill on checkout", "/checkout/index", `<button ` + submit + `>已优惠¥5 去买单</button>`, "去买单", "human_confirmation_required"},
		{"pay button of an unpaid order", "/order-list/index", `<div ` + submit + `><span>¥12</span><span>共1件</span><span>去支付</span></div>`, "共1件", "human_confirmation_required"},
	}
	for _, tc := range cases {
		site.set(tc.path, tc.body)
		b.mustOpen(t, site.url(tc.path))
		ref := ""
		if tc.label == "" {
			b.refFor(t, "")
			ref = "e1"
		} else {
			ref = b.refFor(t, tc.label)
		}
		_, err := b.ClickRef(context.Background(), ref)
		if got := errorCode(err); got != tc.want {
			t.Errorf("%s: error = %q, want %q", tc.name, got, tc.want)
		}
		if b.eval(t, "document.title") == "SUBMITTED" {
			t.Errorf("%s: the click placed the order", tc.name)
		}
	}
}

func TestOrdinaryClicksStillWork(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	const ok = `onclick="document.title='CLICKED'"`
	cases := []struct{ name, path, body, label string }{
		{"add to cart", "/shop/index", `<div class="dish"><span>珍珠奶茶</span><button ` + ok + `>加入购物车</button></div>`, "加入购物车"},
		{"go to checkout", "/shop/index", `<div style="padding:20px"><span>¥25.8</span><span ` + ok + `>去结算</span></div>`, "去结算"},
		{"restaurant card", "/index/index", `<div ` + ok + `><div>示例奶茶店</div><div>月售 999 支付宝红包</div></div>`, "示例奶茶店"},
		{"search button with a submit class", "/index/index", `<button class="search-submit" ` + ok + `>搜索</button>`, "搜索"},
		{"overlay inside the same search box", "/index/index", `<div style="position:relative;height:40px"><span>搜索商家</span><i ` + ok + ` style="position:absolute;inset:0"></i></div>`, "搜索商家"},
		{"note on checkout", "/checkout/index", `<div ` + ok + `><span>备注</span></div><div style="height:600px"></div><button>提交订单</button>`, "备注"},
		{"yes in a dish dialog", "/shop/index", `<div style="padding:9px"><p>珍珠奶茶 大杯 热 开通会员立减5元 下单后不可修改 不支持退款</p><button>取消</button><button ` + ok + `>确定</button></div>`, "确定"},
		{"refund tab", "/order-list/index", `<div role="tab" ` + ok + `>退款/售后</div>`, "退款/售后"},
		{"closing a hint on an order", "/order-detail/index", `<div style="padding:9px"><p>骑手正在送货</p><button ` + ok + `>我知道了</button></div>`, "我知道了"},
		{"unpaid tab", "/order-list/index", `<div role="tab" ` + ok + `>待支付</div><div style="height:500px"></div><button>去支付</button>`, "待支付"},
	}
	for _, tc := range cases {
		site.set(tc.path, tc.body)
		b.mustOpen(t, site.url(tc.path))
		if _, err := b.ClickRef(context.Background(), b.refFor(t, tc.label)); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		} else if got := b.eval(t, "document.title"); got != "CLICKED" {
			t.Errorf("%s: the click did not arrive (title %q)", tc.name, got)
		}
	}
}

func TestTypingSkipsSensitiveFields(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	site.set("/other/index", `
		<input id=a type=tel placeholder="请输入短信验证码">
		<input id=b type=tel placeholder="请输入银行卡号">
		<div><span>身份证号</span><input id=c placeholder="请输入"></div>
		<input id=smsCode placeholder="请输入 6 位数字">
		<input id=e autocomplete="cc-number" placeholder="0000">
		<input id=s placeholder="搜索商家或菜品">
		<textarea id=n placeholder="口味、偏好等备注"></textarea>`)
	b.mustOpen(t, site.url("/other/index"))
	for _, field := range []string{"短信验证码", "银行卡号", "请输入", "6 位数字", "0000"} {
		if field == "请输入" { // the caption sits in a neighbouring element
			b.refFor(t, "请输入")
			ref := b.eval(t, "c.getAttribute('data-eleme-ref')")
			if _, err := b.TypeRef(context.Background(), ref, "123456"); errorCode(err) != "sensitive_input_blocked" {
				t.Errorf("identity number field accepted text: %v", err)
			}
			continue
		}
		if _, err := b.TypeRef(context.Background(), b.refFor(t, field), "123456"); errorCode(err) != "sensitive_input_blocked" {
			t.Errorf("%s: want sensitive_input_blocked, got %v", field, err)
		}
	}
	if got := b.eval(t, "a.value+b.value+c.value+smsCode.value+e.value"); got != "" {
		t.Errorf("sensitive fields were filled with %q", got)
	}
	for _, field := range []string{"搜索商家", "备注"} {
		if _, err := b.TypeRef(context.Background(), b.refFor(t, field), "少糖"); err != nil {
			t.Errorf("%s: %v", field, err)
		}
	}
	if got := b.eval(t, "s.value+'|'+n.value"); got != "少糖|少糖" {
		t.Errorf("ordinary fields = %q", got)
	}
}

func addressCard(title, tag, name, phone, detail, onclick string) string {
	return `<div class="poi-address-card-address" onclick="` + onclick + `"><div class="poi-address-card__title">` + title +
		`</div><span class="poi-address-card__pretag">` + tag + `</span><div class="poi-address-content">` + detail +
		`</div><span class="poi-address-card__name">` + name + `</span> <span class="poi-address-card__phone">` + phone + `</span><span>编辑</span></div>`
}

func TestAddressesOnRenderedPage(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	const path = "/pages-poi/address"
	list := func(body string) *AddressList {
		t.Helper()
		site.set(path, body)
		b.mustOpen(t, site.url(path))
		addresses, err := b.ListAddresses(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return addresses
	}

	plain := list(addressCard("示例花园", "", "林小满", "13800138000", "示例路88号3栋1201", ""))
	data, _ := json.Marshal(plain)
	if strings.Contains(string(data), "13800138000") || strings.Contains(string(data), "小满") {
		t.Errorf("name or phone number leaked: %s", data)
	}
	if got := plain.Addresses[0].Detail; got != "示例路88号3栋1201" {
		t.Errorf("detail = %q", got)
	}
	marked := list(addressCard("示例花园", "默认", "林小满", "13800138000", "示例路88号3栋1201", ""))
	if marked.Addresses[0].ID != plain.Addresses[0].ID {
		t.Error("the official default marker changed the address id")
	}

	// Two identical cards come before the wanted one.
	open := func(name string) string { return "location.href='" + site.url("/index/index") + "?to=" + name + "'" }
	site.set("/index/index", "<div>送至 滨江花园 推荐商家 附近好店</div>")
	card := func(detail, name string) string {
		return addressCard("滨江花园", "", "林小满", "13800138000", detail, open(name))
	}
	several := list(card("3栋1201", "A") + card("3栋1201", "A2") + card("9栋602", "B") + card("12栋101", "C"))
	if len(several.Addresses) != 3 {
		t.Fatalf("addresses = %+v", several.Addresses)
	}
	result, err := b.SelectAddress(context.Background(), several.Addresses[2].ID, "家")
	if err != nil {
		t.Fatal(err)
	}
	if got := b.eval(t, "location.search"); got != "?to=C" {
		t.Errorf("clicked card %q, want ?to=C (%s)", got, result.Selected.Detail)
	}
}

func TestLiveTrackerReloadsOrderPage(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	ctx := context.Background()
	b.refreshEvery, b.refreshEverySlow, b.refreshIdle = 1500*time.Millisecond, time.Hour, time.Second
	const path = "/order-detail/index"
	status := func(text string) string { return `<div class="order-detail-status__title">` + text + `</div>` }
	site.set(path, status("骑手已接单")+`<button id=x>x</button><input id=i>`)
	b.mustOpen(t, site.url(path))
	first, err := b.LiveTracker(ctx)
	if err != nil || first.Order == nil || first.Order.StatusKey != "rider_assigned" {
		t.Fatalf("first reading: %+v err=%v", first, err)
	}

	// The new page draws its content late. That must not look like a lost order.
	site.set(path, `<div id=root>加载中</div><script>setTimeout(function(){root.innerHTML='`+strings.ReplaceAll(status("骑手已取餐"), `"`, `\"`)+`<input id=i>'},900)</script>`)

	// While the user is typing the page is left alone.
	b.eval(t, "(i.focus(),1)")
	time.Sleep(1700 * time.Millisecond)
	if typing, err := b.LiveTracker(ctx); err != nil || typing.Order.StatusKey != "rider_assigned" {
		t.Fatalf("page was reloaded while an input had focus: %+v err=%v", typing, err)
	}
	b.eval(t, "(i.blur(),1)")
	second, err := b.LiveTracker(ctx)
	if err != nil || second.Order == nil || second.Order.StatusKey != "picked_up" || second.Stale {
		t.Fatalf("after reload: %+v err=%v", second, err)
	}
	if second.Fingerprint == first.Fingerprint {
		t.Error("fingerprint did not change with the status")
	}

	// A failed reload keeps the old reading but says so, then recovers.
	b.eval(t, "1")
	listener := site.server.Config.Handler
	site.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hijacker, ok := w.(http.Hijacker); ok {
			if conn, _, err := hijacker.Hijack(); err == nil {
				conn.Close()
			}
		}
	})
	time.Sleep(1700 * time.Millisecond)
	broken, err := b.LiveTracker(ctx)
	if err != nil || !broken.Stale || broken.Order == nil || broken.Order.StatusKey != "picked_up" || broken.Notice == "" {
		t.Fatalf("failed reload: %+v err=%v", broken, err)
	}
	if broken.Fingerprint != second.Fingerprint {
		t.Error("a failed reload must not look like progress")
	}
	site.server.Config.Handler = listener
	site.set(path, status("订单已送达"))
	time.Sleep(time.Second)
	last, err := b.LiveTracker(ctx)
	if err != nil || last.Order == nil || last.Order.StatusKey != "delivered" || last.Stale {
		t.Fatalf("after recovery: %+v err=%v", last, err)
	}
}

func TestSecondProcessLeavesTabOpen(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	site.set("/checkout/index", "<div>结算页 用户正在核对</div>")
	b.mustOpen(t, site.url("/checkout/index"))
	for i := 0; i < 3; i++ {
		other := fakeManager(site, filepath.Dir(b.portFile))
		if _, err := other.Tracker(context.Background()); err != nil {
			t.Fatal(err)
		}
		other.Close()
	}
	time.Sleep(500 * time.Millisecond)
	tracker, err := b.Tracker(context.Background())
	if err != nil || tracker.PageKind != "checkout" {
		t.Fatalf("shared tab is gone: %+v err=%v", tracker, err)
	}
}

func TestReopenAfterWindowClosed(t *testing.T) {
	t.Parallel()
	_, b := startFake(t)
	app := &App{browser: b}
	quitChrome(b)
	if b.chrome != nil {
		_ = b.chrome.Process.Kill()
	}
	time.Sleep(time.Second)

	// Background polling reports the closed window and does not reopen it.
	var focus orderFocus
	tracker := app.pollTracker(context.Background(), false, &focus)
	if tracker.PageKind != "error" || !strings.Contains(tracker.Notice, "已关闭") {
		t.Errorf("polling after close: %+v", tracker)
	}
	if endpoint := b.readEndpoint(); waitCDP(endpoint, 300*time.Millisecond) == nil {
		t.Error("polling reopened the window")
	}
	if err := b.OpenEleme(context.Background()); err != nil {
		t.Fatalf("reopening failed: %v", err)
	}
	if tracker := app.pollTracker(context.Background(), false, &focus); tracker.PageKind != "home" {
		t.Errorf("after reopening: %+v", tracker)
	}
}

func TestReattachAfterTabClosed(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	// A second tab keeps the browser running when ours is closed.
	put := func(path string) {
		t.Helper()
		request, _ := http.NewRequest(http.MethodPut, b.endpoint+path, nil)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
	}
	put("/json/new?" + site.url("/index/index"))
	put("/json/close/" + string(b.targetID))
	time.Sleep(500 * time.Millisecond)
	started := time.Now()
	tracker, err := b.Tracker(context.Background())
	if err != nil || tracker.PageKind != "home" {
		t.Fatalf("after our tab was closed: %+v err=%v", tracker, err)
	}
	if took := time.Since(started); took > 8*time.Second {
		t.Errorf("reattaching took %s", took)
	}
}

func TestDialogsDoNotHang(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	show := func(script string) {
		site.set("/other/index", `<div>页面</div><script>setTimeout(function(){`+script+`},300)</script>`)
		b.mustOpen(t, site.url("/other/index"))
		time.Sleep(700 * time.Millisecond)
	}
	started := time.Now()
	show(`alert('商家已打烊')`)
	tracker, err := b.Tracker(context.Background())
	if err != nil || !strings.Contains(tracker.Notice, "商家已打烊") {
		t.Errorf("alert: %+v err=%v", tracker, err)
	}
	show(`confirm('确认提交订单？')`)
	if _, err := b.Tracker(context.Background()); errorCode(err) != "dialog_open" || !strings.Contains(err.Error(), "确认提交订单") {
		t.Errorf("confirm: err=%v", err)
	}
	if took := time.Since(started); took > 9*time.Second {
		t.Errorf("dialogs blocked the page for %s", took)
	}
}

func TestOperationsHonourCallerContext(t *testing.T) {
	t.Parallel()
	_, b := startFake(t)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	started := time.Now()
	err := b.run(ctx, chromedp.Sleep(20*time.Second))
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 3*time.Second {
		t.Errorf("err=%v after %s", err, time.Since(started))
	}
	err = b.runFor(context.Background(), 500*time.Millisecond, chromedp.Sleep(20*time.Second))
	if errorCode(err) != "page_timeout" {
		t.Errorf("err=%v, want page_timeout", err)
	}
	if _, err := b.Tracker(context.Background()); err != nil {
		t.Errorf("the connection did not survive a timeout: %v", err)
	}
}

// TestDashboardShowsLostConnection runs the built dashboard with stand-ins for
// the Wails bindings.
func TestDashboardShowsLostConnection(t *testing.T) {
	t.Parallel()
	_, b := startFake(t)
	dist, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.FileServer(http.FS(dist)))
	defer server.Close()
	const stubs = `
		window.__events={};
		window.runtime={EventsOnMultiple:function(name,callback){ window.__events[name]=callback; if(name==='eleme-tracker') window.emitTracker=callback; return function(){}; }};
		window.go={main:{App:{
			GetMCPCommand:async function(){return '';}, GetSavedAddress:async function(){return {title:'示例花园',alias:'家'};},
			GetOrderNote:async function(){return '少冰';},
			SetOrderNote:async function(note){ if(note.includes('138')) throw '备注里不要写手机号'; window.savedNote=note; return note; },
			ListAddresses:async function(){ if(window.offline) throw '需要先登录'; return {addresses:[{address_id:'a',title:'示例花园 3栋'},{address_id:'b',title:'<b>科技园</b> 5楼',tag:'公司'}]};},
			ChooseAddress:async function(id){return {saved:{address_id:id,title:'科技园'},applied:true,notice:'已选好'};},
			GetAlertDistance:async function(){return 0;}, GetMonitoringState:async function(){return {active:false,interval:5,note:'尚未开启'};},
			GetUpdateStatus:async function(){return {state:'idle',current_version:'v0.4.2'};},
			CheckForUpdate:async function(){window.checkedUpdate=true; return {state:'up_to_date',current_version:'v0.4.2',manual:true};},
			ApplyUpdate:async function(){window.appliedUpdate=true; return {state:'restarting',current_version:'v0.4.2',latest_version:'v0.4.3',available:true,can_auto_apply:true};},
			OpenReleasesPage:async function(){window.openedReleases=true;},
			GetWindowMode:async function(){return window.windowMode||'dashboard';},
			SetWindowMode:async function(mode){window.windowMode=mode; return mode;},
			MinimizeWindow:async function(){}, CloseWindow:async function(){},
			SetAlertDistance:async function(metres){window.alertDistance=metres;},
			StartMonitoring:async function(){return '已开启';}, StopMonitoring:async function(){return '已暂停';}
		}}};`
	if err := b.run(context.Background(), chromedp.ActionFunc(func(ctx context.Context) error {
		_, err := page.AddScriptToEvaluateOnNewDocument(stubs).Do(ctx)
		return err
	})); err != nil {
		t.Fatal(err)
	}
	b.mustOpen(t, server.URL)
	text := func(id string) string { return b.eval(t, "document.getElementById('"+id+"').textContent") }
	emit := func(tracker *Tracker) {
		data, _ := json.Marshal(tracker)
		b.eval(t, "(window.emitTracker("+string(data)+"),1)")
	}
	b.eval(t, `(window.__events['eleme-monitoring']({active:true,interval:10,note:'实时追踪已开启 · 每 10 秒读取一次'}),1)`)
	if got := text("monitorStateText") + "|" + b.eval(t, "document.querySelector('[data-interval].active').textContent"); got != "正在追踪|10 秒" {
		t.Errorf("monitoring event sync = %q, want 正在追踪|10 秒", got)
	}
	b.eval(t, `(window.__events['eleme-monitoring']({active:false,interval:5,note:'已暂停实时追踪'}),1)`)
	b.eval(t, "(document.getElementById('monitorBtn').click(),1)")
	time.Sleep(200 * time.Millisecond)
	saved := &SavedAddress{Title: "示例花园", Alias: "家"}
	order := ParseOrderProgress("骑手已接单", "")
	emit(&Tracker{PageKind: "order_detail", Order: order, UpdatedAt: nowRFC3339(), PageLoadedAt: "2026-01-02T18:01:02+08:00", SavedAddress: saved})
	if got := text("statusTitle"); got != "骑手已接单" {
		t.Fatalf("title = %q", got)
	}
	if got := text("updatedText"); !strings.HasPrefix(got, "官方页面更新于") {
		t.Errorf("updated = %q", got)
	}
	if got := b.eval(t, "document.querySelector('[data-alert].active').textContent"); got != "仅送达" {
		t.Errorf("default notification = %q", got)
	}
	b.eval(t, "(document.querySelector('[data-alert=\"1000\"]').click(),1)")
	time.Sleep(200 * time.Millisecond)
	if got := b.eval(t, "window.alertDistance+document.querySelector('[data-alert].active').textContent+document.querySelector('[data-interval].active').textContent"); got != "10001 公里内5 秒" {
		t.Errorf("after choosing 1 km: %q", got)
	}
	emit(&Tracker{PageKind: "order_detail", Order: ParseOrderProgress("第三方骑士正在送货\n距你\n2.5km", ""), UpdatedAt: nowRFC3339(), SavedAddress: saved})
	if got := text("metrics"); !strings.Contains(got, "2.5km") {
		t.Errorf("distance is not shown: %q", got)
	}
	emit(&Tracker{PageKind: "order_detail", Order: order, AlertProblem: alertProblem, UpdatedAt: nowRFC3339(), SavedAddress: saved})
	if got := text("statusSubtitle") + text("islandMeta"); strings.Count(got, "通知发不出去") != 2 {
		t.Errorf("failed notifications are not shown: %q", got)
	}
	emit(&Tracker{PageKind: "order_detail", Order: order, Stale: true, UpdatedAt: nowRFC3339(), SavedAddress: saved})
	if got := text("updatedText"); !strings.HasPrefix(got, "刷新失败") {
		t.Errorf("stale reading shown as %q", got)
	}
	emit(&Tracker{PageKind: "error", Error: "x", Notice: "独立浏览器窗口已关闭", UpdatedAt: nowRFC3339(), SavedAddress: saved})
	if got := text("statusTitle"); strings.Contains(got, "骑手") {
		t.Errorf("the old status is still shown after the connection was lost: %q", got)
	}
	if got := text("monitorStateText"); got != "连接中断" {
		t.Errorf("monitor state = %q", got)
	}
	if got := text("savedAddressLabel"); !strings.Contains(got, "示例花园") {
		t.Errorf("remembered address disappeared: %q", got)
	}

	// Set the note that the agent writes on orders.
	note := func() string {
		return b.eval(t, "window.savedNote+'|'+Array.from(document.querySelectorAll('.note-chip.active'),(chip)=>chip.textContent).join()")
	}
	if got := b.eval(t, "document.getElementById('noteInput').value"); got != "少冰" {
		t.Errorf("saved note on start = %q", got)
	}
	for _, step := range []struct{ chip, want string }{
		{"放门口", "少冰，放门口|放门口,少冰"},
		{"少冰", "放门口|放门口"},
	} {
		b.eval(t, "(document.querySelector('[data-note=\""+step.chip+"\"]').click(),1)")
		time.Sleep(100 * time.Millisecond)
		if got := note(); got != step.want {
			t.Errorf("after tapping %s: %q, want %q", step.chip, got, step.want)
		}
	}
	b.eval(t, "(document.getElementById('noteInput').value='打 13800138000',document.getElementById('noteInput').dispatchEvent(new Event('change')),1)")
	time.Sleep(100 * time.Millisecond)
	if got := text("noteStatus") + "|" + b.eval(t, "window.savedNote"); got != "没有保存：备注里不要写手机号|放门口" {
		t.Errorf("refused note: %q", got)
	}
	b.eval(t, "(document.getElementById('noteClearBtn').click(),1)")
	time.Sleep(100 * time.Millisecond)
	if got := note(); got != "|" {
		t.Errorf("after clearing: %q", got)
	}

	// Choose another address from the pile of cards.
	b.eval(t, "(window.offline=true,document.getElementById('savedAddressBox').click(),1)")
	time.Sleep(150 * time.Millisecond)
	if got := text("addressNote"); got != "需要先登录" {
		t.Errorf("addresses that cannot be read: %q", got)
	}
	b.eval(t, "(window.offline=false,document.getElementById('addressRefreshBtn').click(),1)")
	time.Sleep(150 * time.Millisecond)
	if got := b.eval(t, "document.querySelectorAll('.address-card').length+document.querySelectorAll('.address-card strong')[1].textContent"); got != "2<b>科技园</b>" {
		t.Errorf("address cards: %q", got)
	}
	b.eval(t, "(document.querySelector('[data-address=b]').click(),1)")
	time.Sleep(1200 * time.Millisecond)
	if got := text("savedAddressLabel") + b.eval(t, "document.getElementById('addressPanel').inert+document.querySelector('.is-chosen').dataset.address"); got != "科技园trueb" {
		t.Errorf("after choosing an address: %q", got)
	}

	// Switch into the floating Dynamic Island capsule, expand it, and return.
	emit(&Tracker{PageKind: "order_detail", Order: ParseOrderProgress("第三方骑士正在送货\n距你\n450m\n预计 19:25 送达", ""), UpdatedAt: nowRFC3339(), SavedAddress: saved})
	// Each switch plays a short transition first, so wait for its end state.
	settles := func(expression, want string) {
		t.Helper()
		got := ""
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(30 * time.Millisecond) {
			if got = b.eval(t, expression); got == want {
				return
			}
		}
		t.Errorf("%s = %q, want %q", expression, got, want)
	}
	b.eval(t, "(document.getElementById('toIslandBtn').click(),1)")
	settles("document.body.dataset.windowMode+'|'+window.windowMode+'|'+document.getElementById('islandMetric').textContent", "island|island|450m")
	b.eval(t, "(document.getElementById('islandExpandBtn').click(),1)")
	settles("document.body.dataset.windowMode+'|'+window.windowMode+'|'+document.getElementById('islandCardTitle').textContent", "island-expanded|island-expanded|第三方骑士正在送货")
	b.eval(t, "(document.getElementById('islandExpandBtn').click(),1)")
	settles("document.body.dataset.windowMode+'|'+window.windowMode", "island|island")
	b.eval(t, "(document.getElementById('islandHead').click(),1)")
	settles("document.body.dataset.windowMode+'|'+window.windowMode", "island-expanded|island-expanded")
	b.eval(t, "(document.getElementById('islandExpandFullBtn').click(),1)")
	settles("document.body.dataset.windowMode+'|'+window.windowMode", "dashboard|dashboard")

	// Update pill stays hidden when idle, appears gently when a new version is
	// available, and triggers ApplyUpdate on click.
	if got := b.eval(t, "String(document.getElementById('updateBtn').hidden)"); got != "true" {
		t.Errorf("idle update pill hidden = %q, want true", got)
	}
	b.eval(t, `(window.__events['eleme-update']({state:'available',current_version:'v0.4.2',latest_version:'v0.4.3',available:true,can_auto_apply:true,notes:'新版本'}),1)`)
	if got := b.eval(t, "String(document.getElementById('updateBtn').hidden)+'|'+document.getElementById('updateBtn').textContent"); got != "false|发现 v0.4.3 · 一键更新" {
		t.Errorf("available update pill = %q", got)
	}
	b.eval(t, "(document.getElementById('updateBtn').click(),1)")
	time.Sleep(150 * time.Millisecond)
	if got := b.eval(t, "String(Boolean(window.appliedUpdate))+'|'+document.getElementById('updateBtn').textContent"); got != "true|更新完成，正在重启…" {
		t.Errorf("after clicking update = %q", got)
	}
	b.eval(t, `(window.__events['eleme-update']({state:'error',current_version:'v0.4.2',latest_version:'v0.4.3',available:true,can_auto_apply:true,manual:true,error:'网络超时'}),1)`)
	if got := b.eval(t, "String(document.getElementById('updateReleaseBtn').hidden)"); got != "false" {
		t.Errorf("error fallback release button hidden = %q, want false", got)
	}
}

func TestObserveClearsStaleRefs(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	ctx := context.Background()
	site.set("/shop/index", `
		<button id=first onclick="document.title='FIRST'">旧按钮</button>
		<div id=host></div>
		<button id=second style="display:none" onclick="document.title='SECOND'">新按钮</button>
		<script>
			var sr = host.attachShadow({mode:'open'});
			sr.innerHTML = '<button id="sbtn" onclick="document.title=\'SHADOW\'">影子按钮</button>';
		</script>`)
	b.mustOpen(t, site.url("/shop/index"))

	firstView, err := b.Observe(ctx, 0, 0)
	if err != nil || len(firstView.Interactive) < 2 {
		t.Fatalf("first observe: %+v err=%v", firstView, err)
	}
	if got := b.eval(t, "first.getAttribute('data-eleme-ref')"); got != "e1" {
		t.Fatalf("first ref = %q, want e1", got)
	}
	if got := b.eval(t, "host.shadowRoot.getElementById('sbtn').getAttribute('data-eleme-ref')"); got != "e2" {
		t.Fatalf("shadow ref = %q, want e2", got)
	}

	// Hide the earlier controls and reveal a later one that takes e1.
	b.eval(t, "(first.style.display='none', host.style.display='none', second.style.display='inline-block', 1)")
	secondView, err := b.Observe(ctx, 0, 0)
	if err != nil || len(secondView.Interactive) != 1 || secondView.Interactive[0].Ref != "e1" || secondView.Interactive[0].Label != "新按钮" {
		t.Fatalf("second observe: %+v err=%v", secondView, err)
	}
	if got := b.eval(t, "String(first.hasAttribute('data-eleme-ref')) + '|' + String(host.shadowRoot.getElementById('sbtn').hasAttribute('data-eleme-ref'))"); got != "false|false" {
		t.Errorf("stale data-eleme-ref attributes remained: %q", got)
	}
	if _, err := b.ClickRef(ctx, "e1"); err != nil {
		t.Fatalf("clicking refreshed e1 failed: %v", err)
	}
	if got := b.eval(t, "document.title"); got != "SECOND" {
		t.Errorf("clicked wrong element, title = %q, want SECOND", got)
	}
	if _, err := b.ClickRef(ctx, "e2"); errorCode(err) != "stale_ref" {
		t.Errorf("stale e2 error = %q, want stale_ref", errorCode(err))
	}
}

func TestTypeRefContentEditableCustomAndNonEditable(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	ctx := context.Background()
	site.set("/shop/index", `
		<div id=ce contenteditable="true" aria-label="订单备注" style="min-height:32px;border:1px solid #ccc">原有备注</div>
		<tiga-input id=ti placeholder="自定义输入" style="display:block;width:200px;height:36px"></tiga-input>
		<div id=sh></div>
		<button id=btn>普通按钮</button>
		<input id=ro readonly placeholder="只读框" value="不动">
		<div id=mask style="display:none;position:fixed;inset:0;z-index:99;background:rgba(0,0,0,.1)">遮罩</div>
		<script>
			ti.value = '';
			ti.addEventListener('input', function(){ window.__tiInputFired = true; });
			var sr = sh.attachShadow({mode:'open'});
			sr.innerHTML = '<input id="inner" placeholder="影子里搜索">';
		</script>`)
	b.mustOpen(t, site.url("/shop/index"))

	if _, err := b.TypeRef(ctx, b.refFor(t, "原有备注"), "不要香菜"); err != nil {
		t.Fatalf("contenteditable type failed: %v", err)
	}
	if got := b.eval(t, "ce.textContent"); got != "不要香菜" {
		t.Errorf("contenteditable text = %q, want 不要香菜", got)
	}
	if _, err := b.TypeRef(ctx, b.refFor(t, "不要香菜"), ""); err != nil {
		t.Fatalf("contenteditable clear failed: %v", err)
	}
	if got := b.eval(t, "ce.textContent"); got != "" {
		t.Errorf("contenteditable after clear = %q, want empty", got)
	}

	if _, err := b.TypeRef(ctx, b.refFor(t, "自定义输入"), "多加冰"); err != nil {
		t.Fatalf("custom tiga-input type failed: %v", err)
	}
	if got := b.eval(t, "ti.value + '|' + Boolean(window.__tiInputFired)"); got != "多加冰|true" {
		t.Errorf("custom tiga-input = %q, want 多加冰|true", got)
	}

	if _, err := b.TypeRef(ctx, b.refFor(t, "影子里搜索"), "拿铁"); err != nil {
		t.Fatalf("shadow input type failed: %v", err)
	}
	if got := b.eval(t, "sh.shadowRoot.getElementById('inner').value"); got != "拿铁" {
		t.Errorf("shadow input value = %q, want 拿铁", got)
	}

	if _, err := b.TypeRef(ctx, b.refFor(t, "普通按钮"), "abc"); errorCode(err) != "not_editable" {
		t.Errorf("button type error = %q, want not_editable", errorCode(err))
	}
	if _, err := b.TypeRef(ctx, b.refFor(t, "只读框"), "改动"); errorCode(err) != "not_editable" {
		t.Errorf("readonly type error = %q, want not_editable", errorCode(err))
	}
	if got := b.eval(t, "ro.value"); got != "不动" {
		t.Errorf("readonly input mutated to %q", got)
	}

	ref := b.refFor(t, "影子里搜索")
	b.eval(t, "(mask.style.display='block', 1)")
	if _, err := b.TypeRef(ctx, ref, "被挡住了"); errorCode(err) != "obscured" {
		t.Errorf("covered input error = %q, want obscured", errorCode(err))
	}
}

func TestLiveTrackerExistingDoesNotReopenAndSurfacesDialog(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	ctx := context.Background()
	b.refreshEvery, b.refreshEverySlow, b.refreshIdle = 800*time.Millisecond, time.Hour, 0
	const path = "/order-detail/index"
	site.set(path, `<div class="order-detail-status__title">骑手已接单</div>`)
	b.mustOpen(t, site.url(path))

	first, err := b.LiveTrackerExisting(ctx)
	if err != nil || first.Order == nil || first.Order.StatusKey != "rider_assigned" {
		t.Fatalf("first reading: %+v err=%v", first, err)
	}

	// A confirm dialog opened by the reload must surface as dialog_open instead
	// of being swallowed into a stale reading.
	site.set(path, `<div class="order-detail-status__title">骑手已取餐</div><script>confirm('确认继续？')</script>`)
	time.Sleep(time.Second)
	if tracker, err := b.LiveTrackerExisting(ctx); errorCode(err) != "dialog_open" {
		t.Errorf("dialog during reload: tracker=%+v err=%v, want dialog_open", tracker, err)
	}

	// Closing the browser must never cause *Existing helpers to relaunch it.
	quitChrome(b)
	if b.chrome != nil {
		_ = b.chrome.Process.Kill()
	}
	time.Sleep(time.Second)

	if _, err := b.LiveTrackerExisting(ctx); errorCode(err) != "browser_closed" {
		t.Errorf("LiveTrackerExisting after close: %v, want browser_closed", err)
	}
	if _, err := b.TrackerExisting(ctx); errorCode(err) != "browser_closed" {
		t.Errorf("TrackerExisting after close: %v, want browser_closed", err)
	}
	if _, err := b.FocusActiveOrderExisting(ctx); errorCode(err) != "browser_closed" {
		t.Errorf("FocusActiveOrderExisting after close: %v, want browser_closed", err)
	}
	if endpoint := b.readEndpoint(); waitCDP(endpoint, 300*time.Millisecond) == nil {
		t.Error("*Existing call reopened the closed browser")
	}
}

func TestP1GuardsAndSensitiveObservation(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	ctx := context.Background()

	// Sensitive values typed into non-password inputs must not appear in Observe.
	site.set("/other/index", `
		<input id=otp type=tel placeholder="请输入短信验证码" value="918273">
		<input id=card type=tel placeholder="请输入银行卡号" value="6222021234567890">
		<input id=phone type=tel placeholder="请输入手机号" value="13800138000">
		<input id=search placeholder="搜索商家或菜品" value="热奶茶">`)
	b.mustOpen(t, site.url("/other/index"))
	view, err := b.Observe(ctx, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(view)
	for _, secret := range []string{"918273", "6222021234567890", "13800138000"} {
		if strings.Contains(string(encoded), secret) {
			t.Errorf("Observe leaked sensitive input value %q: %s", secret, encoded)
		}
	}
	if !strings.Contains(string(encoded), "热奶茶") {
		t.Errorf("ordinary search value missing from Observe: %s", encoded)
	}

	// Countdown pay button on an unknown checkout path still activates restricted mode.
	site.set("/unknown/index", `<button onclick="document.title='BAD'">继续</button><div style="height:400px"></div><button>去付款(14:59)</button>`)
	b.mustOpen(t, site.url("/unknown/index"))
	if _, err := b.ClickRef(ctx, b.refFor(t, "继续")); errorCode(err) != "human_confirmation_required" {
		t.Errorf("countdown pay page did not restrict unknown control: %v", err)
	}

	// Official address page refuses delete/edit clicks.
	site.set("/pages-poi/address", `<div class="poi-address-card"><button onclick="document.title='BAD'">删除</button><button onclick="document.title='BAD'">编辑</button></div>`)
	b.mustOpen(t, site.url("/pages-poi/address"))
	for _, label := range []string{"删除", "编辑"} {
		if _, err := b.ClickRef(ctx, b.refFor(t, label)); errorCode(err) != "human_confirmation_required" {
			t.Errorf("address %s click error = %q, want human_confirmation_required", label, errorCode(err))
		}
	}

	// External origin (different port) is rejected for both click and type.
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><body><button onclick="document.title='BAD'">普通按钮</button><input placeholder="输入框"></body>`)
	}))
	defer other.Close()
	b.mustOpen(t, other.URL)
	if _, err := b.ClickRef(ctx, b.refFor(t, "普通按钮")); errorCode(err) != "human_confirmation_required" {
		t.Errorf("external origin click error = %q, want human_confirmation_required", errorCode(err))
	}
	if _, err := b.TypeRef(ctx, b.refFor(t, "输入框"), "abc"); errorCode(err) != "human_confirmation_required" {
		t.Errorf("external origin type error = %q, want human_confirmation_required", errorCode(err))
	}

	// A payment page is out of bounds altogether.
	site.set("/cashier/index", `<button onclick="document.title='BAD'">下一步</button><input placeholder="备注">`)
	b.mustOpen(t, site.url("/cashier/index"))
	if _, err := b.Observe(ctx, 0, 0); errorCode(err) != "payment_open" {
		t.Errorf("cashier observe error = %q, want payment_open", errorCode(err))
	}
	if _, err := b.ClickRef(ctx, "e1"); errorCode(err) != "payment_open" {
		t.Errorf("cashier click error = %q, want payment_open", errorCode(err))
	}
	if _, err := b.TypeRef(ctx, "e2", "abc"); errorCode(err) != "payment_open" {
		t.Errorf("cashier type error = %q, want payment_open", errorCode(err))
	}
}

// The official page opens empty and then draws its addresses one after another.
func TestAddressesAreWaitedFor(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	ctx := context.Background()
	const path = "/pages-poi/address"
	site.set("/index/index", "<div>送至 滨江花园 推荐商家 附近好店</div>")
	late := func(delay int, detail string) string {
		card := addressCard("滨江花园", "", "林小满", "13800138000", detail, "location.href=\\'"+site.url("/index/index")+"\\'")
		return fmt.Sprintf(`setTimeout(function(){root.insertAdjacentHTML('beforeend','%s')},%d);`, card, delay)
	}
	site.set(path, `<div id=root></div><script>`+late(1300, "3栋1201")+late(1500, "9栋602")+`</script>`)
	open := func() { b.mustOpen(t, site.url(path)) }

	open()
	list, err := b.ListAddresses(ctx)
	if err != nil || len(list.Addresses) != 2 {
		t.Fatalf("addresses that are drawn late: %+v err=%v", list, err)
	}
	open()
	if _, err := b.SelectAddress(ctx, list.Addresses[1].ID, ""); err != nil {
		t.Errorf("selecting an address that is drawn late: %v", err)
	}

	site.set(path, "<div>还没有收货地址</div>")
	open()
	started := time.Now()
	list, err = b.ListAddresses(ctx)
	if err != nil || len(list.Addresses) != 0 || list.Notice == "" {
		t.Errorf("no addresses: %+v err=%v", list, err)
	}
	if took := time.Since(started); took > addressTimeout+3*time.Second {
		t.Errorf("reading an empty list took %s", took)
	}
}

func pageTabs(t *testing.T, b *BrowserManager) (urls []string) {
	t.Helper()
	response, err := http.Get(b.readEndpoint() + "/json/list")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var tabs []struct{ Type, URL string }
	if err := json.NewDecoder(response.Body).Decode(&tabs); err != nil {
		t.Fatal(err)
	}
	for _, tab := range tabs {
		if tab.Type == "page" {
			urls = append(urls, tab.URL)
		}
	}
	return urls
}

// A new tab used to cover the payment page, and stayed empty.
func TestPaymentIsNotCoveredByATab(t *testing.T) {
	t.Parallel()
	site, b := startFake(t, "--host-resolver-rules=MAP *.alipay.com 127.0.0.1")
	ctx := context.Background()
	provider := strings.Replace(site.url("/cashier/index"), "127.0.0.1", "cashier.alipay.com", 1)
	site.set("/cashier/index", "<div>输入支付密码</div>")

	// An unused tab is taken over instead of adding one more.
	b.mustOpen(t, "about:blank")
	first := fakeManager(site, filepath.Dir(b.portFile))
	defer first.Close()
	if tracker, err := first.Tracker(ctx); err != nil || tracker.PageKind != "home" {
		t.Errorf("attaching to an unused tab: %+v err=%v", tracker, err)
	}
	if tabs := pageTabs(t, b); len(tabs) != 1 || tabs[0] != b.homeURL {
		t.Errorf("tabs after taking over an unused one: %v", tabs)
	}

	b.mustOpen(t, provider)
	other := fakeManager(site, filepath.Dir(b.portFile))
	defer other.Close()
	if _, err := other.Observe(ctx, 0, 0); errorCode(err) != "payment_open" {
		t.Errorf("observing while the user pays: %v", err)
	}
	var focus orderFocus
	if tracker := (&App{browser: other}).pollTracker(ctx, true, &focus); tracker.PageKind != "payment" || tracker.Error != "" || tracker.Notice == "" {
		t.Errorf("dashboard while the user pays: %+v", tracker)
	}
	if tabs := pageTabs(t, b); len(tabs) != 1 || tabs[0] != provider {
		t.Errorf("tabs while the user pays: %v", tabs)
	}
}

// Reloading an order can pass through the login page without asking for
// anything, and the order itself is drawn some seconds later.
func TestPagesGetTimeToShowWhatTheyAre(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	ctx := context.Background()
	b.refreshEvery, b.refreshIdle = time.Second, 0
	const detail, login = "/order-detail/index", "/login/index"
	order := `<div id=root></div><script>setTimeout(function(){root.innerHTML='<div class="order-detail-status__title">骑手正在送货</div>'},1200)</script>`
	site.set(login, `<div>登录</div><script>setTimeout(function(){location.replace('`+site.url(detail)+`')},900)</script>`)
	site.set(detail, `<script>if(performance.getEntriesByType('navigation')[0].type==='reload') location.replace('`+site.url(login)+`')</script>`+order)

	for _, start := range []string{login, detail} {
		b.mustOpen(t, site.url(start))
		if tracker, err := b.Tracker(ctx); err != nil || tracker.LoginRequired || tracker.Order == nil {
			t.Errorf("reading right after opening %s: %+v err=%v", start, tracker, err)
		}
	}
	time.Sleep(1100 * time.Millisecond)
	if tracker, err := b.LiveTracker(ctx); err != nil || tracker.LoginRequired || tracker.Order == nil || tracker.Stale {
		t.Errorf("reload that passes through the login page: %+v err=%v", tracker, err)
	}

	// A login page that stays is reported.
	site.set(login, "<div>请输入手机号登录</div>")
	b.mustOpen(t, site.url(login))
	if tracker, err := b.Tracker(ctx); err != nil || !tracker.LoginRequired {
		t.Errorf("real login page: %+v err=%v", tracker, err)
	}
}

func TestRefundTabAndHiddenPhones(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	ctx := context.Background()
	refund := `<div role="tab" aria-label="退款" onclick="document.title='CLICKED'"><div>退款</div></div>`
	for _, tc := range []struct{ path, body, want string }{
		{"/order-list/index", `<div role="tab">全部</div>` + refund, ""},
		{"/order-list/index", `<div role="button" onclick="document.title='CLICKED'">退款</div>`, "human_confirmation_required"},
		{"/order-list/index", `<div role="tab" onclick="document.title='CLICKED'">申请退款</div>`, "human_confirmation_required"},
		{"/order-list/index", `<div role="tab" aria-label="取消并退款" onclick="document.title='CLICKED'">退款</div>`, "human_confirmation_required"},
		{"/order-detail/index", refund, "human_confirmation_required"},
	} {
		site.set(tc.path, tc.body)
		b.mustOpen(t, site.url(tc.path))
		_, err := b.ClickRef(ctx, b.refFor(t, "退款"))
		if clicked := b.eval(t, "document.title") == "CLICKED"; errorCode(err) != tc.want || clicked != (tc.want == "") {
			t.Errorf("%s %s: clicked=%v err=%v", tc.path, tc.body, clicked, err)
		}
	}

	site.set("/other/index", `<title>13800138000</title><div>示例花园3栋 林小满 13800138000</div><p>138 0013 8001</p><p>+86 138-0013-8002</p>
		<div>订单号</div><div>8093013800138003224</div><button title="13800138004">`+strings.Repeat("很长的地址", 16)+`13800138005</button>`)
	b.mustOpen(t, site.url("/other/index"))
	view, err := b.Observe(ctx, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(view)
	text := strings.ReplaceAll(string(data), "8093013800138003224", "ORDER")
	if strings.Contains(text, "138") || strings.Count(view.Text, "[手机号已隐藏]") != 4 {
		t.Errorf("phone numbers in the observation: %s", data)
	}
	if !strings.Contains(view.Text, "8093013800138003224") || !strings.Contains(view.Text, "示例花园3栋 林小满") {
		t.Errorf("hiding phone numbers changed other text: %s", view.Text)
	}
}
