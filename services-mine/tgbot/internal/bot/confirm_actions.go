package bot

import (
	"crypto/rand"
	"fmt"
	"net/url"
	"strings"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

// Generic confirmation callbacks for destructive actions.
//
// Callback format: "confirm:<kind>:<payload>"
// where payload is URL-escaped and can contain ':' separators.
const confirmCbPrefix = "confirm:"

func sendConfirm(ctx *Ctx, prompt string, kind string, payload string) {
	if kind == "domain:del" {
		token := rand.Text()
		setConv(ctx.ChatID, ctx.TgID, ConvState{Mode: ConvDomainDeleteConfirm, Draft: payload, SearchPrefix: token})
		payload = token
	}

	cb := confirmCbPrefix + kind + ":" + url.QueryEscape(payload)
	confirmLabel := "Delete"
	if strings.Contains(kind, "migrate") {
		confirmLabel = "Confirm"
	}
	if strings.Contains(kind, "reset_score") {
		confirmLabel = "Reset"
	}
	if strings.HasSuffix(kind, ":rotate") {
		confirmLabel = "New secret"
	}
	if kind == "usr:dis" {
		confirmLabel = "Disable"
	}
	kb := tgbotapi.NewInlineKeyboardMarkup(
		tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData(confirmLabel, cb),
			tgbotapi.NewInlineKeyboardButtonData("Cancel", "ui:cancel"),
		),
	)
	m := tgbotapi.NewMessage(ctx.ChatID, prompt)
	m.ReplyMarkup = kb
	_, err := ctx.Bot.Send(m)
	logSendErrorIfEnabled(ctx.ChatID, err, "send message", prompt)
}

func handleConfirmCallback(ctx *Ctx, data string) bool {
	if !strings.HasPrefix(data, confirmCbPrefix) {
		return false
	}

	rest := strings.TrimPrefix(data, confirmCbPrefix)
	idx := strings.LastIndex(rest, ":")
	if idx <= 0 || idx >= len(rest)-1 {
		reply(ctx.Bot, ctx.ChatID, "Некорректный запрос подтверждения.")
		return true
	}

	kind := rest[:idx]
	payloadEsc := rest[idx+1:]
	payload, _ := url.QueryUnescape(payloadEsc)

	switch kind {
	case "agh:unallow":
		confirmAghUnallow(ctx, payload)
		return true
	case "wg:delete":
		peerID := strings.TrimSpace(payload)
		if !ctx.User.Has(RoleAdmin) {
			reply(ctx.Bot, ctx.ChatID, "Недостаточно прав. Нужна роль Admin.")
			return true
		}
		client, err := makeWgClientFromEnv()
		if err != nil {
			reply(ctx.Bot, ctx.ChatID, err.Error())
			return true
		}
		if _, err := validateWgAdminPeerAccess(ctx, client, peerID); err != nil {
			reply(ctx.Bot, ctx.ChatID, "Действие недоступно: "+err.Error())
			return true
		}
		if err := client.deleteClient(peerID); err != nil {
			reply(ctx.Bot, ctx.ChatID, "Не удалось удалить:\n"+truncate(err.Error(), 3500))
			return true
		}
		reply(ctx.Bot, ctx.ChatID, "OK: deleted")
		return true

	case "awg:delete":
		peerID := strings.TrimSpace(payload)
		if !ctx.User.Has(RoleAdmin) {
			reply(ctx.Bot, ctx.ChatID, "Недостаточно прав. Нужна роль Admin.")
			return true
		}
		client, err := makeAwgClientFromEnv()
		if err != nil {
			reply(ctx.Bot, ctx.ChatID, err.Error())
			return true
		}
		if _, err := validateAwgAdminPeerAccess(ctx, peerID); err != nil {
			reply(ctx.Bot, ctx.ChatID, "Действие недоступно: "+err.Error())
			return true
		}
		if err := client.deleteClient(peerID); err != nil {
			reply(ctx.Bot, ctx.ChatID, "Не удалось удалить:\n"+truncate(err.Error(), 3500))
			return true
		}
		reply(ctx.Bot, ctx.ChatID, "OK: deleted")
		return true

	case "wg:u:migrate:awg":
		handleWgToAwgMigration(ctx, payload, false)
		return true

	case "wg:a:migrate:awg":
		handleWgToAwgMigration(ctx, payload, true)
		return true

	case "awg:u:migrate:wg":
		handleAwgToWgMigration(ctx, payload, false)
		return true

	case "awg:a:migrate:wg":
		handleAwgToWgMigration(ctx, payload, true)
		return true

	case "domain:del":
		if !ctx.User.Has(RoleDomainEditor) {
			clearConv(ctx.ChatID, ctx.TgID)
			reply(ctx.Bot, ctx.ChatID, needAnyDeniedText([]Role{RoleDomainEditor}))
			return true
		}
		st, ok := getConv(ctx.ChatID, ctx.TgID)
		if !ok || st.Mode != ConvDomainDeleteConfirm || st.SearchPrefix != payload {
			reply(ctx.Bot, ctx.ChatID, "Подтверждение устарело. Повтори /del.")
			return true
		}
		clearConv(ctx.ChatID, ctx.TgID)
		d := strings.TrimSpace(st.Draft)
		if d == "" {
			reply(ctx.Bot, ctx.ChatID, "Пустой домен.")
			return true
		}
		if ctx.User.Has(RoleDomainManager) || ctx.User.Has(RoleAdmin) {
			sections, err := ctx.Domains.DelDomainAny(d)
			if err != nil {
				replyServiceError(ctx, "домены", "Не удалось удалить домен", err)
				return true
			}
			if len(sections) == 0 {
				reply(ctx.Bot, ctx.ChatID, "Не найдено ни в одной секции: "+d)
				return true
			}
			if len(sections) == 1 {
				reply(ctx.Bot, ctx.ChatID, "Удалено из секции #"+sections[0]+": "+d)
				return true
			}
			reply(ctx.Bot, ctx.ChatID, "Удалено из секций #"+strings.Join(sections, ", #")+": "+d)
			return true
		}

		removed, err := ctx.Domains.DelDomain(ctx.User.Name, d)
		if err != nil {
			replyServiceError(ctx, "домены", "Не удалось удалить домен", err)
			return true
		}
		if !removed {
			reply(ctx.Bot, ctx.ChatID, "Не найдено в твоей секции: "+d)
			return true
		}
		reply(ctx.Bot, ctx.ChatID, "Удалено из секции #"+ctx.User.Name+": "+d)
		return true

	case "acc:del":
		name := strings.TrimSpace(payload)
		if !ctx.User.Has(RoleAdmin) {
			reply(ctx.Bot, ctx.ChatID, "Недостаточно прав. Нужна роль Admin.")
			return true
		}
		msg, err := ctx.Accounts.DeleteByName(name)
		if err != nil {
			reply(ctx.Bot, ctx.ChatID, "Ошибка: "+err.Error())
			return true
		}
		reply(ctx.Bot, ctx.ChatID, msg)
		return true

	case "wg:reset_score":
		profileName := strings.TrimSpace(payload)
		if !ctx.User.Has(RoleAdmin) {
			reply(ctx.Bot, ctx.ChatID, "Недостаточно прав. Нужна роль Admin.")
			return true
		}
		resetDNSGuardRiskScore(ctx, "wg", profileName)
		return true

	case "awg:reset_score":
		profileName := strings.TrimSpace(payload)
		if !ctx.User.Has(RoleAdmin) {
			reply(ctx.Bot, ctx.ChatID, "Недостаточно прав. Нужна роль Admin.")
			return true
		}
		resetDNSGuardRiskScore(ctx, "awg", profileName)
		return true

	case "ovpn:reset_score":
		profileName := strings.TrimSpace(payload)
		if !ctx.User.Has(RoleAdmin) {
			reply(ctx.Bot, ctx.ChatID, "Недостаточно прав. Нужна роль Admin.")
			return true
		}
		resetDNSGuardRiskScore(ctx, "ovpn", profileName)
		return true

	case "usr:dis":
		handleUsrDisableConfirm(ctx, payload)
		return true

	case "usr:del":
		handleUsrDeleteConfirm(ctx, payload)
		return true

	case "mtp:u:rotate", "mtp:a:rotate":
		handleMtpConfirm(ctx, kind, strings.TrimSpace(payload))
		return true

	case "wgn:delete":
		peerID := strings.TrimSpace(payload)
		if !ctx.User.Has(RoleAdmin) {
			reply(ctx.Bot, ctx.ChatID, "Недостаточно прав. Нужна роль Admin.")
			return true
		}
		client, err := makeWgClientFromEnv()
		if err != nil {
			reply(ctx.Bot, ctx.ChatID, err.Error())
			return true
		}
		if err := client.deleteClient(peerID); err != nil {
			reply(ctx.Bot, ctx.ChatID, "Не удалось удалить:\n"+truncate(err.Error(), 3500))
			return true
		}
		reply(ctx.Bot, ctx.ChatID, "OK: deleted")
		return true

	case "awgn:delete":
		peerID := strings.TrimSpace(payload)
		if !ctx.User.Has(RoleAdmin) {
			reply(ctx.Bot, ctx.ChatID, "Недостаточно прав. Нужна роль Admin.")
			return true
		}
		client, err := makeAwgClientFromEnv()
		if err != nil {
			reply(ctx.Bot, ctx.ChatID, err.Error())
			return true
		}
		if err := client.deleteClient(peerID); err != nil {
			reply(ctx.Bot, ctx.ChatID, "Не удалось удалить:\n"+truncate(err.Error(), 3500))
			return true
		}
		reply(ctx.Bot, ctx.ChatID, "OK: deleted")
		return true

	default:
		reply(ctx.Bot, ctx.ChatID, fmt.Sprintf("Неизвестное подтверждение: %s", kind))
		return true
	}
}

func handleWgToAwgMigration(ctx *Ctx, payload string, admin bool) {
	peerID := strings.TrimSpace(payload)
	if !ctx.User.Has(RoleAwgUserControl) {
		reply(ctx.Bot, ctx.ChatID, "Недостаточно прав. Нужна роль AwgUserControl.")
		return
	}

	sourceClient, err := makeWgClientFromEnv()
	if err != nil {
		replyServiceError(ctx, "WireGuard → AWG", "Миграция недоступна", err)
		return
	}
	targetClient, err := makeAwgClientFromEnv()
	if err != nil {
		replyServiceError(ctx, "WireGuard → AWG", "Миграция недоступна", err)
		return
	}

	if admin {
		if _, err := validateWgAdminPeerAccess(ctx, sourceClient, peerID); err != nil {
			replyServiceError(ctx, "WireGuard → AWG", "Действие недоступно", err)
			return
		}
	} else {
		if _, err := validateWgUserPeerAccess(ctx, sourceClient, peerID); err != nil {
			replyServiceError(ctx, "WireGuard → AWG", "Действие недоступно", err)
			return
		}
	}

	res, err := migratePeerBetweenClients(sourceClient, targetClient, peerID, "WG", "AWG")
	if err != nil {
		replyServiceError(ctx, "WireGuard → AWG", "Миграция в AWG не удалась", err)
		return
	}
	reply(ctx.Bot, ctx.ChatID, formatMigrationSuccess("WG", "AWG", res))
}

func handleAwgToWgMigration(ctx *Ctx, payload string, admin bool) {
	peerID := strings.TrimSpace(payload)
	if !ctx.User.Has(RoleWgUserControl) {
		reply(ctx.Bot, ctx.ChatID, "Недостаточно прав. Нужна роль WgUserControl.")
		return
	}

	sourceClient, err := makeAwgClientFromEnv()
	if err != nil {
		replyServiceError(ctx, "AWG → WireGuard", "Миграция недоступна", err)
		return
	}
	targetClient, err := makeWgClientFromEnv()
	if err != nil {
		replyServiceError(ctx, "AWG → WireGuard", "Миграция недоступна", err)
		return
	}

	if admin {
		if _, err := validateAwgAdminPeerAccess(ctx, peerID); err != nil {
			replyServiceError(ctx, "AWG → WireGuard", "Действие недоступно", err)
			return
		}
	} else {
		if _, err := validateAwgUserPeerAccess(ctx, sourceClient, peerID); err != nil {
			replyServiceError(ctx, "AWG → WireGuard", "Действие недоступно", err)
			return
		}
	}

	res, err := migratePeerBetweenClients(sourceClient, targetClient, peerID, "AWG", "WG")
	if err != nil {
		replyServiceError(ctx, "AWG → WireGuard", "Миграция в WG не удалась", err)
		return
	}
	reply(ctx.Bot, ctx.ChatID, formatMigrationSuccess("AWG", "WG", res))
}

func formatMigrationSuccess(fromKind, toKind string, res *migrationResult) string {
	ipLine := "IP сохранён: no"
	if res.IPPreserved {
		ipLine = "IP сохранён: yes (" + res.AssignedIPv4 + ")"
	} else if strings.TrimSpace(res.AssignedIPv4) != "" {
		ipLine = "IP сохранён: no, назначен " + res.AssignedIPv4
	}
	expiresLine := "Expiration сохранён: no"
	if res.ExpiresPreserved {
		expiresLine = "Expiration сохранён: yes"
	}
	return fmt.Sprintf("OK: migrated %s -> %s\nProfile: %s\n%s\n%s", fromKind, toKind, res.TargetName, ipLine, expiresLine)
}
