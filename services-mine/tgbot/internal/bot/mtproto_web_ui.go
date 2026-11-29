package bot

import (
	"fmt"
	"strings"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	qrcode "github.com/skip2/go-qrcode"
)

func sendMtpWebMenu(ctx *Ctx, client *telemtClient, u telemtUser, admin bool) {
	prefix := "mtp:u:"
	if admin {
		prefix = "mtp:a:"
	}
	config, _, err := client.webConfig()
	if err != nil {
		replyServiceError(ctx, "MTProto WEB", "Не удалось получить настройки WEB", err)
		return
	}
	if !config.Enabled || len(config.Vhosts) == 0 {
		reply(ctx.Bot, ctx.ChatID, "WEB-вход не настроен или выключен на сервере telemt. Сначала настрой listener и web.vhosts.")
		return
	}
	var rows [][]tgbotapi.InlineKeyboardButton
	for _, v := range config.Vhosts {
		_, enabled := v.modeFor(u.Username)
		verb, action := "Включить", "we"
		if enabled {
			verb, action = "Отключить", "wd"
		}
		label := verb + " WEB: " + strings.Join(v.hosts(), ", ")
		if base := v.text("base_path"); base != "" {
			label += "/" + base
		}
		rows = append(rows, tgbotapi.NewInlineKeyboardRow(tgbotapi.NewInlineKeyboardButtonData(label, prefix+action+":"+v.key()+":"+u.Username)))
	}
	rows = append(rows, tgbotapi.NewInlineKeyboardRow(
		tgbotapi.NewInlineKeyboardButtonData("WEB Link + QR", prefix+"x:wlink:"+u.Username),
		tgbotapi.NewInlineKeyboardButtonData("Back", prefix+"p:"+u.Username),
	))
	m := tgbotapi.NewMessage(ctx.ChatID, "WEB-доступ для "+u.Username+". Имя, секрет и лимиты пользователя общие с MTProto. Изменения относятся только к выбранному WEB-входу.")
	m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
	_, err = ctx.Bot.Send(m)
	logSendErrorIfEnabled(ctx.ChatID, err, "send message", "mtproto web menu")
}

func handleMtpWebChange(ctx *Ctx, client *telemtClient, data string, admin bool) {
	parts := strings.SplitN(data, ":", 3)
	if len(parts) != 3 || (parts[0] != "we" && parts[0] != "wd") {
		reply(ctx.Bot, ctx.ChatID, "Неверный формат.")
		return
	}
	var u telemtUser
	var err error
	if admin {
		u, err = validateMtpAdminAccess(ctx, client, parts[2])
	} else {
		u, err = validateMtpUserAccess(ctx, client, parts[2])
	}
	if err != nil {
		replyServiceError(ctx, "MTProto WEB", "Действие недоступно", err)
		return
	}
	if err = client.setWebProfile(u.Username, parts[1], parts[0] == "we"); err != nil {
		replyServiceError(ctx, "MTProto WEB", "Не удалось изменить WEB-доступ; обнови меню перед повтором", err)
		return
	}
	reply(ctx.Bot, ctx.ChatID, "WEB-профили сохранены. Telemt применяет изменения автоматически. Секрет и обычный MTProto-доступ сохранены.")
	sendMtpWebMenu(ctx, client, u, admin)
}

func sendMtpWebLinks(ctx *Ctx, client *telemtClient, u telemtUser) {
	config, _, err := client.webConfig()
	if err != nil {
		replyServiceError(ctx, "MTProto WEB", "Не удалось получить настройки WEB", err)
		return
	}
	links, err := config.linksFor(u)
	if err != nil {
		replyServiceError(ctx, "MTProto WEB", "Не удалось получить WEB-ссылку", err)
		return
	}
	for _, link := range links {
		text := fmt.Sprintf("WEB-прокси <b>%s</b>\n%s\n\n<code>%s</code>\n\nСкопируй ссылку в клиент Telegram с поддержкой WEB или отсканируй QR. Ссылка содержит общий с MTProto секрет — не пересылай её.", htmlEscape(u.Username), htmlEscape(link.Endpoint), htmlEscape(link.Link))
		if !u.Enabled {
			text += "\n\n⛔ Пользователь отключён; WEB также недоступен."
		}
		m := tgbotapi.NewMessage(ctx.ChatID, text)
		m.ParseMode = "HTML"
		m.DisableWebPagePreview = true
		_, err = ctx.Bot.Send(m)
		logSendErrorIfEnabled(ctx.ChatID, err, "send message", "mtproto web link")
		png, err := qrcode.Encode(link.Link, qrcode.Medium, 1024)
		if err != nil {
			replyServiceError(ctx, "MTProto WEB", "Не удалось сделать QR-код", err)
			continue
		}
		photo := tgbotapi.NewPhoto(ctx.ChatID, tgbotapi.FileBytes{Name: "webproxy-qr.png", Bytes: png})
		photo.Caption = u.Username + " — WEB — " + link.Endpoint
		_, err = ctx.Bot.Send(photo)
		logSendErrorIfEnabled(ctx.ChatID, err, "send photo", "mtproto web qr")
	}
}
