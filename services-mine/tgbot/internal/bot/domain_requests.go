package bot

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

type domainRequestCard struct {
	ChatID    int64 `json:"chat_id"`
	MessageID int   `json:"message_id"`
}
type domainRequest struct {
	ID        string              `json:"id"`
	Kind      string              `json:"kind"`
	Domain    string              `json:"domain"`
	UserID    int64               `json:"user_id"`
	UserName  string              `json:"user_name"`
	CreatedAt time.Time           `json:"created_at"`
	Status    string              `json:"status"`
	AdminID   int64               `json:"admin_id,omitempty"`
	AdminName string              `json:"admin_name,omitempty"`
	Reply     string              `json:"reply,omitempty"`
	DecidedAt *time.Time          `json:"decided_at,omitempty"`
	Cards     []domainRequestCard `json:"cards,omitempty"`
}

var domainRequestsMu sync.Mutex

// Used only under domainRequestsMu. Reuse stores so concurrent additions never
// acquire different locks for the same FAR file.
var domainRequestFarStores = map[string]*Store{}

func domainRequestsPath(ctx *Ctx) string {
	return filepath.Join(filepath.Dir(ctx.UsersStore.Path), "domain_requests.json")
}
func loadDomainRequests(ctx *Ctx) ([]domainRequest, error) {
	b, err := os.ReadFile(domainRequestsPath(ctx))
	if os.IsNotExist(err) {
		return []domainRequest{}, nil
	}
	if err != nil {
		return nil, err
	}
	var requests []domainRequest
	err = json.Unmarshal(b, &requests)
	return requests, err
}
func saveDomainRequests(ctx *Ctx, requests []domainRequest) error {
	b, err := json.MarshalIndent(requests, "", "  ")
	if err != nil {
		return err
	}
	path := domainRequestsPath(ctx)
	tmp := path + ".tmp"
	if err = os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
func domainRequestKind(kind string) string {
	if kind == "far" {
		return "Через FAR"
	}
	return "Разрешить домен"
}
func domainRequestText(r domainRequest) string {
	status := map[string]string{"pending": "ожидает решения", "applying": "принятие запущено; можно повторить принятие", "accepted": "одобрена", "rejected": "отклонена"}[r.Status]
	text := fmt.Sprintf("Заявка #%s — %s\nДомен: %s\nОт: %s (tg_id=%d)\nСоздана: %s\nСтатус: %s", r.ID, domainRequestKind(r.Kind), r.Domain, r.UserName, r.UserID, r.CreatedAt.In(time.FixedZone("MSK", 3*60*60)).Format("2006-01-02 15:04 МСК"), status)
	if r.AdminID != 0 {
		text += fmt.Sprintf("\nАдминистратор: %s", r.AdminName)
	}
	if r.Reply != "" {
		text += "\nОтвет: " + r.Reply
	}
	return text
}
func domainRequestButtons(id string) tgbotapi.InlineKeyboardMarkup {
	return tgbotapi.NewInlineKeyboardMarkup(
		tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData("Принять", "dreq:accept:"+id), tgbotapi.NewInlineKeyboardButtonData("Отклонить", "dreq:reject:"+id)),
		tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData("Принять+ответить", "dreq:accept_reply:"+id), tgbotapi.NewInlineKeyboardButtonData("Отклонить+ответить", "dreq:reject_reply:"+id)),
	)
}
func RegisterDomainRequestHandlers(reg *CommandRegistry) {
	for _, c := range []struct{ cmd, desc, kind string }{{"/request_far", "попросить маршрутизацию домена через FAR", "far"}, {"/request_allow", "попросить разрешить домен в AdGuard", "allow"}} {
		kind := c.kind
		reg.Command(CommandSpec{Cmd: c.cmd, Args: "[domain]", Desc: c.desc, Section: secDomains}, func(ctx *Ctx, arg string) { handleDomainRequestInput(ctx, arg, kind) }, RequirePrivateWithOpenDM("Заявки доступны в личных сообщениях с ботом."))
		reg.Alias(strings.TrimPrefix(c.cmd, "/"), c.cmd)
	}
	reg.Command(CommandSpec{Cmd: "/request_domain", Desc: "заявка: Через FAR / Разрешить домен", Section: secDomains}, func(ctx *Ctx, _ string) {
		m := tgbotapi.NewMessage(ctx.ChatID, "Что запросить для домена?")
		m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData("🌍 Через FAR", "dreq:new:far"), tgbotapi.NewInlineKeyboardButtonData("🔓 Разрешить домен", "dreq:new:allow")))
		_, err := ctx.Bot.Send(m)
		logSendErrorIfEnabled(ctx.ChatID, err, "send message", "domain request menu")
	}, RequirePrivateWithOpenDM("Заявки доступны в личных сообщениях с ботом."))
	reg.Command(CommandSpec{Cmd: "/domain_requests", Desc: "открытые заявки на домены", Section: secAdminServices, NeedAny: []Role{RoleAdmin}}, showDomainRequests, RequirePrivateWithOpenDM("Заявки доступны в личных сообщениях с ботом."))
}
func handleDomainRequestInput(ctx *Ctx, arg, kind string) {
	if !ctx.IsPrivate {
		return
	}
	if kind != "far" && kind != "allow" {
		return
	}
	if strings.TrimSpace(arg) == "" {
		setConv(ctx.ChatID, ctx.TgID, ConvState{Mode: ConvDomainRequestInput, Draft: kind})
		m := tgbotapi.NewMessage(ctx.ChatID, domainRequestKind(kind)+": введи домен или ссылку отдельным сообщением.\n/cancel — отмена")
		m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData("Отмена", "ui:cancel")))
		_, err := ctx.Bot.Send(m)
		logSendErrorIfEnabled(ctx.ChatID, err, "send message", "domain request input")
		return
	}
	domain, err := normalizeAghAllowDomain(arg)
	if err != nil {
		reply(ctx.Bot, ctx.ChatID, err.Error())
		return
	}
	admins, err := ctx.UsersStore.ListAdmins()
	if err != nil {
		replyServiceError(ctx, "заявки", "Не удалось прочитать администраторов", err)
		return
	}
	if len(admins) == 0 {
		reply(ctx.Bot, ctx.ChatID, "Нет активных администраторов для рассмотрения заявки.")
		return
	}
	domainRequestsMu.Lock()
	defer domainRequestsMu.Unlock()
	requests, err := loadDomainRequests(ctx)
	if err != nil {
		replyServiceError(ctx, "заявки", "Не удалось прочитать заявки", err)
		return
	}
	open := 0
	for _, r := range requests {
		if r.UserID == ctx.TgID && (r.Status == "pending" || r.Status == "applying") {
			open++
			if r.Kind == kind && r.Domain == domain {
				reply(ctx.Bot, ctx.ChatID, "Такая заявка уже ожидает решения: #"+r.ID)
				clearConv(ctx.ChatID, ctx.TgID)
				return
			}
		}
	}
	if open >= 5 {
		reply(ctx.Bot, ctx.ChatID, "У тебя уже 5 открытых заявок. Дождись решения администратора.")
		return
	}
	var random [8]byte
	if _, err = rand.Read(random[:]); err != nil {
		replyServiceError(ctx, "заявки", "Не удалось создать заявку", err)
		return
	}
	r := domainRequest{ID: hex.EncodeToString(random[:]), Kind: kind, Domain: domain, UserID: ctx.TgID, UserName: ctx.User.Name, CreatedAt: time.Now().UTC(), Status: "pending"}
	requests = append(requests, r)
	if err = saveDomainRequests(ctx, requests); err != nil {
		replyServiceError(ctx, "заявки", "Не удалось сохранить заявку", err)
		return
	}
	clearConv(ctx.ChatID, ctx.TgID)
	delivered := 0
	for _, admin := range admins {
		m := tgbotapi.NewMessage(admin.TelegramID, domainRequestText(r))
		m.DisableWebPagePreview = true
		m.ReplyMarkup = domainRequestButtons(r.ID)
		message, e := ctx.Bot.Send(m)
		if e == nil {
			delivered++
			r.Cards = append(r.Cards, domainRequestCard{ChatID: admin.TelegramID, MessageID: message.MessageID})
		}
		logSendErrorIfEnabled(admin.TelegramID, e, "send message", "domain request")
	}
	requests[len(requests)-1] = r
	if err = saveDomainRequests(ctx, requests); err != nil {
		replyServiceError(ctx, "заявки", "Заявка сохранена, но не удалось сохранить карточки уведомлений", err)
	}
	text := "Заявка #" + r.ID + " сохранена: " + domainRequestKind(kind) + " — " + domain + ". Администратор рассмотрит её и при необходимости ответит сюда."
	if delivered == 0 {
		text += " Доставить уведомления админам не удалось; заявка доступна им через /domain_requests."
	}
	reply(ctx.Bot, ctx.ChatID, text)
}
func handleDomainRequestCallback(ctx *Ctx, data string) {
	if !ctx.IsPrivate {
		reply(ctx.Bot, ctx.ChatID, "Заявки доступны только в личных сообщениях.")
		return
	}
	action, id, ok := strings.Cut(data, ":")
	if !ok {
		return
	}
	if action == "new" {
		handleDomainRequestInput(ctx, "", id)
		return
	}
	if !ctx.User.Has(RoleAdmin) {
		reply(ctx.Bot, ctx.ChatID, needAnyDeniedText([]Role{RoleAdmin}))
		return
	}
	switch action {
	case "accept", "reject":
		decideDomainRequest(ctx, id, action, "")
	case "accept_reply", "reject_reply":
		domainRequestsMu.Lock()
		requests, err := loadDomainRequests(ctx)
		domainRequestsMu.Unlock()
		if err != nil {
			replyServiceError(ctx, "заявки", "Не удалось прочитать заявки", err)
			return
		}
		found := false
		for _, r := range requests {
			if r.ID == id {
				found = true
				if r.Status != "pending" && r.Status != "applying" {
					reply(ctx.Bot, ctx.ChatID, "Заявка уже обработана.\n"+domainRequestText(r))
					return
				}
			}
		}
		if !found {
			reply(ctx.Bot, ctx.ChatID, "Заявка не найдена.")
			return
		}
		setConv(ctx.ChatID, ctx.TgID, ConvState{Mode: ConvDomainRequestReply, TargetName: id, Draft: strings.TrimSuffix(action, "_reply")})
		reply(ctx.Bot, ctx.ChatID, "Напиши ответ пользователю (до 2000 символов). Решение будет выполнено после ввода ответа. /cancel — отмена без решения.")
	}
}
func showDomainRequests(ctx *Ctx, _ string) {
	domainRequestsMu.Lock()
	defer domainRequestsMu.Unlock()
	requests, err := loadDomainRequests(ctx)
	if err != nil {
		replyServiceError(ctx, "заявки", "Не удалось прочитать заявки", err)
		return
	}
	count := 0
	for i := range requests {
		r := &requests[i]
		if r.Status != "pending" && r.Status != "applying" {
			continue
		}
		count++
		m := tgbotapi.NewMessage(ctx.ChatID, domainRequestText(*r))
		m.ReplyMarkup = domainRequestButtons(r.ID)
		message, e := ctx.Bot.Send(m)
		err = e
		if e == nil {
			r.Cards = append(r.Cards, domainRequestCard{ChatID: ctx.ChatID, MessageID: message.MessageID})
		}
		logSendErrorIfEnabled(ctx.ChatID, err, "send message", "domain request queue")
		if count >= 20 {
			reply(ctx.Bot, ctx.ChatID, "Показаны первые 20 открытых заявок. После обработки открой список заново.")
			break
		}
	}
	if count == 0 {
		reply(ctx.Bot, ctx.ChatID, "Открытых заявок нет.")
	} else if err = saveDomainRequests(ctx, requests); err != nil {
		replyServiceError(ctx, "заявки", "Не удалось сохранить карточки списка", err)
	}
}

// Called with the persistent request lock held. Both backends are idempotent,
// allowing an interrupted acceptance to be retried safely after a restart.
func applyDomainRequest(ctx *Ctx, r domainRequest, user User) error {
	if r.Kind == "allow" {
		client, err := newAghClientFromEnv()
		if err != nil {
			return err
		}
		_, err = client.changeAllow(user.TelegramID, user.Name, r.Domain, false)
		return err
	}
	if r.Kind != "far" {
		return fmt.Errorf("unknown request kind")
	}
	if ctx.Domains == nil {
		return fmt.Errorf("domain store is not configured")
	}
	store := ctx.Domains
	if path := envTrim("DOMAINS_WORLD_FILE"); path != "" && filepath.Clean(path) != filepath.Clean(store.Path) {
		key, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		if domainRequestFarStores[key] == nil {
			domainRequestFarStores[key] = NewStore(key)
		}
		store = domainRequestFarStores[key]
	}
	_, err := store.AddDomain(user.Name, r.Domain)
	return err
}
func decideDomainRequest(ctx *Ctx, id, action, answer string) {
	if !ctx.IsPrivate || !ctx.User.Has(RoleAdmin) {
		reply(ctx.Bot, ctx.ChatID, "Недостаточно прав для решения заявки.")
		return
	}
	if action != "accept" && action != "reject" {
		return
	}
	domainRequestsMu.Lock()
	defer domainRequestsMu.Unlock()
	requests, err := loadDomainRequests(ctx)
	if err != nil {
		replyServiceError(ctx, "заявки", "Не удалось прочитать заявки", err)
		return
	}
	index := -1
	for i, r := range requests {
		if r.ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		reply(ctx.Bot, ctx.ChatID, "Заявка не найдена.")
		return
	}
	r := &requests[index]
	if r.Status != "pending" && r.Status != "applying" {
		reply(ctx.Bot, ctx.ChatID, "Заявка уже обработана.\n"+domainRequestText(*r))
		return
	}
	if r.Status == "applying" && action == "reject" {
		reply(ctx.Bot, ctx.ChatID, "Принятие заявки уже запускалось. Повтори «Принять», чтобы проверить и завершить его; отклонение сейчас заблокировано.")
		return
	}
	user, exists, err := ctx.UsersStore.GetByID(r.UserID)
	if err != nil {
		replyServiceError(ctx, "заявки", "Не удалось проверить пользователя", err)
		return
	}
	if action == "accept" {
		if !exists || user.Disabled {
			reply(ctx.Bot, ctx.ChatID, "Пользователь удалён или отключён. Принятие недоступно.")
			return
		}
		if r.Status == "applying" && answer == "" {
			answer = r.Reply
		}
		r.Status = "applying"
		r.AdminID = ctx.TgID
		r.AdminName = ctx.User.Name
		r.Reply = answer
		if err = saveDomainRequests(ctx, requests); err != nil {
			replyServiceError(ctx, "заявки", "Не удалось зафиксировать начало выполнения", err)
			return
		}
		if err = applyDomainRequest(ctx, *r, user); err != nil {
			replyServiceError(ctx, "заявки", "Принятие не подтверждено. Исправь причину и повтори «Принять»; повтор безопасен", err)
			return
		}
		r.Status = "accepted"
	} else {
		r.Status = "rejected"
		r.AdminID = ctx.TgID
		r.AdminName = ctx.User.Name
		r.Reply = answer
	}
	now := time.Now().UTC()
	r.DecidedAt = &now
	if err = saveDomainRequests(ctx, requests); err != nil {
		replyServiceError(ctx, "заявки", "Не удалось сохранить решение; повтори принятие для проверки результата", err)
		return
	}
	status := "одобрена"
	if action == "reject" {
		status = "отклонена"
	}
	text := fmt.Sprintf("Заявка #%s %s: %s — %s.", r.ID, status, domainRequestKind(r.Kind), r.Domain)
	if r.Status == "accepted" && r.Kind == "far" {
		text += " Домен добавлен в список FAR; применение зависит от обновления списков маршрутизации."
	}
	if answer != "" {
		text += "\nОтвет администратора: " + answer
	}
	if answer != "" && exists && !user.Disabled {
		_, e := ctx.Bot.Send(tgbotapi.NewMessage(r.UserID, text))
		if e != nil {
			reply(ctx.Bot, ctx.ChatID, "Решение сохранено, но уведомить пользователя не удалось.")
			logSendErrorIfEnabled(r.UserID, e, "send message", "domain request result")
		}
	}
	for _, card := range r.Cards {
		m := tgbotapi.NewEditMessageText(card.ChatID, card.MessageID, domainRequestText(*r))
		kb := tgbotapi.NewInlineKeyboardMarkup()
		m.ReplyMarkup = &kb
		_, e := ctx.Bot.Send(m)
		logSendErrorIfEnabled(card.ChatID, e, "edit message", "domain request closed")
	}
	reply(ctx.Bot, ctx.ChatID, text)
}
