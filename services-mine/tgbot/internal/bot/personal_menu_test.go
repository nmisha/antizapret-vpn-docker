package bot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

func hasMenuCommand(commands []tgbotapi.BotCommand, name string) bool {
	for _, c := range commands {
		if c.Command == name {
			return true
		}
	}
	return false
}

func TestPersonalMenuSectionAndRoleFiltering(t *testing.T) {
	reg := helpTestRegistry(t)
	u := User{Roles: map[Role]bool{RoleMtprotoUserControl: true}}
	prefs := MenuPreferences{Groups: []string{"mtproto", "users"}, Commands: []string{"/users", "/mtproto"}}
	commands := personalMenuCommands(reg, u, prefs)
	if len(commands) != 3 || commands[0].Command != "start" || !hasMenuCommand(commands, "section_mtproto") || !hasMenuCommand(commands, "mtproto") {
		t.Fatalf("wrong selection: %v", commands)
	}
	if hasMenuCommand(commands, "mtproto_admin") || hasMenuCommand(commands, "section_users") || hasMenuCommand(commands, "users") {
		t.Fatal("unauthorized menu command")
	}
	delete(u.Roles, RoleMtprotoUserControl)
	if commands = personalMenuCommands(reg, u, prefs); len(commands) != 1 || commands[0].Command != "start" {
		t.Fatal("revoked commands remain")
	}
	u.Roles[RoleMtprotoUserControl] = true
	if len(personalMenuCommands(reg, u, MenuPreferences{Groups: []string{"mtproto"}})) != 2 {
		t.Fatal("section expanded to all commands")
	}
	u.Disabled = true
	if len(personalMenuCommands(reg, u, prefs)) != 1 {
		t.Fatal("disabled user menu not cleared")
	}
}

func TestPersonalMenuDraftSaveResetAndSectionLauncher(t *testing.T) {
	reg := helpTestRegistry(t)
	bot, ft := newFakeTelegram(t)
	store := newTestUsersStore(t, `[{"telegram_id":100,"name":"alice","roles":["MtprotoUserControl"]}]`)
	u, _, _ := store.GetByID(100)
	ctx := &Ctx{Bot: bot, ChatID: 100, TgID: 100, IsPrivate: true, User: u, UsersStore: store}
	t.Cleanup(func() { clearConv(100, 100) })
	openPersonalMenu(ctx)
	handlePersonalMenuCallback(ctx, "group:mtproto")
	handlePersonalMenuCallback(ctx, "toggle:mtproto:mtproto:0")
	fresh, _, _ := store.GetByID(100)
	if fresh.Menu != nil {
		t.Fatal("draft persisted without save")
	}
	handlePersonalMenuCallback(ctx, "save")
	fresh, _, _ = store.GetByID(100)
	commands := personalMenuCommands(reg, fresh, userMenuPreferences(fresh))
	if !hasMenuCommand(commands, "section_mtproto") || !hasMenuCommand(commands, "mtproto") {
		t.Fatal("selection not persisted")
	}
	// A section command opens the same role-filtered screen as /help <section>.
	reg.R.Dispatch(ctx, "/section_mtproto", "")
	if !strings.Contains(ft.lastText(), "/mtproto") || strings.Contains(ft.lastText(), "/mtproto_admin") {
		t.Fatal("wrong section launcher")
	}
	ctx.User = fresh
	openPersonalMenu(ctx)
	handlePersonalMenuCallback(ctx, "reset")
	fresh, _, _ = store.GetByID(100)
	if fresh.Menu != nil || len(personalMenuCommands(reg, fresh, userMenuPreferences(fresh))) != 2 {
		t.Fatal("reset did not restore defaults")
	}
	openPersonalMenu(ctx)
	handlePersonalMenuCallback(ctx, "group:mtproto")
	resetPrivateFlowsOnCommand(ctx, "/cancel", "/cancel")
	if _, ok := getConv(100, 100); ok {
		t.Fatal("cancel left draft")
	}
	// Old drafts are filtered against current roles at Save.
	openPersonalMenu(ctx)
	handlePersonalMenuCallback(ctx, "group:mtproto")
	ctx.User.Roles = map[Role]bool{}
	handlePersonalMenuCallback(ctx, "save")
	fresh, _, _ = store.GetByID(100)
	if fresh.Menu == nil || len(fresh.Menu.Groups) != 0 {
		t.Fatal("stale role selection saved")
	}
}

func TestPersonalMenuSyncOnRoleChange(t *testing.T) {
	reg := helpTestRegistry(t)
	store := newTestUsersStore(t, `[{"telegram_id":100,"name":"alice","roles":["MtprotoUserControl"],"menu":{"groups":["mtproto"],"commands":["/mtproto"]}}]`)
	menus := make(chan []tgbotapi.BotCommand, 20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "getMe") {
			fmt.Fprint(w, `{"ok":true,"result":{"id":1,"is_bot":true,"first_name":"t","username":"t_bot"}}`)
			return
		}
		r.ParseForm()
		var commands []tgbotapi.BotCommand
		json.Unmarshal([]byte(r.FormValue("commands")), &commands)
		var scope struct {
			Type   string `json:"type"`
			ChatID int64  `json:"chat_id"`
		}
		json.Unmarshal([]byte(r.FormValue("scope")), &scope)
		if scope.Type != "chat" || scope.ChatID != 100 {
			t.Error("menu is not personal")
		}
		menus <- commands
		fmt.Fprint(w, `{"ok":true,"result":true}`)
	}))
	defer srv.Close()
	bot, err := tgbotapi.NewBotAPIWithAPIEndpoint("test", srv.URL+"/bot%s/%s")
	if err != nil {
		t.Fatal(err)
	}
	stop := startUserMenuSync(bot, store, reg)
	defer stop()
	waitMenu := func() []tgbotapi.BotCommand {
		t.Helper()
		select {
		case commands := <-menus:
			return commands
		case <-time.After(3 * time.Second):
			t.Fatal("menu was not updated")
			return nil
		}
	}
	if !hasMenuCommand(waitMenu(), "section_mtproto") {
		t.Fatal("startup selection missing")
	}
	if _, err = store.RevokeByName("alice", RoleMtprotoUserControl); err != nil {
		t.Fatal(err)
	}
	if got := waitMenu(); len(got) != 1 || got[0].Command != "start" {
		t.Fatal("role removal did not update menu")
	}
	if _, err = store.GrantByName("alice", RoleMtprotoUserControl); err != nil {
		t.Fatal(err)
	}
	if !hasMenuCommand(waitMenu(), "section_mtproto") {
		t.Fatal("role grant did not restore selection")
	}
	if _, err = store.DeleteByName("alice"); err != nil {
		t.Fatal(err)
	}
	if len(waitMenu()) != 1 {
		t.Fatal("deleted user's menu not cleared")
	}
}
