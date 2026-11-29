package bot

import (
	"crypto/rand"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

func RegisterAdGuardAllowHandlers(reg *CommandRegistry) {
	for _, command := range []struct {
		cmd, args, desc string
		handler         HandlerFunc
	}{
		{"/agh_allow", "[domain]", "разрешить домен и поддомены в DNS-фильтрации", func(ctx *Ctx, arg string) { handleAghAllowInput(ctx, arg, false) }},
		{"/agh_unallow", "[domain] [owner|all]", "удалить исключение; Admin: владелец или all для всех", func(ctx *Ctx, arg string) { handleAghAllowInput(ctx, arg, true) }},
		{"/agh_allowlist", "[all]", "свои исключения; all для Admin", handleAghAllowList},
	} {
		reg.Command(CommandSpec{Cmd: command.cmd, Args: command.args, Desc: command.desc, Section: secDomains, NeedAny: []Role{RoleAdGuardAllowEditor}}, command.handler,
			RequirePrivateWithOpenDM("Управление исключениями AdGuard доступно в личных сообщениях с ботом."))
		reg.Alias(strings.TrimPrefix(command.cmd, "/"), command.cmd)
	}
}
func aghAllowAccess(ctx *Ctx) bool {
	if !ctx.IsPrivate {
		reply(ctx.Bot, ctx.ChatID, "Управление исключениями доступно только в личных сообщениях.")
		return false
	}
	if !ctx.User.Has(RoleAdGuardAllowEditor) {
		reply(ctx.Bot, ctx.ChatID, needAnyDeniedText([]Role{RoleAdGuardAllowEditor}))
		return false
	}
	return true
}
func handleAghAllowInput(ctx *Ctx, arg string, remove bool) {
	if !aghAllowAccess(ctx) {
		clearConv(ctx.ChatID, ctx.TgID)
		return
	}
	fields := strings.Fields(arg)
	if len(fields) == 0 {
		mode := ConvAghAllowInput
		prompt := "Введи домен для разрешения, например example.com. Исключение действует для всех DNS-клиентов и включает поддомены."
		if remove {
			mode = ConvAghUnallowInput
			prompt = "Введи домен для удаления исключения, например example.com."
			if ctx.User.Has(RoleAdmin) {
				prompt += " Можно указать владельца: example.com имя_пользователя (или Telegram ID). Для удаления у всех: example.com all."
			}
		}
		setConv(ctx.ChatID, ctx.TgID, ConvState{Mode: mode})
		m := tgbotapi.NewMessage(ctx.ChatID, prompt+"\n/cancel — отмена")
		m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData("Отмена", "ui:cancel")))
		_, err := ctx.Bot.Send(m)
		logSendErrorIfEnabled(ctx.ChatID, err, "send message", m.Text)
		return
	}
	if len(fields) > 2 || (!remove && len(fields) > 1) {
		reply(ctx.Bot, ctx.ChatID, "Укажи один домен. При удалении Admin может добавить имя владельца, Telegram ID или all для всех пользователей.")
		return
	}
	domain, err := normalizeAghAllowDomain(fields[0])
	if err != nil {
		reply(ctx.Bot, ctx.ChatID, err.Error())
		return
	}
	ownerID, ownerName := ctx.TgID, ctx.User.Name
	if len(fields) == 2 {
		if !ctx.User.Has(RoleAdmin) {
			reply(ctx.Bot, ctx.ChatID, "Удалять чужие исключения может только Admin.")
			return
		}
		if strings.EqualFold(fields[1], "all") {
			ownerID, ownerName = 0, "всех пользователей"
		} else {
			// Numeric IDs also permit removing sections of users already deleted from the bot.
			ownerID, err = strconv.ParseInt(fields[1], 10, 64)
			if err != nil {
				if ctx.UsersStore == nil {
					reply(ctx.Bot, ctx.ChatID, "Не удалось найти пользователя. Укажи Telegram ID из /agh_allowlist all.")
					return
				}
				u, ok, e := ctx.UsersStore.GetByName(fields[1])
				if e != nil || !ok {
					reply(ctx.Bot, ctx.ChatID, "Пользователь не найден. Можно указать Telegram ID из /agh_allowlist all.")
					return
				}
				ownerID = u.TelegramID
				ownerName = u.Name
			} else {
				ownerName = fields[1]
			}
			if ownerID <= 0 {
				reply(ctx.Bot, ctx.ChatID, "Некорректный Telegram ID.")
				return
			}
		}
	}
	clearConv(ctx.ChatID, ctx.TgID)
	if remove {
		token := rand.Text()
		setConv(ctx.ChatID, ctx.TgID, ConvState{Mode: ConvAghUnallowConfirm, Draft: domain, TargetID: ownerID, TargetName: ownerName, SearchPrefix: token})
		prompt := fmt.Sprintf("Удалить исключение %s у %s (tg_id=%d)? Это не создаст блокирующее правило.", domain, ownerName, ownerID)
		if ownerID == 0 {
			prompt = fmt.Sprintf("Удалить исключение %s из ВСЕХ пользовательских секций, включая свою? Другие домены и правила вне блока бота сохранятся. Это не создаст блокирующее правило.", domain)
		}
		sendConfirm(ctx, prompt, "agh:unallow", token)
		return
	}
	c, err := newAghClientFromEnv()
	if err != nil {
		replyServiceError(ctx, "AdGuard", "Не удалось подключиться к AdGuard", err)
		return
	}
	changed, err := c.changeAllow(ownerID, ownerName, domain, false)
	if err != nil {
		replyServiceError(ctx, "AdGuard", "Не удалось сохранить исключение", err)
		return
	}
	if !changed {
		reply(ctx.Bot, ctx.ChatID, "Уже есть в твоей секции: "+domain)
		return
	}
	reply(ctx.Bot, ctx.ChatID, "Добавлено исключение: "+domain+" и его поддомены. Действует для всех DNS-клиентов.")
	c.replyAllowCheck(ctx, domain)
}
func confirmAghUnallow(ctx *Ctx, token string) {
	if !aghAllowAccess(ctx) {
		clearConv(ctx.ChatID, ctx.TgID)
		return
	}
	st, ok := getConv(ctx.ChatID, ctx.TgID)
	if !ok || st.Mode != ConvAghUnallowConfirm || token != st.SearchPrefix {
		reply(ctx.Bot, ctx.ChatID, "Подтверждение устарело. Повтори /agh_unallow.")
		return
	}
	if st.TargetID != ctx.TgID && !ctx.User.Has(RoleAdmin) {
		clearConv(ctx.ChatID, ctx.TgID)
		reply(ctx.Bot, ctx.ChatID, "Удалять чужие исключения может только Admin.")
		return
	}
	clearConv(ctx.ChatID, ctx.TgID)
	c, err := newAghClientFromEnv()
	if err != nil {
		replyServiceError(ctx, "AdGuard", "Не удалось подключиться к AdGuard", err)
		return
	}
	changed, err := c.changeAllow(st.TargetID, st.TargetName, st.Draft, true)
	if err != nil {
		replyServiceError(ctx, "AdGuard", "Не удалось удалить исключение", err)
		return
	}
	if !changed {
		if st.TargetID == 0 {
			reply(ctx.Bot, ctx.ChatID, "Исключение не найдено ни в одной пользовательской секции: "+st.Draft)
			return
		}
		reply(ctx.Bot, ctx.ChatID, "В указанной секции исключение не найдено: "+st.Draft)
		return
	}
	if st.TargetID == 0 {
		reply(ctx.Bot, ctx.ChatID, "Удалено исключение "+st.Draft+" из всех пользовательских секций. Другие домены и правила вне блока бота сохранены.")
		return
	}
	reply(ctx.Bot, ctx.ChatID, fmt.Sprintf("Удалено исключение %s у %s. Другие исключения, включая записи других пользователей, сохранены.", st.Draft, st.TargetName))
}
func handleAghAllowList(ctx *Ctx, arg string) {
	if !aghAllowAccess(ctx) {
		return
	}
	all := strings.EqualFold(strings.TrimSpace(arg), "all")
	if strings.TrimSpace(arg) != "" && !all {
		reply(ctx.Bot, ctx.ChatID, "Используй /agh_allowlist или /agh_allowlist all (Admin).")
		return
	}
	if all && !ctx.User.Has(RoleAdmin) {
		reply(ctx.Bot, ctx.ChatID, needAnyDeniedText([]Role{RoleAdmin}))
		return
	}
	c, err := newAghClientFromEnv()
	if err != nil {
		replyServiceError(ctx, "AdGuard", "Не удалось подключиться к AdGuard", err)
		return
	}
	rules, err := c.userRules()
	if err != nil {
		replyServiceError(ctx, "AdGuard", "Не удалось получить исключения", err)
		return
	}
	d, err := parseAghAllowRules(rules)
	if err != nil {
		replyServiceError(ctx, "AdGuard", "Не удалось прочитать секции", err)
		return
	}
	var b strings.Builder
	for _, s := range d.Sections {
		if all || s.ID == ctx.TgID {
			fmt.Fprintf(&b, "%s (tg_id=%d):\n", s.Name, s.ID)
			for _, domain := range s.Domains {
				fmt.Fprintf(&b, "%s\n", domain)
			}
			b.WriteString("\n")
		}
	}
	if b.Len() == 0 {
		reply(ctx.Bot, ctx.ChatID, "Исключений пока нет.")
		return
	}
	sendTextChunks(ctx.Bot, ctx.ChatID, b.String())
}
func (c *aghClient) replyAllowCheck(ctx *Ctx, domain string) {
	var result struct {
		Reason string `json:"reason"`
	}
	err := c.allowAPI(http.MethodGet, "filtering/check_host?name="+url.QueryEscape(domain), nil, &result)
	if err != nil {
		reply(ctx.Bot, ctx.ChatID, "Исключение сохранено. Проверить результат фильтрации не удалось.")
		return
	}
	if strings.HasPrefix(result.Reason, "Filtered") {
		reply(ctx.Bot, ctx.ChatID, "Исключение сохранено, но AdGuard всё ещё сообщает блокировку: "+result.Reason+". Нужна проверка других правил.")
	}
}
