package dy

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"douyin/internal/sign"
)

func TestVerifyStatePersistsAcrossRestartsAndIsolatesAccounts(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	baseNow := time.Now()
	now := baseNow

	startClient := func() *Client {
		c, err := NewAt(dir, &http.Transport{})
		if err != nil {
			t.Fatal(err)
		}
		c.nowFunc = func() time.Time { return now }
		_ = c.ReloadCookies()
		return c
	}

	c1 := startClient()
	if c1.RepliesOnPage() {
		t.Fatal("fresh profile must not start in onPage mode")
	}
	future := baseNow.Add(48 * time.Hour).Unix()
	if err := c1.SaveCookies([]Cookie{
		{Name: "sessionid", Value: "sess_user_1", Domain: ".douyin.com", Path: "/", Expires: future},
		{Name: "s_v_web_id", Value: "verify_fp_persisted_1", Domain: "www.douyin.com", Path: "/", Expires: future},
		{Name: "msToken", Value: "ms_persisted_1", Domain: ".douyin.com", Path: "/", Expires: future},
	}); err != nil {
		t.Fatal(err)
	}
	c1.KeepReplyPage()
	if !c1.RepliesOnPage() {
		t.Fatal("KeepReplyPage should enable RepliesOnPage")
	}

	// Simulate app restart 5 days later (within the unified 7-day verification & token window).
	now = baseNow.Add(5 * 24 * time.Hour)
	c2 := startClient()
	if !c2.RepliesOnPage() {
		t.Fatal("RepliesOnPage should remain active 5 days later across app restart")
	}

	// Simulate cookies.json missing s_v_web_id on reload: verify-state.json must backfill verifyFp.
	if err := c2.SaveCookies([]Cookie{
		{Name: "sessionid", Value: "sess_user_1", Domain: ".douyin.com", Path: "/", Expires: future},
	}); err != nil {
		t.Fatal(err)
	}
	c3 := startClient()
	if got := c3.cookies().verifyFp; got != "verify_fp_persisted_1" {
		t.Fatalf("expected verifyFp backfilled from verify-state.json, got %q", got)
	}

	// Switching to another account must clear the previous account's verify window.
	if err := c3.SaveCookies([]Cookie{
		{Name: "sessionid", Value: "sess_user_2", Domain: ".douyin.com", Path: "/", Expires: future},
	}); err != nil {
		t.Fatal(err)
	}
	if c3.RepliesOnPage() {
		t.Fatal("switching accounts must clear previous account's RepliesOnPage state")
	}
}

func TestAbsorbResponseCookiesPersistsRenewedTokensNeverDropsSession(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Now()
	future := now.Add(24 * time.Hour).Unix()

	tr := funcRT(func(r *http.Request) (*http.Response, error) {
		h := http.Header{}
		// Server rotates msToken & s_v_web_id, and tries sending an empty/expired sessionid (which must be ignored!).
		h.Add("Set-Cookie", "msToken=fresh_ms_token_999; Path=/; Domain=.douyin.com; Max-Age=86400")
		h.Add("Set-Cookie", "s_v_web_id=verify_fresh_fp_888; Path=/; Domain=www.douyin.com; Max-Age=86400")
		h.Add("Set-Cookie", "sessionid=; Path=/; Domain=.douyin.com; Max-Age=-1")
		return &http.Response{
			StatusCode: 200,
			Status:     "200 OK",
			Header:     h,
			Body:       io.NopCloser(strings.NewReader(`{"status_code":0,"user":{"sec_uid":"sec_1","nickname":"Xiaoxi"}}`)),
		}, nil
	})
	c := &Client{
		http:      &http.Client{Transport: tr},
		signer:    sign.New(ua),
		configDir: dir,
	}
	if err := c.SaveCookies([]Cookie{
		{Name: "sessionid", Value: "live_sess_abc", Domain: ".douyin.com", Path: "/", Expires: future, LocalWeb: true},
		{Name: "msToken", Value: "old_ms", Domain: ".douyin.com", Path: "/", Expires: future},
	}); err != nil {
		t.Fatal(err)
	}

	u, err := c.Self()
	if err != nil || u.Name != "Xiaoxi" {
		t.Fatalf("Self failed: u=%+v err=%v", u, err)
	}
	if got := c.cookies(); got.msToken != "fresh_ms_token_999" || got.verifyFp != "verify_fresh_fp_888" || !got.signedIn {
		t.Fatalf("in-memory cookies not updated or session lost: %+v", got)
	}
	c.FlushCookies()

	// Reload from disk and verify renewed tokens + original sessionid + LocalWeb were persisted.
	reloaded, err := NewAt(dir, &http.Transport{})
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.SignedIn() || reloaded.cookies().msToken != "fresh_ms_token_999" || reloaded.cookies().verifyFp != "verify_fresh_fp_888" {
		t.Fatalf("reloaded client missing persisted Set-Cookie renewals: %+v", reloaded.cookies())
	}
	saved := reloaded.CurrentCookies()
	if SessionOf(saved) != "live_sess_abc" || !saved[0].LocalWeb {
		t.Fatalf("reloaded sessionid or LocalWeb corrupted: %+v", saved)
	}
}

func TestLoginOwnerTreatsVerifyDataAsErrVerifyNotLogout(t *testing.T) {
	t.Parallel()
	c, _ := fakeDouyin(func(*http.Request) string {
		return `{"status_code":0,"verify_data":{"code":10000},"user":{}}`
	})
	ok, err := c.CheckLogin([]Cookie{{Name: "sessionid", Value: "s"}})
	if ok || !errors.Is(err, ErrVerify) {
		t.Fatalf("CheckLogin with verify_data: ok=%v err=%v, want false + ErrVerify (inconclusive, never logout!)", ok, err)
	}
}

func TestSavedCookiesRecoversFromBackupOnCorruptPrimary(t *testing.T) {
	dir := t.TempDir()
	c := newAt(dir, http.DefaultTransport)
	v1 := []Cookie{{Name: "sessionid", Value: "sess_v1", Domain: ".douyin.com", Path: "/"}}
	v2 := []Cookie{{Name: "sessionid", Value: "sess_v2", Domain: ".douyin.com", Path: "/"}}
	if err := c.SaveCookies(v1); err != nil {
		t.Fatal(err)
	}
	if err := c.SaveCookies(v2); err != nil {
		t.Fatal(err)
	}
	// Corrupt primary cookies.json with truncated JSON; cookies.json.bak still holds v1.
	if err := os.WriteFile(filepath.Join(dir, "cookies.json"), []byte(`[{"name":"broken`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := c.SavedCookies()
	if err != nil {
		t.Fatalf("SavedCookies failed to recover from backup: %v", err)
	}
	if SessionOf(got) != "sess_v1" {
		t.Fatalf("recovered session = %q, want sess_v1", SessionOf(got))
	}
}

func TestMergeSyncedCookiesRetainsAllUnexpiredAuthSupportTokens(t *testing.T) {
	t.Parallel()
	now := int64(1_800_000_000)
	existing := []Cookie{
		{Name: "sessionid", Value: "s1", LocalWeb: true},
		{Name: "msToken", Value: "ms_old", Expires: now + 3600},
		{Name: "sid_guard", Value: "guard_1", Expires: now + 3600},
		{Name: "d_ticket", Value: "dt_1", Expires: now + 3600},
		{Name: "passport_csrf_token", Value: "csrf_1", Expires: now + 3600},
		{Name: "ttwid", Value: "tt_1", Expires: now + 3600},
	}
	incoming := []Cookie{
		{Name: "sessionid", Value: "s1"},
		{Name: "msToken", Value: "ms_new", Expires: now + 7200},
	}
	merged := mergeSyncedCookies(existing, incoming, now)
	want := map[string]string{
		"sessionid":           "s1",
		"msToken":             "ms_new",
		"sid_guard":           "guard_1",
		"d_ticket":            "dt_1",
		"passport_csrf_token": "csrf_1",
		"ttwid":               "tt_1",
	}
	got := make(map[string]string, len(merged))
	for _, ck := range merged {
		got[ck.Name] = ck.Value
	}
	for k, wv := range want {
		if got[k] != wv {
			t.Fatalf("merged[%q] = %q, want %q", k, got[k], wv)
		}
	}
	if !merged[0].LocalWeb {
		t.Fatal("merged sessionid lost LocalWeb provenance")
	}
}
