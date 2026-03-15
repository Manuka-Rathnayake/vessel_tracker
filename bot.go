package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type TelegramUpdate struct {
	UpdateID int `json:"update_id"`
	Message  struct {
		MessageID int `json:"message_id"`
		From      struct {
			ID       int    `json:"id"`
			Username string `json:"username"`
		} `json:"from"`
		Chat struct {
			ID int `json:"id"`
		} `json:"chat"`
		Text string `json:"text"`
	} `json:"message"`
}

type TelegramUpdatesResponse struct {
	OK     bool             `json:"ok"`
	Result []TelegramUpdate `json:"result"`
}

type Bot struct {
	telegram *Telegram
	tracker  *Tracker
	offset   int
}

func NewBot(telegram *Telegram, tracker *Tracker) *Bot {
	return &Bot{telegram: telegram, tracker: tracker}
}

func (b *Bot) Run() {
	log.Println("Telegram bot listening for commands...")
	for {
		updates, err := b.getUpdates()
		if err != nil {
			log.Printf("Bot poll error: %v", err)
			time.Sleep(5 * time.Second)
			continue
		}

		for _, update := range updates {
			b.offset = update.UpdateID + 1
			text := strings.TrimSpace(update.Message.Text)
			if text == "" {
				continue
			}
			chatID := strconv.Itoa(update.Message.Chat.ID)
			b.handleCommand(chatID, text)
		}
	}
}

func (b *Bot) getUpdates() ([]TelegramUpdate, error) {
	apiURL := fmt.Sprintf(
		"https://api.telegram.org/bot%s/getUpdates?offset=%d&timeout=30",
		b.telegram.botToken, b.offset,
	)

	resp, err := http.Get(apiURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	var result TelegramUpdatesResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, err
	}
	return result.Result, nil
}

func (b *Bot) handleCommand(chatID, text string) {
	lower := strings.ToLower(text)

	// Detect MarineTraffic URL pasted directly
	if strings.Contains(lower, "marinetraffic.com") && strings.Contains(lower, "shipid") {
		b.addVesselFromURL(chatID, text)
		return
	}

	switch {
	case lower == "/status" || lower == "/where" || lower == "/s":
		b.sendStatus(chatID)

	case strings.HasPrefix(lower, "/where "):
		name := strings.TrimPrefix(text, "/where ")
		name = strings.TrimPrefix(name, "/Where ")
		b.sendVesselPosition(chatID, name)

	case lower == "/list":
		b.sendList(chatID)

	case lower == "/help" || lower == "/start":
		b.reply(chatID, "🚢 *VesselTracker Commands*\n\n"+
			"`/status` — position of all tracked vessels\n"+
			"`/where SHIP NAME` — position of a specific vessel\n"+
			"`/list` — list all tracked vessels\n"+
			"`/help` — show this message\n\n"+
			"Paste a MarineTraffic vessel URL to add it to tracking\\.")
	}
}

func (b *Bot) addVesselFromURL(chatID, url string) {
	b.reply(chatID, "🔍 Looking up vessel from MarineTraffic, please wait\\.\\.\\.")

	go func() {
		info, err := scrapeVesselFromURL(url)
		if err != nil {
			b.reply(chatID, fmt.Sprintf("❌ Could not get vessel info: %s", err.Error()))
			return
		}

		// Use MTShipID as key if MMSI not found
		key := info.MMSI
		if key == "" {
			key = info.MTShipID
		}

		added := b.tracker.AddVessel(info.Name, info.MTShipID)
		if !added {
			b.reply(chatID, fmt.Sprintf("ℹ️ *%s* is already being tracked\\.", info.Name))
		} else {
			b.reply(chatID, fmt.Sprintf("✅ Now tracking *%s*\\!\nMT shipid: `%s`", info.Name, info.MTShipID))
		}

		if info.Position != nil {
			b.tracker.UpdateFromScrape(info.MTShipID, info.Position)
			v := b.tracker.state.Vessels[info.MTShipID]
			if v != nil {
				b.tracker.mu.Lock()
				msg := formatVesselStatus(v, b.tracker.cfg.Destination.Name)
				b.tracker.mu.Unlock()
				b.reply(chatID, msg)
		}
		}
	}()
}

func (b *Bot) sendStatus(chatID string) {
	b.tracker.mu.Lock()
	defer b.tracker.mu.Unlock()

	if len(b.tracker.state.Vessels) == 0 {
		b.reply(chatID, "No vessels being tracked yet.")
		return
	}

	for _, v := range b.tracker.state.Vessels {
		b.reply(chatID, formatVesselStatus(v, b.tracker.cfg.Destination.Name))
	}
}

func (b *Bot) sendVesselPosition(chatID, query string) {
	b.tracker.mu.Lock()
	defer b.tracker.mu.Unlock()

	query = strings.ToLower(query)
	for _, v := range b.tracker.state.Vessels {
		if strings.Contains(strings.ToLower(v.Name), query) ||
			strings.Contains(v.MTShipID, query) {
			b.reply(chatID, formatVesselStatus(v, b.tracker.cfg.Destination.Name))
			return
		}
	}
	b.reply(chatID, fmt.Sprintf("No vessel found matching '%s'", query))
}

func (b *Bot) sendList(chatID string) {
	b.tracker.mu.Lock()
	defer b.tracker.mu.Unlock()

	if len(b.tracker.state.Vessels) == 0 {
		b.reply(chatID, "No vessels tracked.")
		return
	}

	msg := "🚢 *Tracked Vessels*\n\n"
	for _, v := range b.tracker.state.Vessels {
		status := fmt.Sprintf("%.1f%%", v.Progress)
		if v.Arrived {
			status = "ARRIVED"
		} else if !v.OriginSet {
			status = "waiting for signal"
		}
		msg += fmt.Sprintf("• *%s* — %s\n", v.Name, status)
	}
	b.reply(chatID, msg)
}

func (b *Bot) reply(chatID, message string) {
	t := &Telegram{botToken: b.telegram.botToken, chatID: chatID}
	if err := t.Send(message); err != nil {
		log.Printf("Bot reply error: %v", err)
	}
}

func formatVesselStatus(v *VesselState, destName string) string {
	if !v.OriginSet {
		return fmt.Sprintf("🚢 *%s*\nFetching position\\.\\.\\.", v.Name)
	}

	mapsLink := fmt.Sprintf("https://www.google.com/maps?q=%.4f,%.4f", v.Latitude, v.Longitude)

	progress := fmt.Sprintf("%.1f%%", v.Progress)
	if v.Arrived {
		progress = "ARRIVED ⚓"
	}

	lastSeen := "just now"
	if !v.LastUpdate.IsZero() {
		mins := int(time.Since(v.LastUpdate).Minutes())
		if mins < 60 {
			lastSeen = fmt.Sprintf("%d min ago", mins)
		} else {
			lastSeen = fmt.Sprintf("%.1f hrs ago", time.Since(v.LastUpdate).Hours())
		}
	}

	return fmt.Sprintf(
		"🚢 *%s*\n"+
			"📍 [View on Map](%s)\n"+
			"Position: `%.4f°N, %.4f°E`\n"+
			"Progress: *%s* to %s\n"+
			"Speed: %.1f knots | Course: %.0f°\n"+
			"Distance to go: *%.0f km*\n"+
			"Last update: %s",
		v.Name,
		mapsLink,
		v.Latitude, v.Longitude,
		progress, destName,
		v.Speed, v.Course,
		v.DistanceToGo,
		lastSeen,
	)
}

