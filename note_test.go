package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestOrderNoteIsCleanedAndKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	a := &App{browser: &BrowserManager{prefs: NewPreferencesStore(path)}}
	for raw, want := range map[string]string{
		"  少冰、\n放门口\t ": "少冰、 放门口",
		"不要香菜\x00":      "不要香菜",
		"":              "",
	} {
		if got, err := a.SetOrderNote(raw); err != nil || got != want {
			t.Errorf("SetOrderNote(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	if _, err := a.SetOrderNote("放门口"); err != nil {
		t.Fatal(err)
	}
	for _, refused := range []string{"到了打 138 0013 8000", "+86 13800138000", strings.Repeat("辣", maxOrderNoteRunes+1)} {
		if _, err := a.SetOrderNote(refused); err == nil {
			t.Errorf("SetOrderNote(%q) was accepted", refused)
		}
	}
	// A new store stands for the MCP process, which reads what the dashboard wrote.
	agent := &BrowserManager{prefs: NewPreferencesStore(path)}
	if got := agent.OrderNote(); got != "放门口" {
		t.Errorf("note after refused changes = %q, want 放门口", got)
	}
}

func TestCheckoutWithoutTheNoteIsPointedOut(t *testing.T) {
	t.Parallel()
	site, b := startFake(t)
	ctx := context.Background()
	b.raiseWindow = func(uint32, bool) bool { return true }
	// Real checkout pages show the note far below what Tracker.PageText keeps.
	site.set("/checkout/index", "<div>确认订单</div><div>"+strings.Repeat("菜品 ", 900)+"</div><div>备注</div><div>放门口，少冰</div><button>提交订单</button>")
	b.mustOpen(t, site.url("/checkout/index"))
	handOver := func(note string) (*Tracker, string) {
		t.Helper()
		if err := b.prefs.SaveOrderNote(note); err != nil {
			t.Fatal(err)
		}
		tracker, err := b.HandOverPayment(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return tracker, b.noteWarning(ctx, tracker)
	}
	if tracker, warning := handOver("少冰、放门口"); warning != "" || tracker.OrderNote != "少冰、放门口" {
		t.Errorf("note on the page: warning %q, order_note %q", warning, tracker.OrderNote)
	}
	if _, warning := handOver("放门口、不要香菜"); !strings.Contains(warning, "放门口、不要香菜") {
		t.Errorf("a missing phrase is not pointed out: %q", warning)
	}
	if _, warning := handOver(""); warning != "" {
		t.Errorf("no note, but warned: %q", warning)
	}
}
