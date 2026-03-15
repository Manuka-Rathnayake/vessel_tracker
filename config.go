package main

import (
	"os"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Telegram struct {
		BotToken string `yaml:"bot_token"`
		ChatID   string `yaml:"chat_id"`
	} `yaml:"telegram"`

	Destination struct {
		Name            string  `yaml:"name"`
		Latitude        float64 `yaml:"latitude"`
		Longitude       float64 `yaml:"longitude"`
		ArrivalRadiusKm float64 `yaml:"arrival_radius_km"`
	} `yaml:"destination"`

	AlertThresholds []int `yaml:"alert_thresholds"`

	Vessels []VesselConfig `yaml:"vessels"`
}

type VesselConfig struct {
	Name     string `yaml:"name"`
	MTShipID string `yaml:"mt_ship_id"`
}

func loadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	if len(cfg.AlertThresholds) == 0 {
		cfg.AlertThresholds = []int{25, 50, 75, 90}
	}
	if cfg.Destination.ArrivalRadiusKm == 0 {
		cfg.Destination.ArrivalRadiusKm = 20
	}
	// Allow env vars to override secrets
	if token := os.Getenv("TELEGRAM_BOT_TOKEN"); token != "" {
		cfg.Telegram.BotToken = token
	}
	if chatID := os.Getenv("TELEGRAM_CHAT_ID"); chatID != "" {
		cfg.Telegram.ChatID = chatID
	}
	return &cfg, nil
}

func saveConfig(cfg *Config, path string) error {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}
