package bot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

func TestConfigureBotMenu(t *testing.T) {
	var scopes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "getMe") {
			fmt.Fprint(w, `{"ok":true,"result":{"id":1,"is_bot":true,"first_name":"test","username":"test_bot"}}`)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "setMyCommands") {
			t.Errorf("unexpected method %s", r.URL.Path)
		}
		r.ParseForm()
		var commands []tgbotapi.BotCommand
		if err := json.Unmarshal([]byte(r.FormValue("commands")), &commands); err != nil || len(commands) != 2 || commands[0].Command != "start" || commands[1].Command != "help" {
			t.Error("wrong client commands")
		}
		var scope struct {
			Type string `json:"type"`
		}
		json.Unmarshal([]byte(r.FormValue("scope")), &scope)
		scopes = append(scopes, scope.Type)
		fmt.Fprint(w, `{"ok":true,"result":true}`)
	}))
	defer srv.Close()
	bot, err := tgbotapi.NewBotAPIWithAPIEndpoint("test", srv.URL+"/bot%s/%s")
	if err != nil {
		t.Fatal(err)
	}
	if err = configureBotMenu(bot); err != nil {
		t.Fatal(err)
	}
	if len(scopes) != 2 || scopes[1] != "all_private_chats" {
		t.Fatalf("wrong scopes: %v", scopes)
	}
}

func TestDomainDeleteRequiresConfirmation(t *testing.T) {
	bot, _ := newFakeTelegram(t)
	user := User{Name: "alice", Roles: map[Role]bool{RoleDomainEditor: true}}
	_, ctx, _, _ := requestTestContexts(t)
	ctx.Bot = bot
	ctx.User = user
	t.Cleanup(func() { clearConv(ctx.ChatID, ctx.TgID) })
	longDomain := strings.Repeat("a", 60) + ".example.com"
	if _, err := ctx.Domains.AddDomain("alice", longDomain); err != nil {
		t.Fatal(err)
	}
	handleDel(ctx, longDomain)
	list, _ := ctx.Domains.List("alice")
	if len(list) != 1 {
		t.Fatal("deleted before confirmation")
	}
	st, ok := getConv(ctx.ChatID, ctx.TgID)
	if !ok || st.Mode != ConvDomainDeleteConfirm {
		t.Fatal("no confirmation state")
	}
	if len(confirmCbPrefix+"domain:del:"+st.SearchPrefix) > 64 {
		t.Fatal("long domain breaks callback limit")
	}
	ctx.User.Roles = map[Role]bool{}
	handleConfirmCallback(ctx, confirmCbPrefix+"domain:del:"+st.SearchPrefix)
	list, _ = ctx.Domains.List("alice")
	if len(list) != 1 {
		t.Fatal("revoked role permitted deletion")
	}
	ctx.User = user
	ctx.User.Roles = map[Role]bool{RoleDomainEditor: true}
	handleConfirmCallback(ctx, confirmCbPrefix+"domain:del:"+st.SearchPrefix)
	list, _ = ctx.Domains.List("alice")
	if len(list) != 1 {
		t.Fatal("revoked confirmation remained valid")
	}
	handleDel(ctx, longDomain)
	st, _ = getConv(ctx.ChatID, ctx.TgID)
	handleConfirmCallback(ctx, confirmCbPrefix+"domain:del:"+st.SearchPrefix)
	list, _ = ctx.Domains.List("alice")
	if len(list) != 0 {
		t.Fatal("confirmation did not delete")
	}
}
