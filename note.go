package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The user can leave a note on the dashboard, such as 少冰、放门口. The agent
// reads it and writes it on the checkout page; the program never types it there
// itself.

// maxOrderNoteRunes keeps the note short enough for a takeout order.
const maxOrderNoteRunes = 60

// cleanOrderNote makes what the user typed into the one line that goes on an order.
func cleanOrderNote(note string) (string, error) {
	note = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, note)
	note = strings.Join(strings.Fields(note), " ")
	if addressPhoneRE.MatchString(note) {
		return "", errors.New("备注里不要写手机号，本机不保存手机号")
	}
	if utf8.RuneCountInString(note) > maxOrderNoteRunes {
		return "", fmt.Errorf("备注最多 %d 个字", maxOrderNoteRunes)
	}
	return note, nil
}

// OrderNote is the note set on the dashboard, or "" for none.
func (b *BrowserManager) OrderNote() string {
	if b == nil || b.prefs == nil {
		return ""
	}
	prefs, err := b.prefs.Load()
	if err != nil {
		return ""
	}
	return prefs.OrderNote
}

// noteWarning is not empty when the checkout page does not show the note.
func (b *BrowserManager) noteWarning(ctx context.Context, checkout *Tracker) string {
	note := b.OrderNote()
	if note == "" || checkout.PageKind != "checkout" {
		return ""
	}
	// Tracker.PageText is cut short, and the note row is near the bottom.
	if state, err := b.readPageStateMode(ctx, false); err == nil && showsNote(state.Text, note) {
		return ""
	}
	return "结算页上没有看到用户在看板上设置的备注“" + note + "”。请先写进结算页的备注，确认显示后再请用户付款。"
}

// showsNote accepts the phrases of a note in any order and punctuation.
func showsNote(page, note string) bool {
	page = normalizeForCompare(page)
	separator := func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("，,、；;。！!", r) }
	for _, phrase := range strings.FieldsFunc(note, separator) {
		if !strings.Contains(page, phrase) {
			return false
		}
	}
	return true
}

// GetOrderNote returns the note that goes on the user's orders.
func (a *App) GetOrderNote() string {
	return a.browser.OrderNote()
}

// SetOrderNote remembers the note and returns it as it was saved; "" clears it.
func (a *App) SetOrderNote(note string) (string, error) {
	clean, err := cleanOrderNote(note)
	if err != nil {
		return "", err
	}
	return clean, a.browser.prefs.SaveOrderNote(clean)
}
