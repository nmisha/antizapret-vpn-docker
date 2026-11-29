package bot

import (
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

type MenuPreferences struct {
	Commands []string `json:"commands"`
	Groups   []string `json:"groups"`
}

func defaultMenuPreferences() MenuPreferences {
	return MenuPreferences{Commands: []string{"/help"}, Groups: []string{}}
}
func userMenuPreferences(u User) MenuPreferences {
	if u.Menu == nil {
		return defaultMenuPreferences()
	}
	return MenuPreferences{Commands: append([]string{}, u.Menu.Commands...), Groups: append([]string{}, u.Menu.Groups...)}
}

func personalMenuCommands(reg *CommandRegistry, u User, prefs MenuPreferences) []tgbotapi.BotCommand {
	commands := []tgbotapi.BotCommand{{Command: "start", Description: "Открыть меню бота"}}
	if u.Disabled {
		return commands
	}
	for _, g := range helpGroupsForUser(reg, u) {
		if slices.Contains(prefs.Groups, g.Key) {
			commands = append(commands, tgbotapi.BotCommand{Command: "section_" + g.Key, Description: "Раздел: " + g.Title})
		}
	}
	for _, spec := range reg.VisibleSpecsForUser(u) {
		if spec.Cmd != "/start" && slices.Contains(prefs.Commands, spec.Cmd) {
			commands = append(commands, tgbotapi.BotCommand{Command: strings.TrimPrefix(spec.Cmd, "/"), Description: shortLabel(spec.Desc, 256)})
		}
	}
	return commands
}

func (us *UsersStore) setMenuPreferences(id int64, prefs *MenuPreferences) (User, error) {
	us.mu.Lock()
	defer us.mu.Unlock()
	snap, err := us.loadUnlocked()
	if err != nil {
		return User{}, err
	}
	for i := range snap.List {
		if snap.List[i].TelegramID == id {
			snap.List[i].Menu = prefs
			if err = us.saveUnlocked(snap.List); err != nil {
				return User{}, err
			}
			return snap.List[i], nil
		}
	}
	return User{}, fmt.Errorf("пользователь не найден")
}

func publishPersonalMenu(bot *tgbotapi.BotAPI, reg *CommandRegistry, u User) error {
	commands := personalMenuCommands(reg, u, userMenuPreferences(u))
	if len(commands) > 100 {
		return fmt.Errorf("в меню Telegram допускается не более 100 команд")
	}
	_, err := bot.Request(tgbotapi.NewSetMyCommandsWithScope(tgbotapi.NewBotCommandScopeChat(u.TelegramID), commands...))
	return err
}

// All store writes signal this single worker, including grants, revokes, role
// buttons, disables and deletion. Network calls never hold the users store lock.
// Re-read after a queued change so an older publication cannot be the final one.
func startUserMenuSync(bot *tgbotapi.BotAPI, store *UsersStore, reg *CommandRegistry) func() {
	store.menuChanged = make(chan struct{}, 1)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		last := map[int64]string{}
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-store.menuChanged:
			case <-ticker.C:
			}
			users, err := store.ListUsers()
			if err != nil {
				log.Printf("Personal menu sync: %v", err)
				continue
			}
			present := map[int64]bool{}
			for _, u := range users {
				present[u.TelegramID] = true
				commands := personalMenuCommands(reg, u, userMenuPreferences(u))
				data, _ := json.Marshal(commands)
				if last[u.TelegramID] == string(data) {
					continue
				}
				if err = publishPersonalMenu(bot, reg, u); err != nil {
					log.Printf("Personal menu sync tg_id=%d: %v", u.TelegramID, err)
					continue
				}
				last[u.TelegramID] = string(data)
			}
			for id := range last {
				if !present[id] {
					if err = publishPersonalMenu(bot, reg, User{TelegramID: id, Disabled: true}); err != nil {
						log.Printf("Personal menu cleanup tg_id=%d: %v", id, err)
					} else {
						delete(last, id)
					}
				}
			}
		}
	}()
	store.menuChanged <- struct{}{}
	return func() { close(stop); <-done }
}

func RegisterPersonalMenuHandlers(reg *CommandRegistry) {
	reg.Command(CommandSpec{Cmd: "/menu", Desc: "настроить персональное меню Telegram", Section: secQuickStart}, func(ctx *Ctx, _ string) { openPersonalMenu(ctx) }, RequirePrivateWithOpenDM("Настройка меню доступна в личных сообщениях с ботом."))
	groups := append([]helpGroup{}, helpGroups...)
	groups = append(groups, helpGroup{Key: "other", Title: "Прочее"})
	for _, g := range groups {
		key := g.Key
		reg.Handle("/section_"+key, func(ctx *Ctx, _ string) { showHelp(ctx, key) })
	}
}

func openPersonalMenu(ctx *Ctx) {
	if !ctx.IsPrivate {
		reply(ctx.Bot, ctx.ChatID, "Настройка меню доступна только в личных сообщениях.")
		return
	}
	if gCmdRegistry == nil {
		reply(ctx.Bot, ctx.ChatID, "Реестр команд недоступен.")
		return
	}
	prefs := userMenuPreferences(ctx.User)
	data, _ := json.Marshal(prefs)
	setConv(ctx.ChatID, ctx.TgID, ConvState{Mode: ConvPersonalMenu, Draft: string(data)})
	showPersonalMenu(ctx, prefs, "", 0)
}

func toggleMenuValue(values []string, value string) []string {
	if slices.Contains(values, value) {
		return slices.DeleteFunc(values, func(v string) bool { return v == value })
	}
	return append(values, value)
}
func menuMark(selected bool) string {
	if selected {
		return "✅ "
	}
	return "⬜ "
}

func menuGroupCommands(reg *CommandRegistry, u User, key string) []CommandSpec {
	for _, g := range helpGroupsForUser(reg, u) {
		if g.Key == key {
			var specs []CommandSpec
			for _, block := range g.Blocks {
				for _, s := range block.Items {
					if s.Cmd != "/start" {
						specs = append(specs, s)
					}
				}
			}
			return specs
		}
	}
	return nil
}

func showPersonalMenu(ctx *Ctx, prefs MenuPreferences, key string, page int) {
	var rows [][]tgbotapi.InlineKeyboardButton
	text := "⚙️ Персональное меню Telegram\n/start всегда включён. Отметь разделы и отдельные команды, затем нажми «Сохранить».\nРаздел добавляет одну команду открытия своего экрана, а не все команды внутри."
	if key == "" {
		for _, g := range helpGroupsForUser(gCmdRegistry, ctx.User) {
			rows = append(rows, tgbotapi.NewInlineKeyboardRow(
				tgbotapi.NewInlineKeyboardButtonData(menuMark(slices.Contains(prefs.Groups, g.Key))+"Раздел: "+g.Title, "menu:group:"+g.Key),
				tgbotapi.NewInlineKeyboardButtonData("Команды →", "menu:list:"+g.Key+":0"),
			))
		}
	} else {
		specs := menuGroupCommands(gCmdRegistry, ctx.User, key)
		const pageSize = 8
		pages := (len(specs) + pageSize - 1) / pageSize
		if pages < 1 {
			pages = 1
		}
		if page < 0 {
			page = 0
		}
		if page >= pages {
			page = pages - 1
		}
		text = fmt.Sprintf("⚙️ Отдельные команды — страница %d/%d\n/start всегда включён. Выбор команды не включает весь раздел.", page+1, pages)
		for i := page * pageSize; i < len(specs) && i < (page+1)*pageSize; i++ {
			s := specs[i]
			data := fmt.Sprintf("menu:toggle:%s:%s:%d", strings.TrimPrefix(s.Cmd, "/"), key, page)
			rows = append(rows, tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData(menuMark(slices.Contains(prefs.Commands, s.Cmd))+s.Cmd+" — "+shortLabel(s.Desc, 45), data)))
		}
		var nav []tgbotapi.InlineKeyboardButton
		if page > 0 {
			nav = append(nav, tgbotapi.NewInlineKeyboardButtonData("←", fmt.Sprintf("menu:list:%s:%d", key, page-1)))
		}
		if page+1 < pages {
			nav = append(nav, tgbotapi.NewInlineKeyboardButtonData("→", fmt.Sprintf("menu:list:%s:%d", key, page+1)))
		}
		if len(nav) > 0 {
			rows = append(rows, nav)
		}
		rows = append(rows, tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData("← Разделы", "menu:list::0")))
	}
	rows = append(rows, tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData("Сохранить", "menu:save"), tgbotapi.NewInlineKeyboardButtonData("Сбросить настройки", "menu:reset")))
	rows = append(rows, tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData("Отмена", "ui:cancel")))
	showOrEditHTML(ctx, htmlEscape(text), tgbotapi.NewInlineKeyboardMarkup(rows...))
}

func handlePersonalMenuCallback(ctx *Ctx, data string) {
	if !ctx.IsPrivate {
		reply(ctx.Bot, ctx.ChatID, "Настройка меню доступна только в личных сообщениях.")
		return
	}
	if data == "open" {
		openPersonalMenu(ctx)
		return
	}
	if gCmdRegistry == nil {
		return
	}
	st, ok := getConv(ctx.ChatID, ctx.TgID)
	if !ok || st.Mode != ConvPersonalMenu {
		reply(ctx.Bot, ctx.ChatID, "Настройка меню устарела. Открой /menu заново.")
		return
	}
	var prefs MenuPreferences
	if json.Unmarshal([]byte(st.Draft), &prefs) != nil {
		clearConv(ctx.ChatID, ctx.TgID)
		return
	}
	parts := strings.Split(data, ":")
	key := ""
	page := 0
	switch parts[0] {
	case "save", "reset":
		var saved *MenuPreferences
		if parts[0] == "save" {
			// Recheck current roles when saving, including drafts opened earlier.
			valid := personalMenuCommands(gCmdRegistry, ctx.User, prefs)
			if len(valid) > 100 {
				reply(ctx.Bot, ctx.ChatID, "Выбрано больше 100 пунктов. Убери часть команд.")
				return
			}
			clean := MenuPreferences{Commands: []string{}, Groups: []string{}}
			for _, c := range valid {
				if c.Command == "start" {
					continue
				}
				if g, ok := strings.CutPrefix(c.Command, "section_"); ok {
					clean.Groups = append(clean.Groups, g)
				} else {
					clean.Commands = append(clean.Commands, "/"+c.Command)
				}
			}
			saved = &clean
		}
		if _, err := ctx.UsersStore.setMenuPreferences(ctx.TgID, saved); err != nil {
			replyServiceError(ctx, "меню", "Не удалось сохранить настройки меню", err)
			return
		}
		clearConv(ctx.ChatID, ctx.TgID)
		reply(ctx.Bot, ctx.ChatID, "Настройки меню сохранены. Меню Telegram обновится автоматически; при задержке закрой и открой его снова.")
		return
	case "group":
		if len(parts) != 2 {
			return
		}
		allowed := false
		for _, g := range helpGroupsForUser(gCmdRegistry, ctx.User) {
			if g.Key == parts[1] {
				allowed = true
			}
		}
		if !allowed {
			reply(ctx.Bot, ctx.ChatID, "Раздел больше недоступен по текущим ролям.")
			return
		}
		prefs.Groups = toggleMenuValue(prefs.Groups, parts[1])
	case "list":
		if len(parts) != 3 {
			return
		}
		key = parts[1]
		page, _ = strconv.Atoi(parts[2])
	case "toggle":
		if len(parts) != 4 {
			return
		}
		key = parts[2]
		page, _ = strconv.Atoi(parts[3])
		command := "/" + parts[1]
		allowed := false
		for _, s := range menuGroupCommands(gCmdRegistry, ctx.User, key) {
			if s.Cmd == command {
				allowed = true
			}
		}
		if !allowed {
			reply(ctx.Bot, ctx.ChatID, "Команда больше недоступна по текущим ролям.")
			return
		}
		prefs.Commands = toggleMenuValue(prefs.Commands, command)
	default:
		return
	}
	encoded, _ := json.Marshal(prefs)
	st.Draft = string(encoded)
	setConv(ctx.ChatID, ctx.TgID, st)
	showPersonalMenu(ctx, prefs, key, page)
}
