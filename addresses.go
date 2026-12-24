package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
)

// addressTimeout is how long the official page may take to show the addresses.
const addressTimeout = 6 * time.Second

var addressIDRE = regexp.MustCompile(`^addr_[a-f0-9]{16}$`)

// addressCardsCoreJS finds the address cards. raw keeps one line per rendered
// text so that the name, phone and labels can be told apart from the address.
const addressCardsCoreJS = `
function elemeAddressCards(){
  var nodes = document.querySelectorAll('.poi-address-card-address');
  if(!nodes.length) nodes = document.querySelectorAll('.poi-address-card');
  var out = [];
  for(var i=0;i<nodes.length;i++){
    if(!elemeVisible(nodes[i])) continue;
    var raw=elemeTextOf(nodes[i]);
    if(elemeClean(raw).length>1) out.push({card:nodes[i],raw:raw});
  }
  return out;
}
`

const addressCardsJS = `(function(){` + jsCore + addressCardsCoreJS + `
  var cards=elemeAddressCards(), out=[];
  for(var i=0;i<cards.length;i++){
    var card=cards[i].card;
    function field(sel){ var el=card.querySelector(sel); return el ? elemeClean(elemeTextOf(el)) : ''; }
    var title=field('.poi-address-card__title');
    var tag=field('.poi-address-card__pretag');
    var recipient=field('.poi-address-card__name');
    var phone=field('.poi-address-card__phone');
    out.push({title:title,tag:tag,recipient:recipient,phone:phone,raw:cards[i].raw,position:i});
  }
  return JSON.stringify(out);
})()`

const openAddressBookJS = `(function(){` + jsCore + `
  var selectors=['.error-view-btn-choose','.locationWrap','.address-txt','.address-arrow'];
  for(var s=0;s<selectors.length;s++){
    var nodes=document.querySelectorAll(selectors[s]);
    for(var i=0;i<nodes.length;i++){
      if(!elemeVisible(nodes[i])) continue;
      try{ nodes[i].click(); return 'clicked:'+selectors[s]; }catch(e){}
    }
  }
  var all=[]; elemeAll(document,all);
  var words={'手动定位':1,'选择收货地址':1,'切换地址':1,'收货地址':1,'更新定位':1};
  for(var j=0;j<all.length;j++){
    var el=all[j]; if(!elemeVisible(el)) continue;
    var t=elemeClean(el.textContent||'');
    if(!words[t] || t.length>8) continue;
    var target=el;
    for(var d=0;d<4 && target.parentElement;d++){
      var tag=target.tagName||'';
      var cls=String(target.className||'');
      if(tag==='BUTTON'||tag==='A'||/btn|button|click|entry|link/i.test(cls)) break;
      target=target.parentElement;
    }
    try{ target.click(); return 'clicked:text'; }catch(e){}
  }
  return 'not-found';
})()`

// The card is clicked only if it still shows exactly the text that was matched
// against the requested address_id, in case the list changed in between.
const clickAddressCardJS = `(function(position, expected){` + jsCore + addressCardsCoreJS + `
  var found=elemeAddressCards()[position];
  if(!found) return 'missing';
  if(found.raw!==expected) return 'changed';
  var card=found.card;
  var target=card.querySelector('.poi-address-content') || card.querySelector('.poi-address-card__box') || card;
  try{ target.scrollIntoView({block:'center'}); }catch(e){}
  try{ target.click(); return 'clicked'; }catch(e){ return 'error'; }
})`

// showMoreAddressesJS opens the rest of a list that the page has cut short.
const showMoreAddressesJS = `(function(){` + jsCore + `
  var all=[], more=null; elemeAll(document,all);
  for(var i=0;i<all.length;i++) if(elemeSquash(all[i].textContent)==='查看更多地址' && elemeVisible(all[i])) more=all[i];
  if(more) more.click();
  return !!more;
})()`

// shownAddressJS reads which address the home page delivers to. It is the first
// thing on that page.
const shownAddressJS = `(function(){` + jsCore + `
  var nodes=document.querySelectorAll('.locationWrap,.address-txt');
  for(var i=0;i<nodes.length;i++){ var t=elemeVisible(nodes[i]) ? elemeSquash(elemeTextOf(nodes[i])) : ''; if(t) return t; }
  return document.body ? elemeSquash(elemeTextOf(document.body).split('\n')[0]) : '';
})()`

func (b *BrowserManager) readRawAddressCards(ctx context.Context) ([]rawAddressCard, error) {
	if err := b.ensure(ctx); err != nil {
		return nil, err
	}
	var encoded string
	if err := b.run(ctx, chromedp.Evaluate(addressCardsJS, &encoded)); err != nil {
		return nil, err
	}
	var cards []rawAddressCard
	if err := json.Unmarshal([]byte(encoded), &cards); err != nil {
		return nil, fmt.Errorf("解析官方收货地址列表失败: %w", err)
	}
	return cards, nil
}

// waitForAddressCards reads the address cards once two readings agree. The page
// draws them some time after it has opened, so an empty list is only believed
// after addressTimeout.
func (b *BrowserManager) waitForAddressCards(ctx context.Context) ([]rawAddressCard, error) {
	var previous []rawAddressCard
	for deadline := time.Now().Add(addressTimeout); ; {
		cards, err := b.readRawAddressCards(ctx)
		late := !time.Now().Before(deadline)
		var actionErr *ActionError
		if err != nil && (late || ctx.Err() != nil || asActionError(err, &actionErr)) {
			return nil, err
		}
		if err == nil && (late || len(cards) > 0 && slices.Equal(cards, previous)) {
			return cards, nil
		}
		previous = cards
		if err := b.run(ctx, chromedp.Sleep(400*time.Millisecond)); err != nil {
			return nil, err
		}
	}
}

// allAddressCards also reads the addresses that the page hides at first.
func (b *BrowserManager) allAddressCards(ctx context.Context) ([]rawAddressCard, error) {
	cards, err := b.waitForAddressCards(ctx)
	if err != nil || len(cards) == 0 {
		return cards, err
	}
	var more bool
	if err := b.run(ctx, chromedp.Evaluate(showMoreAddressesJS, &more)); err != nil {
		return nil, err
	}
	for deadline := time.Now().Add(addressTimeout / 2); more && time.Now().Before(deadline); {
		if err := b.run(ctx, chromedp.Sleep(300*time.Millisecond)); err != nil {
			return nil, err
		}
		if longer, err := b.readRawAddressCards(ctx); err == nil && len(longer) > len(cards) {
			return b.waitForAddressCards(ctx)
		}
	}
	return cards, nil
}

// ensureAddressBook opens the official address picker from the H5 home page.
// It only clicks ordinary address/location entries; login remains manual.
func (b *BrowserManager) ensureAddressBook(ctx context.Context) error {
	if err := b.ensure(ctx); err != nil {
		return err
	}
	deadline := time.Now().Add(16 * time.Second)
	lastClick := time.Time{}
	clicked := false
	navAttempted := false
	for time.Now().Before(deadline) && ctx.Err() == nil {
		state, err := b.readPageState(ctx)
		if err == nil {
			kind, _ := ClassifyPage(state.URL)
			switch kind {
			case "addresses":
				return nil
			case "login":
				if state.age() < b.openGrace { // the site can pass through this page
					time.Sleep(380 * time.Millisecond)
					continue
				}
				return &ActionError{Code: "login_required", Message: "查看或选择收货地址需要先登录。请用户在独立浏览器窗口手动登录，再重试。"}
			}
			if !clicked && (time.Since(lastClick) > 2200*time.Millisecond || lastClick.IsZero()) {
				var result string
				if err := b.run(ctx, chromedp.Evaluate(openAddressBookJS, &result)); err == nil && strings.HasPrefix(result, "clicked") {
					clicked = true
					lastClick = time.Now()
				}
			}
			// A home page can take a few seconds to finish its location attempt.
			// If the address entry still isn't visible, navigate home once more.
			if !clicked && !navAttempted && kind != "home" && time.Since(lastClick) > 2*time.Second {
				navAttempted = true
				_ = b.navigate(ctx, b.homeURL, 1700*time.Millisecond)
			} else if !clicked && !navAttempted && kind == "home" && time.Since(lastClick) > 2*time.Second && len(state.Text) < 8 {
				navAttempted = true
				_ = b.navigate(ctx, b.homeURL, 1700*time.Millisecond)
			} else if clicked && time.Since(lastClick) > 2500*time.Millisecond {
				// The click may have been on a non-interactive skeleton; allow
				// another attempt now that the page has rendered further.
				clicked = false
				lastClick = time.Now()
			}
		}
		time.Sleep(380 * time.Millisecond)
	}
	return &ActionError{Code: "address_page_unavailable", Message: "没能打开官方收货地址页。请确认独立浏览器已登录、网络正常，或在可见页面手动打开地址列表后再让 Agent 重试。"}
}

func (b *BrowserManager) addressOptionsFromCards(cards []rawAddressCard, saved *SavedAddress) []AddressOption {
	options := make([]AddressOption, 0, len(cards))
	seen := map[string]bool{}
	for _, raw := range cards {
		option := buildAddressOption(raw, len(options)+1)
		if option.ID == "" || seen[option.ID] {
			continue
		}
		seen[option.ID] = true
		if saved != nil && saved.ID == option.ID {
			option.IsSavedDefault = true
		}
		options = append(options, option)
	}
	return options
}

// ListAddresses reads the user's official saved-address cards. It never adds,
// edits or deletes an address, and never calls a private address API.
func (b *BrowserManager) ListAddresses(ctx context.Context) (*AddressList, error) {
	if err := b.ensureAddressBook(ctx); err != nil {
		return nil, err
	}
	cards, err := b.allAddressCards(ctx)
	if err != nil {
		return nil, err
	}
	saved := b.SavedAddressPreference()
	options := b.addressOptionsFromCards(cards, saved)
	list := &AddressList{
		Addresses:    options,
		SavedDefault: saved,
	}
	if len(options) == 0 {
		list.Notice = "官方地址页已打开，但当前没有读到已保存的收货地址。可以在官方页面手动新增，程序不会替你编造或创建地址。"
	} else {
		for _, option := range options {
			if option.IsSavedDefault {
				list.SavedDefaultAvailable = true
				break
			}
		}
		if saved != nil && !list.SavedDefaultAvailable {
			list.Notice = "上次用的地址已不在官方列表中（可能被删除或编辑过）。请让用户重新选择。"
		} else {
			list.Notice = "以上是官方页面当前显示的收货地址，手机号和收件人已脱敏。选择某个地址会修改官方页面的当前配送目的地，请先确认用户意图。"
		}
	}
	return list, nil
}

func normalizeForCompare(value string) string {
	return strings.Join(strings.Fields(value), "")
}

// SelectAddress picks one official saved address and remembers it on this
// machine as the one that was used last, which is the default from then on.
func (b *BrowserManager) SelectAddress(ctx context.Context, addressID, alias string) (*AddressSelectionResult, error) {
	addressID = strings.TrimSpace(addressID)
	if !addressIDRE.MatchString(addressID) {
		return nil, &ActionError{Code: "invalid_address_id", Message: "address_id 格式应类似 addr_0123456789abcdef；请先调用 eleme_list_addresses 获取。"}
	}
	if err := b.ensureAddressBook(ctx); err != nil {
		return nil, err
	}
	cards, err := b.allAddressCards(ctx)
	if err != nil {
		return nil, err
	}
	options := b.addressOptionsFromCards(cards, b.SavedAddressPreference())
	var chosen *AddressOption
	for i := range options {
		if options[i].ID == addressID {
			chosen = &options[i]
			break
		}
	}
	if chosen == nil {
		return nil, &ActionError{Code: "address_not_found", Message: "官方地址列表里已经找不到这个 address_id（地址可能被编辑、删除，或页面已刷新）。请重新调用 eleme_list_addresses，并向用户确认。"}
	}
	expected, _ := json.Marshal(chosen.raw)
	script := fmt.Sprintf("%s(%d,%s)", clickAddressCardJS, chosen.position, expected)
	var clickResult string
	if err := b.run(ctx, chromedp.Evaluate(script, &clickResult)); err != nil {
		return nil, err
	}
	if clickResult != "clicked" {
		return nil, &ActionError{Code: "address_click_failed", Message: "没能点击官方地址卡片，请重新调用 eleme_list_addresses 后再试，或在可见浏览器里手动选择。"}
	}
	head := chosen.Title
	if fields := strings.Fields(head); len(fields) > 0 {
		head = fields[0]
	}
	needle := normalizeForCompare(head)
	deadline := time.Now().Add(12 * time.Second)
	verified := false
	for time.Now().Before(deadline) && ctx.Err() == nil {
		time.Sleep(420 * time.Millisecond)
		state, err := b.readPageState(ctx)
		if err != nil {
			continue
		}
		kind, _ := ClassifyPage(state.URL)
		if kind == "login" {
			return nil, &ActionError{Code: "login_required", Message: "选择地址时跳转到了登录页。请用户手动登录后重试。"}
		}
		if kind == "addresses" {
			continue
		}
		if needle != "" && strings.Contains(normalizeForCompare(state.Text), needle) && len(strings.TrimSpace(state.Text)) > 10 {
			verified = true
			break
		}
		if time.Since(deadline.Add(-12*time.Second)) > 9*time.Second && needle == "" {
			verified = true
			break
		}
	}
	if !verified {
		return nil, &ActionError{Code: "address_selection_unverified", Message: "点击了地址卡片，但没能在官方页面上确认已切换到该地址。请重新观察或列出地址。"}
	}
	prefs, err := b.prefs.SaveDefault(chosen.saved(alias), true)
	if err != nil {
		return nil, fmt.Errorf("地址已切换，但写入本机偏好失败: %w", err)
	}
	result := &AddressSelectionResult{
		Selected:     *chosen,
		SavedDefault: prefs.Default,
		Notice:       "已在官方页面选好这个收货地址，并在这台电脑上记为“上次用的地址”，以后打开饿了么会自动用它。",
	}
	if tracker, err := b.Tracker(ctx); err == nil {
		result.Tracker = tracker
	}
	return result, nil
}

// ApplySavedAddress selects the address that was used last in the official
// address picker.
func (b *BrowserManager) ApplySavedAddress(ctx context.Context) (*AddressSelectionResult, error) {
	saved := b.SavedAddressPreference()
	if saved == nil {
		return nil, &ActionError{Code: "no_saved_address", Message: "本机还没有用过的收货地址。请先问用户要送到哪里，用 eleme_list_addresses 查看官方地址，再用 eleme_select_address 选择；用户也可以自己在桌面看板上选。"}
	}
	result, err := b.SelectAddress(ctx, saved.ID, "")
	if err != nil {
		var actionErr *ActionError
		if ok := asActionError(err, &actionErr); ok && actionErr.Code == "address_not_found" {
			return nil, &ActionError{Code: "saved_address_unavailable", Message: "上次用的地址已不在官方地址列表中（可能被删除或编辑过）。请重新列出地址并请用户选择。"}
		}
		return nil, err
	}
	result.Notice = "已在官方页面选好上次用的收货地址。"
	return result, nil
}

// OpenHome opens the home page and sets it to the address that was used last.
// The official page forgets its address, and one that it guesses from the
// location could be anywhere.
func (b *BrowserManager) OpenHome(ctx context.Context) (*Tracker, error) {
	if err := b.OpenEleme(ctx); err != nil {
		return nil, err
	}
	notice, err := b.useLastAddress(ctx)
	if err != nil {
		return nil, err
	}
	tracker, err := b.Tracker(ctx)
	if err == nil && notice != "" && !tracker.LoginRequired {
		tracker.Notice = notice
	}
	return tracker, err
}

func (b *BrowserManager) useLastAddress(ctx context.Context) (notice string, err error) {
	prefs, err := b.prefs.Load()
	if err != nil || prefs.Default == nil {
		return "", nil
	}
	label := "“" + cleanSavedAlias(prefs.Default.Alias, prefs.Default.Title) + "”"
	if prefs.Applied == prefs.Default.ID && b.homeDeliversTo(ctx, prefs.Default.Title) {
		return "收货地址是上次用的" + label + "。", nil
	}
	if state, err := b.readPageStateRetry(ctx); err != nil {
		return "", err
	} else if kind, _ := ClassifyPage(state.URL); kind != "home" {
		return "", nil // most likely the login page
	}
	_, err = b.ApplySavedAddress(ctx)
	if err == nil {
		return "收货地址已自动选为上次用的" + label + "。", nil
	}
	if ctx.Err() != nil || isTerminalTrackerErr(err) || isPaymentOpen(err) {
		return "", err
	}
	if state, readErr := b.readPageState(ctx); readErr == nil {
		if kind, _ := ClassifyPage(state.URL); kind == "addresses" {
			_ = b.OpenEleme(ctx)
		}
	}
	return "没能自动选好上次用的收货地址" + label + "，下单前请先选地址。原因：" + err.Error(), nil
}

// homeDeliversTo gives the home page a moment to show its address.
func (b *BrowserManager) homeDeliversTo(ctx context.Context, title string) bool {
	for range 6 {
		var shown string
		if err := b.run(ctx, chromedp.Evaluate(shownAddressJS, &shown)); err != nil {
			return false
		}
		if strings.Contains(normalizeForCompare(shown), normalizeForCompare(title)) {
			return true
		}
		if err := b.run(ctx, chromedp.Sleep(400*time.Millisecond)); err != nil {
			return false
		}
	}
	return false
}

func asActionError(err error, target **ActionError) bool {
	if err == nil {
		return false
	}
	if typed, ok := err.(*ActionError); ok {
		*target = typed
		return true
	}
	return false
}

// ForgetSavedAddress clears only the local preference. Official Ele.me
// addresses and the current page selection are left untouched.
func (b *BrowserManager) ForgetSavedAddress(_ context.Context) (map[string]any, error) {
	existed := b.SavedAddressPreference() != nil
	if err := b.prefs.ClearDefault(); err != nil {
		return nil, err
	}
	return map[string]any{
		"cleared":       existed,
		"saved_default": nil,
		"message":       "仅清除本机记住的“上次用的地址”；没有删除或修改饿了么账号里的地址，也没有更改当前页面已选的配送地址。",
	}, nil
}
