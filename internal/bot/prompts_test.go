package bot

import (
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

func TestFindPrompt(t *testing.T) {
	const chat = int64(-100)
	now := time.Now()
	key := promptKey(chat, 50)
	prompts.Store(key, pendingPrompt{homeID: "h", msgID: 50, at: now})
	lastPrompt.Store(chat, key)
	t.Cleanup(func() { prompts.Delete(key); lastPrompt.Delete(chat) })

	msg := func(replyTo int) *tgbotapi.Message {
		m := &tgbotapi.Message{Chat: &tgbotapi.Chat{ID: chat}, Text: "0:00"}
		if replyTo != 0 {
			m.ReplyToMessage = &tgbotapi.Message{MessageID: replyTo}
		}
		return m
	}
	for name, m := range map[string]*tgbotapi.Message{
		"reply to the prompt":      msg(50),
		"reply to another message": msg(49), // e.g. the scenario card
		"plain text":               msg(0),  // private chat
	} {
		if k, p, ok := findPrompt(m, now.Add(time.Minute)); !ok || k != key || p.msgID != 50 {
			t.Errorf("%s: not matched", name)
		}
	}
	if _, _, ok := findPrompt(msg(0), now.Add(promptFresh+time.Second)); ok {
		t.Error("a stale prompt must not take plain messages")
	}
	if _, _, ok := findPrompt(msg(50), now.Add(promptFresh+time.Second)); !ok {
		t.Error("a direct reply works however old the prompt is")
	}
	other := msg(0)
	other.Chat.ID = chat - 1
	if _, _, ok := findPrompt(other, now); ok {
		t.Error("prompts are per chat")
	}
}
