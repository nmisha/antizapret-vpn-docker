package bot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

func TestAghAllowAndDeleteThroughCallback(t *testing.T) {
	previousSettings := getSettingsCached()
	settings := previousSettings
	settings.BotEnabledForUsers = true
	setSettingsCached(settings)
	t.Cleanup(func() { setSettingsCached(previousSettings) })
	bot, ft := newFakeTelegram(t)
	users := newTestUsersStore(t, `[{"telegram_id":123,"name":"editor","roles":["AdGuardAllowEditor"]}]`)
	u, _, err := users.GetByID(123)
	if err != nil {
		t.Fatal(err)
	}
	ctx := &Ctx{Bot: bot, ChatID: 123, TgID: 123, IsPrivate: true, User: u, UsersStore: users}
	t.Cleanup(func() { clearConv(123, 123) })
	t.Setenv("USERS_FILE", filepath.Join(t.TempDir(), "users.json"))
	rules := []string{"! manual", "||blocked.example^"}
	writes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/control/filtering/status":
			json.NewEncoder(w).Encode(map[string]any{"user_rules": rules})
		case "/control/filtering/set_rules":
			writes++
			var body struct {
				Rules []string `json:"rules"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			rules = body.Rules
		default:
			t.Errorf("unexpected API request: %s (no check_host needed)", r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	endpoint, _ := url.Parse(srv.URL)
	for key, value := range map[string]string{"AGH_HOST": endpoint.Hostname(), "AGH_PORT": endpoint.Port(), "AGH_LOGIN": "admin", "AGH_PASSWORD": "secret", "AGH_SCHEME": "http"} {
		t.Setenv(key, value)
	}
	handleAghAllowInput(ctx, "example.com", false)
	if writes != 1 || len(ft.sent()) != 1 || !strings.Contains(ft.lastText(), "Добавлено исключение") {
		t.Fatalf("unexpected add result: writes=%d text=%q", writes, ft.lastText())
	}
	handleAghAllowInput(ctx, "", true)
	handleConversationStateIfAny(ctx, "example.com", "", "")
	st, ok := getConv(123, 123)
	if !ok || st.Mode != ConvAghUnallowConfirm {
		t.Fatal("missing deletion confirmation")
	}
	data := confirmCbPrefix + "agh:unallow:" + url.QueryEscape(st.SearchPrefix)
	// A group callback cannot remove rules or consume the private confirmation.
	handleCallback(bot, users, nil, nil, &tgbotapi.CallbackQuery{ID: "group", From: &tgbotapi.User{ID: 123}, Data: data, Message: &tgbotapi.Message{Chat: &tgbotapi.Chat{ID: -100, Type: "group"}}})
	if writes != 1 || !strings.Contains(ft.lastText(), "только в личных") {
		t.Fatalf("group deletion guard: writes=%d text=%q", writes, ft.lastText())
	}
	handleCallback(bot, users, nil, nil, &tgbotapi.CallbackQuery{ID: "private", From: &tgbotapi.User{ID: 123}, Data: data, Message: &tgbotapi.Message{Chat: &tgbotapi.Chat{ID: 123, Type: "private"}}})
	if writes != 2 || !strings.Contains(ft.lastText(), "Удалено исключение") {
		t.Fatalf("private deletion failed: writes=%d text=%q", writes, ft.lastText())
	}
	d, err := parseAghAllowRules(rules)
	if err != nil || len(d.Sections) != 0 || !reflect.DeepEqual(d.Before, []string{"! manual", "||blocked.example^"}) {
		t.Fatal("wrong deletion result")
	}
}

func TestAghAllowDocument(t *testing.T) {
	original := []string{"! manual", "||blocked.example^", "||*^$dnsrewrite=REFUSED,client=az-local"}
	d, err := parseAghAllowRules(original)
	if err != nil {
		t.Fatal(err)
	}
	d.Sections = []aghAllowSection{{ID: 2, Name: "vasya", Domains: []string{"example.com"}}, {ID: 3, Name: "petya", Domains: []string{"example.com"}}}
	rules := append(d.rules(), "@@||manual.example^")
	parsed, err := parseAghAllowRules(rules)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(parsed.Before, original) || !reflect.DeepEqual(parsed.After, []string{"@@||manual.example^"}) {
		t.Fatal("manual rules changed")
	}
	if !reflect.DeepEqual(parsed.rules(), rules) {
		t.Fatal("roundtrip changed rules")
	}
	for _, bad := range [][]string{{aghAllowBegin}, {aghAllowEnd, aghAllowBegin}, {aghAllowBegin, aghAllowBegin, aghAllowEnd}, {aghAllowBegin, "! BEGIN USER 2 name=x", "||block.example^", "! END USER 2", aghAllowEnd}, {aghAllowBegin, "! BEGIN USER 2 name=x", aghAllowEnd}} {
		if _, err := parseAghAllowRules(bad); err == nil {
			t.Fatalf("accepted malformed block: %v", bad)
		}
	}
}
func TestNormalizeAghAllowDomain(t *testing.T) {
	for input, want := range map[string]string{
		" Example.COM. ": "example.com",
		"пример.рф":      "xn--e1afmkfd.xn--p1ai",
		"https://Example.COM:443/path/to/page/?x=1#section": "example.com",
		"HTTP://example.com///":                             "example.com",
		"example.com/path?x=1":                              "example.com",
		"example.com?x=1":                                   "example.com",
		"example.com#section":                               "example.com",
		"https://пример.рф/путь":                            "xn--e1afmkfd.xn--p1ai",
	} {
		got, err := normalizeAghAllowDomain(input)
		if err != nil || got != want {
			t.Fatalf("%q: %q %v", input, got, err)
		}
	}
	for _, input := range []string{"example.com$important", "*.example.com", "@@||example.com^", "example.com\n@@||other.com^", "https://example.com/path\nother.com", "https://user@example.com/", "https://127.0.0.1/path", "127.0.0.1", "com", "bad..example"} {
		if _, err := normalizeAghAllowDomain(input); err == nil {
			t.Fatalf("accepted %q", input)
		}
	}
}
func TestAghAllowAPIChanges(t *testing.T) {
	t.Setenv("USERS_FILE", filepath.Join(t.TempDir(), "users.json"))
	var mu sync.Mutex
	rules := []string{"! untouched", "||manual.example^"}
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		u, p, ok := r.BasicAuth()
		if !ok || u != "admin" || p != "secret" {
			t.Error("missing authorization")
		}
		switch r.URL.Path {
		case "/control/filtering/status":
			json.NewEncoder(w).Encode(map[string]any{"user_rules": rules})
		case "/control/filtering/set_rules":
			if r.Method != http.MethodPost {
				t.Error("wrong method")
			}
			var body struct {
				Rules []string `json:"rules"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			rules = body.Rules
			posts++
		default:
			t.Error("unexpected API call")
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c := &aghClient{baseURL: srv.URL, login: "admin", pass: "secret", hc: srv.Client()}
	for _, op := range []struct {
		id           int64
		remove, want bool
	}{{1, false, true}, {1, false, false}, {2, false, true}, {1, true, true}, {1, true, false}} {
		changed, err := c.changeAllow(op.id, "user", "example.com", op.remove)
		if err != nil || changed != op.want {
			t.Fatalf("%+v: %v %v", op, changed, err)
		}
	}
	d, err := parseAghAllowRules(rules)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Sections) != 1 || d.Sections[0].ID != 2 || len(d.Sections[0].Domains) != 1 {
		t.Fatal("removed another owner's exception")
	}
	if !reflect.DeepEqual(d.Before, []string{"! untouched", "||manual.example^"}) || posts != 3 {
		t.Fatal("manual rules changed or unnecessary write")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(envTrim("USERS_FILE")), "agh-user-rules-backup.json")); err != nil {
		t.Fatal("missing backup")
	}
	// Two different users adding concurrently must not overwrite one another.
	var wg sync.WaitGroup
	for _, id := range []int64{3, 4} {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			if _, err := c.changeAllow(id, "parallel", "parallel.example", false); err != nil {
				t.Error(err)
			}
		}(id)
	}
	wg.Wait()
	d, err = parseAghAllowRules(rules)
	if err != nil || len(d.Sections) != 3 {
		t.Fatalf("lost concurrent update: %v %v", d, err)
	}
	// Remove the same exception for everyone in one write, preserving other domains.
	if _, err := c.changeAllow(2, "user", "parallel.example", false); err != nil {
		t.Fatal(err)
	}
	postsBefore := posts
	if changed, err := c.changeAllow(0, "", "parallel.example", true); err != nil || !changed {
		t.Fatalf("remove all: %v %v", changed, err)
	}
	d, err = parseAghAllowRules(rules)
	if err != nil || len(d.Sections) != 1 || d.Sections[0].ID != 2 || !reflect.DeepEqual(d.Sections[0].Domains, []string{"example.com"}) {
		t.Fatalf("remove all changed other exceptions: %+v %v", d, err)
	}
	if posts != postsBefore+1 || !reflect.DeepEqual(d.Before, []string{"! untouched", "||manual.example^"}) {
		t.Fatal("remove all did not preserve manual rules or used multiple writes")
	}
	if changed, err := c.changeAllow(0, "", "parallel.example", true); err != nil || changed || posts != postsBefore+1 {
		t.Fatalf("remove absent domain: %v %v", changed, err)
	}
}
func TestAghAllowDialogsAndPermissions(t *testing.T) {
	bot, ft := newFakeTelegram(t)
	ctx := &Ctx{Bot: bot, ChatID: 4321, TgID: 4321, IsPrivate: true, User: User{Name: "editor", Roles: map[Role]bool{RoleAdGuardAllowEditor: true}}}
	t.Cleanup(func() { clearConv(ctx.ChatID, ctx.TgID) })
	handleAghAllowInput(ctx, "", false)
	st, ok := getConv(ctx.ChatID, ctx.TgID)
	if !ok || st.Mode != ConvAghAllowInput {
		t.Fatal("no domain prompt")
	}
	handleConversationStateIfAny(ctx, "bad$rule", "", "")
	st, _ = getConv(ctx.ChatID, ctx.TgID)
	if st.Mode != ConvAghAllowInput {
		t.Fatal("invalid input closed dialog")
	}
	handleAghAllowInput(ctx, "example.com 999", true)
	if !strings.Contains(ft.lastText(), "только Admin") {
		t.Fatal("editor could target another owner")
	}
	ctx.User.Roles[RoleAdmin] = true
	handleAghAllowInput(ctx, "example.com ALL", true)
	st, ok = getConv(ctx.ChatID, ctx.TgID)
	if !ok || st.TargetID != 0 || !strings.Contains(ft.lastText(), "ВСЕХ") {
		t.Fatal("admin remove-all confirmation missing")
	}
	delete(ctx.User.Roles, RoleAdmin)
	confirmAghUnallow(ctx, st.SearchPrefix)
	if !strings.Contains(ft.lastText(), "только Admin") {
		t.Fatal("remove-all confirmation ignored revoked admin role")
	}
	handleAghAllowInput(ctx, "example.com all", true)
	if !strings.Contains(ft.lastText(), "только Admin") {
		t.Fatal("editor could remove all owners")
	}
	ctx.User.Roles[RoleAdmin] = true
	handleAghAllowInput(ctx, "example.com 999", true)
	st, ok = getConv(ctx.ChatID, ctx.TgID)
	if !ok || st.Mode != ConvAghUnallowConfirm || st.TargetID != 999 {
		t.Fatal("admin cannot target deleted user ID")
	}
	confirmAghUnallow(ctx, "stale")
	if !strings.Contains(ft.lastText(), "устарело") {
		t.Fatal("stale confirmation accepted")
	}
	delete(ctx.User.Roles, RoleAdmin)
	confirmAghUnallow(ctx, st.SearchPrefix)
	if !strings.Contains(ft.lastText(), "только Admin") {
		t.Fatal("privilege revocation ignored")
	}
	handleAghAllowInput(ctx, "", true)
	st, ok = getConv(ctx.ChatID, ctx.TgID)
	if !ok || st.Mode != ConvAghUnallowInput {
		t.Fatal("no removal prompt")
	}
	resetPrivateFlowsOnCommand(ctx, "/cancel", "/cancel")
	if _, ok = getConv(ctx.ChatID, ctx.TgID); ok {
		t.Fatal("cancel left dialog")
	}
}

func TestAghAllowUncertainWriteAndConflict(t *testing.T) {
	for _, scenario := range []string{"lost_response", "parallel_edit", "missing_rules"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("USERS_FILE", filepath.Join(t.TempDir(), "users.json"))
			rules := []string{"||manual.example^"}
			reads, posts := 0, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/control/filtering/status" {
					reads++
					if scenario == "missing_rules" {
						w.Write([]byte(`{}`))
						return
					}
					if scenario == "parallel_edit" && reads == 2 {
						rules = append(rules, "! concurrent manual edit")
					}
					json.NewEncoder(w).Encode(map[string]any{"user_rules": rules})
					return
				}
				posts++
				var body struct {
					Rules []string `json:"rules"`
				}
				json.NewDecoder(r.Body).Decode(&body)
				rules = body.Rules
				// Simulate a committed write followed by an HTTP failure.
				w.WriteHeader(http.StatusBadGateway)
			}))
			defer srv.Close()
			c := &aghClient{baseURL: srv.URL, hc: srv.Client()}
			changed, err := c.changeAllow(1, "owner", "example.com", false)
			if scenario == "lost_response" {
				if err != nil || !changed || posts != 1 {
					t.Fatalf("committed write not recognized: %v %v", changed, err)
				}
			} else if err == nil || changed || posts != 0 {
				t.Fatalf("unsafe write: %v %v posts=%d", changed, err, posts)
			}
		})
	}
}
