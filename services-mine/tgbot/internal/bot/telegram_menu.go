package bot

import tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

// Public fallback for chats without a personalized command scope. Registered
// users receive their selected, role-filtered menu through startUserMenuSync.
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
