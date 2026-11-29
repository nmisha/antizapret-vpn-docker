package bot

import (
	"strings"
)

func handleMtprotoCallback(ctx *Ctx, data string) {
	if !mtprotoEnabled() {
		reply(ctx.Bot, ctx.ChatID, mtprotoDisabledText)
		return
	}
	if !ctx.IsPrivate {
		reply(ctx.Bot, ctx.ChatID, "MTProto прокси доступны только в личных сообщениях боту.")
		return
	}
	client, err := newTelemtClientFromEnv()
	if err != nil {
		replyServiceError(ctx, "MTProto", "Действие недоступно", err)
		return
	}

	switch {
	case strings.HasPrefix(data, "mtp:u:we:") || strings.HasPrefix(data, "mtp:u:wd:"):
		handleMtpWebChange(ctx, client, strings.TrimPrefix(data, "mtp:u:"), false)
	case data == "mtp:u:back":
		handleMtproto(ctx, "")

	case strings.HasPrefix(data, "mtp:u:p:"):
		u, err := validateMtpUserAccess(ctx, client, strings.TrimPrefix(data, "mtp:u:p:"))
		if err != nil {
			replyServiceError(ctx, "MTProto", "Доступ к прокси недоступен", err)
			return
		}
		sendMtpUserActions(ctx, client, u, false)

	case strings.HasPrefix(data, "mtp:u:x:"):
		act, name, ok := strings.Cut(strings.TrimPrefix(data, "mtp:u:x:"), ":")
		if !ok {
			reply(ctx.Bot, ctx.ChatID, "Неверный формат.")
			return
		}
		u, err := validateMtpUserAccess(ctx, client, name)
		if err != nil {
			replyServiceError(ctx, "MTProto", "Доступ к прокси недоступен", err)
			return
		}
		switch act {
		case "web":
			sendMtpWebMenu(ctx, client, u, false)
		case "wlink":
			sendMtpWebLinks(ctx, client, u)
		case "link":
			sendMtpLink(ctx, u)
		case "rot":
			sendConfirm(ctx, "Выпустить новый секрет для "+mtpDisplayName(name, ctx.User.Has(RoleAdmin))+"? Старые MTProto- и WEB-ссылки перестанут работать на всех устройствах.", "mtp:u:rotate", name)
		default:
			reply(ctx.Bot, ctx.ChatID, "Неизвестное действие.")
		}

	case strings.HasPrefix(data, "mtp:a:"):
		if !ctx.User.Has(RoleAdmin) {
			reply(ctx.Bot, ctx.ChatID, "Недостаточно прав. Нужна роль Admin.")
			return
		}
		handleMtprotoAdminCallback(ctx, client, strings.TrimPrefix(data, "mtp:a:"))

	default:
		reply(ctx.Bot, ctx.ChatID, "Неизвестный callback.")
	}
}

func handleMtprotoAdminCallback(ctx *Ctx, client *telemtClient, data string) {
	showScope := func(scope wgAdminScope) {
		setMtpAdminScope(ctx.TgID, scope)
		users, err := getMtpUsersForScope(ctx, client, scope)
		if err != nil {
			reply(ctx.Bot, ctx.ChatID, "Ошибка: "+truncate(err.Error(), 3500))
			return
		}
		sendMtpUsersList(ctx, users, "mtp:a:p:", true)
	}

	switch {
	case strings.HasPrefix(data, "we:") || strings.HasPrefix(data, "wd:"):
		handleMtpWebChange(ctx, client, data, true)
	case data == "scope:my":
		showScope(wgAdminScope{Mode: wgScopeMy})
	case data == "scope:all":
		showScope(wgAdminScope{Mode: wgScopeAll})
	case data == "scope:user":
		sendMtpBotUsersList(ctx)
	case strings.HasPrefix(data, "user:"):
		showScope(wgAdminScope{Mode: wgScopeUser, UserName: normalizeName(strings.TrimPrefix(data, "user:"))})

	case data == "back":
		scope, ok := getMtpAdminScope(ctx.TgID)
		if !ok {
			handleMtprotoAdmin(ctx, "")
			return
		}
		showScope(scope)

	case data == "add":
		if _, ok := getMtpAdminScope(ctx.TgID); !ok {
			reply(ctx.Bot, ctx.ChatID, "Кнопка устарела, открой список прокси заново.")
			return
		}
		setMtpPending(ctx.TgID, mtpPending{Kind: mtpPendingAdd})
		reply(ctx.Bot, ctx.ChatID, "Отправь имя нового MTProto прокси одним сообщением: латиница, цифры, _ . -, до 32 символов. "+
			"Пользователь бота увидит прокси, если имя начинается с одного из его префиксов mtproto_profiles."+
			mtpScopePrefixesHint(ctx)+"\n/cancel — отмена.")

	case strings.HasPrefix(data, "p:"):
		u, err := validateMtpAdminAccess(ctx, client, strings.TrimPrefix(data, "p:"))
		if err != nil {
			reply(ctx.Bot, ctx.ChatID, "Действие недоступно: "+truncate(err.Error(), 3500))
			return
		}
		sendMtpUserActions(ctx, client, u, true)

	case strings.HasPrefix(data, "l:"):
		key, name, ok := strings.Cut(strings.TrimPrefix(data, "l:"), ":")
		f, known := mtpLimitFieldByKey(key)
		if !ok || !known {
			reply(ctx.Bot, ctx.ChatID, "Неверный формат.")
			return
		}
		if _, err := validateMtpAdminAccess(ctx, client, name); err != nil {
			reply(ctx.Bot, ctx.ChatID, "Действие недоступно: "+truncate(err.Error(), 3500))
			return
		}
		setMtpPending(ctx.TgID, mtpPending{Kind: mtpPendingLimit, Name: name, Field: f.Key})
		noneHint := "none — убрать индивидуальный лимит (будет значение по умолчанию из config.toml)."
		if f.Key == "quota" {
			noneHint = "none — убрать квоту и её период автосброса."
		} else if f.Key == "period" {
			noneHint = "none — выключить автосброс, сохранив размер квоты и текущий расход."
		}
		reply(ctx.Bot, ctx.ChatID, f.Label+" для "+name+": отправь значение одним сообщением.\nФормат: "+f.Hint+
			"\n"+noneHint+"\n/cancel — отмена.")

	case strings.HasPrefix(data, "x:"):
		act, name, ok := strings.Cut(strings.TrimPrefix(data, "x:"), ":")
		if !ok {
			reply(ctx.Bot, ctx.ChatID, "Неверный формат.")
			return
		}
		u, err := validateMtpAdminAccess(ctx, client, name)
		if err != nil {
			reply(ctx.Bot, ctx.ChatID, "Действие недоступно: "+truncate(err.Error(), 3500))
			return
		}
		switch act {
		case "link":
			sendMtpLink(ctx, u)
		case "wlink":
			sendMtpWebLinks(ctx, client, u)
		case "web":
			sendMtpWebMenu(ctx, client, u, true)
		case "lim":
			sendMtpLimitsMenu(ctx, client, u)
		case "on", "off":
			nu, err := client.setEnabled(name, act == "on")
			if err != nil {
				reply(ctx.Bot, ctx.ChatID, "Не удалось изменить состояние:\n"+truncate(err.Error(), 3500))
				return
			}
			sendMtpUserActions(ctx, client, nu, true)
		case "rq":
			if err := client.resetQuota(name); err != nil {
				reply(ctx.Bot, ctx.ChatID, "Не удалось сбросить квоту:\n"+truncate(err.Error(), 3500))
				return
			}
			reply(ctx.Bot, ctx.ChatID, "OK: расход квоты сброшен только для "+name+". Размер квоты и период автосброса сохранены; общий трафик не обнуляется.")
			if fresh, err := client.getUser(name); err == nil {
				sendMtpLimitsMenu(ctx, client, fresh)
			}
		case "rot":
			sendConfirm(ctx, "Выпустить новый секрет для "+name+"? Старые MTProto- и WEB-ссылки перестанут работать на всех устройствах.", "mtp:a:rotate", name)
		case "del":
			// Button from messages sent before removal of delete.
			reply(ctx.Bot, ctx.ChatID, "Удаление прокси — в telemt-panel: она заодно убирает своё правило автосброса, историю и WEB-профили. В боте можно отключить прокси (Disable).")
		default:
			reply(ctx.Bot, ctx.ChatID, "Неизвестное действие.")
		}

	default:
		reply(ctx.Bot, ctx.ChatID, "Неизвестный callback.")
	}
}

// mtpScopePrefixesHint lists the prefixes of the bot user selected in the admin scope.
func mtpScopePrefixesHint(ctx *Ctx) string {
	scope, _ := getMtpAdminScope(ctx.TgID)
	var u User
	switch scope.Mode {
	case wgScopeMy:
		u = ctx.User
	case wgScopeUser:
		found, ok, err := ctx.UsersStore.GetByName(scope.UserName)
		if err != nil || !ok {
			return ""
		}
		u = found
	default:
		return ""
	}
	if len(u.MtprotoProfilesRaw) == 0 {
		return "\nУ " + u.Name + " нет префиксов mtproto_profiles: созданный прокси будет виден только в scope All."
	}
	return "\nПрефиксы " + u.Name + ": " + strings.Join(u.MtprotoProfilesRaw, ", ")
}

// refreshMtpUserLinks re-reads the user when a create/rotate response came without links.
func refreshMtpUserLinks(client *telemtClient, u telemtUser) telemtUser {
	if u.TLSLink() != "" || u.Username == "" {
		return u
	}
	if fresh, err := client.getUser(u.Username); err == nil {
		return fresh
	}
	return u
}

// handleMtpConfirm performs confirmed actions; kind is "mtp:<u|a>:rotate".
func handleMtpConfirm(ctx *Ctx, kind, name string) {
	if !mtprotoEnabled() {
		reply(ctx.Bot, ctx.ChatID, mtprotoDisabledText)
		return
	}
	client, err := newTelemtClientFromEnv()
	if err != nil {
		replyServiceError(ctx, "MTProto", "Действие недоступно", err)
		return
	}
	admin := strings.HasPrefix(kind, "mtp:a:")
	if admin {
		_, err = validateMtpAdminAccess(ctx, client, name)
	} else {
		_, err = validateMtpUserAccess(ctx, client, name)
	}
	if err != nil {
		replyServiceError(ctx, "MTProto", "Действие недоступно", err)
		return
	}

	switch {
	case strings.HasSuffix(kind, ":rotate"):
		u, err := client.rotateSecret(name)
		if err != nil {
			replyServiceError(ctx, "MTProto", "Не удалось сменить секрет", err)
			return
		}
		reply(ctx.Bot, ctx.ChatID, "OK: новый секрет выпущен. Старые MTProto- и WEB-ссылки больше не работают. Новую WEB-ссылку можно получить кнопкой WEB Link + QR.")
		sendMtpLink(ctx, refreshMtpUserLinks(client, u))
	default:
		reply(ctx.Bot, ctx.ChatID, "Неизвестное подтверждение: "+kind)
	}
}
