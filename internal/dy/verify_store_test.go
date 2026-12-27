package dy

import (
	"errors"
	"io"
	"net/http"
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

	// Simulate app restart 2 hours later (well past old 10-minute cliff, within new 12-hour window).
	now = baseNow.Add(2 * time.Hour)
	c2 := startClient()
	if !c2.RepliesOnPage() {
		t.Fatal("RepliesOnPage should remain active 2 hours later across app restart")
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
