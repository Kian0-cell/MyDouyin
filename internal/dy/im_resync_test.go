package dy

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"
)

type resyncDMWeb struct {
	synced    bool
	loads     int
	resyncs   int
	evalReply string
	cookies   []Cookie
}

func (w *resyncDMWeb) Load(_ context.Context, _ string, _ bool) error {
	w.loads++
	return nil
}

func (w *resyncDMWeb) Cookies() ([]Cookie, error) {
	if !w.synced {
		return nil, nil
	}
	return w.cookies, nil
}

func (w *resyncDMWeb) ResyncDouyinCookies() error {
	w.resyncs++
	w.synced = true
	return nil
}

func (w *resyncDMWeb) Eval(_ context.Context, _ string) ([]byte, error) {
	return []byte(w.evalReply), nil
}

func TestSendIMResyncsColdWebViewCookies(t *testing.T) {
	t.Parallel()
	cs := []Cookie{{Name: "sessionid", Value: "sess_live_1", Domain: ".douyin.com"}}
	body := pb(nil).uint(3, 0).bytes(6, pb(nil).bytes(100, pb(nil).uint(1, 98765).uint(3, 0)))
	reply, _ := json.Marshal(imSendReply{HTTP: 200, Body: body})
	w := &resyncDMWeb{
		cookies:   cs,
		evalReply: string(reply),
	}
	c := &Client{configDir: t.TempDir()}
	l := loginFromCookies(cs)
	c.login.Store(&l)
	c.SetWeb(w)

	ch := Chat{
		ownerSession: imSession(c.cookies()),
		ID:           "0:1:10:20",
		ShortID:      42,
		InboxType:    1,
	}
	msg, err := c.SendDirectMessage(ch, "你好")
	if err != nil {
		t.Fatalf("SendDirectMessage failed after cookie resync: %v", err)
	}
	if !msg.Mine || msg.Text != "你好" {
		t.Fatalf("unexpected sent message: %+v", msg)
	}
	if w.resyncs != 1 || w.loads < 2 {
		t.Fatalf("expected 1 resync and reload, got resyncs=%d loads=%d", w.resyncs, w.loads)
	}
}

func TestIMSendJSWaitsForLazyWebpackChunks(t *testing.T) {
	t.Parallel()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	reqPB := pb(nil).uint(1, 100)
	js := imSendScript(reqPB, time.Now().Add(20*time.Second), false)
	encodedResp := base64.StdEncoding.EncodeToString([]byte("ok"))
	script := `
const assert = require('node:assert/strict');
const navigator = {platform:'Win32', userAgent:'WebView2', appCodeName:'Mozilla', appVersion:'1', cookieEnabled:true, language:'zh-CN', onLine:true};
const document = {readyState:'complete', referrer:''}, screen = {width:1440, height:900};
const location = {origin:'https://www.douyin.com'};
const identity = {instance: () => ({getIdentitySecurityToken: async () => ({identity_security_param:'tok', real_device_id:'7'})})};
const proto = {Request:{decode:()=>({headers:{}, device_id:'1'}), encode:m=>({finish:()=>new Uint8Array([111,107])})}};
const req = id => id === 'identity' ? {identity} : {proto};
req.m = {};
const window = {webpackChunkdouyin_web:{push:args=>args[2](req)}, bdms:{}, DTraitSDK:{}, __mdSignReady:true};
class XMLHttpRequest {
  open() {} setRequestHeader() {} getResponseHeader() {}
  send() { this.status = 200; this.response = new Uint8Array([111, 107]).buffer; this.onloadend(); }
}
// Simulate lazy IM chunks arriving 250ms after bdms boots.
setTimeout(() => {
  req.m.identity = 'getIdentitySecurityTokenRequest';
  req.m.proto = 'SendMessageRequestBody=';
}, 250);
(async () => {
  const res = await (async () => { ` + js + ` })();
  assert.equal(res.http, 200);
  assert.equal(res.body, '` + encodedResp + `');
})().catch(e => { console.error(e.message); process.exitCode = 1; });`
	cmd := exec.CommandContext(t.Context(), node)
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("lazy IM chunk wait failed: %v: %s", err, out)
	}
}
