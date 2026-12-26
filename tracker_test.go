package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/target"
)

func TestStatusRules(t *testing.T) {
	cases := []struct {
		text  string
		key   string
		stage int
	}{
		{"等待商家接单", "submitted", 0},
		{"商家已接单", "merchant_accepted", 1},
		{"商家备餐中", "preparing", 1},
		{"骑手已接单", "rider_assigned", 2},
		{"骑手正在前往商家", "rider_assigned", 2},
		{"骑手已取餐", "picked_up", 3},
		{"配送中", "delivering", 4},
		{"骑手已取餐，配送中", "delivering", 4},
		{"即将送达", "arriving", 4},
		{"订单已送达", "delivered", 5},
		{"订单已完成", "delivered", 5},
		{"已完成", "delivered", 5},
		{"骑手已完成取餐", "picked_up", 3},
		{"待支付", "pending_payment", 0},
		{"订单已取消", "cancelled", -1},
		{"已退款", "refunded", -1},
		{"第三方骑士已接单", "rider_assigned", 2},
		{"第三方骑士正在取货", "picking_up", 2},
		{"第三方骑士正在店内取货", "picking_up", 2},
		{"骑士已取餐", "picked_up", 3},
		{"第三方骑士正在送货", "delivering", 4},
		{"骑士正赶往商家", "rider_assigned", 2}, // seen on a real order
		{"骑士已到达商家", "rider_assigned", 2},
		{"骑士正取餐", "picking_up", 2},
		{"骑士已取到餐", "picked_up", 3},
		{"骑士正送货", "delivering", 4},
		{"骑士正在按序送货", "delivering", 4}, // seen on a real Taobao Flash-Buy order
		{"第三方骑士正在按序送货", "delivering", 4},
		{"骑士正在顺路配送", "delivering", 4},
		{"骑士正在为您加速送餐", "delivering", 4},
		{"骑士正按序赶往商家", "rider_assigned", 2},
		{"骑士正在店里排队取餐", "picking_up", 2},
		{"骑士正在为你送餐", "delivering", 4},
		{"骑士正赶往你的位置", "delivering", 4},
		{"骑手已到达", "arriving", 4},
		{"已为您在20分钟内送达", "delivered", 5}, // seen on a real order
		{"已为你准时送达", "delivered", 5},
		{"已为您提前5分钟送达", "delivered", 5},
		{"已于12:30送达", "delivered", 5},
		{"订单已准时送达，服务保障已结束", "delivered", 5},
	}
	for _, tc := range cases {
		rule, ok := classifyStatus(tc.text)
		if !ok {
			t.Errorf("%q was not recognized", tc.text)
			continue
		}
		if rule.key != tc.key || rule.stage != tc.stage {
			t.Errorf("%q => %s/%d, want %s/%d", tc.text, rule.key, rule.stage, tc.key, tc.stage)
		}
	}
	for _, text := range []string{"", "浏览菜单", "正在加载", "预计18:30送达"} {
		if rule, ok := classifyStatus(text); ok {
			t.Errorf("%q must not be a status, got %+v", text, rule)
		}
	}
}

func TestParseCompletedOrderDetail(t *testing.T) {
	raw := strings.Join([]string{
		"标题",
		"订单已送到指定位置",
		"送至",
		"示例小区 1 栋 101",
		"买家 13800138000",
		"申请售后",
		"再买一单",
		"评价赢红包",
		"号码保护",
		"示例奶茶店(示例店)",
		"共2件",
		"总优惠¥4",
		"实付¥21.8",
		"收货信息",
		"示例小区 1 栋 101 买家 13800138000",
		"配送方式",
		"闪购准时达",
		"配送骑士",
		"张师傅(安全之星)",
		"送达时间",
		"尽快送达",
		"订单号",
		"1000 0000 0000 0008 972",
		"订单信息",
		"骑士是否穿戴橙色淘宝闪购制服",
	}, "\n")
	p := ParseOrderProgress(raw, "订单已送到指定位置")
	if p == nil {
		t.Fatal("expected progress")
	}
	if p.StatusKey != "delivered" || p.Stage != 5 || p.StageLabel != "已送达" {
		t.Fatalf("unexpected delivery progress: %+v", p)
	}
	if p.RawStatus != "订单已送到指定位置" {
		t.Errorf("raw status = %q", p.RawStatus)
	}
	if p.Rider != "张师傅(安全之星)" {
		t.Errorf("rider = %q", p.Rider)
	}
	if p.OrderRef != "尾号 8972" {
		t.Errorf("order ref = %q", p.OrderRef)
	}
	for _, line := range p.Highlights {
		if strings.Contains(line, "13800138000") || strings.Contains(line, "示例小区") {
			t.Errorf("private delivery info leaked into highlights: %q", line)
		}
	}
	if len(p.Highlights) == 0 || p.Highlights[0] != "订单已送到指定位置" {
		t.Errorf("highlights = %#v", p.Highlights)
	}
}

func TestParseActiveRiderOrder(t *testing.T) {
	raw := strings.Join([]string{
		"骑手正在前往商家",
		"预计 18:45 送达",
		"距您 1.2km",
		"商家已接单",
		"配送骑士",
		"王师傅",
		"订单号：202612241234567890",
	}, "\n")
	p := ParseOrderProgress(raw, "")
	if p == nil {
		t.Fatal("expected progress")
	}
	if p.StatusKey != "rider_assigned" || p.Stage != 2 {
		t.Fatalf("unexpected status: %+v", p)
	}
	if p.Rider != "王师傅" {
		t.Errorf("rider = %q", p.Rider)
	}
	if p.ETA != "预计 18:45 送达" {
		t.Errorf("eta = %q", p.ETA)
	}
	if p.Distance != "距您 1.2km" {
		t.Errorf("distance = %q", p.Distance)
	}
	if p.OrderRef != "尾号 7890" {
		t.Errorf("order ref = %q", p.OrderRef)
	}
}

func TestTitleHintWinsOverFooterText(t *testing.T) {
	raw := "商家正在备餐中\n订单已准时送达后自动完成评价\n预计 19:10 送达"
	p := ParseOrderProgress(raw, "商家正在备餐中")
	if p == nil || p.StatusKey != "preparing" || p.Stage != 1 {
		t.Fatalf("title hint should win: %+v", p)
	}
	if p.ETA != "预计 19:10 送达" {
		t.Errorf("eta = %q", p.ETA)
	}
}

func TestNoOrderOnOrdinaryPage(t *testing.T) {
	if p := ParseOrderProgress("首页\n为你推荐附近的商家\n水果\n搜索", ""); p != nil {
		t.Fatalf("ordinary page must not invent an order: %+v", p)
	}
}

func TestPageClassification(t *testing.T) {
	cases := map[string]string{
		"https://h5.ele.me/login/?redirect=x":                                                  "login",
		"https://passport.ele.me/oauth2/authorize":                                             "login",
		"https://mclient.alipay.com/cashier/index":                                             "payment",
		"https://h5.ele.me/minisite/pages/index/index?spm=x":                                   "home",
		"https://h5.ele.me/minisite/order-list/index":                                          "orders",
		"https://h5.ele.me/minisite/pages/order-list/index?spm=x":                              "orders",
		"https://h5.ele.me/2021001185671035/pages/ele-order-detail-tb/ele-order-detail-tb?x=1": "order_detail",
		"https://h5.ele.me/2021001185671035/pages/ele-takeout-index/ele-takeout-index":         "restaurant",
		"https://h5.ele.me/newretail/p/ushop/":                                                 "restaurant",
		"https://h5.ele.me/minisearch/result?from=mobile.default":                              "search",
		"https://h5.ele.me/minisite/pages/checkout/index":                                      "checkout",
		"https://h5.ele.me/minisite/pages/create-order/index":                                  "checkout",
	}
	for raw, want := range cases {
		if got, _ := ClassifyPage(raw); got != want {
			t.Errorf("ClassifyPage(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestFinanceGuard(t *testing.T) {
	blocked := []string{"提交订单", "立即支付", "去支付", "确认付款", "开通免密支付", "打赏骑士", "取消订单", "申请退款", "联系骑手", "获取验证码"}
	for _, label := range blocked {
		if !financeGuardRE.MatchString(label) {
			t.Errorf("expected guard to block %q", label)
		}
	}
	allowed := []string{"加入购物车", "去结算", "搜索", "订单", "选规格", "返回", "首页", "切换地址", "商家", "收藏"}
	for _, label := range allowed {
		if financeGuardRE.MatchString(label) {
			t.Errorf("ordinary shopping control %q was wrongly blocked", label)
		}
	}
}

func TestGuardedLabels(t *testing.T) {
	for _, label := range []string{"去付款", "继续支付", "支付宝支付", "微信支付", "支付 ¥25.8", "¥25.8 支付", "确认提交", "提交 订单", "确认\n支付", "极速支付", "免密支付", "付款", "确认订单", "提交", "同意协议并支付", "确认送达", "电话骑士", "催单", "已收到", "立即登录", "登录", "开通超级吃货卡", "删除收货地址", "新增地址", "提交评价", "点击完成付款"} {
		if !isGuardedLabel(label) {
			t.Errorf("expected %q to be left to the human", label)
		}
	}
	for _, label := range []string{"", "加入购物车", "去结算", "搜索", "待支付", "待付款", "备注", "实付¥21.8", "地址", "刷新", "去评价", "支持支付宝红包"} {
		if isGuardedLabel(label) {
			t.Errorf("ordinary label %q was blocked", label)
		}
	}
}

func TestPrivacyAndFingerprint(t *testing.T) {
	if got := maskPhones("联系人 13800138000"); strings.Contains(got, "13800138000") {
		t.Fatalf("phone not masked: %q", got)
	}
	if got := maskPhones("买家13800138000"); got != "买家[手机号已隐藏]" {
		t.Fatalf("adjacent Chinese + phone not masked: %q", got)
	}
	// A 19-digit order number that happens to contain 13... must not be mangled.
	const orderLine = "订单号 8000000013800138000"
	if got := maskPhones(orderLine); got != orderLine {
		t.Fatalf("order number wrongly masked as phone: %q", got)
	}
	if trackerFingerprint("a", "b") != trackerFingerprint("a", "b") {
		t.Fatal("fingerprint must be deterministic")
	}
	if trackerFingerprint("a", "b") == trackerFingerprint("a", "c") {
		t.Fatal("fingerprint must change with progress")
	}
}

// The wording and line breaks are those of a real order carried by another
// platform's rider; names, address and numbers are made up.
func TestParseThirdPartyRiderOrder(t *testing.T) {
	raw := strings.Join([]string{
		"标题", "第三方骑士正在送货", "预计", "19:25-19:40", "送至", "示例小区 1 栋 101 买家 13800138000",
		"确认送达", "联系商家", "电话骑士", "催单", "取消订单", "开发票", "做任务，领红包", "本单送达后计入任务进度",
		"示例汉堡(示例店)", "共1件", "实付", "¥", "31.8", "配送方式", "商家自配送", "配送骑士", "自配送",
		"发票", "未添加开票信息", "送达时间", "01-02(周五)19:25-19:40", "订单号", "1000000000000008972", "距你 2.5km",
	}, "\n")
	p := ParseOrderProgress(raw, "")
	if p == nil {
		t.Fatal("expected progress")
	}
	if p.StatusKey != "delivering" || p.RawStatus != "第三方骑士正在送货" {
		t.Errorf("status = %+v", p)
	}
	if p.ETA != "预计 19:25-19:40" {
		t.Errorf("eta = %q", p.ETA)
	}
	if p.Rider != "" {
		t.Errorf("delivery method taken for the rider's name: %q", p.Rider)
	}
	if p.DistanceM != 2500 {
		t.Errorf("distance = %q / %d", p.Distance, p.DistanceM)
	}
	if strings.Contains(strings.Join(p.Highlights, "|"), "2.5km") {
		t.Errorf("the changing distance is listed as news: %q", p.Highlights)
	}
	for _, noise := range []string{"电话骑士", "配送骑士", "联系骑士"} {
		if strings.Contains(strings.Join(p.Highlights, "|"), noise) {
			t.Errorf("button/field label %q leaked into highlights: %q", noise, p.Highlights)
		}
	}
}

func TestDistanceToUser(t *testing.T) {
	for line, want := range map[string]int{
		"距你 850m": 850, "距你 850M": 850, "距您0.9公里": 900, "距离您 1.0km": 1000, "距你 1.2KM": 1200, "距收货地址 300 米": 300,
		"距商家 800m": 0, "距离 800m": 0, "预计 19:25": 0,
	} {
		if text, metres := extractDistance([]string{line}); metres != want || (text == "") != strings.HasPrefix(line, "预计") {
			t.Errorf("%q => %q, %d m, want %d", line, text, metres, want)
		}
	}
}

// Lines about later must not end an order that is still on its way.
func TestFooterDoesNotEndTheOrder(t *testing.T) {
	cases := []struct{ name, text, heading, key, raw string }{
		{"unknown heading, invoice footer", "骑手乘坐飞船\n订单完成后可申请发票", "骑手乘坐飞船", "", ""},
		{"unknown heading, progress bar", "骑手乘坐飞船\n配送中\n已送达", "骑手乘坐飞船", "delivering", "骑手乘坐飞船"},
		{"arrival time as heading", "预计 19:25 送达\n骑手正在送货\n已送达", "预计 19:25 送达", "delivering", "骑手正在送货"},
		{"known heading", "骑手正在送货\n订单完成后可申请发票", "骑手正在送货", "delivering", "骑手正在送货"},
		{"no heading, footers only", "商品已送达后可评价\n订单完成后可申请发票\n如订单已取消，款项将退回\n支付超时订单将自动取消", "", "", ""},
		{"no heading, really delivered", "订单已送达，请及时取餐\n订单完成后可申请发票", "", "delivered", "订单已送达，请及时取餐"},
		{"placeholder heading", "标题\n已送到指定位置", "标题", "delivered", "已送到指定位置"},
		{"cancelled for not paying", "支付超时，订单已自动取消", "", "cancelled", "支付超时，订单已自动取消"},
	}
	for _, tc := range cases {
		key, raw := "", ""
		if order := ParseOrderProgress(tc.text, tc.heading); order != nil {
			key, raw = order.StatusKey, order.RawStatus
		}
		if key != tc.key || raw != tc.raw {
			t.Errorf("%s: %q %q, want %q %q", tc.name, key, raw, tc.key, tc.raw)
		}
	}
}

// The pages of a real order, with made-up personal details.
func TestRealOrderFromKitchenToDoor(t *testing.T) {
	const (
		during = "\n预计\n02:40-02:55\n服务\n超1分钟赔-若超时，即02:56后送达赔2元可叠加红包\n改订单信息\n联系商家\n联系骑士\n催单\n取消订单\n开发票"
		after  = "\n申请售后\n再买一单\n去评价\n联系商家\n联系骑士\n打赏骑士\n开发票\n超1分钟赔\n查看详情\n订单已准时送达，服务保障已结束\n如发现食品变质、存在异物或引发就医，均可申请理赔"
		footer = "\n示例面馆\n共3件\n实付\n¥\n31.3\n送达时间\n尽快送达\n订单号\n8000000000000001234"
	)
	var watch orderWatch
	for _, step := range []struct {
		bubble, heading, rest string
		key, event            string
	}{
		{"", "商家正在备餐", during, "preparing", ""},
		{"距商家\n190m\n", "骑士正赶往商家", during, "rider_assigned", ""},
		{"", "骑士正在店内取货", during, "picking_up", ""},
		{"距你 3.2km\n", "骑士正在为你送货", during, "delivering", ""},
		{"距你 333m\n", "骑士正在为你送货", during, "delivering", eventNear},
		{"距你 208m\n", "骑士正在为你送货", during, "delivering", ""},
		{"", "已为您在20分钟内送达", after, "delivered", "delivered"},
	} {
		order := ParseOrderProgress(step.bubble+step.heading+step.rest+footer, step.heading)
		if order == nil || order.StatusKey != step.key || order.RawStatus != step.heading || order.OrderRef != "尾号 1234" {
			t.Fatalf("%s: %+v, want %s", step.heading, order, step.key)
		}
		if event := watch.step(&Tracker{Order: order}, 500); event != step.event {
			t.Errorf("%s: event %q, want %q", step.heading, event, step.event)
		}
	}

	// The same end in words that are not known, and one that is not the end.
	const heading = "美味已抵达战场"
	if order := ParseOrderProgress(heading+after+footer, heading); order == nil || order.StatusKey != "delivered" || order.RawStatus != heading {
		t.Errorf("unknown heading after delivery: %+v", order)
	}
	for _, rest := range []string{during, during + "\n去评价", "\n再买一单"} {
		if order := ParseOrderProgress(heading+rest+footer, heading); order != nil && order.finished() {
			t.Errorf("order ended by an unknown heading with %q", rest)
		}
	}
	for _, promise := range []string{"已为您加速，预计20分钟内送达", "骑手已出发，20分钟内送达", "超过02:48送达起赔", "已为您优先配送"} {
		if rule, ok := classifyStatus(promise); ok && rule.over() {
			t.Errorf("%q taken for %s", promise, rule.key)
		}
	}
}

// On a real order the map said "距商家" until pickup and "距你" afterwards.
func TestDistanceExplainsUnknownHeading(t *testing.T) {
	for _, tc := range []struct{ text, heading, key string }{
		{"距你 450m\n骑手乘坐飞船", "骑手乘坐飞船", "delivering"},
		{"距你 450m\n骑手乘坐飞船\n商家已接单", "骑手乘坐飞船", "delivering"},
		{"距商家 190m\n骑手乘坐飞船", "骑手乘坐飞船", ""},
		{"距你 450m\n骑手已接单", "骑手已接单", "rider_assigned"},
		{"距你 450m\n示例店", "", ""},
	} {
		key := ""
		if order := ParseOrderProgress(tc.text, tc.heading); order != nil {
			key = order.StatusKey
			if key == "delivering" && (order.DistanceM != 450 || order.RawStatus != tc.heading) {
				t.Errorf("%q: %+v", tc.text, order)
			}
		}
		if key != tc.key {
			t.Errorf("%q under %q: %q, want %q", tc.text, tc.heading, key, tc.key)
		}
	}
}

func TestRiderDistanceBeatsMerchantDistance(t *testing.T) {
	cases := []struct {
		lines  []string
		text   string
		metres int
	}{
		{[]string{"商家距您 480m", "距你 2.5km"}, "距你 2.5km", 2500},
		{[]string{"距商家 300m", "距你 450m"}, "距你 450m", 450},
		{[]string{"距商家 300m · 距你 450m"}, "距你 450m", 450},
		{[]string{"商家自配送 距您 480m"}, "距您 480m", 480},
		{[]string{"门店地址距您 480m"}, "", 0},
		{[]string{"距商家 300m"}, "距商家 300m", 0},
	}
	for _, tc := range cases {
		if text, metres := extractDistance(tc.lines); text != tc.text || metres != tc.metres {
			t.Errorf("%q => %q %d, want %q %d", tc.lines, text, metres, tc.text, tc.metres)
		}
	}
}

func TestOrderPageLabels(t *testing.T) {
	for _, label := range []string{"确定", "确 认", "好的", "是的", "取消", "确认取消", "仍要取消", "退款", "仅退款", "申请取消", "不要了", "删除"} {
		if !isOrderChange(label) {
			t.Errorf("%q was not left to the human on an order page", label)
		}
	}
	for _, label := range []string{"全部", "已取消", "退款/售后", "待收货", "收货地址", "我知道了", "再买一单", "返回", "查看更多", "示例汉堡 已送达 套餐 共1件 不支持无理由退款"} {
		if isOrderChange(label) {
			t.Errorf("harmless label %q was blocked on an order page", label)
		}
	}
	for _, label := range []string{"立即开通", "同意并开通", "确认购买", "去买单", "已优惠¥5 去买单", "结账", "我要退款", "仅退款"} {
		if !isGuardedLabel(label) {
			t.Errorf("%q was not left to the human", label)
		}
	}
	for _, label := range []string{"选好了", "去结算", "确定", "示例奶茶店 月售 999 限时特惠 马上买单更划算"} {
		if isGuardedLabel(label) {
			t.Errorf("ordinary label %q was blocked", label)
		}
	}
}

func TestInteractiveOriginAllowlist(t *testing.T) {
	b := &BrowserManager{homeURL: elemeURL}
	for _, allowed := range []string{
		"https://h5.ele.me/minisite/pages/index/index",
		"https://m.ele.me/shop/123",
	} {
		if err := b.checkInteractiveURL(allowed); err != nil {
			t.Errorf("expected %q allowed, got %v", allowed, err)
		}
	}
	cases := map[string]string{
		"https://h5.ele.me/login/":                   "login_required",
		"https://passport.ele.me/oauth2/authorize":   "login_required",
		"https://mclient.alipay.com/cashier/pay.htm": "human_confirmation_required",
		"https://cashier.ele.me/pay":                 "human_confirmation_required",
		"https://phishing.ele.me/checkout":           "human_confirmation_required",
		"https://r.ele.me/payment":                   "human_confirmation_required",
		"https://tb.ele.me/app/shop/order-detail":    "human_confirmation_required", // read, not clicked
		"https://example.com/phishing":               "human_confirmation_required",
		"http://h5.ele.me/minisite/pages/index":      "human_confirmation_required",
	}
	for raw, want := range cases {
		if got := errorCode(b.checkInteractiveURL(raw)); got != want {
			t.Errorf("checkInteractiveURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestManagedPageURLAllowlist(t *testing.T) {
	b := &BrowserManager{homeURL: elemeURL}
	cases := map[string]bool{
		"https://h5.ele.me/minisite/pages/index/index": true,
		"https://ele.me/":                       true,
		"https://www.ele.me/":                   true,
		"https://m.ele.me/shop/123":             true,
		"https://phishing.ele.me/checkout":      false,
		"https://h5.ele.me.evil.example/":       false,
		"http://h5.ele.me/minisite/pages/index": false,
		"about:blank":                           false,
	}
	for raw, want := range cases {
		if got := b.managedPageURL(raw); got != want {
			t.Errorf("managedPageURL(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestChoosePage(t *testing.T) {
	b := &BrowserManager{homeURL: elemeURL}
	const (
		h5    = "https://h5.ele.me/minisite/pages/index/index"
		pay   = "https://r.ele.me/payment"
		shop  = "https://tb.ele.me/app/eleme-newretail-c-h5/order-detail"
		bank  = "https://maliprod.alipay.com/h5pay/cashierPreConfirm/index.html"
		wx    = "https://wx.tenpay.com/cgi-bin/mmpayweb-bin/checkmweb"
		empty = "about:blank"
	)
	for _, tc := range []struct {
		tabs            []string
		official, blank string
		paying          bool
	}{
		{[]string{empty, shop, h5}, h5, "", false},
		{[]string{shop}, shop, "", false},
		{[]string{empty, pay}, "", empty, true},
		{[]string{pay, shop}, shop, "", false},
		{[]string{bank}, "", "", true},
		{[]string{empty, wx}, "", empty, true},
		{[]string{bank, h5}, h5, "", false},
		{[]string{empty}, "", empty, false},
		{[]string{"https://phishing.ele.me/payment", "http://tb.ele.me/", "https://example.com/"}, "", "", false},
	} {
		targets := []*target.Info{{Type: "iframe", TargetID: "frame", URL: h5}}
		for _, raw := range tc.tabs {
			targets = append(targets, &target.Info{Type: "page", TargetID: target.ID(raw), URL: raw})
		}
		official, blank, paying := b.choosePage(targets)
		if string(official) != tc.official || string(blank) != tc.blank || paying != tc.paying {
			t.Errorf("%v: %q, %q, paying=%v", tc.tabs, official, blank, paying)
		}
	}
}

func TestFindChromeHonorsEnvOverride(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "fake-chrome")
	if err := os.WriteFile(fake, []byte("stub"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ELEME_AGENT_CHROME", fake)
	got, err := findChrome()
	if err != nil || got != fake {
		t.Fatalf("findChrome with env = %q, err=%v, want %q", got, err, fake)
	}
	t.Setenv("ELEME_AGENT_CHROME", filepath.Join(t.TempDir(), "missing-chrome"))
	if _, err := findChrome(); err == nil {
		t.Fatal("findChrome accepted a nonexistent ELEME_AGENT_CHROME path")
	}
}
