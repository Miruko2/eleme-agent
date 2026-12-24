package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreferencesPersistAndForget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ElemeAgent", "preferences.json")
	store := NewPreferencesStore(path)

	empty, err := store.Load()
	if err != nil || empty.Default != nil {
		t.Fatalf("fresh store should be empty: %+v err=%v", empty, err)
	}
	if _, err := store.SaveDefault(SavedAddress{ID: "addr_0123456789abcdef", Title: "示例花园", Alias: "家", Tag: "常用"}, true); err != nil {
		t.Fatal(err)
	}
	// A new store simulates restarting the desktop app / starting a new MCP process.
	reloaded, err := NewPreferencesStore(path).Load()
	if err != nil || reloaded.Default == nil {
		t.Fatalf("saved address was not persisted: %+v err=%v", reloaded, err)
	}
	got := reloaded.Default
	if got.ID != "addr_0123456789abcdef" || got.Title != "示例花园" || got.Alias != "家" || got.Tag != "常用" || got.SavedAt == "" {
		t.Fatalf("unexpected saved preference: %+v", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, privateField := range []string{"13800138000", "示例路88号", "recipient", "phone"} {
		if strings.Contains(string(data), privateField) {
			t.Errorf("preference file must not copy private address data %q: %s", privateField, data)
		}
	}

	if err := store.ClearDefault(); err != nil {
		t.Fatal(err)
	}
	cleared, _ := store.Load()
	if cleared.Default != nil {
		t.Fatalf("default should be cleared, got %+v", cleared.Default)
	}
	manager := &BrowserManager{prefs: store}
	result, err := manager.ForgetSavedAddress(context.Background())
	if err != nil || result["cleared"] != false {
		t.Fatalf("clearing an already empty preference should be harmless: %#v err=%v", result, err)
	}
}

func TestAddressLabels(t *testing.T) {
	for raw, want := range map[string][2]string{
		"示例花园 3栋\n家\n林小满\n13800138000":       {"家", ""},
		"示例花园 3栋\n5楼\n林小满\n13800138000":      {"", "5楼"},
		"示例花园 3栋\n示例路旁边的门\n林小满\n13800138000": {"", "示例路旁边的门"},
		"示例花园 3栋\n林小满\n13800138000":          {"", ""},
	} {
		option := buildAddressOption(rawAddressCard{Title: "示例花园 3栋", Recipient: "林小满", Phone: "13800138000", Raw: raw}, 1)
		if got := [2]string{option.Tag, option.Detail}; got != want {
			t.Errorf("%q: tag and detail = %q, want %q", raw, got, want)
		}
	}
}

func TestAddressCardParsingAndStableID(t *testing.T) {
	raw := rawAddressCard{
		Title:     "示例花园",
		Tag:       "常用",
		Recipient: "林小满",
		Phone:     "13800138000",
		Raw:       "示例花园\n编辑\n常用\n林小满\n13800138000\n示例路88号3栋1201\n删除",
	}
	option := buildAddressOption(raw, 1)
	if !addressIDRE.MatchString(option.ID) {
		t.Fatalf("id = %q is not opaque address format", option.ID)
	}
	if option.Detail != "示例路88号3栋1201" {
		t.Errorf("detail = %q", option.Detail)
	}
	if option.RecipientMasked != "林••" || option.PhoneMasked != "138****8000" {
		t.Errorf("PII not masked: %q %q", option.RecipientMasked, option.PhoneMasked)
	}
	if option.Title != "示例花园" || option.Tag != "常用" {
		t.Errorf("label fields changed: %+v", option)
	}

	// Official pages add or remove a default/selected marker. That cosmetic
	// change must not invalidate the locally remembered address ID.
	selectedRaw := raw
	selectedRaw.Raw = "默认\n" + raw.Raw
	selected := buildAddressOption(selectedRaw, 1)
	if selected.ID != option.ID {
		t.Fatalf("cosmetic selection marker changed id: %s != %s", selected.ID, option.ID)
	}
	saved := &SavedAddress{ID: option.ID, Title: option.Title, Alias: "家"}
	options := (&BrowserManager{}).addressOptionsFromCards([]rawAddressCard{selectedRaw}, saved)
	if len(options) != 1 || !options[0].IsSavedDefault {
		t.Fatalf("saved address should be marked in official list: %+v", options)
	}

	changed := raw
	changed.Raw = "示例花园\n编辑\n常用\n林小满\n13800138000\n示例路99号5栋602\n删除"
	if buildAddressOption(changed, 1).ID == option.ID {
		t.Fatal("edited address should get a different opaque id")
	}
}

func TestAddressLineWithNameAndPhoneTogether(t *testing.T) {
	cases := []struct{ recipient, phone, line, want string }{
		{"林小满", "13800138000", "林小满 13800138000", ""},
		{"林小满", "13800138000", "林小满(先生) 138 0013 8000", ""},
		{"", "", "林小满 女士 138****8000", ""},
		{"林", "13800138000", "林荫路 5 号", "林荫路 5 号"},
		{"林小满", "13800138000", "示例路88号3栋1201 林小满 13800138000", "示例路88号3栋1201"},
	}
	for _, tc := range cases {
		if got := scrubAddressLine(tc.line, tc.recipient, tc.phone); got != tc.want {
			t.Errorf("scrubAddressLine(%q) = %q, want %q", tc.line, got, tc.want)
		}
	}
	// Without a title element the first line is used, and it is written to disk.
	option := buildAddressOption(rawAddressCard{Raw: "林小满 13800138000\n示例花园\n3栋1201"}, 1)
	if option.Title != "示例花园" {
		t.Errorf("fallback title = %q", option.Title)
	}
}

func TestPhoneAndNameMasking(t *testing.T) {
	if got := maskPhonePartial("13800138000"); got != "138****8000" {
		t.Errorf("phone mask = %q", got)
	}
	if got := maskPhonePartial("12345"); got != "12345" {
		t.Errorf("short non-phone value should remain, got %q", got)
	}
	if got := maskName("林小满"); got != "林••" || strings.Contains(got, "小满") {
		t.Errorf("name mask = %q", got)
	}
	if got := maskName("林"); got != "林*" {
		t.Errorf("single rune mask = %q", got)
	}
}
