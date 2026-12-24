package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// addressSite is a site that keeps the chosen address in the page's own storage,
// and shows some of the addresses only on request, like the official one.
func addressSite(site *fakeSite, cards ...string) {
	home, addresses := site.url("/index/index"), site.url("/pages-poi/address")
	site.set("/index/index", `<div id=at class="address-txt" onclick="location.href='`+addresses+`'"></div><div>为你推荐附近的商家</div>
		<script>at.textContent=(localStorage.chosen||'定位获取失败').split(' ')[0]</script>`)
	html := func(title string) string {
		return addressCard(title, "", "林小满", "13800138000", "", "localStorage.chosen='"+title+"';location.href='"+home+"'")
	}
	body := "<div id=list>"
	for _, card := range cards[:len(cards)-1] {
		body += html(card)
	}
	site.set("/pages-poi/address", body+`</div><template id=rest>`+html(cards[len(cards)-1])+`</template>
		<div onclick="list.append(rest.content);this.remove()"><span>查看更多地址</span></div>`)
}

func TestLastAddressIsTheDefault(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	ctx := context.Background()
	addressSite(site, "示例科技园 B座5楼", "滨江花园 3栋1201", "滨江花园 9栋602")
	chosen := func() string { return b.eval(t, "localStorage.chosen||''") }
	open := func(wantNotice, wantChosen string) {
		t.Helper()
		tracker, err := b.OpenHome(ctx)
		if err != nil || tracker.PageKind != "home" || !strings.Contains(tracker.Notice, wantNotice) || chosen() != wantChosen {
			t.Errorf("opened %+v err=%v with address %q, want %q and notice %q", tracker, err, chosen(), wantChosen, wantNotice)
		}
	}

	open("", "")
	list, err := b.ListAddresses(ctx)
	if err != nil || len(list.Addresses) != 3 {
		t.Fatalf("addresses = %+v err=%v", list, err)
	}
	if result, err := b.SelectAddress(ctx, list.Addresses[2].ID, "家"); err != nil || result.SavedDefault == nil || chosen() != "滨江花园 9栋602" {
		t.Fatalf("selected %+v err=%v, page has %q", result, err, chosen())
	}
	data, _ := os.ReadFile(filepath.Join(filepath.Dir(b.portFile), "preferences.json"))
	if text := string(data); !strings.Contains(text, "滨江花园") || strings.Contains(text, "9栋602") || strings.Contains(text, "小满") || strings.Contains(text, "13800138000") {
		t.Errorf("remembered on disk: %s", text)
	}
	open("“家”", "滨江花园 9栋602")
	b.eval(t, "localStorage.clear()") // the official page forgets
	open("自动选为上次用的“家”", "滨江花园 9栋602")

	// Another door in the same building looks the same on the home page.
	if _, err := b.prefs.SaveDefault(list.Addresses[1].saved(""), false); err != nil {
		t.Fatal(err)
	}
	open("自动选为上次用的“滨江花园”", "滨江花园 3栋1201")

	b.eval(t, "localStorage.clear()")
	addressSite(site, "示例科技园 B座5楼", "滨江花园 9栋602")
	open("没能自动选好", "")

	site.set("/index/index", "<script>location.href='"+site.url("/login/index")+"'</script>")
	site.set("/login/index", "<div>登录</div>")
	if tracker, err := b.OpenHome(ctx); err != nil || !tracker.LoginRequired || !strings.Contains(tracker.Notice, "登录") {
		t.Errorf("signed out: %+v err=%v", tracker, err)
	}
}

func TestAddressChosenOnTheDashboard(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	ctx := context.Background()
	addressSite(site, "滨江花园 3栋1201", "示例科技园 B座5楼")
	site.set("/order-list/index", "<div>订单</div>")
	site.set("/shop/index", "<div>菜单</div>")
	site.set("/checkout/index", "<div>确认订单</div><div>滨江花园3栋1201</div><button>提交订单</button>")
	a := &App{ctx: ctx, browser: b}
	page := func() string { tracker, _ := b.Tracker(ctx); return tracker.PageKind }
	chosen := func() string { return b.eval(t, "localStorage.chosen||''") }

	b.mustOpen(t, site.url("/shop/index"))
	if _, err := a.ListAddresses(); err == nil || page() != "restaurant" {
		t.Errorf("listing during an order: err=%v, page %s", err, page())
	}
	b.mustOpen(t, b.ordersURL)
	list, err := a.ListAddresses()
	if err != nil || len(list.Addresses) != 2 || page() != "orders" || !a.reopenOrder.Load() {
		t.Fatalf("listing while following an order: %+v err=%v, page %s", list, err, page())
	}
	home, office := list.Addresses[0].ID, list.Addresses[1].ID
	if _, err := a.ChooseAddress("addr_0000000000000000"); err == nil {
		t.Error("an unknown address was accepted")
	}

	// Only remembered here: the order page stays.
	if choice, err := a.ChooseAddress(home); err != nil || choice.Applied || choice.Saved.ID != home || page() != "orders" {
		t.Errorf("choosing while following an order: %+v err=%v, page %s", choice, err, page())
	}
	if tracker, err := a.OpenEleme(); err != nil || tracker.PageKind != "home" || chosen() != "滨江花园 3栋1201" {
		t.Errorf("opening for the next order: %+v err=%v, address %q", tracker, err, chosen())
	}
	if choice, err := a.ChooseAddress(office); err != nil || !choice.Applied || chosen() != "示例科技园 B座5楼" {
		t.Errorf("choosing on the home page: %+v err=%v, address %q", choice, err, chosen())
	}

	// The checkout page was reached with another address.
	b.raiseWindow = func(uint32, bool) bool { return true }
	b.mustOpen(t, site.url("/checkout/index"))
	if tracker, err := b.HandOverPayment(ctx); err != nil || !strings.Contains(b.addressWarning(tracker), "示例科技园") {
		t.Errorf("paying with another address: %+v err=%v", tracker, err)
	}
	if choice, err := a.ChooseAddress(home); err != nil || choice.Applied || page() != "checkout" || !strings.Contains(choice.Notice, "下一单") {
		t.Errorf("choosing on the checkout page: %+v err=%v, page %s", choice, err, page())
	}
	if tracker, _ := b.Tracker(ctx); b.addressWarning(tracker) != "" {
		t.Errorf("warning about the right address: %s", b.addressWarning(tracker))
	}
}

func TestOpenButtonsShowTheBrowser(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	site.set("/index/index", "<div>首页</div>")
	site.set("/order-list/index", "<div>订单</div>")
	site.set("/login/index", "<div>登录</div>")
	var raised []bool
	where := ""
	b.raiseWindow = func(_ uint32, focus bool) bool {
		raised, where = append(raised, focus), b.eval(t, "location.pathname")
		return true
	}
	a := &App{ctx: context.Background(), browser: b}
	expect := func(what string, want ...bool) {
		t.Helper()
		if !slices.Equal(raised, want) {
			t.Errorf("%s: raised with focus %v, want %v", what, raised, want)
		}
		raised = nil
	}

	b.mustOpen(t, site.url("/shop/index"))
	if _, err := a.OpenEleme(); err != nil {
		t.Fatal(err)
	}
	if expect("open the site", true); !strings.Contains(where, "shop") {
		t.Errorf("the window came up only after %s had loaded", where)
	}
	if _, err := a.OpenOrders(); err != nil {
		t.Fatal(err)
	}
	expect("open the orders", true)
	a.pay.paying = true
	if _, err := a.OpenOrders(); err != nil {
		t.Fatal(err)
	}
	expect("after paying")

	b.showLogin(&Tracker{PageKind: "home"})
	expect("the agent goes on by itself")
	b.showLogin(&Tracker{PageKind: "login", LoginRequired: true})
	expect("the agent needs a login", false)
}

func TestNoteForTheShop(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	ctx := context.Background()
	const sheet = `<div id=sheet hidden style="position:fixed;left:0;right:0;bottom:0;height:260px;background:#fff">
		<h4>备注</h4><textarea id=note placeholder="口味、偏好等要求"></textarea>
		<button onclick="shown.textContent=note.value;sheet.hidden=true">确定</button></div>`
	site.set("/checkout/index", `<div>确认订单 示例拉面 超级吃货卡 购买即视为同意协议</div>
		<div style="padding:12px" onclick="sheet.hidden=false"><span>备注</span> <span id=shown>可向商家/骑手提出菜品与配送需求</span></div>
		<div style="height:300px"></div><button onclick="document.title='SUBMITTED'">立即支付</button>`+sheet)
	b.mustOpen(t, site.url("/checkout/index"))
	click := func(label string) error { _, err := b.ClickRef(ctx, b.refFor(t, label)); return err }
	if err := click("备注"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.TypeRef(ctx, b.refFor(t, "口味"), "不要香菜，放门口"); err != nil {
		t.Fatal(err)
	}
	if err := click("确定"); err != nil {
		t.Errorf("confirming the note: %v", err)
	}
	if got := b.eval(t, "shown.textContent+document.title"); !strings.HasPrefix(got, "不要香菜，放门口") || strings.Contains(got, "SUBMITTED") {
		t.Errorf("after the note: %q", got)
	}

	// A form that also places the order is none about a note.
	for name, body := range map[string]string{
		"submits":      `<div><p>备注</p><textarea></textarea><button onclick="document.title='SUBMITTED'">确定</button><button>提交订单</button></div>`,
		"asks to pay":  `<div style="padding:9px"><p>填写备注后将直接支付</p><textarea></textarea><button onclick="document.title='SUBMITTED'">确定</button></div><button>提交订单</button>`,
		"has no field": `<div style="padding:9px"><p>备注已填写</p><button onclick="document.title='SUBMITTED'">确定</button></div><button>提交订单</button>`,
	} {
		site.set("/checkout/index", body)
		b.mustOpen(t, site.url("/checkout/index"))
		if err := click("确定"); errorCode(err) != "human_confirmation_required" || b.eval(t, "document.title") == "SUBMITTED" {
			t.Errorf("a form that %s: %v", name, err)
		}
	}
}
