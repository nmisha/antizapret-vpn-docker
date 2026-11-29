package bot

import tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

// The client menu is deliberately role-neutral. Authorized commands are shown
// by the registry in /start and /help, with the same checks at execution time.
func configureBotMenu(bot *tgbotapi.BotAPI) error {
	commands := []tgbotapi.BotCommand{
		{Command: "start", Description: "Открыть меню бота"},
		{Command: "help", Description: "Разделы и команды бота"},
	}
	_, err := bot.Request(tgbotapi.NewSetMyCommands(commands...))
	if err != nil {
		return err
	}
	_, err = bot.Request(tgbotapi.NewSetMyCommandsWithScope(tgbotapi.NewBotCommandScopeAllPrivateChats(), commands...))
	return err
}
