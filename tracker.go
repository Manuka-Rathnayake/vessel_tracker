package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sync"
	"time"
)

type VesselState struct {
	MTShipID     string    `json:"mt_ship_id"`
	Name         string    `json:"name"`
	Latitude     float64   `json:"latitude"`
	Longitude    float64   `json:"longitude"`
	Speed        float64   `json:"speed"`
	Course       float64   `json:"course"`
	OriginLat    float64   `json:"origin_lat"`
	OriginLon    float64   `json:"origin_lon"`
	OriginSet    bool      `json:"origin_set"`
	Progress     float64   `json:"progress"`
	DistanceToGo float64   `json:"distance_to_go"`
	AlertsSent   []int     `json:"alerts_sent"`
	LastUpdate   time.Time `json:"last_update"`
	Arrived      bool      `json:"arrived"`
}

type AppState struct {
	Vessels map[string]*VesselState `json:"vessels"` // keyed by MTShipID
}

type Tracker struct {
	cfg       *Config
	state     *AppState
	mu        sync.Mutex
	telegram  *Telegram
	statePath string
}

func NewTracker(cfg *Config, telegram *Telegram) *Tracker {
	t := &Tracker{
		cfg:       cfg,
		telegram:  telegram,
		statePath: "state.json",
		state: &AppState{
			Vessels: make(map[string]*VesselState),
		},
	}
	t.loadState()

	for _, v := range cfg.Vessels {
		if _, ok := t.state.Vessels[v.MTShipID]; !ok {
			t.state.Vessels[v.MTShipID] = &VesselState{
				MTShipID: v.MTShipID,
				Name:     v.Name,
			}
		}
	}

	return t
}

func (t *Tracker) loadState() {
	data, err := os.ReadFile(t.statePath)
	if err != nil {
		return
	}
	json.Unmarshal(data, t.state)
}

func (t *Tracker) saveState() {
	t.mu.Lock()
	defer t.mu.Unlock()
	data, _ := json.MarshalIndent(t.state, "", "  ")
	os.WriteFile(t.statePath, data, 0644)
}

func (t *Tracker) Run() {
	// Save state every minute
	go func() {
		ticker := time.NewTicker(time.Minute)
		for range ticker.C {
			t.saveState()
		}
	}()

	// Scrape every 10 minutes, run immediately on start
	t.runScraper()
	ticker := time.NewTicker(10 * time.Minute)
	for range ticker.C {
		t.runScraper()
	}
}

func (t *Tracker) runScraper() {
	t.mu.Lock()
	vessels := make([]*VesselState, 0)
	for _, v := range t.state.Vessels {
		if !v.Arrived {
			vessels = append(vessels, v)
		}
	}
	t.mu.Unlock()

	for _, vessel := range vessels {
		log.Printf("[Scraper] Fetching position for %s (MT shipid: %s)", vessel.Name, vessel.MTShipID)
		pos, err := scrapeMarineTraffic(vessel.MTShipID)
		if err != nil {
			log.Printf("[Scraper] %s: %v", vessel.Name, err)
			continue
		}

		t.mu.Lock()
		vessel.Latitude = pos.Latitude
		vessel.Longitude = pos.Longitude
		vessel.Speed = pos.Speed
		vessel.Course = pos.Course
		vessel.LastUpdate = pos.Timestamp

		if !vessel.OriginSet {
			vessel.OriginLat = pos.Latitude
			vessel.OriginLon = pos.Longitude
			vessel.OriginSet = true
		}

		destLat := t.cfg.Destination.Latitude
		destLon := t.cfg.Destination.Longitude
		totalDist := haversine(vessel.OriginLat, vessel.OriginLon, destLat, destLon)
		distFromOrigin := haversine(vessel.OriginLat, vessel.OriginLon, pos.Latitude, pos.Longitude)
		vessel.DistanceToGo = haversine(pos.Latitude, pos.Longitude, destLat, destLon)
		if totalDist > 0 {
			vessel.Progress = (distFromOrigin / totalDist) * 100
			if vessel.Progress > 100 {
				vessel.Progress = 100
			}
		}

		log.Printf("[Scraper] %s: %.4f°N %.4f°E | %.1fkn | %.1f%% | %.0fkm to go",
			vessel.Name, pos.Latitude, pos.Longitude, pos.Speed, vessel.Progress, vessel.DistanceToGo)

		// Arrival check
		if vessel.DistanceToGo <= t.cfg.Destination.ArrivalRadiusKm && !vessel.Arrived {
			vessel.Arrived = true
			go t.telegram.Send(fmt.Sprintf(
				"⚓ *%s* has arrived at *%s*\\!\nPosition: `%.4f°N, %.4f°E`\nSpeed: %.1f knots",
				vessel.Name, t.cfg.Destination.Name, pos.Latitude, pos.Longitude, pos.Speed,
			))
			t.mu.Unlock()
			continue
		}

		// Threshold alerts
		for _, threshold := range t.cfg.AlertThresholds {
			if int(vessel.Progress) >= threshold && !t.alertSent(vessel, threshold) {
				vessel.AlertsSent = append(vessel.AlertsSent, threshold)
				go t.telegram.Send(fmt.Sprintf(
					"📍 *%s* is *%d%%* of the way to %s\n"+
						"Position: `%.4f°N, %.4f°E`\n"+
						"Speed: %.1f knots\n"+
						"Distance remaining: *%.0f km*",
					vessel.Name, threshold, t.cfg.Destination.Name,
					pos.Latitude, pos.Longitude,
					pos.Speed, vessel.DistanceToGo,
				))
			}
		}
		t.mu.Unlock()
	}
}

func (t *Tracker) AddVessel(name, mtShipID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	if _, exists := t.state.Vessels[mtShipID]; exists {
		return false
	}

	t.state.Vessels[mtShipID] = &VesselState{
		MTShipID: mtShipID,
		Name:     name,
	}

	for _, vc := range t.cfg.Vessels {
		if vc.MTShipID == mtShipID {
			return true
		}
	}
	t.cfg.Vessels = append(t.cfg.Vessels, VesselConfig{
		Name:     name,
		MTShipID: mtShipID,
	})
	saveConfig(t.cfg, "config.yaml")
	return true
}

func (t *Tracker) UpdateFromScrape(mtShipID string, pos *ScrapedPosition) {
	t.mu.Lock()
	vessel, ok := t.state.Vessels[mtShipID]
	if !ok {
		t.mu.Unlock()
		return
	}

	vessel.Latitude = pos.Latitude
	vessel.Longitude = pos.Longitude
	vessel.Speed = pos.Speed
	vessel.Course = pos.Course
	vessel.LastUpdate = pos.Timestamp

	if !vessel.OriginSet {
		vessel.OriginLat = pos.Latitude
		vessel.OriginLon = pos.Longitude
		vessel.OriginSet = true
	}

	destLat := t.cfg.Destination.Latitude
	destLon := t.cfg.Destination.Longitude
	totalDist := haversine(vessel.OriginLat, vessel.OriginLon, destLat, destLon)
	distFromOrigin := haversine(vessel.OriginLat, vessel.OriginLon, pos.Latitude, pos.Longitude)
	vessel.DistanceToGo = haversine(pos.Latitude, pos.Longitude, destLat, destLon)
	if totalDist > 0 {
		vessel.Progress = (distFromOrigin / totalDist) * 100
		if vessel.Progress > 100 {
			vessel.Progress = 100
		}
	}
	t.mu.Unlock()
}

func (t *Tracker) PrintStatus() {
	t.mu.Lock()
	defer t.mu.Unlock()

	if len(t.state.Vessels) == 0 {
		fmt.Println("No vessels tracked.")
		return
	}

	fmt.Printf("\n%-10s %-25s %-10s %-8s\n", "ShipID", "Name", "Progress", "Speed")
	fmt.Println("------------------------------------------------------------")
	for _, v := range t.state.Vessels {
		progress := fmt.Sprintf("%.1f%%", v.Progress)
		if v.Arrived {
			progress = "ARRIVED"
		} else if !v.OriginSet {
			progress = "WAITING..."
		}
		fmt.Printf("%-10s %-25s %-10s %.1fkn\n", v.MTShipID, v.Name, progress, v.Speed)
	}
	fmt.Println()
}

func (t *Tracker) alertSent(vessel *VesselState, threshold int) bool {
	for _, sent := range vessel.AlertsSent {
		if sent == threshold {
			return true
		}
	}
	return false
}

func navStatusText(status int) string {
	switch status {
	case 0:
		return "Underway (engine)"
	case 1:
		return "At anchor"
	case 5:
		return "Moored"
	case 8:
		return "Underway (sailing)"
	default:
		return "Unknown"
	}
}
