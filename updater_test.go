package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCompareSemver(t *testing.T) {
	cases := []struct {
		a, b   string
		want   int
		wantOK bool
	}{
		{"v0.4.2", "v0.4.1", 1, true},
		{"0.10.0", "0.9.9", 1, true},
		{"v1.0.0", "v0.99.99", 1, true},
		{"v0.4.2", "0.4.2", 0, true},
		{"v0.4.1", "v0.4.2", -1, true},
		{"v0.4.2-beta.1", "v0.4.1", 0, false},
		{"latest", "v0.4.1", 0, false},
		{"0.4", "0.4.0", 0, false},
	}
	for _, tc := range cases {
		got, ok := compareSemver(tc.a, tc.b)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("compareSemver(%q, %q) = (%d, %v), want (%d, %v)", tc.a, tc.b, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestParseSHA256ForAsset(t *testing.T) {
	want := strings.Repeat("ab", 32)
	other := strings.Repeat("cd", 32)

	sums := other + "  other.zip\n" + strings.ToUpper(want) + " *eleme-agent.exe\n"
	if got := parseSHA256ForAsset(sums, "eleme-agent.exe"); got != want {
		t.Errorf("SHA256SUMS parse = %q, want %q", got, want)
	}
	if got := parseSHA256ForAsset(want+"\n", "eleme-agent.exe"); got != want {
		t.Errorf("bare digest parse = %q, want %q", got, want)
	}
	notes := "### 校验信息\n- `eleme-agent.exe` (Windows x64) SHA-256: `" + want + "`\n"
	if got := parseSHA256ForAsset(notes, "eleme-agent.exe"); got != want {
		t.Errorf("release notes parse = %q, want %q", got, want)
	}
	if got := parseSHA256ForAsset("no hash here", "eleme-agent.exe"); got != "" {
		t.Errorf("unexpected digest = %q", got)
	}
}

func TestAllowedUpdateURLs(t *testing.T) {
	allowed := []string{
		"https://api.github.com/repos/Miruko2/eleme-agent/releases/latest",
		"https://github.com/Miruko2/eleme-agent/releases/download/v0.4.2/eleme-agent.exe",
		"https://release-assets.githubusercontent.com/github-production-release-asset/123/abc",
		"https://objects.githubusercontent.com/github-production-release-asset/123/abc",
	}
	for _, raw := range allowed {
		if !isAllowedUpdateURL(raw, false) {
			t.Errorf("expected allowed URL: %s", raw)
		}
	}
	blocked := []string{
		"http://github.com/Miruko2/eleme-agent/releases/download/v0.4.2/eleme-agent.exe",
		"https://evil.example.com/eleme-agent.exe",
		"https://github.com.evil.com/eleme-agent.exe",
		"file:///C:/Windows/cmd.exe",
	}
	for _, raw := range blocked {
		if isAllowedUpdateURL(raw, false) {
			t.Errorf("expected blocked URL: %s", raw)
		}
	}
	if !isAllowedReleasePageURL("https://github.com/Miruko2/eleme-agent/releases/tag/v0.4.2") {
		t.Error("expected official release page allowed")
	}
	if isAllowedReleasePageURL("https://github.com/someone/else/releases") {
		t.Error("other repo release page should not be allowed")
	}
}

func TestUpdaterCheckAndApplyHappyPath(t *testing.T) {
	newBinary := append([]byte("MZ"), []byte(strings.Repeat("NEW-RELEASE-PAYLOAD", 1024))...)
	sum := sha256.Sum256(newBinary)
	digest := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.4.3",
				HTMLURL: srv.URL + "/releases/tag/v0.4.3",
				Body:    "## v0.4.3\n- 修复若干问题\n- 优化灵动岛体验",
				Assets: []githubReleaseAsset{
					{Name: "eleme-agent.exe", Size: int64(len(newBinary)), BrowserDownloadURL: srv.URL + "/download"},
					{Name: "SHA256SUMS.txt", BrowserDownloadURL: srv.URL + "/sums"},
				},
			})
		case "/sums":
			fmt.Fprintf(w, "%s  eleme-agent.exe\n", digest)
		case "/download":
			http.Redirect(w, r, "/cdn/eleme-agent.exe", http.StatusFound)
		case "/cdn/eleme-agent.exe":
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(newBinary)))
			_, _ = w.Write(newBinary)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	exePath := filepath.Join(dir, "eleme-agent.exe")
	if err := os.WriteFile(exePath, []byte("MZ-OLD-BINARY"), 0o755); err != nil {
		t.Fatal(err)
	}

	var relaunchedExe string
	var relaunchedArgs []string
	var seenStates []string

	u := newAppUpdater("0.4.2", func(st UpdateStatus) {
		seenStates = append(seenStates, st.State)
	})
	u.apiURL = srv.URL + "/latest"
	u.releasesPageURL = srv.URL + "/releases"
	u.allowTestHosts = true
	u.goos = "windows"
	u.exePath = func() (string, error) { return exePath, nil }
	u.relaunch = func(exe string, args []string) error {
		relaunchedExe = exe
		relaunchedArgs = append([]string(nil), args...)
		return nil
	}

	status, err := u.Check(context.Background(), false)
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !status.Available || !status.CanAutoApply || status.LatestVersion != "v0.4.3" || status.State != "available" {
		t.Fatalf("unexpected check status: %+v", status)
	}

	applied, err := u.Apply(context.Background(), []string{dashboardFlagIsland, dashboardFlagAutoTrack})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if applied.State != "restarting" {
		t.Fatalf("applied state = %q, want restarting", applied.State)
	}

	gotBytes, err := os.ReadFile(exePath)
	if err != nil || string(gotBytes) != string(newBinary) {
		t.Fatalf("replaced binary mismatch: len=%d err=%v", len(gotBytes), err)
	}
	oldBytes, err := os.ReadFile(exePath + ".old")
	if err != nil || string(oldBytes) != "MZ-OLD-BINARY" {
		t.Fatalf("backup binary mismatch: %q err=%v", string(oldBytes), err)
	}
	if relaunchedExe != exePath {
		t.Errorf("relaunchedExe = %q, want %q", relaunchedExe, exePath)
	}
	wantArgs := []string{fmt.Sprintf("%s%d", updateFlagWaitPID, os.Getpid()), dashboardFlagIsland, dashboardFlagAutoTrack}
	if !reflect.DeepEqual(relaunchedArgs, wantArgs) {
		t.Errorf("relaunchedArgs = %v, want %v", relaunchedArgs, wantArgs)
	}
	if parseWaitPIDFlag(relaunchedArgs) != os.Getpid() {
		t.Errorf("parseWaitPIDFlag(%v) != %d", relaunchedArgs, os.Getpid())
	}
	for _, wantState := range []string{"available", "downloading", "verifying", "applying", "restarting"} {
		found := false
		for _, s := range seenStates {
			if s == wantState {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("state %q missing from transitions %v", wantState, seenStates)
		}
	}

	// Next launch cleans up .old and stray update tmp files.
	_ = os.WriteFile(filepath.Join(dir, ".eleme-agent-update-leftover.tmp"), []byte("x"), 0o600)
	cleanupOldExecutables(exePath)
	if _, err := os.Stat(exePath + ".old"); !os.IsNotExist(err) {
		t.Errorf(".old backup was not cleaned up")
	}
	if _, err := os.Stat(filepath.Join(dir, ".eleme-agent-update-leftover.tmp")); !os.IsNotExist(err) {
		t.Errorf("stale temp file was not cleaned up")
	}
}

func TestUpdaterRejectsBadSHAAndBadBinary(t *testing.T) {
	badBinary := []byte("MZ-TAMPERED-PAYLOAD")
	expected := strings.Repeat("0", 64)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.5.0",
				HTMLURL: srv.URL + "/releases/tag/v0.5.0",
				Body:    "- `eleme-agent.exe` SHA-256: `" + expected + "`",
				Assets:  []githubReleaseAsset{{Name: "eleme-agent.exe", BrowserDownloadURL: srv.URL + "/download"}},
			})
		case "/download":
			_, _ = w.Write(badBinary)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	exePath := filepath.Join(dir, "eleme-agent.exe")
	if err := os.WriteFile(exePath, []byte("MZ-ORIGINAL"), 0o755); err != nil {
		t.Fatal(err)
	}

	relaunched := false
	u := newAppUpdater("0.4.2", nil)
	u.apiURL = srv.URL + "/latest"
	u.allowTestHosts = true
	u.goos = "windows"
	u.exePath = func() (string, error) { return exePath, nil }
	u.relaunch = func(string, []string) error { relaunched = true; return nil }

	status, err := u.Apply(context.Background(), nil)
	if err == nil || status.State != "error" || !strings.Contains(status.Error, "SHA-256") {
		t.Fatalf("expected SHA-256 mismatch error, got status=%+v err=%v", status, err)
	}
	if relaunched {
		t.Fatal("must not relaunch on SHA-256 mismatch")
	}
	got, _ := os.ReadFile(exePath)
	if string(got) != "MZ-ORIGINAL" {
		t.Fatalf("original executable was modified: %q", string(got))
	}

	// Non-PE payload with matching SHA-256 must still be rejected on Windows.
	nonPE := []byte("<html>not an exe</html>")
	sum := sha256.Sum256(nonPE)
	expected = hex.EncodeToString(sum[:])
	badBinary = nonPE
	status, err = u.Apply(context.Background(), nil)
	if err == nil || !strings.Contains(status.Error, "Windows 程序") {
		t.Fatalf("expected non-MZ rejection, got status=%+v err=%v", status, err)
	}
}

func TestUpdaterSilentBackgroundFailureAndDisableEnv(t *testing.T) {
	u := newAppUpdater("0.4.2", nil)
	u.apiURL = "http://127.0.0.1:1/unreachable"
	u.allowTestHosts = true

	// Background check fails silently without entering error state.
	st, err := u.Check(context.Background(), false)
	if err == nil || st.State != "idle" {
		t.Fatalf("background failure should stay idle, got %+v err=%v", st, err)
	}

	// Manual check surfaces error to the user.
	st, err = u.Check(context.Background(), true)
	if err == nil || st.State != "error" || !st.Manual {
		t.Fatalf("manual failure should report error, got %+v err=%v", st, err)
	}

	// Disable env skips automatic background check without error.
	t.Setenv(updateDisabledEnv, "1")
	u2 := newAppUpdater("0.4.2", nil)
	u2.apiURL = "http://127.0.0.1:1/unreachable"
	u2.allowTestHosts = true
	st, err = u2.Check(context.Background(), false)
	if err != nil || st.State != "idle" {
		t.Fatalf("disabled background check should be no-op, got %+v err=%v", st, err)
	}
}
