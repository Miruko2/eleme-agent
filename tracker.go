package main

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// OrderProgress is a privacy-minded view of what Ele.me renders on the order
// page. It is intentionally built from visible text, never from private APIs.
type OrderProgress struct {
	StatusKey   string   `json:"status_key"`
	StatusLabel string   `json:"status_label"`
	RawStatus   string   `json:"raw_status"`
	Stage       int      `json:"stage"`
	StageLabel  string   `json:"stage_label"`
	Rider       string   `json:"rider,omitempty"`
	ETA         string   `json:"eta,omitempty"`
	Distance    string   `json:"distance,omitempty"`
	DistanceM   int      `json:"distance_m,omitempty"` // rider to the user in metres; 0 when not shown
	OrderRef    string   `json:"order_ref,omitempty"`
	Highlights  []string `json:"highlights"`
}

// Tracker is the result of one read of the visible browser page.
type Tracker struct {
	URL           string         `json:"url"`
	Title         string         `json:"title"`
	PageKind      string         `json:"page_kind"`
	PageLabel     string         `json:"page_label"`
	LoggedIn      bool           `json:"logged_in"` // true only when order content proves access
	LoginRequired bool           `json:"login_required"`
	Order         *OrderProgress `json:"order,omitempty"`
	Notice        string         `json:"notice,omitempty"`
	PageText      string         `json:"page_text,omitempty"`
	UpdatedAt     string         `json:"updated_at"`               // when the page text was read
	PageLoadedAt  string         `json:"page_loaded_at,omitempty"` // when the official page itself was loaded
	Stale         bool           `json:"stale,omitempty"`          // the last reload failed; this is an earlier reading
	Fingerprint   string         `json:"fingerprint"`
	Error         string         `json:"error,omitempty"`
	PayReady      bool           `json:"pay_ready,omitempty"`     // it is the user's turn to check the order and pay
	AlertProblem  string         `json:"alert_problem,omitempty"` // why the desktop app cannot send notifications
	SavedAddress  *SavedAddress  `json:"saved_address"`
	OrderNote     string         `json:"order_note,omitempty"` // what the user wants written on their orders
}

var stageLabels = []string{
	"已下单",
	"商家接单",
	"骑手接单",
	"已取餐",
	"配送中",
	"已送达",
}

type statusRule struct {
	key    string
	label  string
	stage  int
	needle []string
}

// The order matters: "骑手已接单" must reach the rider rule before the more
// general merchant "已接单" rule. Completed is checked first because official
// titles include phrases such as "已送到指定位置".
var statusRules = []statusRule{
	{"delivered", "已送达", 5, []string{"已送达", "已送到指定位置", "已送至指定", "已送到", "订单已完成", "已完成订单", "交易已完成", "交易完成", "已完成配送", "配送完成", "订单完成", "已签收"}},
	{"cancelled", "已取消", -1, []string{"已取消", "订单已取消", "交易关闭", "订单已关闭", "支付超时", "商家拒单", "订单失败", "已失效"}},
	{"refunded", "已退款", -1, []string{"已退款", "退款成功", "已原路退回"}},
	{"pending_payment", "待支付", 0, []string{"待支付", "等待支付", "待付款", "等待付款", "未支付"}},
	// Arriving at the merchant must not be taken for arriving at the user.
	{"rider_assigned", "骑手已接单", 2, []string{"骑手已到达商家", "骑手已经到达商家", "骑手已到商家", "骑手到达商家", "骑手已抵达商家"}},
	{"arriving", "即将送达", 4, []string{"即将送达", "马上送达", "即将到达", "即将送到", "已到达附近", "骑手已到达", "已经到达", "正在为您送达"}},
	{"delivering", "配送中", 4, []string{"配送中", "派送中", "正在配送", "正在派送", "正在送往", "正在送货", "正在送餐", "送货中", "送餐中", "按序送货", "按序送餐", "按序配送", "顺路送货", "顺路送餐", "顺路配送", "加速送货", "加速送餐", "加速配送", "加急送货", "加急配送", "正在为您送", "正在为您配送", "正在为您派送", "正在赶往您", "正在前往您", "正在向您赶来", "正在送达", "配送途中", "送餐途中"}},
	{"picked_up", "骑手已取餐", 3, []string{"已完成取餐", "完成取餐", "已取餐", "已取货", "取餐完成", "已从商家取餐", "已取到餐", "已取到货", "已拿到餐", "已从商家出发"}},
	{"picking_up", "骑手取餐中", 2, []string{"正在取货", "正在取餐", "正在店内取", "取货中", "取餐中"}},
	{"rider_assigned", "骑手已接单", 2, []string{"骑手已接单", "骑手接单成功", "骑手正在前往商家", "骑手正前往商家", "骑手正在赶往商家", "骑手正在赶来", "已分配骑手", "骑手待取餐", "骑手等待取餐", "骑手已到店", "骑手到店"}},
	{"preparing", "商家备餐中", 1, []string{"备餐中", "正在备餐", "商家制作中", "制作中", "正在制作", "商家已出餐", "待骑手取餐", "等待骑手取餐", "等待骑手接单", "商家准备中"}},
	{"merchant_accepted", "商家已接单", 1, []string{"商家已接单", "商家确认接单", "商家已确认", "已接单"}},
	{"submitted", "已下单", 0, []string{"订单已提交", "已下单", "等待商家接单", "待商家接单", "待接单", "等待商家确认", "订单确认中"}},
}

// statusWording evens out how the site varies the same status: "骑士正赶往商家"
// and "骑手正在赶往商家", "第三方骑士" for couriers of other platforms, 你 and 您.
var statusWording = strings.NewReplacer("骑士", "骑手", "正在", "正", "你", "您")

var (
	// "已为您在20分钟内送达", but not "已为您加速，预计20分钟内送达".
	deliveredRE           = regexp.MustCompile(`已(?:为您|帮您)?(?:在|于|仅用|用时|提前|准时|按时|超时|成功|\d{1,2}[:：]\d{2}|\d+(?:分钟|小时|分|秒)|内)*送达`)
	deliveringModifierRE  = regexp.MustCompile(`骑手.{0,8}(?:送货|送餐|配送|派送|送往)`)
	riderToShopModifierRE = regexp.MustCompile(`骑手.{0,8}(?:前往|赶往|赶赴|奔赴)商家`)
	pickingUpModifierRE   = regexp.MustCompile(`骑手.{0,8}(?:取餐|取货)`)
	phoneRE               = regexp.MustCompile(`1[3-9]\d{9}`)
	orderDigitsRE = regexp.MustCompile(`\d[\d ]{5,}\d`)
	inlineOrderRE = regexp.MustCompile(`订单(?:号|编号)[：:\s]*([0-9][0-9 ]{5,}[0-9])`)
	etaLineRE     = regexp.MustCompile(`预计.{0,16}(送达|到达|分钟)|预计\s*\d{1,2}:\d{2}|约\s*\d+\s*分钟|还需\s*\d+\s*分钟|还有\s*\d+\s*分钟|最早.{0,10}送达|\d{1,2}:\d{2}\s*前送达|预计送达时间`)
	distanceRE    = regexp.MustCompile(`(?i)距(?:离)?(?:你|您|商家|收货地址|目标)?\s*[：:]?\s*\d+(?:\.\d+)?\s*(?:km|公里|千米|米|m)`)
	// "商家距您 480m" is about the restaurant, not about the rider.
	merchantToUserRE = regexp.MustCompile(`(?:商家|店铺|门店|餐厅|商户|本店)(?:离|地址|位置)?\s*距(?:离)?(?:你|您)`)
	// Sentences about what happens once an order is over are not its status.
	conditionalRE  = regexp.MustCompile(`(?:完成|送达|送到|签收|取消|关闭|退款)(?:之后|以后|后[^门]|后$|时[^间]|时$)|将.{0,4}(?:取消|关闭|完成)|^(?:如[^约期]|若|一旦)`)
	toUserRE       = regexp.MustCompile(`(?i)距(?:离)?(?:你|您|收货地址|目标)\s*[：:]?\s*(\d+(?:\.\d+)?)\s*(km|公里|千米|米|m)`)
	splitLabelRE   = regexp.MustCompile(`^(?:预计|距(?:离)?(?:你|您))$`)
	riderInlineRE  = regexp.MustCompile(`^(?:配送)?(?:骑手|骑士)[：:\s]+([^\s，,。]{1,18})$`)
	highlightRE      = regexp.MustCompile(`已送达|已送到|送到指定|配送中|即将送达|骑手|骑士|商家已|备餐|已取餐|已接单|正在.{0,8}(配送|赶来|前往|制作|备餐)|预计.{0,18}(送达|分钟)|还需|还有.{0,6}分钟|等待商家|待支付|已取消|已退款|订单已完成|超时`)
	highlightNoiseRE = regexp.MustCompile(`^(?:联系|电话|打赏|配送|本单|送餐)?(?:骑手|骑士)(?:信息)?$|是否穿戴`)
	etaRelevantRE    = regexp.MustCompile(`预计|送达|到达|分钟`)
	etaLineExclude = regexp.MustCompile(`超时|超\s*\d+\s*分钟赔|准时达|保单|理赔|退款|红包|优惠|实付|总价|配送费`)
)

func normalizeLines(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\u200b", "")
	raw = strings.ReplaceAll(raw, "\ufeff", "")
	raw = strings.ReplaceAll(raw, "\u00a0", " ")
	parts := strings.Split(raw, "\n")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		line := strings.Join(strings.Fields(strings.TrimSpace(part)), " ")
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// joinSplitLabels puts a label and its value back together when the page draws
// them as separate elements, e.g. "预计" and "19:25-19:40".
func joinSplitLabels(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if last := len(out) - 1; last >= 0 && splitLabelRE.MatchString(out[last]) && line[0] >= '0' && line[0] <= '9' {
			out[last] += " " + line
			continue
		}
		out = append(out, line)
	}
	return out
}

func classifyStatus(candidate string) (statusRule, bool) {
	candidate = strings.Join(strings.Fields(strings.TrimSpace(candidate)), "")
	if candidate == "" || utf8.RuneCountInString(candidate) > 80 {
		return statusRule{}, false
	}
	candidate = statusWording.Replace(candidate)
	if candidate == "已完成" || deliveredRE.MatchString(candidate) {
		return statusRules[0], true
	}
	for _, rule := range statusRules {
		for _, needle := range rule.needle {
			if strings.Contains(candidate, statusWording.Replace(needle)) {
				return rule, true
			}
		}
	}
	switch {
	case deliveringModifierRE.MatchString(candidate) && !strings.Contains(candidate, "商家") && !strings.Contains(candidate, "取餐") && !strings.Contains(candidate, "取货"):
		return onTheWay, true
	case riderToShopModifierRE.MatchString(candidate):
		return statusRule{key: "rider_assigned", label: "骑手已接单", stage: 2}, true
	case pickingUpModifierRE.MatchString(candidate) && !strings.Contains(candidate, "待骑手") && !strings.Contains(candidate, "等待骑手"):
		return statusRule{key: "picking_up", label: "骑手取餐中", stage: 2}, true
	}
	return statusRule{}, false
}

var onTheWay = statusRule{key: "delivering", label: "配送中", stage: 4}

// over is true for a status that ends the order.
func (r statusRule) over() bool { return r.stage < 0 || r.stage >= len(stageLabels)-1 }

// reviewable is true when the page of an order asks for a review and no longer
// offers to hurry or cancel the order.
func reviewable(lines []string) bool {
	return slices.Contains(lines, "去评价") && !slices.Contains(lines, "催单") && !slices.Contains(lines, "取消订单")
}

// statusHeading cleans up the dedicated status heading; "" when there is none.
func statusHeading(titleHint string) string {
	hint := strings.Join(strings.Fields(titleHint), " ")
	if hint == "标题" || utf8.RuneCountInString(hint) > 76 {
		return ""
	}
	return hint
}

// extractStatus prefers the dedicated status heading on a detail page and
// falls back to the first short rendered line carrying a known status. Other
// lines never end an order against a heading that says something else: they are
// often about later, like "订单完成后可申请发票".
func extractStatus(lines []string, titleHint string) (raw string, rule statusRule, ok bool) {
	hint := statusHeading(titleHint)
	if rule, found := classifyStatus(hint); found {
		return hint, rule, true
	}
	for _, line := range lines {
		if utf8.RuneCountInString(line) > 76 || containsPhone(line) {
			continue
		}
		rule, found := classifyStatus(line)
		if !found || rule.over() && (hint != "" || conditionalRE.MatchString(strings.ReplaceAll(line, " ", ""))) {
			continue
		}
		// Show the official wording even though it is not known.
		if hint != "" && !etaLineRE.MatchString(hint) && !containsPhone(hint) {
			line = hint
		}
		return line, rule, true
	}
	return "", statusRule{}, false
}

func extractRider(lines []string) string {
	labels := map[string]bool{
		"配送骑士": true, "配送骑手": true, "骑手": true, "骑士": true, "本单骑手": true, "送餐骑手": true, "骑手信息": true,
	}
	for i, line := range lines {
		clean := strings.TrimSpace(line)
		if labels[clean] {
			for j := i + 1; j < len(lines) && j <= i+3; j++ {
				candidate := strings.TrimSpace(lines[j])
				if strings.HasSuffix(candidate, "自配送") {
					return "" // names the delivery method, not a person
				}
				n := utf8.RuneCountInString(candidate)
				if n < 1 || n > 24 || containsPhone(candidate) || strings.ContainsAny(candidate, "：:") {
					continue
				}
				if _, isLabel := labels[candidate]; isLabel {
					continue
				}
				if _, isStatus := classifyStatus(candidate); isStatus {
					// A rider's name normally does not contain a status verb. "王师傅" is fine.
					if !strings.Contains(candidate, "师傅") && !strings.Contains(candidate, "骑士") && !strings.Contains(candidate, "骑手") {
						continue
					}
				}
				return candidate
			}
		}
		if match := riderInlineRE.FindStringSubmatch(clean); len(match) == 2 && !containsPhone(match[1]) {
			return strings.TrimSpace(match[1])
		}
	}
	return ""
}

func extractETA(lines []string, rawStatus string) string {
	candidates := append([]string{rawStatus}, lines...)
	for _, line := range candidates {
		if line == "" || utf8.RuneCountInString(line) > 46 || containsPhone(line) {
			continue
		}
		if etaLineExclude.MatchString(line) || !etaRelevantRE.MatchString(line) {
			continue
		}
		if etaLineRE.MatchString(line) {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

// extractDistance returns the rider's distance to the user, or else the first
// other distance on the page, such as the one to the merchant, without metres.
func extractDistance(lines []string) (text string, metres int) {
	for _, line := range lines {
		if utf8.RuneCountInString(line) > 60 || containsPhone(line) || merchantToUserRE.MatchString(line) {
			continue
		}
		if match := toUserRE.FindStringSubmatch(line); match != nil {
			value, _ := strconv.ParseFloat(match[1], 64)
			unit := strings.ToLower(match[2])
			if unit != "米" && unit != "m" {
				value *= 1000
			}
			return strings.TrimSpace(match[0]), max(1, int(math.Round(value)))
		}
		if text == "" {
			text = strings.TrimSpace(distanceRE.FindString(line))
		}
	}
	return text, 0
}

// withoutDistance drops the constantly changing distance from a line.
func withoutDistance(line string) string {
	return strings.TrimSpace(distanceRE.ReplaceAllString(line, ""))
}

func extractOrderRef(lines []string) string {
	lastFour := func(value string) string {
		digits := strings.ReplaceAll(value, " ", "")
		digits = strings.TrimFunc(digits, func(r rune) bool { return r < '0' || r > '9' })
		if len(digits) < 6 {
			return ""
		}
		if len(digits) > 4 {
			digits = digits[len(digits)-4:]
		}
		return "尾号 " + digits
	}
	for _, line := range lines {
		if match := inlineOrderRE.FindStringSubmatch(line); len(match) == 2 {
			if ref := lastFour(match[1]); ref != "" {
				return ref
			}
		}
	}
	for i, line := range lines {
		clean := strings.TrimSpace(strings.TrimRight(line, "|复制"))
		if clean == "订单号" || clean == "订单编号" {
			for j := i + 1; j < len(lines) && j <= i+2; j++ {
				if ref := lastFour(orderDigitsRE.FindString(lines[j])); ref != "" {
					return ref
				}
			}
		}
	}
	return ""
}

func extractHighlights(lines []string, rawStatus string) []string {
	out := make([]string, 0, 8)
	seen := map[string]bool{}
	add := func(line string) {
		line = strings.TrimSpace(line)
		if line == "" || seen[line] || len(out) >= 8 {
			return
		}
		if utf8.RuneCountInString(line) < 3 || utf8.RuneCountInString(line) > 48 {
			return
		}
		if containsPhone(line) || strings.Contains(line, "¥") || strings.Contains(line, "￥") || highlightNoiseRE.MatchString(line) {
			return
		}
		seen[line] = true
		out = append(out, line)
	}
	add(rawStatus)
	for _, line := range lines {
		if line = withoutDistance(line); highlightRE.MatchString(line) {
			add(line)
		}
	}
	return out
}

// ParseOrderProgress turns rendered order text into a conservative progress
// model. Unknown wording is preserved rather than guessed.
func ParseOrderProgress(raw, titleHint string) *OrderProgress {
	lines := joinSplitLabels(normalizeLines(raw))
	rawStatus, rule, ok := extractStatus(lines, titleHint)
	distance, metres := extractDistance(lines)
	// When the heading uses words that are not known, the rest of the page can
	// still tell. The map measures to the merchant until the food is picked up
	// and to the user after that, and reviews open once the order has arrived.
	if heading := statusHeading(titleHint); heading != "" {
		if _, known := classifyStatus(heading); !known {
			switch {
			case metres > 0 && rule.stage < 3:
				rawStatus, rule, ok = heading, onTheWay, true
			case metres == 0 && reviewable(lines):
				rawStatus, rule, ok = heading, statusRules[0], true
			}
		}
	}
	if !ok {
		return nil
	}
	progress := &OrderProgress{
		StatusKey:   rule.key,
		StatusLabel: rule.label,
		RawStatus:   rawStatus,
		Stage:       rule.stage,
		StageLabel:  stageLabel(rule.stage),
		Rider:       extractRider(lines),
		ETA:         extractETA(lines, rawStatus),
		Distance:    distance,
		DistanceM:   metres,
		OrderRef:    extractOrderRef(lines),
		Highlights:  extractHighlights(lines, rawStatus),
	}
	if progress.Highlights == nil {
		progress.Highlights = []string{}
	}
	return progress
}

// finished is true once nothing more will happen to the order.
func (o *OrderProgress) finished() bool {
	return statusRule{stage: o.Stage}.over()
}

func stageLabel(stage int) string {
	if stage < 0 || stage >= len(stageLabels) {
		return "状态待确认"
	}
	return stageLabels[stage]
}

func isAuthHost(host string) bool {
	for _, prefix := range []string{"login.", "passport.", "auth.", "oauth.", "account.", "baxia."} {
		if strings.HasPrefix(host, prefix) {
			return true
		}
	}
	return false
}

func isPaymentHost(host string) bool {
	if host == "alipay.com" || strings.HasSuffix(host, ".alipay.com") ||
		host == "alipay.net" || strings.HasSuffix(host, ".alipay.net") ||
		host == "tenpay.com" || strings.HasSuffix(host, ".tenpay.com") ||
		host == "pay.weixin.qq.com" {
		return true
	}
	for _, prefix := range []string{"cashier.", "pay."} {
		if strings.HasPrefix(host, prefix) {
			return true
		}
	}
	return false
}

// ClassifyPage labels the kinds of pages the browser helper understands.
func ClassifyPage(rawURL string) (kind, label string) {
	lower := strings.ToLower(rawURL)
	path := lower
	if idx := strings.IndexAny(lower, "?#"); idx >= 0 {
		path = lower[:idx]
	}
	host := ""
	if parsed, err := url.Parse(lower); err == nil {
		host = strings.ToLower(parsed.Hostname())
	}
	switch {
	case isPaymentHost(host) || strings.Contains(path, "/cashier") || strings.Contains(path, "/payment") || strings.Contains(path, "/pay/"):
		return "payment", "支付页"
	case isAuthHost(host) || strings.Contains(path, "/login") || strings.Contains(path, "/signin") || strings.Contains(path, "/oauth") || strings.Contains(path, "/passport") || strings.Contains(path, "/captcha") || strings.Contains(path, "/punish") || strings.Contains(path, "/sms-verify") || strings.Contains(path, "/minilogin"):
		return "login", "登录页"
	case strings.Contains(path, "pages-poi/address") || strings.Contains(path, "address-list"):
		return "addresses", "收货地址"
	case strings.Contains(path, "order-detail") || strings.Contains(path, "order_detail"):
		return "order_detail", "订单详情"
	case strings.Contains(path, "order-list") || strings.Contains(path, "order_list"):
		return "orders", "订单列表"
	case strings.Contains(path, "checkout") || strings.Contains(path, "order-confirm") || strings.Contains(path, "order_confirm") || strings.Contains(path, "confirm-order") || strings.Contains(path, "confirm_order") || strings.Contains(path, "create-order") || strings.Contains(path, "order-create") || strings.Contains(path, "submit-order") || strings.Contains(path, "order-submit") || strings.Contains(path, "settle"):
		return "checkout", "确认订单"
	case strings.Contains(path, "minisearch") || strings.Contains(path, "search"):
		return "search", "搜索"
	case strings.Contains(path, "takeout-index") || strings.Contains(path, "/ushop") || strings.Contains(path, "restaurant") || strings.Contains(path, "/shop"):
		return "restaurant", "餐厅菜单"
	case strings.Contains(path, "/cart"):
		return "cart", "购物车"
	case strings.Contains(path, "/minisite/pages/index") || path == "https://h5.ele.me/" || path == "https://h5.ele.me":
		return "home", "首页"
	default:
		return "other", "其他页面"
	}
}

func isASCIIDigit(b byte) bool { return b >= '0' && b <= '9' }

// findPhoneSpans finds standalone 11-digit mainland mobile numbers while
// ignoring 11-digit substrings embedded inside longer IDs such as 19-digit
// order numbers.
func findPhoneSpans(value string) [][]int {
	raw := phoneRE.FindAllStringIndex(value, -1)
	if len(raw) == 0 {
		return nil
	}
	out := make([][]int, 0, len(raw))
	for _, span := range raw {
		if span[0] > 0 && isASCIIDigit(value[span[0]-1]) {
			continue
		}
		if span[1] < len(value) && isASCIIDigit(value[span[1]]) {
			continue
		}
		out = append(out, span)
	}
	return out
}

func containsPhone(value string) bool {
	return len(findPhoneSpans(value)) > 0
}

func maskPhones(value string) string {
	spans := findPhoneSpans(value)
	if len(spans) == 0 {
		return value
	}
	var b strings.Builder
	last := 0
	for _, span := range spans {
		b.WriteString(value[last:span[0]])
		b.WriteString("[手机号已隐藏]")
		last = span[1]
	}
	b.WriteString(value[last:])
	return b.String()
}

func truncateRunes(value string, max int) string {
	if max <= 0 || utf8.RuneCountInString(value) <= max {
		return value
	}
	runes := []rune(value)
	return string(runes[:max]) + "…"
}

func trackerFingerprint(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
	return hex.EncodeToString(sum[:8])
}

func nowRFC3339() string {
	return time.Now().Format(time.RFC3339)
}
