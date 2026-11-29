package bot

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func webTestVhost(t *testing.T, raw string) telemtWebVhost {
	t.Helper()
	var v telemtWebVhost
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestTelemtWebLinks(t *testing.T) {
	const secret = "0123456789abcdef0123456789abcdef"
	u := telemtUser{Username: "alice", Links: telemtLinks{TLS: []string{"tg://proxy?server=native.example&secret=ee" + secret + "6578616d706c652e636f6d"}}}
	v := webTestVhost(t, `{"host":"web.example","base_path":"","profiles":[{"user":"alice","secret_mode":"dd"}]}`)
	config := telemtWebConfig{Enabled: true, Vhosts: []telemtWebVhost{v}}
	links, err := config.linksFor(u)
	if err != nil || len(links) != 1 {
		t.Fatalf("links: %v %v", links, err)
	}
	parsed, _ := url.Parse(links[0].Link)
	if parsed.Scheme != "tg" || parsed.Host != "webproxy" || parsed.Query().Get("secret") != "dd"+secret || parsed.Query().Get("server") != "web.example" || parsed.Query().Has("port") {
		t.Fatal("incorrect root WEB link")
	}
	// Grouped hosts and a path use the documented 0x70 + mode + secret contract.
	v = webTestVhost(t, `{"hosts":["web.example","backup.example"],"base_path":"Telegram/web","profiles":[{"user":"alice","secret_mode":"dd"}]}`)
	config.Vhosts = []telemtWebVhost{v}
	links, err = config.linksFor(u)
	if err != nil || len(links) != 2 {
		t.Fatalf("group links: %v %v", links, err)
	}
	for _, link := range links {
		parsed, _ = url.Parse(link.Link)
		decoded, err := base64.RawURLEncoding.DecodeString(parsed.Query().Get("secret"))
		if err != nil || len(decoded) != 18 || decoded[0] != 0x70 || decoded[1] != 0xdd || !strings.HasSuffix(parsed.Query().Get("server"), "/Telegram/web") {
			t.Fatal("incorrect path link")
		}
	}
	v = webTestVhost(t, `{"host":"web.example","profiles":[{"user":"alice","secret_mode":"plain"}]}`)
	config.Vhosts = []telemtWebVhost{v}
	links, err = config.linksFor(u)
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ = url.Parse(links[0].Link)
	if parsed.Query().Get("secret") != secret {
		t.Fatal("plain mode changed secret")
	}
	for _, bad := range []telemtWebConfig{
		{Enabled: false, Vhosts: []telemtWebVhost{v}},
		{Enabled: true, Vhosts: []telemtWebVhost{webTestVhost(t, `{"host":"web.example","profiles":[{"user":"other","secret_mode":"dd"}]}`)}},
		{Enabled: true, Vhosts: []telemtWebVhost{webTestVhost(t, `{"host":"*.example","profiles":[{"user":"alice","secret_mode":"dd"}]}`)}},
	} {
		if _, err := bad.linksFor(u); err == nil {
			t.Fatal("unassigned or unavailable WEB link exposed")
		}
	}
	if _, err := config.linksFor(telemtUser{Username: "alice"}); err == nil {
		t.Fatal("missing secret accepted")
	}
}

func TestTelemtWebMutationPreservesConfig(t *testing.T) {
	first := webTestVhost(t, `{"host":"web.example","public_addr":"203.0.113.1:443","decoy":{"mode":"static_directory","directory":"/decoy"},"profiles":[{"user":"other","secret_mode":"plain","max_sessions":9}]}`)
	second := webTestVhost(t, `{"host":"second.example","public_addr":"203.0.113.2:443","profiles":[{"user":"alice","secret_mode":"plain"}]}`)
	vhosts := []telemtWebVhost{first, second}
	posts := 0
	c := newTestTelemtClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/config" || r.Header.Get("Authorization") != "tok" {
			t.Fatal("unexpected request")
		}
		if r.Method == http.MethodGet {
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "revision": "current", "data": map[string]any{"web": map[string]any{"enabled": true, "vhosts": vhosts}}})
			return
		}
		posts++
		if r.Header.Get("If-Match") != "current" {
			t.Error("missing optimistic concurrency")
		}
		var patch map[string]json.RawMessage
		json.NewDecoder(r.Body).Decode(&patch)
		if len(patch) != 1 {
			t.Error("modified unrelated config sections")
		}
		var web map[string]json.RawMessage
		json.Unmarshal(patch["web"], &web)
		if len(web) != 1 {
			t.Error("modified unrelated WEB settings")
		}
		json.Unmarshal(web["vhosts"], &vhosts)
		io.WriteString(w, `{"ok":true,"revision":"next","data":{}}`)
	})
	key := first.key()
	if err := c.setWebProfile("alice", key, true); err != nil {
		t.Fatal(err)
	}
	profiles, _ := vhosts[0].profiles()
	if len(profiles) != 2 || profileText(profiles[0], "user") != "other" || string(profiles[0]["max_sessions"]) != "9" {
		t.Fatal("existing profile changed")
	}
	if mode, ok := vhosts[0].modeFor("alice"); !ok || mode != "dd" {
		t.Fatal("WEB profile not added")
	}
	if !reflect.DeepEqual(second, vhosts[1]) || string(first["decoy"]) != string(vhosts[0]["decoy"]) {
		t.Fatal("other config changed")
	}
	if err := c.setWebProfile("alice", key, true); err != nil || posts != 1 {
		t.Fatal("enable not idempotent")
	}
	// Reordering cannot retarget an old button to another vhost.
	vhosts[0], vhosts[1] = vhosts[1], vhosts[0]
	if err := c.setWebProfile("alice", key, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := vhosts[0].modeFor("alice"); !ok {
		t.Fatal("removed profile on unrelated endpoint")
	}
	if _, ok := vhosts[1].modeFor("alice"); ok {
		t.Fatal("target profile retained")
	}
	if err := c.setWebProfile("alice", "stale", true); err == nil {
		t.Fatal("stale endpoint accepted")
	}
}

func TestTelemtWebRevisionConflict(t *testing.T) {
	v := webTestVhost(t, `{"host":"web.example","profiles":[]}`)
	c := newTestTelemtClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprintf(w, `{"ok":true,"revision":"old","data":{"web":{"enabled":true,"vhosts":[%s]}}}`, mustWebJSON(v))
			return
		}
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"ok":false,"error":{"code":"revision_conflict","message":"changed"}}`)
	})
	if err := c.setWebProfile("alice", v.key(), true); err == nil || !strings.Contains(err.Error(), "revision_conflict") {
		t.Fatalf("lost conflict: %v", err)
	}
}

func mustWebJSON(v telemtWebVhost) string { b, _ := json.Marshal(v); return string(b) }

func TestMtpWebCallbackAccess(t *testing.T) {
	bot, ft := newFakeTelegram(t)
	ctx := &Ctx{Bot: bot, ChatID: 100, TgID: 100, IsPrivate: true, User: User{Name: "alice", Roles: map[Role]bool{RoleMtprotoUserControl: true}, MtprotoProfiles: []string{"alice"}}}
	c := newTestTelemtClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unauthorized request %s %s", r.Method, r.URL.Path)
	})
	for _, data := range []string{"we:12345678:alice", "wd:12345678:alice"} {
		handleMtprotoAdminCallback(ctx, c, data)
		if !strings.Contains(ft.lastText(), "недостаточно прав") {
			t.Fatal("non-admin can modify WEB")
		}
	}
	if _, err := validateMtpUserAccess(ctx, c, "bob"); err == nil {
		t.Fatal("foreign WEB profile accessible")
	}
	// Longest names still fit Telegram's 64-byte callback limit.
	if len("mtp:a:we:12345678:"+strings.Repeat("a", 40)) > 64 {
		t.Fatal("WEB callback too long")
	}
}

func TestMtpWebLinkAndQR(t *testing.T) {
	bot, ft := newFakeTelegram(t)
	ctx := &Ctx{Bot: bot, ChatID: 100, TgID: 100, IsPrivate: true}
	c := newTestTelemtClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/config" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		io.WriteString(w, `{"ok":true,"revision":"r","data":{"web":{"enabled":true,"vhosts":[{"host":"web.example","profiles":[{"user":"alice","secret_mode":"dd"}]}]}}}`)
	})
	u := telemtUser{Username: "alice", Enabled: false, Links: telemtLinks{Secure: []string{"tg://proxy?server=native.example&secret=dd0123456789abcdef0123456789abcdef"}}}
	sendMtpWebLinks(ctx, c, u)
	ft.mu.Lock()
	defer ft.mu.Unlock()
	// The shared fake records ordinary form fields, not multipart photo fields.
	if len(ft.sends) != 2 || ft.sends[0] != "sendMessage:100" || !strings.HasPrefix(ft.sends[1], "sendPhoto:") {
		t.Fatalf("link and QR not delivered: %v", ft.sends)
	}
	if !strings.Contains(ft.texts[0], "tg://webproxy?") || !strings.Contains(ft.texts[0], "отключён") {
		t.Fatal("missing WEB link or disabled warning")
	}
	var markup struct {
		Rows [][]struct {
			Text string `json:"text"`
			URL  string `json:"url"`
		} `json:"inline_keyboard"`
	}
	if err := json.Unmarshal([]byte(ft.markups[0]), &markup); err != nil || len(markup.Rows) != 1 || len(markup.Rows[0]) != 1 {
		t.Fatal("WEB connect button missing")
	}
	button := markup.Rows[0][0]
	if button.Text != "Подключить" || !strings.HasPrefix(button.URL, "tg://webproxy?") {
		t.Fatal("incorrect WEB connect button")
	}
}

func TestMtpShortLabels(t *testing.T) {
	if mtpDisplayName("tpw.example.org", false) != "tpw. ..." || mtpDisplayName("tpw.example.org", true) != "tpw.example.org" || mtpDisplayName("alice", false) != "alice" {
		t.Fatal("wrong display name")
	}
	bot, ft := newFakeTelegram(t)
	ctx := &Ctx{Bot: bot, ChatID: 100, User: User{Roles: map[Role]bool{RoleMtprotoUserControl: true}}}
	users := []telemtUser{{Username: "tpw.one.example", Enabled: true}, {Username: "tpw.two.example", Enabled: true}}
	sendMtpUsersList(ctx, users, "mtp:u:p:", false)
	ft.mu.Lock()
	defer ft.mu.Unlock()
	if strings.Contains(ft.texts[0], "one.example") {
		t.Fatal("full domain in text")
	}
	var markup struct {
		Rows [][]struct {
			Text string `json:"text"`
			Data string `json:"callback_data"`
		} `json:"inline_keyboard"`
	}
	if err := json.Unmarshal([]byte(ft.markups[0]), &markup); err != nil {
		t.Fatal(err)
	}
	if markup.Rows[0][0].Text == markup.Rows[0][1].Text {
		t.Fatal("short labels collide")
	}
	for i, button := range markup.Rows[0] {
		if strings.Contains(button.Text, "example") || button.Data != "mtp:u:p:"+users[i].Username {
			t.Fatal("label changed identity or exposed domain")
		}
	}
}

func TestMtpWebAdminScope(t *testing.T) {
	bot, ft := newFakeTelegram(t)
	ctx := &Ctx{Bot: bot, ChatID: 100, TgID: 100, IsPrivate: true, User: User{Roles: map[Role]bool{RoleAdmin: true}, MtprotoProfiles: []string{"alice"}}}
	setMtpAdminScope(ctx.TgID, wgAdminScope{Mode: wgScopeMy})
	t.Cleanup(func() { clearMtpAdminScope(ctx.TgID) })
	c := newTestTelemtClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/users" {
			t.Errorf("out-of-scope request %s %s", r.Method, r.URL.Path)
		}
		io.WriteString(w, `{"ok":true,"data":[{"username":"alice"},{"username":"bob"}]}`)
	})
	handleMtprotoAdminCallback(ctx, c, "we:12345678:bob")
	if !strings.Contains(ft.lastText(), "scope") {
		t.Fatal("WEB mutation escaped selected admin scope")
	}
}

func TestMtpWebSelfService(t *testing.T) {
	bot, ft := newFakeTelegram(t)
	ctx := &Ctx{Bot: bot, ChatID: 100, TgID: 100, IsPrivate: true, User: User{Roles: map[Role]bool{RoleMtprotoUserControl: true}, MtprotoProfiles: []string{"alice"}}}
	v := webTestVhost(t, `{"host":"web.example","profiles":[{"user":"other","secret_mode":"dd"}]}`)
	writes := 0
	c := newTestTelemtClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/users/alice" {
			io.WriteString(w, `{"ok":true,"data":{"username":"alice","enabled":true}}`)
			return
		}
		if r.URL.Path != "/v1/config" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if r.Method == http.MethodPatch {
			writes++
			if r.Header.Get("If-Match") != "r" {
				t.Error("missing revision")
			}
			var body struct {
				Web telemtWebConfig `json:"web"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			v = body.Web.Vhosts[0]
			io.WriteString(w, `{"ok":true,"data":{}}`)
			return
		}
		fmt.Fprintf(w, `{"ok":true,"revision":"r","data":{"web":{"enabled":true,"vhosts":[%s]}}}`, mustWebJSON(v))
	})
	key := v.key()
	handleMtpWebChange(ctx, c, "we:"+key+":alice", false)
	if _, ok := v.modeFor("alice"); !ok || writes != 1 {
		t.Fatal("user cannot enable own WEB profile")
	}
	handleMtpWebChange(ctx, c, "wd:"+key+":alice", false)
	if _, ok := v.modeFor("alice"); ok || writes != 2 {
		t.Fatal("user cannot disable own WEB profile")
	}
	if _, ok := v.modeFor("other"); !ok {
		t.Fatal("changed another user's WEB profile")
	}
	handleMtpWebChange(ctx, c, "we:"+key+":bob", false)
	if writes != 2 || !strings.Contains(ft.lastText(), "отозван") {
		t.Fatal("foreign profile allowed")
	}
	ctx.User.MtprotoProfiles = nil
	handleMtpWebChange(ctx, c, "we:"+key+":alice", false)
	if writes != 2 {
		t.Fatal("revoked prefix allowed a write")
	}
	ctx.User.MtprotoProfiles = []string{"alice"}
	delete(ctx.User.Roles, RoleMtprotoUserControl)
	handleMtpWebChange(ctx, c, "we:"+key+":alice", false)
	if writes != 2 || !strings.Contains(ft.lastText(), "недостаточно прав") {
		t.Fatal("revoked role allowed a write")
	}
}
