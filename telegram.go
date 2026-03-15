package main

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
)

type Telegram struct {
	botToken string
	chatID   string
}

func NewTelegram(botToken, chatID string) *Telegram {
	return &Telegram{botToken: botToken, chatID: chatID}
}

func (t *Telegram) Send(message string) error {
	if t.botToken == "" || t.chatID == "" {
		log.Println("[Alert]", message)
		return nil
	}

	apiURL := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", t.botToken)
	resp, err := http.PostForm(apiURL, url.Values{
		"chat_id":    {t.chatID},
		"text":       {message},
		"parse_mode": {"Markdown"},
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return fmt.Errorf("telegram API error: %s", body)
	}
	return nil
}
