package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
)

const configPath = "config.yaml"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "status" {
		showStatus()
		return
	}
	runTracker()
}

func runTracker() {
	cfg, err := loadConfig(configPath)
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	log.Printf("Tracking %d vessel(s) via MarineTraffic.", len(cfg.Vessels))

	telegram := NewTelegram(cfg.Telegram.BotToken, cfg.Telegram.ChatID)
	tracker := NewTracker(cfg, telegram)

	bot := NewBot(telegram, tracker)
	go bot.Run()

	// Health endpoint so Render keeps the service alive
	go func() {
		port := os.Getenv("PORT")
		if port == "" {
			port = "8080"
		}
		http.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintln(w, "ok")
		})
		log.Printf("Health endpoint on :%s", port)
		http.ListenAndServe(":"+port, nil)
	}()

	tracker.Run()
}

func showStatus() {
	cfg, err := loadConfig(configPath)
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}
	telegram := NewTelegram(cfg.Telegram.BotToken, cfg.Telegram.ChatID)
	tracker := NewTracker(cfg, telegram)
	tracker.PrintStatus()
}

func printUsage() {
	fmt.Println("Usage:")
	fmt.Println("  vesseltracker         Start tracking")
	fmt.Println("  vesseltracker status  Show current status")
}
