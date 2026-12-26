package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/gofrs/flock"
)

const (
	elemeURL       = "https://h5.ele.me/minisite/pages/index/index?spm=a2ogi.13147251.0.0"
	elemeOrdersURL = "https://h5.ele.me/minisite/pages/order-list/index?spm=a2ogi.13147251.0.0"
	mobileWidth    = 390
	mobileHeight   = 844

	// focusTimeout is how long a tapped order may take to open.
	focusTimeout = 8 * time.Second
)

// BrowserManager owns a dedicated, visible Chrome/Edge profile. It never reads
// the user's everyday browser profile, cookies, local storage tokens, or
// network response bodies. Everything below observes or clicks rendered UI.
type BrowserManager struct {
	// op serializes every use of the connection fields below. It is a channel
	// rather than a mutex so that waiting for it can honour a caller's context.
	op chan struct{}

	baseCtx     context.Context
	baseCancel  context.CancelFunc
	rootCancel  context.CancelFunc
	ctx         context.Context
	cancel      context.CancelFunc
	allocCancel context.CancelFunc
	endpoint    string
	targetID    target.ID
	closed      bool

	chrome      *exec.Cmd
	portFile    string
	profileDir  string
	homeURL     string
	ordersURL   string
	launchArgs  []string
	prefs       *PreferencesStore
	processLock *flock.Flock

	dialogs dialogState
	live    liveState

	refreshEvery     time.Duration
	refreshEverySlow time.Duration
	refreshIdle      time.Duration
	refreshHeld      time.Duration
	openGrace        time.Duration // how long a page may take to show what it is

	raiseWindow func(pid uint32, focus bool) bool // brings the browser window to the front
}

func NewBrowserManager() *BrowserManager {
	baseCtx, baseCancel := context.WithCancel(context.Background())
	base, err := os.UserConfigDir()
	if err != nil {
		base = "."
	}
	root := filepath.Join(base, "ElemeAgent")
	prefs, err := defaultPreferencesPath()
	if err != nil {
		prefs = filepath.Join(root, "preferences.json")
	}
	return &BrowserManager{
		op:         make(chan struct{}, 1),
		baseCtx:    baseCtx,
		baseCancel: baseCancel,
		portFile:   filepath.Join(root, "chrome-port"),
		profileDir: filepath.Join(root, "chrome-profile"),
		homeURL:    elemeURL,
		ordersURL:  elemeOrdersURL,
		prefs:      NewPreferencesStore(prefs),

		refreshEvery:     defaultRefreshEvery,
		refreshEverySlow: defaultRefreshEverySlow,
		refreshIdle:      defaultRefreshIdle,
		refreshHeld:      defaultRefreshHeld,
		openGrace:        defaultOpenGrace,
		raiseWindow:      raiseBrowser,
	}
}

func (b *BrowserManager) OpenEleme(ctx context.Context) error {
	return b.navigate(ctx, b.homeURL, 1400*time.Millisecond)
}

func (b *BrowserManager) OpenOrders(ctx context.Context) error {
	return b.navigate(ctx, b.ordersURL, 1800*time.Millisecond)
}

func (b *BrowserManager) GoBack(ctx context.Context) error {
	if err := b.ensure(ctx); err != nil {
		return err
	}
	if err := b.runFor(ctx, navigationTimeout, chromedp.NavigateBack()); err != nil {
		return err
	}
	return b.run(ctx, chromedp.Sleep(900*time.Millisecond))
}

func (b *BrowserManager) readEndpoint() string {
	data, err := os.ReadFile(b.portFile)
	if err != nil {
		return ""
	}
	port, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || port < 1 || port > 65535 {
		return ""
	}
	return "http://127.0.0.1:" + strconv.Itoa(port)
}

func waitCDP(endpoint string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 800 * time.Millisecond}
	for time.Now().Before(deadline) {
		resp, err := client.Get(endpoint + "/json/version")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return errors.New("CDP endpoint unavailable")
}

func freePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}

func findChrome() (string, error) {
	if custom := strings.TrimSpace(os.Getenv("ELEME_AGENT_CHROME")); custom != "" {
		if info, err := os.Stat(custom); err == nil && !info.IsDir() {
			return custom, nil
		}
		return "", fmt.Errorf("环境变量 ELEME_AGENT_CHROME 指向的浏览器不存在: %s", custom)
	}
	var lookupNames, candidates []string
	switch runtime.GOOS {
	case "windows":
		lookupNames = []string{"chrome.exe", "msedge.exe"}
		roots := []string{
			os.Getenv("ProgramFiles"),
			os.Getenv("ProgramFiles(x86)"),
			os.Getenv("LOCALAPPDATA"),
			`C:\Program Files`,
			`C:\Program Files (x86)`,
		}
		rels := []string{
			`Google\Chrome\Application\chrome.exe`,
			`Microsoft\Edge\Application\msedge.exe`,
			`Chromium\Application\chrome.exe`,
			`BraveSoftware\Brave-Browser\Application\brave.exe`,
		}
		seen := map[string]bool{}
		for _, root := range roots {
			if root == "" {
				continue
			}
			for _, rel := range rels {
				p := filepath.Join(root, rel)
				key := strings.ToLower(p)
				if !seen[key] {
					seen[key] = true
					candidates = append(candidates, p)
				}
			}
		}
	case "darwin":
		home, _ := os.UserHomeDir()
		apps := []string{
			"Google Chrome.app/Contents/MacOS/Google Chrome",
			"Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"Chromium.app/Contents/MacOS/Chromium",
			"Brave Browser.app/Contents/MacOS/Brave Browser",
		}
		for _, app := range apps {
			candidates = append(candidates, filepath.Join("/Applications", app))
			if home != "" {
				candidates = append(candidates, filepath.Join(home, "Applications", app))
			}
		}
	default:
		lookupNames = []string{
			"google-chrome", "google-chrome-stable",
			"microsoft-edge", "microsoft-edge-stable",
			"chromium", "chromium-browser", "brave-browser",
		}
	}
	for _, name := range lookupNames {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}
	return "", errors.New("未找到 Chrome 或 Edge，请先安装其中一个浏览器，或通过环境变量 ELEME_AGENT_CHROME 指定浏览器路径")
}

// jsCore is a small composed-tree reader. Ele.me's newer H5 pages render many
// labels inside open shadow roots, where document.body.innerText cannot see
// them. It only reads visible DOM text, never storage, cookies, or headers.
const jsCore = `
var ELEME_SKIP = {SCRIPT:1, STYLE:1, NOSCRIPT:1, TEMPLATE:1, HEAD:1, META:1, LINK:1};
function elemeClean(s){ return String(s == null ? '' : s).replace(/\s+/g, ' ').trim(); }
function elemeStyle(el){ try { return getComputedStyle(el); } catch(e) { return null; } }
function elemeVisible(el){
  if(!el || el.nodeType !== 1) return false;
  var cs = elemeStyle(el);
  if(!cs || cs.display === 'none' || cs.visibility === 'hidden' || cs.visibility === 'collapse') return false;
  if(cs.display === 'contents') return true;
  var r = el.getBoundingClientRect();
  return r.width > 0 && r.height > 0;
}
var ELEME_SENSITIVE_TEXT = /密码|验证码|校验码|动态码|短信码|银行卡|信用卡|储蓄卡|卡号|cvv|cvc|身份证|证件号|支付信息|安全码|有效期|手机号|手机号码|联系电话|登录账号/i;
var ELEME_SENSITIVE_ATTR = /passw(or)?d|passcode|\bpwd\b|paypwd|captcha|(sms|verify|verification|check|auth)[-_]?code|\botp\b|one-time-code|cc-(number|csc|exp|name)|(card|bank)[-_]?(no|num|number)|id[-_]?card|cvv|cvc|tel-national|\b(mobile|phone|username)\b/i;
function elemeIsSensitiveInput(node){
  if(!node || node.nodeType !== 1) return false;
  if(String(node.type || '').toLowerCase() === 'password') return true;
  var text=[], attrs=[];
  ['placeholder','aria-label','aria-placeholder','title','data-placeholder'].forEach(function(k){ text.push(elemeAttr(node,k)); });
  ['name','id','autocomplete','type','class'].forEach(function(k){ attrs.push(elemeAttr(node,k).replace(/([a-z])([A-Z])/g,'$1-$2')); });
  if(node.labels){ for(var l=0;l<node.labels.length;l++) text.push(elemeClean(node.labels[l].textContent||'')); }
  for(var up=elemeParent(node),d=0;up && d<3;up=elemeParent(up),d++){
    if(up===document.body || (up.querySelectorAll && up.querySelectorAll('input,textarea').length>1)) break;
    var cap=elemeSquash(up.textContent||''); if(cap.length>40) break;
    text.push(cap);
  }
  return ELEME_SENSITIVE_TEXT.test(elemeSquash(text.join(' '))) || ELEME_SENSITIVE_ATTR.test(attrs.join(' '));
}
function elemeDeepText(node, out){
  if(!node) return;
  if(node.nodeType === 3){ var s = elemeClean(node.nodeValue); if(s) out.push(s); return; }
  if(node.nodeType !== 1 && node.nodeType !== 11) return;
  if(node.nodeType === 1){
    var tag = node.tagName;
    if(ELEME_SKIP[tag]) return;
    if(tag === 'INPUT' || tag === 'TEXTAREA'){
      var type = String(node.type || '').toLowerCase();
      if(type !== 'password' && type !== 'hidden' && !elemeIsSensitiveInput(node) && elemeVisible(node)){
        var v = elemeClean(node.value || '');
        if(v) out.push(v);
      }
      return;
    }
    if(tag === 'SLOT'){
      var assigned = typeof node.assignedNodes === 'function' ? node.assignedNodes({flatten:true}) : [];
      if(assigned.length){ for(var a=0;a<assigned.length;a++) elemeDeepText(assigned[a], out); }
      else { for(var b=0;b<node.childNodes.length;b++) elemeDeepText(node.childNodes[b], out); }
      return;
    }
    var cs = elemeStyle(node);
    if(!cs || cs.display === 'none' || cs.visibility === 'hidden' || cs.visibility === 'collapse') return;
    if(cs.display !== 'contents'){
      var r = node.getBoundingClientRect();
      if(r.width <= 0 || r.height <= 0) return;
    }
    if(node.shadowRoot){ elemeDeepText(node.shadowRoot, out); return; }
  }
  for(var i=0;i<node.childNodes.length;i++) elemeDeepText(node.childNodes[i], out);
}
function elemeTextOf(node){
  var out=[]; elemeDeepText(node,out); return out.join('\n');
}
function elemeAll(root, out){
  if(!root) return;
  var all = root.querySelectorAll('*');
  for(var i=0;i<all.length;i++){
    var el=all[i]; out.push(el);
    if(el.shadowRoot) elemeAll(el.shadowRoot, out);
  }
}
function elemeFindRef(root, ref){
  if(!root || !root.querySelector) return null;
  var hit = root.querySelector('[data-eleme-ref="' + ref + '"]');
  if(hit) return hit;
  var all = root.querySelectorAll('*');
  for(var i=0;i<all.length;i++){
    if(all[i].shadowRoot){ var nested=elemeFindRef(all[i].shadowRoot, ref); if(nested) return nested; }
  }
  return null;
}
function elemeParent(el){
  if(!el) return null;
  if(el.assignedSlot) return el.assignedSlot;
  if(el.parentElement) return el.parentElement;
  var root=el.getRootNode ? el.getRootNode() : null;
  return (root && root.host) || null;
}
function elemeInside(outer, inner){
  for(var cur=inner;cur;cur=elemeParent(cur)) if(cur===outer) return true;
  return false;
}
function elemeAttr(el, name){ return elemeClean(el && el.getAttribute && el.getAttribute(name) || ''); }
function elemeSquash(s){ return String(s == null ? '' : s).replace(/[\s\u200b-\u200d\ufeff]+/g,''); }
// Nobody needs a phone number to order or to follow an order.
function elemeHidePhones(s){
  return String(s == null ? '' : s).replace(/(^|\D)(?:(?:\+|00)?86[ -]?)?1[3-9]\d[ -]?\d{4}[ -]?\d{4}(?!\d)/g, '$1[手机号已隐藏]');
}
function elemeActiveElement(){
  var el=document.activeElement;
  while(el && el.shadowRoot && el.shadowRoot.activeElement) el=el.shadowRoot.activeElement;
  return el;
}
`

const pageStateJS = `(function(){` + jsCore + `
  if(!document.body) return JSON.stringify({url:location.href,title:document.title,text:'',titleHint:'',cards:[]});
  var text = elemeTextOf(document.body);
  if(text.length > 36000) text = text.slice(0,36000) + '\n…';
  var hintEl = document.querySelector('.order-detail-status__title');
  var hint = hintEl ? elemeClean(elemeTextOf(hintEl)) : '';
  var cards = [];
  var nodes = document.querySelectorAll('.ol-card');
  for(var i=0;i<nodes.length && i<20;i++){
    if(!elemeVisible(nodes[i])) continue;
    var t = elemeTextOf(nodes[i]);
    var statusEl = nodes[i].querySelector('.ol-card-head-status');
    if(t.length > 2) cards.push({position:i,status:statusEl ? elemeClean(elemeTextOf(statusEl)) : '',text:t.slice(0,4000)});
  }
  // The rider's distance is drawn in a map bubble. Its container has no size of
  // its own, so elemeTextOf leaves it out.
  var distance = '';
  if(/order/.test(location.pathname)){
    var all=[], texts=[]; elemeAll(document,all);
    for(var a=0;a<all.length;a++){
      if(ELEME_SKIP[all[a].tagName]) continue;
      for(var n=all[a].firstChild;n;n=n.nextSibling){
        var s = n.nodeType === 3 ? elemeClean(n.nodeValue) : '';
        if(s) texts.push({s:s,el:all[a]});
      }
    }
    for(var d=0;d<texts.length && !distance;d++){
      if(!/^距离?[你您]/.test(texts[d].s) || !elemeVisible(texts[d].el)) continue;
      distance = /\d/.test(texts[d].s) || !texts[d+1] ? texts[d].s : texts[d].s + ' ' + texts[d+1].s;
    }
  }
  // Remember when the page was last touched, so a reload never interrupts it.
  var now=performance.now(), touched=window.__elemeAgentTouched;
  if(!touched){
    touched=window.__elemeAgentTouched={at:-1e9};
    ['pointerdown','touchstart','keydown','input','wheel'].forEach(function(type){
      window.addEventListener(type,function(){ touched.at=performance.now(); },{capture:true,passive:true});
    });
  }
  var active=elemeActiveElement();
  var busy=!!active && (/^(INPUT|TEXTAREA|SELECT|IFRAME)$/.test(active.tagName||'') || active.isContentEditable);
  if(!busy) touched.held=null;
  else if(touched.held!==active){ touched.held=active; touched.heldAt=now; }
  return JSON.stringify({url:location.href,title:elemeClean(document.title),text:text,titleHint:hint,cards:cards,distance:distance,ageMs:now,idleMs:now-touched.at,busy:busy,heldMs:busy?now-touched.heldAt:0});
})()`

type rawPageState struct {
	URL       string         `json:"url"`
	Title     string         `json:"title"`
	Text      string         `json:"text"`
	TitleHint string         `json:"titleHint"`
	Cards     []rawOrderCard `json:"cards"`
	Distance  string         `json:"distance"` // rider distance from the map bubble
	AgeMS     float64        `json:"ageMs"`    // time since the document was loaded
	IdleMS    float64        `json:"idleMs"`   // time since the page was last touched
	Busy      bool           `json:"busy"`     // an input or embedded frame has focus
	HeldMS    float64        `json:"heldMs"`   // for how long it has had it
}

// rawOrderCard is one order in the order list.
type rawOrderCard struct {
	Position int    `json:"position"`
	Status   string `json:"status"`
	Text     string `json:"text"`
}

// isOrderListETAStatus matches Ele.me / Taobao Flash-Buy order-list head
// statuses that show an active delivery window (e.g. "预计18:15-18:30送达")
// instead of a stage label. Finished or cancelled cards never display an ETA
// in .ol-card-head-status.
func isOrderListETAStatus(status string) bool {
	status = strings.Join(strings.Fields(strings.TrimSpace(status)), " ")
	if status == "" || utf8.RuneCountInString(status) > 46 || containsPhone(status) {
		return false
	}
	return etaLineRE.MatchString(status) && !etaLineExclude.MatchString(status)
}

// activeCard returns the first order in the list that is still in progress, or
// else the most recent one with active=false. unknown is a status the rules do
// not cover, which must not be mistaken for "nothing in progress".
func activeCard(cards []rawOrderCard) (order *OrderProgress, position int, active bool, unknown string) {
	for _, card := range cards {
		parsed := ParseOrderProgress(card.Text, card.Status)
		if parsed == nil {
			if status := strings.Join(strings.Fields(strings.TrimSpace(card.Status)), " "); isOrderListETAStatus(status) {
				lines := joinSplitLabels(normalizeLines(card.Text))
				highlights := extractHighlights(lines, status)
				if highlights == nil {
					highlights = []string{}
				}
				return &OrderProgress{
					StatusKey:   "in_progress",
					StatusLabel: "进行中",
					RawStatus:   status,
					Stage:       1,
					StageLabel:  "进行中",
					ETA:         status,
					OrderRef:    extractOrderRef(lines),
					Highlights:  highlights,
				}, card.Position, true, ""
			}
			if unknown == "" {
				unknown = card.Status
			}
			continue
		}
		if !parsed.finished() {
			return parsed, card.Position, true, ""
		}
		if order == nil {
			order, position = parsed, card.Position
		}
	}
	return order, position, false, unknown
}

func (b *BrowserManager) readPageState(ctx context.Context) (*rawPageState, error) {
	return b.readPageStateMode(ctx, true)
}

func (b *BrowserManager) readPageStateMode(ctx context.Context, launch bool) (*rawPageState, error) {
	if err := b.attach(ctx, launch); err != nil {
		return nil, err
	}
	var encoded string
	if err := b.run(ctx, chromedp.Evaluate(pageStateJS, &encoded)); err != nil {
		return nil, err
	}
	var state rawPageState
	if err := json.Unmarshal([]byte(encoded), &state); err != nil {
		return nil, fmt.Errorf("读取页面结构失败: %w", err)
	}
	return &state, nil
}

func (b *BrowserManager) readPageStateRetry(ctx context.Context) (*rawPageState, error) {
	return b.readPageStateRetryMode(ctx, true)
}

func (b *BrowserManager) readPageStateRetryMode(ctx context.Context, launch bool) (*rawPageState, error) {
	state, err := b.readPageStateMode(ctx, launch)
	var actionErr *ActionError
	if err == nil || ctx.Err() != nil || errors.As(err, &actionErr) {
		return state, err
	}
	// The document can be replaced while it is being read.
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(350 * time.Millisecond):
	}
	return b.readPageStateMode(ctx, launch)
}

// Tracker reads the visible order page as it is and returns a stable progress
// model. It never reloads the page; see LiveTracker for that.
func (b *BrowserManager) Tracker(ctx context.Context) (*Tracker, error) {
	return b.trackerMode(ctx, true)
}

// TrackerExisting reads the visible order page only when the dedicated browser
// is already running, never reopening a window the user closed.
func (b *BrowserManager) TrackerExisting(ctx context.Context) (*Tracker, error) {
	return b.trackerMode(ctx, false)
}

func (b *BrowserManager) trackerMode(ctx context.Context, launch bool) (*Tracker, error) {
	_, tracker, err := b.readSettled(ctx, launch)
	if err != nil {
		return nil, err
	}
	return b.withDialogNotice(tracker), nil
}

func (b *BrowserManager) withDialogNotice(tracker *Tracker) *Tracker {
	if notice := b.dialogs.takeNotice(); notice != "" {
		tracker.Notice = strings.TrimSpace(notice + " " + tracker.Notice)
	}
	return tracker
}

func (b *BrowserManager) trackerFromState(state *rawPageState) *Tracker {
	kind, label := ClassifyPage(state.URL)
	tracker := &Tracker{
		URL:           sanitizeURLForDisplay(state.URL),
		Title:         state.Title,
		PageKind:      kind,
		PageLabel:     label,
		LoggedIn:      false,
		LoginRequired: kind == "login",
		PageText:      truncateRunes(maskPhones(state.Text), 1800),
		UpdatedAt:     nowRFC3339(),
		PageLoadedAt:  time.Now().Add(-state.age()).Format(time.RFC3339),
		SavedAddress:  b.SavedAddressPreference(),
		OrderNote:     b.OrderNote(),
	}
	switch kind {
	case "login":
		tracker.Notice = "需要登录：请在弹出的独立浏览器窗口中手动完成登录，然后点击“打开订单”。程序不会代填账号、验证码或支付信息。"
	case "orders":
		order, _, active, unknown := activeCard(state.Cards)
		if unknown != "" {
			tracker.LoggedIn = true
			tracker.Notice = "订单列表里有一笔订单的状态是“" + truncateRunes(maskPhones(unknown), 30) + "”，程序还不认识这个状态。请打开这笔订单查看进度。"
		} else if order != nil {
			tracker.Notice = "订单列表里暂时没有进行中的订单，显示最近一笔订单。"
			if active {
				tracker.Notice = "正在读取订单列表中的进行中订单；打开该订单详情可看到骑手、预计送达时间等更细的页面文字。"
			}
			tracker.Order = order
			tracker.LoggedIn = true
		} else if len(state.Cards) == 0 {
			if p := ParseOrderProgress(state.Text, state.TitleHint); p != nil {
				tracker.Order = p
				tracker.LoggedIn = true
			} else {
				tracker.Notice = "订单页已打开，但当前页面还没有可读取的订单。"
			}
		} else {
			tracker.Notice = "订单页已打开，但没有识别到订单状态。"
		}
	case "order_detail":
		// The map bubble comes first: it is certain to be about the rider.
		if p := ParseOrderProgress(state.Distance+"\n"+state.Text, state.TitleHint); p != nil {
			tracker.Order = p
			tracker.LoggedIn = true
		} else if heading := statusHeading(state.TitleHint); heading != "" {
			tracker.LoggedIn = true
			tracker.Notice = "官方页面显示的状态是“" + truncateRunes(maskPhones(heading), 30) + "”，程序还不认识这个状态。请以官方页面为准。"
		} else {
			tracker.Notice = "这是订单详情页，但页面文字中没有识别到配送状态；请稍等页面加载完成后再刷新。"
		}
	default:
		tracker.Notice = "当前不在订单页。点击“打开订单”或让 Agent 调用 eleme_open_orders 查看送餐进度。"
	}
	// The distance changes with every reading. It is not part of the fingerprint,
	// or whoever waits for a change would be woken up all the time.
	parts := []string{tracker.PageKind}
	if order := tracker.Order; order != nil {
		tracker.PageText = "" // the structured fields say it in far fewer words
		parts = append(parts, order.StatusKey, withoutDistance(order.RawStatus), order.Rider, withoutDistance(order.ETA), order.OrderRef, withoutDistance(strings.Join(order.Highlights, "|")))
	}
	tracker.Fingerprint = trackerFingerprint(parts...)
	return tracker
}

// ElementRef is returned by Observe for the agent to refer to a visible
// control on the next click/type call.
type ElementRef struct {
	Ref   string `json:"ref"`
	Role  string `json:"role"`
	Label string `json:"label"`
	Tag   string `json:"tag,omitempty"`
	Hint  string `json:"hint,omitempty"`
}

// PageView is the agent-facing observation of the rendered Ele.me page.
type PageView struct {
	URL         string       `json:"url"`
	Title       string       `json:"title"`
	PageKind    string       `json:"page_kind"`
	PageLabel   string       `json:"page_label"`
	LoginNeeded bool         `json:"login_needed"`
	Text        string       `json:"text"`
	Interactive []ElementRef `json:"interactive"`
	Notice      string       `json:"notice,omitempty"`
}

const observeJS = `(function(){` + jsCore + `
  if(!document.body) return JSON.stringify({url:location.href,title:document.title,text:'',items:[]});
  var all=[]; elemeAll(document,all);
  for(var c=0;c<all.length;c++){
    if(all[c].hasAttribute && all[c].hasAttribute('data-eleme-ref')){
      try{ all[c].removeAttribute('data-eleme-ref'); }catch(e){}
    }
  }
  var refs=[], seen=[], seenSemantic=[];
  function mark(el, role, label){
    if(!el || refs.length>=150 || !elemeVisible(el)) return;
    if(seen.indexOf(el)>=0) return;
    label=elemeHidePhones(elemeClean(label));
    if(!label) return;
    if(label.length>90) label=label.slice(0,90)+'…';
    var tag=el.tagName || '';
    var ref='e'+(refs.length+1);
    var aria=el.getAttribute && (el.getAttribute('aria-label') || el.getAttribute('title') || '');
    seen.push(el); refs.push({ref:ref,role:role,label:label,tag:tag.toLowerCase(),hint:elemeHidePhones(elemeClean(aria)).slice(0,60)});
    try{ el.setAttribute('data-eleme-ref',ref); }catch(e){}
  }
  function alreadyCovered(el){
    var cur=el;
    while(cur){
      if(seenSemantic.indexOf(cur)>=0) return true;
      if(cur.parentElement) cur=cur.parentElement;
      else { var root=cur.getRootNode && cur.getRootNode(); cur=(root && root.host) ? root.host : null; }
    }
    return false;
  }
  var semanticRoles={button:1,link:1,tab:1,menuitem:1,option:1,checkbox:1,radio:1,switch:1,combobox:1,textbox:1,searchbox:1,spinbutton:1};
  for(var i=0;i<all.length;i++){
    var el=all[i]; if(!elemeVisible(el)) continue;
    var tag=el.tagName || ''; var role='';
    if(tag==='TIGA-INPUT' || tag==='INPUT' || tag==='TEXTAREA') role='textbox';
    else if(tag==='BUTTON') role='button';
    else if(tag==='A') role='link';
    else if(tag==='SELECT') role='combobox';
    else if(tag==='SUMMARY') role='button';
    else if(el.isContentEditable) role='textbox';
    if(!role && el.getAttribute){
      var ar=String(el.getAttribute('role') || '').toLowerCase();
      if(semanticRoles[ar]) role=ar;
      if(ar==='button' || ar==='link') role=ar;
    }
    if(!role) continue;
    var label='';
    if(tag==='INPUT' || tag==='TEXTAREA'){
      var type=String(el.type || '').toLowerCase();
      if(type==='hidden') continue;
      if(type==='password'){ label='[密码输入框已隐藏]'; }
      else {
        label=el.getAttribute('aria-label') || el.getAttribute('placeholder') || el.getAttribute('title') || el.getAttribute('name') || ('输入框('+type+')');
        if(el.value){
          label += elemeIsSensitiveInput(el) ? ' · [敏感输入已隐藏]' : (' · 当前值：'+el.value);
        }
      }
    } else if(tag==='TIGA-INPUT'){
      var inner=el.shadowRoot ? el.shadowRoot.querySelector('input,textarea') : null;
      var inputType=inner ? String(inner.type || '').toLowerCase() : '';
      if(inputType==='password') label='[密码输入框已隐藏]';
      else label=el.getAttribute('placeholder') || (inner && inner.getAttribute('placeholder')) || el.getAttribute('aria-label') || '输入框';
    } else {
      label=elemeTextOf(el);
      if(!label) label=el.getAttribute('aria-label') || el.getAttribute('title') || '';
    }
    var before=refs.length;
    mark(el,role,label);
    if(refs.length>before) seenSemantic.push(el);
  }
  for(var j=0;j<all.length && refs.length<150;j++){
    var e=all[j]; if(!elemeVisible(e)) continue;
    var direct='';
    if(e.childNodes){ for(var k=0;k<e.childNodes.length;k++){ var n=e.childNodes[k]; if(n.nodeType===3) direct+=n.nodeValue+' '; } }
    if(!elemeClean(direct)) continue;
    if(alreadyCovered(e)) continue;
    var tagName=e.tagName || '';
    if(tagName==='HTML' || tagName==='BODY' || tagName==='OPTION') continue;
    var label=elemeClean(elemeTextOf(e));
    if(!label || label.length>55) continue;
    var clicky=/(plus|add|minus|reduce|stepper|increase|decrease|cart|buy|checkout|settle|pay|submit|btn|button|tab|switch|close|back|search|spec|sku|option|select|delete|clear|edit|save)/i.test(String(e.className || '')+' '+String(e.id || ''));
    if(/^[¥￥$]|^[\d.%分秒]+$/.test(label) && !clicky) continue;
    if((label==='+' || label==='-') && !clicky) continue;
    mark(e, clicky ? 'control' : 'text', label);
  }
  for(var q=0;q<all.length && refs.length<150;q++){
    var icon=all[q]; if(seen.indexOf(icon)>=0 || !elemeVisible(icon)) continue;
    var meta=String(icon.className || '')+' '+String(icon.id || '')+' '+String(icon.getAttribute('aria-label') || '')+' '+String(icon.getAttribute('title') || '');
    if(!/(add|plus|minus|reduce|stepper|increase|decrease|cart|buy|checkout|settle|pay|button|btn|tab|switch|close|back|search|spec|sku|option|select|delete|clear|edit|save)/i.test(meta)) continue;
    var rr=icon.getBoundingClientRect(); if(rr.width>180 || rr.height>110) continue;
    if(icon.childElementCount>0 && !(icon.shadowRoot && icon.shadowRoot.querySelectorAll('*').length<=2)) continue;
    var alt=elemeClean(icon.getAttribute('aria-label') || icon.getAttribute('title') || icon.getAttribute('alt') || '');
    var classHint='';
    if(!alt){ var tokens=String(icon.className || '').trim().split(/\s+/); for(var z=0;z<tokens.length;z++){ if(/^[a-z][a-z0-9_-]{2,36}$/i.test(tokens[z]) && /add|plus|minus|reduce|step|cart|checkout|settle|pay|submit|btn|button|close|back|search|spec|sku|option|select|delete|clear|edit|save/i.test(tokens[z]) && !/^comp-id-/.test(tokens[z])){ classHint=tokens[z]; break; } } }
    var ll=alt || ('[控件:'+(classHint || 'icon')+']');
    mark(icon,'control',ll);
  }
  var text=elemeHidePhones(elemeTextOf(document.body)); if(text.length>22000) text=text.slice(0,22000)+'\n…';
  return JSON.stringify({url:location.href,title:elemeHidePhones(elemeClean(document.title)),text:text,items:refs});
})()`

// Observe reads rendered text plus a bounded list of visible controls. It is
// read-only. Refs stay attached to DOM nodes until the page rerenders.
func (b *BrowserManager) Observe(ctx context.Context, maxText, maxElements int) (*PageView, error) {
	if err := b.ensure(ctx); err != nil {
		return nil, err
	}
	var encoded string
	if err := b.run(ctx, chromedp.Evaluate(observeJS, &encoded)); err != nil {
		return nil, err
	}
	var raw struct {
		URL   string       `json:"url"`
		Title string       `json:"title"`
		Text  string       `json:"text"`
		Items []ElementRef `json:"items"`
	}
	if err := json.Unmarshal([]byte(encoded), &raw); err != nil {
		return nil, fmt.Errorf("解析页面观察结果失败: %w", err)
	}
	kind, label := ClassifyPage(raw.URL)
	view := &PageView{
		URL:         sanitizeURLForDisplay(raw.URL),
		Title:       raw.Title,
		PageKind:    kind,
		PageLabel:   label,
		LoginNeeded: kind == "login",
		Interactive: raw.Items,
	}
	if maxText <= 0 {
		maxText = 8000
	}
	if maxText > 24000 {
		maxText = 24000
	}
	view.Text = truncateRunes(raw.Text, maxText)
	if maxElements <= 0 {
		maxElements = 120
	}
	if maxElements > len(view.Interactive) {
		maxElements = len(view.Interactive)
	}
	view.Interactive = view.Interactive[:maxElements]
	switch {
	case kind == "login":
		view.Notice = "LOGIN REQUIRED：请让用户在弹出的独立浏览器窗口中手动登录。Agent 不得代填账号、验证码、支付密码或绕过登录。"
	case len(view.Interactive) == 0:
		view.Notice = "页面未发现可操作控件，可能仍在加载；请稍后重新观察。"
	}
	return view, nil
}

// sanitizeURLForDisplay removes query values and fragments, keeping only the
// origin and path so tracking parameters and search keywords aren't repeated.
func sanitizeURLForDisplay(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return raw
	}
	return parsed.Scheme + "://" + parsed.Host + parsed.Path
}

// FocusActiveOrder opens the first in-progress order's detail from the order
// list. It returns false when the list has no in-progress order to open.
func (b *BrowserManager) FocusActiveOrder(ctx context.Context) (bool, error) {
	return b.focusActiveOrderMode(ctx, true)
}

// FocusActiveOrderExisting behaves like FocusActiveOrder without launching a
// closed browser window.
func (b *BrowserManager) FocusActiveOrderExisting(ctx context.Context) (bool, error) {
	return b.focusActiveOrderMode(ctx, false)
}

func (b *BrowserManager) focusActiveOrderMode(ctx context.Context, launch bool) (bool, error) {
	state, err := b.readPageStateRetryMode(ctx, launch)
	if err != nil {
		return false, err
	}
	// The dashboard and an agent share the tab, so the other one may have opened
	// the order already.
	if current := b.trackerFromState(state); current.PageKind == "order_detail" {
		return current.Order != nil && !current.Order.finished(), nil
	}
	_, position, active, _ := activeCard(state.Cards)
	if !active {
		return false, nil
	}
	// The head of a card links to the restaurant; its body opens the order.
	script := fmt.Sprintf(`(function(){
    var card=document.querySelectorAll('.ol-card')[%d];
    if(!card) return false;
    var body=card.querySelector('.ol-card-template-background') || card;
    try{ body.scrollIntoView({block:'center'}); }catch(e){}
    body.click();
    return true;
  })()`, position)
	var clicked bool
	if err := b.run(ctx, chromedp.Evaluate(script, &clicked)); err != nil || !clicked {
		return false, err
	}
	// Wait for the order itself: the detail page stays blank for some seconds.
	kind := "orders"
	for deadline := time.Now().Add(focusTimeout); (kind == "orders" || kind == "order_detail") && time.Now().Before(deadline); {
		if err := b.run(ctx, chromedp.Sleep(300*time.Millisecond)); err != nil {
			return false, err
		}
		state, err := b.readPageStateMode(ctx, false)
		if err != nil {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			if isTerminalTrackerErr(err) {
				return false, err
			}
			continue
		}
		tracker := b.trackerFromState(state)
		if kind = tracker.PageKind; kind == "order_detail" && tracker.Order != nil {
			return true, nil
		}
	}
	if kind == "order_detail" {
		return true, nil
	}
	if kind != "orders" {
		return false, b.navigateMode(ctx, b.ordersURL, 1800*time.Millisecond, launch)
	}
	return false, nil
}

// orderFocus keeps whoever follows an order on its detail page, the only one
// that shows the rider's distance.
type orderFocus struct {
	opened    bool      // the order was opened before
	listSince time.Time // since when the browser has been back on the order list
}

// keepOrderOpen opens the active order when the browser shows the order list.
// The first time it does so at once. After that somebody went back to the list
// on purpose, so it waits until they have left the page alone for a while. Only
// errors that end the reading are returned.
func (b *BrowserManager) keepOrderOpen(ctx context.Context, focus *orderFocus) error {
	read := b.readPageStateRetryMode
	if focus.opened {
		read = b.readPageStateMode // the reading that follows retries anyway
	}
	state, err := read(ctx, false)
	if err != nil {
		if ctx.Err() != nil || isTerminalTrackerErr(err) {
			return err
		}
		return nil
	}
	if kind, _ := ClassifyPage(state.URL); kind != "orders" {
		focus.listSince = time.Time{}
		return nil
	}
	if focus.listSince.IsZero() {
		focus.listSince = time.Now()
	}
	if focus.opened && (state.Busy || state.idle() < b.refreshIdle || time.Since(focus.listSince) < b.refreshIdle) {
		return nil
	}
	opened, err := b.FocusActiveOrderExisting(ctx)
	if err != nil && (ctx.Err() != nil || isTerminalTrackerErr(err)) {
		return err
	}
	if opened {
		*focus = orderFocus{opened: true}
	}
	return nil
}

// ActionError is a policy refusal or stale-reference error safe to show to an
// agent without exposing browser internals.
type ActionError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *ActionError) Error() string { return e.Message }

// ClickRef performs a trusted mouse click on a visible control discovered by
// Observe. High-impact monetary/destructive actions are never automated.
func (b *BrowserManager) ClickRef(ctx context.Context, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if !refRE.MatchString(ref) {
		return "", &ActionError{Code: "invalid_ref", Message: "控件引用格式应为 e1、e2…；请先调用 eleme_observe_page。"}
	}
	if err := b.ensure(ctx); err != nil {
		return "", err
	}
	state, err := b.readPageState(ctx)
	if err != nil {
		return "", err
	}
	if err := b.checkInteractiveURL(state.URL); err != nil {
		return "", err
	}
	kind, _ := ClassifyPage(state.URL)
	info, err := b.targetInfo(ctx, ref)
	if err != nil {
		return "", err
	}
	if !info.Found {
		return "", &ActionError{Code: "stale_ref", Message: "控件 " + ref + " 已不在当前页面，请重新调用 eleme_observe_page 获取最新引用。"}
	}
	if info.URL != "" {
		if err := b.checkInteractiveURL(info.URL); err != nil {
			return "", err
		}
		kind, _ = ClassifyPage(info.URL)
	}
	if info.Width <= 0 || info.Height <= 0 {
		return "", &ActionError{Code: "not_visible", Message: "控件 " + ref + " 当前不可见，请滚动页面或重新观察。"}
	}
	if info.Disabled {
		return "", &ActionError{Code: "disabled", Message: "控件 " + ref + " 当前不可点击（可能未到可操作状态）。"}
	}
	if err := guardClick(kind, info); err != nil {
		return "", err
	}
	if err := b.run(ctx, chromedp.Sleep(220*time.Millisecond)); err != nil {
		return "", err
	}
	// The page may have moved or changed while scrolling the control into view,
	// so both the geometry and the safety check are repeated right before the
	// click.
	info, err = b.targetInfo(ctx, ref)
	if err != nil {
		return "", err
	}
	if !info.Found || info.Width <= 0 || info.Height <= 0 {
		return "", &ActionError{Code: "stale_ref", Message: "页面发生变化，请重新观察后再试。"}
	}
	if info.Disabled {
		return "", &ActionError{Code: "disabled", Message: "控件 " + ref + " 当前不可点击（可能未到可操作状态）。"}
	}
	if info.URL != "" {
		if err := b.checkInteractiveURL(info.URL); err != nil {
			return "", err
		}
		kind, _ = ClassifyPage(info.URL)
	}
	if err := guardClick(kind, info); err != nil {
		return "", err
	}
	if err := b.run(ctx, chromedp.MouseClickXY(info.X, info.Y)); err != nil {
		return "", err
	}
	_ = b.run(ctx, chromedp.Sleep(520*time.Millisecond))
	after, _ := b.readPageStateMode(ctx, false)
	page := ""
	if after != nil {
		_, page = ClassifyPage(after.URL)
	}
	message := fmt.Sprintf("已点击 %s（%s）。当前页面：%s。页面可能仍在加载，请重新观察确认结果。", ref, truncateRunes(maskPhones(info.Label), 36), page)
	if notice := b.dialogs.takeNotice(); notice != "" {
		message += notice
	}
	return message, nil
}

const editableCoreJS = `
function elemeIsTextInput(node){
  if(!node || node.disabled || node.readOnly) return false;
  if(node.tagName==='TEXTAREA') return true;
  if(node.tagName==='INPUT'){
    var t=String(node.type||'text').toLowerCase();
    return !/^(button|submit|reset|image|checkbox|radio|file|hidden|range|color)$/.test(t);
  }
  return false;
}
function elemeFindEditable(el){
  if(!el) return null;
  if(elemeIsTextInput(el) || el.isContentEditable) return el;
  var roots=[];
  if(el.shadowRoot) roots.push(el.shadowRoot);
  roots.push(el);
  for(var r=0;r<roots.length;r++){
    var list=roots[r].querySelectorAll ? roots[r].querySelectorAll('input,textarea,[contenteditable]') : [];
    for(var i=0;i<list.length;i++){
      if(elemeIsTextInput(list[i]) || list[i].isContentEditable) return list[i];
    }
  }
  return null;
}
function elemeIsCustomTextbox(el){
  if(!el) return false;
  if(el.tagName==='TIGA-INPUT') return true;
  var role=elemeAttr(el,'role').toLowerCase();
  return role==='textbox' || role==='searchbox' || role==='combobox';
}
`

// TypeRef inserts literal text into a visible, non-sensitive text field.
func (b *BrowserManager) TypeRef(ctx context.Context, ref, text string) (string, error) {
	ref = strings.TrimSpace(ref)
	if !refRE.MatchString(ref) {
		return "", &ActionError{Code: "invalid_ref", Message: "控件引用格式应为 e1、e2…；请先调用 eleme_observe_page。"}
	}
	if utf8.RuneCountInString(text) > 300 {
		return "", &ActionError{Code: "text_too_long", Message: "单次输入最多 300 个字符。"}
	}
	if err := b.ensure(ctx); err != nil {
		return "", err
	}
	state, err := b.readPageState(ctx)
	if err != nil {
		return "", err
	}
	if err := b.checkInteractiveURL(state.URL); err != nil {
		return "", err
	}
	info, err := b.targetInfo(ctx, ref)
	if err != nil {
		return "", err
	}
	if !info.Found {
		return "", &ActionError{Code: "stale_ref", Message: "控件 " + ref + " 已不在当前页面，请重新观察。"}
	}
	if info.URL != "" {
		if err := b.checkInteractiveURL(info.URL); err != nil {
			return "", err
		}
	}
	if isSensitiveField(info) {
		return "", &ActionError{Code: "sensitive_input_blocked", Message: "该输入框可能涉及密码、验证码或支付信息，程序不会代填。"}
	}
	if info.Width <= 0 || info.Height <= 0 || info.Hit == "none" {
		return "", &ActionError{Code: "not_visible", Message: "控件 " + ref + " 当前不可见，请滚动页面或重新观察。"}
	}
	if info.Disabled {
		return "", &ActionError{Code: "disabled", Message: "控件 " + ref + " 当前不可输入。"}
	}
	if info.Hit == "covered" {
		return "", &ActionError{Code: "obscured", Message: "控件被页面上的其他内容挡住了，请先处理遮挡内容，再重新观察。"}
	}
	quoted, _ := json.Marshal(ref)
	focusJS := `(function(){` + jsCore + editableCoreJS + `
    var el=elemeFindRef(document,` + string(quoted) + `);
    if(!el) return 'missing';
    var target=elemeFindEditable(el);
    if(target){
      target.focus();
      if(target.isContentEditable){
        var range=document.createRange();
        range.selectNodeContents(target);
        var sel=getSelection();
        sel.removeAllRanges();
        sel.addRange(range);
        return 'contenteditable';
      }
      if(typeof target.select==='function'){ try{ target.select(); }catch(e){} }
      return (target.tagName||'input').toLowerCase();
    }
    if(elemeIsCustomTextbox(el) && typeof el.focus==='function'){
      el.focus();
      return 'custom';
    }
    return 'not-editable';
  })()`
	var focused string
	if err := b.run(ctx, chromedp.Evaluate(focusJS, &focused)); err != nil {
		return "", err
	}
	switch focused {
	case "missing":
		return "", &ActionError{Code: "stale_ref", Message: "控件 " + ref + " 已不在当前页面，请重新观察。"}
	case "not-editable":
		return "", &ActionError{Code: "not_editable", Message: "控件 " + ref + " 不是可输入的文本框。"}
	}
	useNativeInsert := true
	if focused == "contenteditable" || focused == "custom" {
		// Native Input.insertText handles standard inputs; for contenteditable
		// and custom controls use the safe DOM editing path first.
		escaped, _ := json.Marshal(text)
		fillJS := `(function(){` + jsCore + editableCoreJS + `
      var el=elemeFindRef(document,` + string(quoted) + `);
      if(!el) return 'missing';
      var target=elemeFindEditable(el) || (elemeIsCustomTextbox(el) ? el : null);
      if(!target) return 'not-editable';
      var val=` + string(escaped) + `;
      if(target.isContentEditable){
        target.focus();
        var range=document.createRange();
        range.selectNodeContents(target);
        var sel=getSelection();
        sel.removeAllRanges();
        sel.addRange(range);
        var ok=false;
        if(val===''){ try{ ok=document.execCommand('delete',false); }catch(e){} }
        else { try{ ok=document.execCommand('insertText',false,val); }catch(e){} }
        if(!ok){
          target.textContent=val;
          target.dispatchEvent(new Event('input',{bubbles:true,composed:true}));
        }
        return 'ok';
      }
      var proto = target instanceof HTMLInputElement ? HTMLInputElement.prototype
                : target instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype
                : null;
      if(proto){
        var desc=Object.getOwnPropertyDescriptor(proto,'value');
        if(desc && desc.set){
          desc.set.call(target,val);
          target.dispatchEvent(new Event('input',{bubbles:true,composed:true}));
          target.dispatchEvent(new Event('change',{bubbles:true,composed:true}));
          return 'ok';
        }
      }
      if('value' in target){
        try{
          target.value=val;
          target.dispatchEvent(new Event('input',{bubbles:true,composed:true}));
          target.dispatchEvent(new Event('change',{bubbles:true,composed:true}));
          return 'ok';
        }catch(e){}
      }
      return 'insert';
    })()`
		var fillResult string
		if err := b.run(ctx, chromedp.Evaluate(fillJS, &fillResult)); err != nil {
			return "", err
		}
		switch fillResult {
		case "ok":
			useNativeInsert = false
		case "insert":
			useNativeInsert = true
		case "missing":
			return "", &ActionError{Code: "stale_ref", Message: "控件 " + ref + " 已不在当前页面，请重新观察。"}
		case "not-editable":
			return "", &ActionError{Code: "not_editable", Message: "控件 " + ref + " 不是可输入的文本框。"}
		default:
			return "", &ActionError{Code: "type_failed", Message: "输入未能写入该控件，请重新观察后再试。"}
		}
	}
	if useNativeInsert {
		if text == "" {
			if err := b.run(ctx, chromedp.KeyEvent("\b")); err != nil {
				return "", err
			}
		} else if err := b.run(ctx, chromedp.ActionFunc(func(actionCtx context.Context) error {
			return input.InsertText(text).Do(actionCtx)
		})); err != nil {
			return "", err
		}
	}
	_ = b.run(ctx, chromedp.Sleep(260*time.Millisecond))
	return fmt.Sprintf("已向 %s 输入 %d 个字符。请重新观察页面确认输入结果，再点击对应提交/搜索按钮。", ref, utf8.RuneCountInString(text)), nil
}

// ScrollPage scrolls the dominant scrollable region by deltaY CSS pixels.
func (b *BrowserManager) ScrollPage(ctx context.Context, deltaY int) (string, error) {
	if deltaY == 0 {
		deltaY = 620
	}
	if deltaY > 4000 {
		deltaY = 4000
	}
	if deltaY < -4000 {
		deltaY = -4000
	}
	if err := b.ensure(ctx); err != nil {
		return "", err
	}
	script := fmt.Sprintf(`(function(){`+jsCore+`
    var all=[]; elemeAll(document,all);
    var best=null, bestArea=0;
    for(var i=0;i<all.length;i++){
      var e=all[i]; if(e.scrollHeight<=e.clientHeight+24) continue;
      var cs=elemeStyle(e); if(!cs || !/(auto|scroll)/.test(String(cs.overflowY||''))) continue;
      var r=e.getBoundingClientRect(); var area=r.width*r.height;
      if(r.width<180 || r.height<180) continue; if(area>bestArea){best=e;bestArea=area;}
    }
    var before=window.scrollY;
    if(best){best.scrollTop += %d; return JSON.stringify({container:String(best.className||best.tagName).slice(0,80),scrollTop:best.scrollTop,scrollHeight:best.scrollHeight,clientHeight:best.clientHeight});}
    window.scrollBy(0,%d);
    return JSON.stringify({container:'window',scrollTop:window.scrollY,scrollHeight:document.documentElement.scrollHeight,clientHeight:innerHeight,before:before});
  })()`, deltaY, deltaY)
	var encoded string
	if err := b.run(ctx, chromedp.Evaluate(script, &encoded)); err != nil {
		return "", err
	}
	_ = b.run(ctx, chromedp.Sleep(420*time.Millisecond))
	return encoded, nil
}
