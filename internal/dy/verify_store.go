package dy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"douyin/internal/securestore"
)

// Optional hooks wired by Desktop to mirror long-storage verification state &
// renewed cookies into Xo Rust Core's AES-256-GCM encrypted vault so tearing
// down hidden WebView2 after 30s idle never loses verification trust or cookies.
var (
	OnVerifyStateSaved func(sessionHash, verifyFp, msToken string, replyPageUntilUnix int64)
	OnVerifyStateLoad  func() (sessionHash, verifyFp, msToken string, replyPageUntilUnix int64, ok bool)
	OnCookiesSynced    func(cookieHeader string)
	OnCookiesRestore   func() string
	OnSessionCleared   func()
)

const (
	verifyStateFileName   = "verify-state.json"
	verifyTokenKeepMaxAge = 30 * 24 * time.Hour // 30-day persistent verifyFp / msToken trust
	cookieFlushInterval   = 3 * time.Second
)

// verifyState persists Douyin verification trust (replyPageUntil) and the
// latest valid verifyFp (s_v_web_id) / msToken across app restarts so users do
// not repeatedly hit captcha or search/comment blocks every 10 minutes or on
// every relaunch. Bound to the SHA-256 digest of the active sessionid so
// switching accounts never leaks tokens across profiles.
type verifyState struct {
	SessionHash    string `json:"session_hash"`
	ReplyPageUntil int64  `json:"reply_page_until"`
	VerifyFp       string `json:"verify_fp,omitempty"`
	MsToken        string `json:"ms_token,omitempty"`
	UpdatedAt      int64  `json:"updated_at"`
}

func sessionHashForLogin(l login) string {
	sid := imSession(l)
	if sid == "" {
		return "guest"
	}
	sum := sha256.Sum256([]byte(sid))
	return hex.EncodeToString(sum[:16])
}

func (c *Client) verifyStateFilePath() (string, bool) {
	if c == nil || c.ephemeral || c.configDir == "" {
		return "", false
	}
	return filepath.Join(c.configDir, verifyStateFileName), true
}

func (c *Client) saveVerifyState(untilNano int64) {
	path, ok := c.verifyStateFilePath()
	if !ok {
		return
	}
	l := c.cookies()
	st := verifyState{
		SessionHash:    sessionHashForLogin(l),
		ReplyPageUntil: untilNano,
		VerifyFp:       l.verifyFp,
		MsToken:        l.msToken,
		UpdatedAt:      c.now().Unix(),
	}
	if b, err := json.Marshal(st); err == nil {
		_ = writePrivate(path, b)
	}
	if fn := OnVerifyStateSaved; fn != nil {
		fn(st.SessionHash, st.VerifyFp, st.MsToken, untilNano/int64(time.Second))
	}
}

func (c *Client) clearVerifyState() {
	if path, ok := c.verifyStateFilePath(); ok {
		for _, p := range []string{path, path + ".bak"} {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				_ = err
			}
		}
	}
}

// restoreVerifyState restores a persisted verification window and backfills
// verifyFp / msToken for the same account session on startup or ReloadCookies.
func (c *Client) restoreVerifyState(l *login) {
	if l == nil {
		return
	}
	var st verifyState
	loaded := false
	if path, ok := c.verifyStateFilePath(); ok {
		if raw, err := securestore.ReadFile(path); err == nil && json.Unmarshal(raw, &st) == nil {
			loaded = true
		}
	}
	if !loaded {
		if fn := OnVerifyStateLoad; fn != nil {
			if sh, fp, ms, untilSec, ok := fn(); ok {
				st = verifyState{
					SessionHash:    sh,
					ReplyPageUntil: untilSec * int64(time.Second),
					VerifyFp:       fp,
					MsToken:        ms,
					UpdatedAt:      c.now().Unix(),
				}
				loaded = true
			}
		}
	}
	if !loaded {
		return
	}
	if st.SessionHash != sessionHashForLogin(*l) {
		return
	}
	now := c.now()
	if st.ReplyPageUntil > now.UnixNano() {
		c.replyPageUntil.Store(st.ReplyPageUntil)
	}
	if st.UpdatedAt > 0 && now.Sub(time.Unix(st.UpdatedAt, 0)) <= verifyTokenKeepMaxAge {
		if l.verifyFp == "" && st.VerifyFp != "" {
			l.verifyFp = st.VerifyFp
		}
		if l.msToken == "" && st.MsToken != "" {
			l.msToken = st.MsToken
		}
	}
}

// isRenewableResponseCookie reports whether an HTTP Set-Cookie header from
// Douyin carries a token or session renewal we should keep in memory and disk.
func isRenewableResponseCookie(name string, signedIn bool) bool {
	switch name {
	case "msToken", "s_v_web_id", "ttwid", "UIFID", "UIFID_TEMP",
		"odin_tt", "sid_guard", "session_tlb_tag", "d_ticket",
		"passport_csrf_token", "passport_csrf_token_default",
		"_bd_ticket_crypt_cookie", "bd_ticket_guard_client_data":
		return true
	case "sessionid", "sessionid_ss", "sid_tt", "uid_tt", "uid_tt_ss", "sid_ucp_v1", "ssid_ucp_v1":
		return signedIn
	}
	return false
}

// isCoreSessionCookie names primary login cookies that must NEVER be cleared
// or overwritten with empty/expired values by a stray HTTP Set-Cookie header.
func isCoreSessionCookie(name string) bool {
	switch name {
	case "sessionid", "sessionid_ss", "sid_tt", "uid_tt", "uid_tt_ss", "sid_ucp_v1", "ssid_ucp_v1":
		return true
	}
	return false
}

// absorbResponseCookies captures valid Set-Cookie renewals (such as fresh
// msToken, s_v_web_id, ttwid, UIFID, sid_guard, odin_tt) returned on direct Go
// HTTP responses, immediately refreshing the in-memory login and debouncing
// atomic persistence to cookies.json for signed-in profiles.
func (c *Client) absorbResponseCookies(rc []*http.Cookie) {
	if c == nil || len(rc) == 0 {
		return
	}
	now := c.now()
	nowUnix := now.Unix()
	signedIn := c.SignedIn()

	var updates []*http.Cookie
	for _, ck := range rc {
		if ck == nil || ck.Name == "" || ck.Value == "" || ck.MaxAge < 0 {
			continue
		}
		if !ck.Expires.IsZero() && ck.Expires.Unix() <= nowUnix {
			continue
		}
		if !isRenewableResponseCookie(ck.Name, signedIn) {
			continue
		}
		updates = append(updates, ck)
	}
	if len(updates) == 0 {
		return
	}

	c.cookieSaveMu.Lock()
	defer c.cookieSaveMu.Unlock()

	// Guest mode (no cookies.json session): still keep fresh msToken / verifyFp / uifid in memory.
	if len(c.memCookies) == 0 {
		cur := c.cookies()
		if cur.cookie == "" {
			return
		}
		changed := false
		for _, u := range updates {
			if isCoreSessionCookie(u.Name) {
				continue
			}
			switch u.Name {
			case "msToken":
				if cur.msToken != u.Value {
					cur.msToken = u.Value
					changed = true
				}
			case "s_v_web_id":
				if cur.verifyFp != u.Value {
					cur.verifyFp = u.Value
					changed = true
				}
			case "UIFID":
				if cur.uifid != u.Value {
					cur.uifid = u.Value
					changed = true
				}
			}
		}
		if changed {
			c.login.Store(&cur)
		}
		return
	}

	merged := slices.Clone(c.memCookies)
	changed := false
	tokenChanged := false
	for _, u := range updates {
		var exp int64
		if u.MaxAge > 0 {
			exp = now.Add(time.Duration(u.MaxAge) * time.Second).Unix()
		} else if !u.Expires.IsZero() {
			exp = u.Expires.Unix()
		}
		dom := u.Domain
		if dom == "" {
			dom = ".douyin.com"
		}
		path := u.Path
		if path == "" {
			path = "/"
		}
		idx := slices.IndexFunc(merged, func(k Cookie) bool {
			return k.Name == u.Name
		})
		if idx >= 0 {
			if merged[idx].Value == u.Value && (exp == 0 || merged[idx].Expires == exp) {
				continue
			}
			merged[idx].Value = u.Value
			if exp > 0 {
				merged[idx].Expires = exp
			}
			changed = true
		} else {
			merged = append(merged, Cookie{
				Name:     u.Name,
				Value:    u.Value,
				Domain:   dom,
				Path:     path,
				Expires:  exp,
				Secure:   u.Secure || true,
				HTTPOnly: u.HttpOnly,
			})
			changed = true
		}
		if u.Name == "msToken" || u.Name == "s_v_web_id" {
			tokenChanged = true
		}
	}
	if !changed {
		return
	}

	c.memCookies = merged
	l := loginFromCookies(merged)
	if until := c.replyPageUntil.Load(); until > now.UnixNano() {
		// Preserve backfilled verifyFp / msToken if still empty.
		c.restoreVerifyState(&l)
	}
	c.login.Store(&l)

	// Persist to disk for real profile directories, throttled to avoid burst I/O.
	if !c.ephemeral && c.configDir != "" && LoggedIn(merged) {
		if c.lastCookieFlush.IsZero() || now.Sub(c.lastCookieFlush) >= cookieFlushInterval {
			if file, err := c.cookieFilePath(); err == nil {
				if b, err := json.Marshal(merged); err == nil && !slices.Equal(b, c.savedCookies) {
					if writePrivate(file, b) == nil {
						c.savedCookies = b
						c.lastCookieFlush = now
						notifyCookiesSynced(merged)
					}
				}
			}
		}
		if tokenChanged {
			if until := c.replyPageUntil.Load(); until > now.UnixNano() {
				c.saveVerifyState(until)
			}
		}
	}
}

func notifyCookiesSynced(cs []Cookie) {
	fn := OnCookiesSynced
	if fn == nil || !LoggedIn(cs) {
		return
	}
	parts := make([]string, 0, len(cs))
	for _, ck := range cs {
		if ck.Name != "" && ck.Value != "" {
			parts = append(parts, ck.Name+"="+ck.Value)
		}
	}
	if len(parts) > 0 {
		fn(strings.Join(parts, "; "))
	}
}

func parseCookieHeaderToCookies(raw string) []Cookie {
	var out []Cookie
	seen := make(map[string]bool)
	for _, part := range strings.Split(raw, ";") {
		part = strings.TrimSpace(part)
		name, val, ok := strings.Cut(part, "=")
		name, val = strings.TrimSpace(name), strings.TrimSpace(val)
		if !ok || name == "" || val == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, Cookie{
			Name:   name,
			Value:  val,
			Domain: ".douyin.com",
			Path:   "/",
			Secure: true,
		})
	}
	return out
}

// FlushCookies immediately writes any in-memory renewed cookies to cookies.json.
func (c *Client) FlushCookies() {
	if c == nil || c.ephemeral || c.configDir == "" {
		return
	}
	c.cookieSaveMu.Lock()
	defer c.cookieSaveMu.Unlock()
	if len(c.memCookies) == 0 || !LoggedIn(c.memCookies) {
		return
	}
	file, err := c.cookieFilePath()
	if err != nil {
		return
	}
	b, err := json.Marshal(c.memCookies)
	if err != nil || slices.Equal(b, c.savedCookies) {
		return
	}
	if writePrivate(file, b) == nil {
		c.savedCookies = b
		c.lastCookieFlush = c.now()
		notifyCookiesSynced(c.memCookies)
	}
}

// mergeSyncedCookies merges cookies read from WebView (incoming) with the
// client's in-memory cookies (existing) for the same session: preserving
// incoming's order and renewed values while retaining LocalWeb provenance and
// any unexpired dynamic verification/auth tokens that a partial WebView read omitted.
func mergeSyncedCookies(existing, incoming []Cookie, nowUnix int64) []Cookie {
	if len(existing) == 0 {
		return incoming
	}
	out := slices.Clone(incoming)
	hadLocalWeb := slices.ContainsFunc(existing, func(k Cookie) bool { return k.LocalWeb })
	if hadLocalWeb && !slices.ContainsFunc(out, func(k Cookie) bool { return k.LocalWeb }) {
		for i := range out {
			if out[i].Name == "sessionid" {
				out[i].LocalWeb = true
			}
		}
	}
	if SessionOf(existing) != SessionOf(incoming) {
		return out
	}
	present := make(map[string]bool, len(out))
	for _, k := range out {
		if k.Value != "" {
			present[k.Name] = true
		}
	}
	for _, k := range existing {
		if k.Value == "" || present[k.Name] {
			continue
		}
		if k.Expires > 0 && k.Expires <= nowUnix {
			continue
		}
		if isRenewableResponseCookie(k.Name, true) {
			out = append(out, k)
			present[k.Name] = true
		}
	}
	return out
}
