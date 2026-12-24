package main

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/chromedp/chromedp"
)

// The rules in this file decide what the agent may click or fill in. They fail
// closed: when a control cannot be shown to be harmless, the human does it.

// targetInfo describes a control and, just as important, what a real mouse
// click at its centre would land on.
type targetInfo struct {
	Found    bool    `json:"found"`
	URL      string  `json:"url"`
	Tag      string  `json:"tag"`
	Class    string  `json:"class"`
	Role     string  `json:"role"`
	Label    string  `json:"label"`
	Aria     string  `json:"aria"`
	Title    string  `json:"title"`
	Type     string  `json:"type"`
	Disabled bool    `json:"disabled"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	Width    float64 `json:"width"`
	Height   float64 `json:"height"`

	// Hit is "self" when the click lands on the control or its content, "near"
	// when it lands on something else inside the same small block, "covered"
	// when an unrelated element is in the way, and "none" when it is off-screen.
	Hit      string `json:"hit"`
	HitLabel string `json:"hitLabel"`
	HitClass string `json:"hitClass"`
	// Around holds the text of the small blocks that enclose the click point.
	// A click bubbles up to them, so a harmless label inside a submit bar still
	// submits.
	Around []string `json:"around"`
	// Dialog holds the text of the dialog or panel the control belongs to, which
	// is where a bare "确定" says what it agrees to.
	Dialog string `json:"dialog"`
	// Form holds the text of the smallest block that has the control and a text
	// box in it.
	Form string `json:"form"`
	// Control is true for elements that are buttons or links in their own right.
	Control bool `json:"control"`
	// SubmitVisible is true when a submit-order or pay button is on the page.
	SubmitVisible bool `json:"submitVisible"`

	FieldText  string `json:"fieldText"`
	FieldAttrs string `json:"fieldAttrs"`
}

const submitLabelPattern = `(提交订单|提交并支付|确认提交|确认下单|立即下单|一键下单|极速下单|确认支付|确认付款|立即支付|立即付款|去支付|去付款|继续支付|继续付款|极速支付|免密支付|微信支付|支付宝支付|同意.{0,8}(支付|付款)|^(提交|支付|付款)$)`

const riskyActions = `(取消.{0,6}订单|退款|退单|售后|清空|删除|开通|续费|扣款|代扣|打赏|退出登录|注销|解绑|支付|付款|下单|购买)`

var (
	refRE = regexpCompile(`^e[1-9][0-9]{0,3}$`)

	// financeGuardRE lists actions that are always left to the human.
	financeGuardRE = regexpCompile(`提交订单|提交并支付|确认提交|(立即|确认|一键|极速|马上)下单|(立即|确认|去|继续|重新|极速|快捷|免密|微信|支付宝|完成)(支付|付款)|(支付|付款)[¥￥]?\d|[¥￥]\d+(\.\d+)?(元)?(支付|付款)|确认收货|确认送达|确认收到|立即购买|开通.{0,8}(免密|快捷支付|自动扣款|会员|吃货卡|超级吃货卡|月卡|季卡|年卡|连续包月)|续费|购买会员|同意.{0,16}(扣款|支付|付款|登录)|打赏|取消订单|申请退款|申请售后|删除订单|清空购物车|退出登录|注销账号|(立即|一键|短信|手机|确认|授权)登录|授权并登录|发送验证码|获取验证码|联系骑手|联系商家|联系骑士|呼叫骑手|电话(骑手|骑士|商家)|拨打|删除(?:收货)?地址|编辑地址|修改地址|新增(?:收货)?地址|保存并使用|保存地址|提交评价|发布评价|匿名评价|提交投诉|我要投诉|举报商家`)
	// bareSubmitRE matches labels that mean "submit", or answer a question about
	// the order, only when they stand alone.
	bareSubmitRE = regexpCompile(`^(提交|确认订单|支付|付款|催单|已收到|未收到|登录)$`)
	// bareAddressMutationRE blocks edit/delete/add controls on the official
	// address list page.
	bareAddressMutationRE = regexpCompile(`^(删除|编辑|修改|新增)$`)
	// spendLabelRE matches short labels that buy or sign up for something, or ask
	// for the money back. Longer ones are mostly banners and restaurant cards.
	spendLabelRE = regexpCompile(`(立即|确认|确定|马上|一键|极速|同意并|并)(开通|购买|续费|买单|结账|结帐|退款)|(去|我要)(买单|结账|结帐)|(我要|仅|极速)退款|^(买单|结账|结帐|开通|续费)$|确认收餐|确认取餐`)

	// Tracking an order only needs to look at it. On order pages a short label
	// that changes the order, or answers a question about it, is left to the
	// human; the names of tabs and states are not such labels.
	orderChangeRE = regexpCompile(`取消|退款|退单|退货|售后|撤销|不要了|确认收|删除`)
	refundTabRE   = regexpCompile(`^(退款|售后|退款[/·]?售后)$`)
	harmlessOrder = strings.NewReplacer("已取消", "", "已退款", "", "退款/售后", "", "退款·售后", "", "退款售后", "")
	// confirmRE matches buttons that only say yes, and riskyQuestionRE what they
	// must not say yes to on any page.
	confirmRE       = regexpCompile(`^(确定|确认|是|是的|好|好的|同意|继续|仍要继续|确定继续|确认继续|ok|yes)(了|吧)?$`)
	riskyQuestionRE = regexpCompile(`(是否|确认|确定|同意|要不要|想要|将|继续).{0,8}` + riskyActions + `|` + riskyActions + `.{0,12}(吗|[?？])|确认收货|自动扣款|免密(支付)?(协议|服务)`)

	// payWordRE applies to short labels, after removing the harmless phrases.
	payWordRE       = regexpCompile(`支付|付款`)
	harmlessPayText = strings.NewReplacer("待支付", "", "待付款", "", "等待支付", "", "等待付款", "", "未支付", "", "支付宝红包", "", "微信红包", "", "支持支付宝", "", "支持微信", "", "在线支付", "")

	// submitNearbyRE is used on enclosing blocks, where a mention of a payment
	// method is normal but a submit or pay button is not.
	submitNearbyRE = regexpCompile(`提交订单|提交并支付|确认提交|(立即|确认|一键|极速|马上)下单|(立即|确认|去|继续|重新|极速|免密|完成)(支付|付款)|(支付|付款)[¥￥]\d|[¥￥]\d+(\.\d+)?(元)?(支付|付款)|开通.{0,8}(免密|快捷支付|自动扣款|会员|吃货卡)|同意.{0,16}(扣款|支付|付款)|(去|确认|立即|马上)(买单|结账|结帐)`)
	// submitClassRE recognises unlabelled icon buttons by their class name.
	submitClassRE = regexpCompile(`submit|(^|[^a-z])pay|pay(btn|button|ment)|(btn|button)pay|cashier|place-?_?order`)

	// On a page that can place an order only these controls may be clicked.
	safeCheckoutRE     = regexpCompile(`备注|口味|忌口|餐具|红包|优惠|代金券|抵用券|送达时间|配送时间|预约|尽快送达|立即送出|地址|发票|号码保护|无接触|放门口|展开|收起|查看更多|选规格|加入购物车|去结算|去凑单|购物车|搜索|^(返回|关闭|取消|完成|\+|-|不需要|需要|今天|明天)$|^\d{1,2}[:：]\d{2}`)
	safeCheckoutIconRE = regexpCompile(`plus|(^|[^a-z])add|minus|reduce|stepper|increase|decrease|close|back|search`)
	unsafeCheckoutRE   = regexpCompile(`开通|会员|续费|购买|免密|代扣|扣款|分期|花呗|白条|同意|协议|支付|付款|提交|下单|买单|结账|结帐|删除|新增|编辑|登录`)

	// A note for the shop is confirmed in a small form of its own.
	noteFormRE    = regexpCompile(`备注|口味|忌口|偏好`)
	noteConfirmRE = regexpCompile(`^(确定|确认|保存|提交备注|保存备注|确认备注)$`)

	sensitiveFieldRE = regexpCompile(`密码|验证码|校验码|动态码|短信码|银行卡|信用卡|储蓄卡|卡号|cvv|cvc|身份证|证件号|支付信息|安全码|有效期|手机号|手机号码|联系电话|登录账号`)
	sensitiveAttrRE  = regexpCompile(`passw(or)?d|passcode|\bpwd\b|paypwd|captcha|(sms|verify|verification|check|auth)[-_]?code|\botp\b|one-time-code|cc-(number|csc|exp|name)|(card|bank)[-_]?(no|num|number)|id[-_]?card|cvv|cvc|tel-national|\b(mobile|phone|username)\b`)
)

func regexpCompile(s string) *regexp.Regexp { return regexp.MustCompile(`(?i)` + s) }

// isOfficialInteractiveHost keeps automated actions on the known Ele.me web
// origins. A suffix check would also trust arbitrary subdomains, including a
// compromised or phishing host below ele.me.
func isOfficialInteractiveHost(host string) bool {
	switch strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), ".")) {
	case "h5.ele.me", "ele.me", "www.ele.me", "m.ele.me":
		return true
	default:
		return false
	}
}

// isOfficialPageHost also accepts the origins the site itself moves on to: its
// own payment page and the orders of supermarkets. They are read and followed
// like the others, but automated clicks and typing stay off them.
func isOfficialPageHost(host string) bool {
	switch strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), ".")) {
	case "tb.ele.me", "r.ele.me":
		return true
	default:
		return isOfficialInteractiveHost(host)
	}
}

// compactText removes all spacing. Labels are often split over several elements
// ("提交" + "订单"), which would otherwise hide them from the rules above.
func compactText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || (r >= '\u200b' && r <= '\u200d') || r == '\ufeff' {
			return -1
		}
		return r
	}, s)
}

func isGuardedLabel(label string) bool {
	compact := compactText(label)
	if compact == "" {
		return false
	}
	if financeGuardRE.MatchString(compact) || bareSubmitRE.MatchString(compact) {
		return true
	}
	length := utf8.RuneCountInString(compact)
	return length <= 14 && spendLabelRE.MatchString(compact) ||
		length <= 36 && payWordRE.MatchString(harmlessPayText.Replace(compact))
}

// isOrderChange reports whether a control on an order page would change the
// order, or might confirm such a change.
func isOrderChange(label string) bool {
	compact := compactText(label)
	return confirmRE.MatchString(compact) ||
		utf8.RuneCountInString(compact) <= 12 && orderChangeRE.MatchString(harmlessOrder.Replace(compact))
}

// confirmsRisk reports whether a control says yes to spending money or to
// undoing something, judging by the dialog around it.
func confirmsRisk(label, dialog string) bool {
	return confirmRE.MatchString(compactText(label)) && riskyQuestionRE.MatchString(harmlessPayText.Replace(compactText(dialog)))
}

// checkInteractiveURL restricts automated clicks and typing to non-auth,
// non-payment Ele.me pages (or the manager's configured test origin).
func (b *BrowserManager) checkInteractiveURL(rawURL string) error {
	kind, _ := ClassifyPage(rawURL)
	switch kind {
	case "login":
		return &ActionError{Code: "login_required", Message: "当前在登录或认证页。请让用户在可见浏览器中手动登录；程序不自动操作登录表单。"}
	case "payment":
		return &ActionError{Code: "human_confirmation_required", Message: "当前在支付或收银台页面。出于资金安全，程序不会代为点击或输入，请用户在可见浏览器中亲自完成。"}
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return &ActionError{Code: "human_confirmation_required", Message: "当前页面地址无法识别，请用户在可见浏览器中亲自操作。"}
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	allowedEleme := scheme == "https" && isOfficialInteractiveHost(host) && !isAuthHost(host) && !isPaymentHost(host)
	allowedHome := false
	if home, err := url.Parse(b.homeURL); err == nil {
		allowedHome = strings.EqualFold(parsed.Scheme, home.Scheme) && strings.EqualFold(parsed.Host, home.Host)
	}
	if !allowedEleme && !allowedHome && scheme == "https" && isOfficialPageHost(host) {
		return &ActionError{Code: "human_confirmation_required", Message: "这是饿了么的超市便利或付款相关页面，程序只读取内容，不会代为点击或输入，请用户在可见浏览器中亲自操作。"}
	}
	if !allowedEleme && !allowedHome {
		return &ActionError{Code: "human_confirmation_required", Message: "当前页面已离开饿了么官方域名，出于安全考虑程序不会代为点击或输入，请用户在可见浏览器中亲自核对并操作。"}
	}
	return nil
}

// guardClick refuses clicks that could spend money, or whose effect cannot be
// predicted because something else is in the way.
func guardClick(pageKind string, info *targetInfo) error {
	refuse := &ActionError{Code: "human_confirmation_required", Message: "为了资金安全，程序不会代点提交订单、支付、取消/退款、打赏或联系等敏感按钮，也不会代为确认这类弹窗。请用户亲自核对订单并在可见浏览器中完成这一步。"}
	if pageKind == "payment" {
		return refuse
	}

	orderPage := pageKind == "orders" || pageKind == "order_detail"
	label := strings.Join([]string{info.Label, info.Aria, info.Title}, " ")
	// The order list has a tab for refunds, which only filters the list.
	refundTab := pageKind == "orders" && info.Role == "tab" && info.Hit == "self"
	for _, text := range []string{info.Label, info.Aria, info.Title, info.HitLabel} {
		refundTab = refundTab && (compactText(text) == "" || refundTabRE.MatchString(compactText(text)))
	}
	for _, text := range []string{info.Label, info.Aria, info.Title, label, info.HitLabel} {
		if isGuardedLabel(text) {
			return refuse
		}
		if orderPage && !refundTab && isOrderChange(text) || confirmsRisk(text, info.Dialog) {
			return refuse
		}
		if pageKind == "addresses" && bareAddressMutationRE.MatchString(compactText(text)) {
			return refuse
		}
	}
	unlabelled := compactText(label) == ""
	if unlabelled && submitClassRE.MatchString(info.Class+" "+info.HitClass) {
		return refuse
	}
	switch info.Hit {
	case "none":
		return &ActionError{Code: "not_visible", Message: "控件当前不在可点击的位置，请滚动页面或重新观察。"}
	case "covered":
		return &ActionError{Code: "obscured", Message: "控件被页面上的其他内容（弹窗、浮层或底部栏）挡住了，点下去会点到别的东西。请先处理遮挡内容，再重新观察。"}
	}

	// Order pages show "去支付" next to unrelated orders; the block check below
	// covers them without restricting the whole page.
	restricted := pageKind == "checkout" || (info.SubmitVisible && !orderPage)
	if restricted || !info.Control {
		for _, text := range info.Around {
			if submitNearbyRE.MatchString(compactText(text)) {
				return refuse
			}
		}
	}
	if !restricted {
		return nil
	}
	compact := compactText(label)
	if noteConfirmRE.MatchString(compact) && isNoteForm(info.Form) {
		return nil
	}
	safe := utf8.RuneCountInString(compact) <= 60 && safeCheckoutRE.MatchString(compact) && !unsafeCheckoutRE.MatchString(compact)
	if unlabelled {
		safe = safeCheckoutIconRE.MatchString(info.Class)
	}
	if !safe {
		return &ActionError{Code: "human_confirmation_required", Message: "当前页面可以直接提交订单或付款，程序只允许点击备注、餐具、优惠、地址、送达时间、返回等明确安全的控件。这一步请用户在可见浏览器中亲自操作。"}
	}
	return nil
}

// isNoteForm reports whether a form is only about a note for the shop. Any
// mention of ordering or paying makes it something else.
func isNoteForm(form string) bool {
	compact := compactText(form)
	return compact != "" && utf8.RuneCountInString(compact) <= 400 && noteFormRE.MatchString(compact) &&
		!unsafeCheckoutRE.MatchString(strings.ReplaceAll(compact, "提交备注", "")) && !riskyQuestionRE.MatchString(compact)
}

// isSensitiveField reports whether a text box asks for credentials or payment
// data, judging by everything that tells a person what to type into it.
func isSensitiveField(info *targetInfo) bool {
	if info.Type == "password" {
		return true
	}
	text := strings.Join([]string{info.Label, info.Aria, info.Title, info.Class, info.FieldText}, " ")
	return sensitiveFieldRE.MatchString(compactText(text)) || sensitiveAttrRE.MatchString(info.FieldAttrs)
}

const targetInfoJS = `
  var el=elemeFindRef(document,REF);
  if(!el) return JSON.stringify({found:false});
  try{ el.scrollIntoView({block:'center',inline:'center'}); }catch(e){}
  var r=el.getBoundingClientRect(), cs=elemeStyle(el);
  var x=r.left+r.width/2, y=r.top+r.height/2;
  function words(node){
    if(!node) return '';
    var t=elemeClean(elemeTextOf(node));
    if(node.tagName==='INPUT' && /^(submit|button|image|reset)$/i.test(node.type||'')) t=elemeClean(node.value||'')+' '+elemeAttr(node,'alt');
    else if(!t) t=elemeAttr(node,'alt');
    return t.trim();
  }
  function small(node, maxHeight){
    if(!node || node===document.body || node===document.documentElement) return false;
    var b=node.getBoundingClientRect();
    return b.height>0 && b.height<=maxHeight;
  }

  var hit=document.elementFromPoint(x,y);
  while(hit && hit.shadowRoot){ var deeper=hit.shadowRoot.elementFromPoint(x,y); if(!deeper || deeper===hit) break; hit=deeper; }
  var where='none';
  if(hit){
    where='covered';
    if(elemeInside(el,hit)) where='self';
    else for(var c=elemeParent(el);c;c=elemeParent(c)){ if(elemeInside(c,hit)){ if(small(c,160) || hit===c) where='near'; break; } }
  }
  var around=[];
  [el,hit].forEach(function(start){
    for(var a=start;a;a=elemeParent(a)){
      if(!small(a,innerHeight*0.45)) continue;
      var t=elemeSquash(elemeTextOf(a));
      if(t && t.length<=160 && around.indexOf(t)<0) around.push(t);
    }
  });

  var dialog='';
  for(var p=elemeParent(el);p && p!==document.body && p!==document.documentElement;p=elemeParent(p)){
    if(p.getBoundingClientRect && p.getBoundingClientRect().height>innerHeight+1) break;
    var said=elemeSquash(elemeTextOf(p));
    if(said.length>600){ if(dialog.length<60) dialog=said.slice(0,600); break; }
    if(said.length>dialog.length) dialog=said;
  }

  // The smallest block around the control that also has a text box in it.
  var form='';
  for(var f=elemeParent(el);f && f!==document.body && f!==document.documentElement;f=elemeParent(f)){
    var boxes=[]; elemeAll(f,boxes);
    boxes=boxes.filter(function(n){ return (n.tagName==='TEXTAREA' || n.tagName==='INPUT' || n.isContentEditable) && elemeVisible(n); });
    if(boxes.length){ form=boxes.map(function(n){ return elemeAttr(n,'placeholder'); }).join(' ')+' '+elemeSquash(elemeTextOf(f)); break; }
  }

  var submitRE=new RegExp(SUBMIT), submitVisible=false, all=[];
  elemeAll(document,all);
  for(var i=0;i<all.length && !submitVisible;i++){
    var n=all[i]; if(n.childElementCount>4) continue;
    var own=n.tagName==='INPUT' ? (/^(submit|button)$/i.test(n.type||'') ? n.value : '') : n.textContent;
    own=elemeSquash(own); if(!own || own.length>36) continue;
    own=own.replace(/合计|实付|[¥￥\d.,，:：()（）元·]/g,'');
    if(submitRE.test(own) && elemeVisible(n)) submitVisible=true;
  }

  var box=el;
  if(!/^(INPUT|TEXTAREA)$/.test(el.tagName) && !el.isContentEditable)
    box=(el.shadowRoot && el.shadowRoot.querySelector('input,textarea,[contenteditable]')) || (el.querySelector && el.querySelector('input,textarea,[contenteditable]')) || el;
  var fieldText=[], fieldAttrs=[];
  [el,box].forEach(function(f){
    ['placeholder','aria-label','aria-placeholder','title','data-placeholder'].forEach(function(k){ fieldText.push(elemeAttr(f,k)); });
    ['name','id','autocomplete','type','class'].forEach(function(k){ fieldAttrs.push(elemeAttr(f,k).replace(/([a-z])([A-Z])/g,'$1-$2')); });
    if(f.labels) for(var l=0;l<f.labels.length;l++) fieldText.push(elemeTextOf(f.labels[l]));
  });
  // The caption of a form row is usually a sibling, not a real label element.
  for(var up=elemeParent(box),d=0;up && d<4;up=elemeParent(up),d++){
    if(up===document.body || (up.querySelectorAll && up.querySelectorAll('input,textarea').length>1)) break;
    var caption=elemeSquash(elemeTextOf(up)); if(caption.length>40) break;
    fieldText.push(caption);
  }

  // When the click falls through to a large container, its text is most of the
  // page and says nothing about the click; the small blocks above cover it.
  var hitWords=(where==='none' || where==='covered' || (elemeInside(hit,el) && !small(hit,160))) ? '' : words(hit);
  var isInput=el.tagName==='INPUT' || el.tagName==='TEXTAREA';
  var label=isInput && !/^(submit|button|image|reset)$/i.test(el.type||'') ? '' : words(el);
  return JSON.stringify({
    found:true, url:location.href, tag:String(el.tagName||'').toLowerCase(), class:String(elemeAttr(el,'class')+' '+(el.id||'')).slice(0,220), role:elemeAttr(el,'role').toLowerCase(), label:label.slice(0,2000),
    aria:elemeAttr(el,'aria-label'), title:elemeAttr(el,'title'), type:String((box.type||el.type)||'').toLowerCase(),
    disabled:!!el.disabled || el.getAttribute('aria-disabled')==='true' || !!(cs && cs.pointerEvents==='none'),
    x:x, y:y, width:r.width, height:r.height,
    hit:where, hitLabel:hitWords.slice(0,2000), hitClass:hit ? elemeAttr(hit,'class') : '',
    around:around, dialog:dialog, form:form.slice(0,2000), control:/^(BUTTON|A|INPUT|TEXTAREA|SELECT|.+-(BUTTON|BTN))$/i.test(el.tagName) || /^(button|link|tab|menuitem|option|radio|switch)$/.test(elemeAttr(el,'role')),
    submitVisible:submitVisible, fieldText:fieldText.join(' '), fieldAttrs:fieldAttrs.join(' ')
  });
`

func (b *BrowserManager) targetInfo(ctx context.Context, ref string) (*targetInfo, error) {
	quotedRef, _ := json.Marshal(ref)
	quotedPattern, _ := json.Marshal(submitLabelPattern)
	body := strings.NewReplacer("REF)", string(quotedRef)+")", "(SUBMIT)", "("+string(quotedPattern)+")").Replace(targetInfoJS)
	var encoded string
	if err := b.run(ctx, chromedp.Evaluate(`(function(){`+jsCore+body+`})()`, &encoded)); err != nil {
		return nil, err
	}
	var info targetInfo
	if err := json.Unmarshal([]byte(encoded), &info); err != nil {
		return nil, err
	}
	return &info, nil
}
