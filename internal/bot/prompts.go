package bot

import (
	"fmt"
	"sync"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

// Prompts ask the user to type a value as a reply to a bot message
// (ForceReply), e.g. a temperature or a time. Pending prompts live in memory:
// after a restart the user just presses the button again.
//
// In groups the bot runs in privacy mode and only receives commands and
// replies to its own messages, so the reply must be forced for everyone
// (not Selective: that targets the author of the replied-to message, the bot
// itself). A message that misses the prompt (a reply to another bot message,
// or plain text in a private chat) goes to the chat's latest fresh prompt.

// promptFunc handles a reply; it returns false to keep waiting (bad input).
type promptFunc func(m *tgbotapi.Message) bool

type pendingPrompt struct {
	homeID string // the chat must still have access to this home
	handle promptFunc
	msgID  int
	at     time.Time
}

// promptFresh: how long a prompt also accepts messages that are not a reply to it.
const promptFresh = 10 * time.Minute

// prompts: "<chatID>:<promptMsgID>" -> pendingPrompt;
// lastPrompt: chatID -> key of the chat's latest prompt.
var prompts, lastPrompt sync.Map

func promptKey(chatID int64, msgID int) string { return fmt.Sprintf("%d:%d", chatID, msgID) }

// ask sends a prompt as a reply to replyTo and registers its handler.
func (b *Bot) ask(chatID int64, replyTo int, homeID, text, placeholder string, handle promptFunc) {
	msg := tgbotapi.NewMessage(chatID, text)
	msg.ReplyMarkup = tgbotapi.ForceReply{ForceReply: true, InputFieldPlaceholder: placeholder}
	msg.ReplyToMessageID = replyTo
	sent, err := b.api.Send(msg)
	if err != nil {
		b.log.Error("send prompt", "err", b.errText(err))
		return
	}
	key := promptKey(chatID, sent.MessageID)
	prompts.Store(key, pendingPrompt{homeID: homeID, handle: handle, msgID: sent.MessageID, at: time.Now()})
	lastPrompt.Store(chatID, key)
}

// findPrompt returns the prompt a message answers: the one it replies to, or
// else the chat's latest prompt if it is fresh.
func findPrompt(m *tgbotapi.Message, now time.Time) (string, pendingPrompt, bool) {
	if m.ReplyToMessage != nil {
		key := promptKey(m.Chat.ID, m.ReplyToMessage.MessageID)
		if v, ok := prompts.Load(key); ok {
			return key, v.(pendingPrompt), true
		}
	}
	k, ok := lastPrompt.Load(m.Chat.ID)
	if !ok {
		return "", pendingPrompt{}, false
	}
	key := k.(string)
	v, ok := prompts.Load(key)
	if !ok || now.Sub(v.(pendingPrompt).at) > promptFresh {
		return "", pendingPrompt{}, false
	}
	return key, v.(pendingPrompt), true
}

// handlePromptReply handles a reply to a prompt and reports whether the
// message was one. On success the prompt and the reply are deleted
// (deleting the user's reply needs admin rights in groups; failures are ignored).
func (b *Bot) handlePromptReply(m *tgbotapi.Message) bool {
	if m.Text == "" {
		return false
	}
	key, p, ok := findPrompt(m, time.Now())
	if !ok {
		return false
	}
	if !b.hasHome(m.Chat.ID, p.homeID) {
		return true
	}
	if !p.handle(m) {
		return true
	}
	prompts.Delete(key)
	lastPrompt.CompareAndDelete(m.Chat.ID, key)
	_, _ = b.api.Request(tgbotapi.NewDeleteMessage(m.Chat.ID, p.msgID))
	_, _ = b.api.Request(tgbotapi.NewDeleteMessage(m.Chat.ID, m.MessageID))
	return true
}
