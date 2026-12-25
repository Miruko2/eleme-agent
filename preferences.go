package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SavedAddress is deliberately small: the local preference remembers which
// official saved address was used last, not a copy of the phone number,
// coordinates, or door number. The opaque ID is derived from the official
// card's visible fields and is only meaningful on this machine.
type SavedAddress struct {
	ID      string `json:"address_id"`
	Title   string `json:"title"`
	Alias   string `json:"alias,omitempty"`
	Tag     string `json:"tag,omitempty"`
	SavedAt string `json:"saved_at"`
}

type AddressPreferences struct {
	Version    int           `json:"version"`
	Default    *SavedAddress `json:"default_address,omitempty"` // the address that was used last
	Applied    string        `json:"applied_address,omitempty"` // ID of the one last selected on the official page
	AlertM     int           `json:"alert_within_m,omitempty"`  // notify when the rider is this close; 0 is off
	WindowMode string        `json:"window_mode,omitempty"`     // "dashboard" or "island"
	IslandDock string        `json:"island_dock,omitempty"`     // "left" or "right" when the island stands at an edge
	OrderNote  string        `json:"order_note,omitempty"`      // what the user wants written on their orders
	UpdatedAt  string        `json:"updated_at,omitempty"`
}

type PreferencesStore struct {
	path string
}

func defaultPreferencesPath() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "ElemeAgent", "preferences.json"), nil
}

func NewPreferencesStore(path string) *PreferencesStore {
	return &PreferencesStore{path: path}
}

func (s *PreferencesStore) Load() (*AddressPreferences, error) {
	empty := &AddressPreferences{Version: 1}
	if s == nil || s.path == "" {
		return empty, nil
	}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	var prefs AddressPreferences
	if err := json.Unmarshal(data, &prefs); err != nil {
		return empty, err
	}
	if prefs.Version == 0 {
		prefs.Version = 1
	}
	return &prefs, nil
}

func (s *PreferencesStore) write(prefs *AddressPreferences) error {
	if s == nil || s.path == "" {
		return errors.New("没有可用的配置存储路径")
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	prefs.Version = 1
	data, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// SaveDefault remembers the address that was used last. applied tells whether it
// is also selected on the official page already.
func (s *PreferencesStore) SaveDefault(address SavedAddress, applied bool) (*AddressPreferences, error) {
	prefs, err := s.Load()
	if err != nil {
		return nil, err
	}
	if address.Alias == "" && prefs.Default != nil && prefs.Default.ID == address.ID {
		address.Alias = prefs.Default.Alias
	}
	if applied {
		prefs.Applied = address.ID
	}
	address.Title = truncateRunes(strings.TrimSpace(address.Title), 80)
	address.Alias = truncateRunes(strings.TrimSpace(address.Alias), 32)
	address.Tag = truncateRunes(strings.TrimSpace(address.Tag), 24)
	address.SavedAt = nowRFC3339()
	prefs.Default = &address
	prefs.UpdatedAt = address.SavedAt
	if err := s.write(prefs); err != nil {
		return nil, err
	}
	return prefs, nil
}

func (s *PreferencesStore) SaveAlertDistance(metres int) error {
	prefs, err := s.Load()
	if err != nil {
		return err
	}
	prefs.AlertM = metres
	prefs.UpdatedAt = nowRFC3339()
	return s.write(prefs)
}

func (s *PreferencesStore) SaveWindowMode(mode string) error {
	prefs, err := s.Load()
	if err != nil {
		return err
	}
	prefs.WindowMode = normalizeSavedWindowMode(mode)
	prefs.UpdatedAt = nowRFC3339()
	return s.write(prefs)
}

func (s *PreferencesStore) SaveIslandDock(edge string) error {
	prefs, err := s.Load()
	if err != nil || prefs.IslandDock == edge {
		return err
	}
	prefs.IslandDock = edge
	prefs.UpdatedAt = nowRFC3339()
	return s.write(prefs)
}

func (s *PreferencesStore) SaveOrderNote(note string) error {
	prefs, err := s.Load()
	if err != nil {
		return err
	}
	prefs.OrderNote = note
	prefs.UpdatedAt = nowRFC3339()
	return s.write(prefs)
}

func normalizeSavedWindowMode(mode string) string {
	if isIslandMode(strings.ToLower(strings.TrimSpace(mode))) {
		return windowModeIsland
	}
	return windowModeDashboard
}

func (s *PreferencesStore) ClearDefault() error {
	prefs, err := s.Load()
	if err != nil {
		return err
	}
	if prefs.Default == nil {
		return nil
	}
	prefs.Default, prefs.Applied = nil, ""
	prefs.UpdatedAt = nowRFC3339()
	return s.write(prefs)
}

// SavedAddressPreference returns a copy of the remembered default, or nil when
// none has been saved. A corrupt file never prevents the tracker from running.
func (b *BrowserManager) SavedAddressPreference() *SavedAddress {
	if b == nil || b.prefs == nil {
		return nil
	}
	prefs, err := b.prefs.Load()
	if err != nil || prefs.Default == nil {
		return nil
	}
	copyValue := *prefs.Default
	return &copyValue
}

func (b *BrowserManager) GetSavedAddress(_ context.Context) (*SavedAddress, error) {
	return b.SavedAddressPreference(), nil
}

// AddressOption is an official address currently rendered by Ele.me. Only the
// phone and recipient are masked in the structured view; the delivery detail is
// kept so the user/agent can distinguish e.g. home from office.
type AddressOption struct {
	ID              string `json:"address_id"`
	Index           int    `json:"index"`
	Title           string `json:"title"`
	Tag             string `json:"tag,omitempty"`
	RecipientMasked string `json:"recipient_masked,omitempty"`
	PhoneMasked     string `json:"phone_masked,omitempty"`
	Detail          string `json:"detail"`
	IsSavedDefault  bool   `json:"is_saved_default"`

	// position and raw identify the card on the page. They are not exported:
	// raw contains the unmasked name and phone number.
	position int
	raw      string
}

// saved is what this machine remembers of an address. The official title ends in
// the door number, which is left out.
func (o AddressOption) saved(alias string) SavedAddress {
	title := o.Title
	if words := strings.Fields(title); len(words) > 0 {
		title = words[0]
	}
	return SavedAddress{ID: o.ID, Title: title, Alias: strings.TrimSpace(alias), Tag: o.Tag}
}

// AddressList is returned by eleme_list_addresses.
type AddressList struct {
	Addresses             []AddressOption `json:"addresses"`
	SavedDefault          *SavedAddress   `json:"saved_default"`
	SavedDefaultAvailable bool            `json:"saved_default_available"`
	Notice                string          `json:"notice,omitempty"`
}

// AddressSelectionResult is returned after clicking an official saved address.
type AddressSelectionResult struct {
	Selected     AddressOption `json:"selected"`
	SavedDefault *SavedAddress `json:"saved_default"`
	Tracker      *Tracker      `json:"tracker,omitempty"`
	Notice       string        `json:"notice,omitempty"`
}

type rawAddressCard struct {
	Title     string `json:"title"`
	Tag       string `json:"tag"`
	Recipient string `json:"recipient"`
	Phone     string `json:"phone"`
	Raw       string `json:"raw"`
	Position  int    `json:"position"`
}

func maskPhonePartial(value string) string {
	digits := []rune(strings.TrimSpace(value))
	if len(digits) < 7 {
		return strings.TrimSpace(value)
	}
	var b strings.Builder
	b.WriteString(string(digits[:3]))
	b.WriteString("****")
	b.WriteString(string(digits[len(digits)-4:]))
	return b.String()
}

func maskName(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	runes := []rune(value)
	if len(runes) == 1 {
		return string(runes[0]) + "*"
	}
	return string(runes[0]) + strings.Repeat("•", len(runes)-1)
}

var addressNoiseLines = map[string]bool{
	"编辑": true, "删除": true, "默认": true, "默认地址": true, "设为默认": true, "设为默认地址": true,
	"已设为默认": true, "已默认": true, "常用": true, "标签": true, "新增收货地址": true, "新增地址": true,
	"选择收货地址": true, "地址管理": true, "更多": true, "完成": true, "保存": true,
}

var (
	addressPhoneRE = regexp.MustCompile(`(?:\+?86[\s-]?)?1[3-9]\d[\s-]?[\d*]{4}[\s-]?[\d*]{4}`)
	honorificRE    = regexp.MustCompile(`^[（(]?(先生|女士|小姐)[)）]?$`)
)

// scrubAddressLine removes the recipient's name and phone number from one line
// of an address card. They usually have their own elements, but some layouts
// put "name phone" in a single text.
func scrubAddressLine(line, recipient, phone string) string {
	before := line
	if phone != "" {
		line = strings.ReplaceAll(line, phone, " ")
	}
	line = addressPhoneRE.ReplaceAllString(line, " ")
	hadPhone := line != before
	if hadPhone && recipient != "" {
		line = strings.ReplaceAll(line, recipient, " ")
	}
	kept := strings.Fields(line)
	if recipient != "" || hadPhone {
		out := kept[:0]
		for _, word := range kept {
			if word == recipient || honorificRE.MatchString(word) {
				continue
			}
			if name := strings.TrimPrefix(word, recipient); recipient != "" && name != word && honorificRE.MatchString(name) {
				continue
			}
			out = append(out, word)
		}
		kept = out
	}
	line = strings.Join(kept, " ")
	// The page did not say what the recipient is called, but a few characters
	// next to a phone number are a name.
	if hadPhone && recipient == "" && utf8.RuneCountInString(line) <= 8 {
		return ""
	}
	return line
}

// addressLines returns the lines that describe the place itself, without the
// title, name, phone number, tag and button labels.
func addressLines(card rawAddressCard) []string {
	var out []string
	skip := map[string]bool{"": true, card.Title: true, card.Tag: true, card.Recipient: true, card.Phone: true}
	for _, line := range normalizeLines(card.Raw) {
		if skip[line] || addressNoiseLines[line] {
			continue
		}
		// Some H5 versions put the edit/delete labels in the same line.
		line = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(line, "编辑"), "删除"))
		line = scrubAddressLine(line, card.Recipient, card.Phone)
		if skip[line] || addressNoiseLines[line] {
			continue
		}
		out = append(out, line)
	}
	return out
}

func buildAddressOption(card rawAddressCard, index int) AddressOption {
	card.Title = strings.TrimSpace(card.Title)
	card.Tag = strings.TrimSpace(card.Tag)
	card.Recipient = strings.TrimSpace(card.Recipient)
	card.Phone = strings.TrimSpace(card.Phone)
	card.Title = scrubAddressLine(card.Title, card.Recipient, card.Phone)
	if card.Title == "" {
		if lines := addressLines(card); len(lines) > 0 {
			card.Title = lines[0]
		}
	}
	lines := addressLines(card)

	// Fingerprint only stable semantic fields, excluding selection indicators,
	// edit/delete labels and tags that can change when a default is applied.
	stable := append([]string{card.Title, card.Recipient, card.Phone}, lines...)
	key := strings.ToLower(strings.Join(strings.Fields(strings.Join(stable, "|")), ""))
	sum := sha256.Sum256([]byte(key))
	id := "addr_" + hex.EncodeToString(sum[:8])
	// The user's own label for an address, such as 家, comes without a field name.
	detail := strings.Join(lines, " ")
	if card.Tag == "" && utf8.RuneCountInString(detail) <= 4 && !strings.ContainsFunc(detail, unicode.IsDigit) {
		card.Tag, detail = detail, ""
	}
	return AddressOption{
		ID:              id,
		Index:           index,
		Title:           truncateRunes(card.Title, 80),
		Tag:             truncateRunes(card.Tag, 24),
		RecipientMasked: maskName(card.Recipient),
		PhoneMasked:     maskPhonePartial(card.Phone),
		Detail:          truncateRunes(detail, 180),
		position:        card.Position,
		raw:             card.Raw,
	}
}

func hasVisibleRune(value string) bool {
	for _, r := range value {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func cleanSavedAlias(alias, title string) string {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return title
	}
	if utf8.RuneCountInString(alias) > 32 {
		return string([]rune(alias)[:32])
	}
	return alias
}
