package bot

import (
	"fmt"
	"sync"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

// Prompts ask the user to type a value as a reply to a bot message
// (ForceReply), e.g. a temperature or a time. Pending prompts live in memory:
// after a restart the user just presses the button again.

// promptFunc handles a reply; it returns false to keep waiting (bad input).
type promptFunc func(m *tgbotapi.Message) bool

type pendingPrompt struct {
	homeID string // the chat must still have access to this home
	handle promptFunc
}

// prompts: "<chatID>:<promptMsgID>" -> pendingPrompt.
var prompts sync.Map

func promptKey(chatID int64, msgID int) string { return fmt.Sprintf("%d:%d", chatID, msgID) }

// ask sends a prompt as a reply to replyTo and registers its handler.
func (b *Bot) ask(chatID int64, replyTo int, homeID, text, placeholder string, handle promptFunc) {
	msg := tgbotapi.NewMessage(chatID, text)
	msg.ReplyMarkup = tgbotapi.ForceReply{ForceReply: true, Selective: true, InputFieldPlaceholder: placeholder}
	msg.ReplyToMessageID = replyTo
	sent, err := b.api.Send(msg)
	if err != nil {
		b.log.Error("send prompt", "err", b.errText(err))
		return
	}
	prompts.Store(promptKey(chatID, sent.MessageID), pendingPrompt{homeID: homeID, handle: handle})
}

// handlePromptReply handles a reply to a prompt and reports whether the
// message was one. On success the prompt and the reply are deleted
// (deleting the user's reply needs admin rights in groups; failures are ignored).
func (b *Bot) handlePromptReply(m *tgbotapi.Message) bool {
	if m.ReplyToMessage == nil {
		return false
	}
	key := promptKey(m.Chat.ID, m.ReplyToMessage.MessageID)
	v, ok := prompts.Load(key)
	if !ok {
		return false
	}
	p := v.(pendingPrompt)
	if !b.hasHome(m.Chat.ID, p.homeID) {
		return true
	}
	if !p.handle(m) {
		return true
	}
	prompts.Delete(key)
	_, _ = b.api.Request(tgbotapi.NewDeleteMessage(m.Chat.ID, m.ReplyToMessage.MessageID))
	_, _ = b.api.Request(tgbotapi.NewDeleteMessage(m.Chat.ID, m.MessageID))
	return true
}
