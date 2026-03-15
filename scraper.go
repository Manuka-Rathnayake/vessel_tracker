package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
	"github.com/go-rod/stealth"
)

type ScrapedPosition struct {
	Latitude  float64
	Longitude float64
	Speed     float64
	Course    float64
	Timestamp time.Time
}

type VesselInfo struct {
	Name     string
	MMSI     string
	MTShipID string
	Position *ScrapedPosition
}

// scrapeVesselFromURL parses the MT shipid from a URL then scrapes name, MMSI, and position
func scrapeVesselFromURL(mtURL string) (*VesselInfo, error) {
	re := regexp.MustCompile(`shipid[:/](\d+)`)
	m := re.FindStringSubmatch(mtURL)
	if m == nil {
		return nil, fmt.Errorf("no shipid found in URL: %s", mtURL)
	}
	return scrapeVesselByShipID(m[1])
}

func scrapeVesselByShipID(mtShipID string) (*VesselInfo, error) {
	url := "https://www.marinetraffic.com/en/ais/details/ships/shipid:" + mtShipID

	l := launcher.New().
		Headless(true).
		Leakless(false).
		Set("disable-blink-features", "AutomationControlled").
		Set("no-sandbox", "")
	if chromeBin := os.Getenv("CHROME_BIN"); chromeBin != "" {
		l = l.Bin(chromeBin)
	}
	controlURL := l.MustLaunch()

	browser := rod.New().ControlURL(controlURL).MustConnect()
	defer func() {
		recover()
		browser.MustClose()
	}()

	page := stealth.MustPage(browser)

	info := &VesselInfo{MTShipID: mtShipID}
	positionRe := regexp.MustCompile(`vessels/.*/position`)
	headerRe := regexp.MustCompile(`vesselDetails/headerInfo`)

	router := page.HijackRequests()
	router.MustAdd("*", func(ctx *rod.Hijack) {
		reqURL := ctx.Request.URL().String()

		if positionRe.MatchString(reqURL) || headerRe.MatchString(reqURL) {
			err := ctx.LoadResponse(&http.Client{Timeout: 10 * time.Second}, true)
			if err != nil {
				ctx.ContinueRequest(&proto.FetchContinueRequest{})
				return
			}
			body := ctx.Response.Body()
			log.Printf("[Scraper] MT API: %s → %s", reqURL, truncate(body, 300))

			var data map[string]interface{}
			if err := json.Unmarshal([]byte(body), &data); err == nil {
				// Extract position
				if positionRe.MatchString(reqURL) && info.Position == nil {
					lat, latOK := toFloat(firstOf(data, "lat", "latitude"))
					lon, lonOK := toFloat(firstOf(data, "lon", "longitude"))
					if latOK && lonOK && !(lat == 0 && lon == 0) {
						info.Position = &ScrapedPosition{
							Latitude:  lat,
							Longitude: lon,
							Timestamp: time.Now(),
						}
						if ts, ok := firstOf(data, "timestamp", "lastPos").(float64); ok && ts > 0 {
							info.Position.Timestamp = time.Unix(int64(ts), 0)
						}
						info.Position.Speed, _ = toFloat(firstOf(data, "speed"))
						info.Position.Course, _ = toFloat(firstOf(data, "course", "heading"))
					}
				}
				// Extract vessel name and MMSI from header info
				if headerRe.MatchString(reqURL) {
					if v, ok := data["name"].(string); ok && v != "" {
						info.Name = v
					}
					if v, ok := data["mmsi"].(string); ok && v != "" {
						info.MMSI = v
					} else if v, ok := data["mmsi"].(float64); ok {
						info.MMSI = fmt.Sprintf("%.0f", v)
					}
				}
			}
			return
		}

		ctx.ContinueRequest(&proto.FetchContinueRequest{})
	})
	go router.Run()

	log.Printf("[Scraper] Opening MT for shipid:%s", mtShipID)
	page.Navigate(url)
	page.WaitLoad()
	time.Sleep(8 * time.Second)

	if info.Name == "" || info.MMSI == "" || info.Position == nil {
		log.Printf("[Scraper] Missing data after API intercept (name=%q mmsi=%q pos=%v), trying DOM", info.Name, info.MMSI, info.Position)
		extractFromMTPage(page, info)
	}

	if info.Name == "" {
		return nil, fmt.Errorf("could not get vessel info for MT shipid %s", mtShipID)
	}
	log.Printf("[Scraper] Vessel: %s MMSI=%s pos=%.4f,%.4f", info.Name, info.MMSI, func() float64 {
		if info.Position != nil {
			return info.Position.Latitude
		}
		return 0
	}(), func() float64 {
		if info.Position != nil {
			return info.Position.Longitude
		}
		return 0
	}())
	return info, nil
}

func extractFromMTPage(page *rod.Page, info *VesselInfo) {
	defer func() { recover() }()

	// Try to get title for vessel name
	if info.Name == "" {
		if title, err := page.Eval(`() => document.title`); err == nil {
			name := strings.TrimSpace(title.Value.String())
			name = strings.Split(name, " - ")[0]
			if name != "" {
				info.Name = name
			}
		}
	}

	// Search script tags for MMSI and position
	latRe := regexp.MustCompile(`"(?:LATITUDE|lat)"\s*:\s*"?([-\d.]+)"?`)
	lonRe := regexp.MustCompile(`"(?:LONGITUDE|lon)"\s*:\s*"?([-\d.]+)"?`)
	mmsiRe := regexp.MustCompile(`"(?:MMSI|mmsi)"\s*:\s*"?(\d{9})"?`)

	scripts, _ := page.Elements("script")
	for _, script := range scripts {
		text, err := script.Text()
		if err != nil || text == "" {
			continue
		}
		if info.MMSI == "" {
			if m := mmsiRe.FindStringSubmatch(text); m != nil {
				info.MMSI = m[1]
			}
		}
		if info.Position == nil {
			latM := latRe.FindStringSubmatch(text)
			lonM := lonRe.FindStringSubmatch(text)
			if latM != nil && lonM != nil {
				var lat, lon float64
				fmt.Sscanf(latM[1], "%f", &lat)
				fmt.Sscanf(lonM[1], "%f", &lon)
				if lat != 0 || lon != 0 {
					info.Position = &ScrapedPosition{Latitude: lat, Longitude: lon, Timestamp: time.Now()}
				}
			}
		}
	}
}

func scrapeMarineTraffic(mtShipID string) (*ScrapedPosition, error) {
	info, err := scrapeVesselByShipID(mtShipID)
	if err != nil {
		return nil, err
	}
	if info.Position == nil {
		return nil, fmt.Errorf("no position found for MT shipid %s", mtShipID)
	}
	return info.Position, nil
}

func extractFromMTScripts(page *rod.Page) *ScrapedPosition {
	defer func() { recover() }()

	latRe := regexp.MustCompile(`"(?:LATITUDE|lat)"\s*:\s*"?([-\d.]+)"?`)
	lonRe := regexp.MustCompile(`"(?:LONGITUDE|lon)"\s*:\s*"?([-\d.]+)"?`)
	speedRe := regexp.MustCompile(`"(?:SPEED|speed)"\s*:\s*"?([\d.]+)"?`)
	courseRe := regexp.MustCompile(`"(?:COURSE|course|COG)"\s*:\s*"?([\d.]+)"?`)
	tsRe := regexp.MustCompile(`"(?:TIMESTAMP|timestamp|lastPos)"\s*:\s*"?(\d{10,})"?`)

	scripts, err := page.Elements("script")
	if err != nil {
		return nil
	}

	for _, script := range scripts {
		text, err := script.Text()
		if err != nil || text == "" {
			continue
		}

		latMatch := latRe.FindStringSubmatch(text)
		lonMatch := lonRe.FindStringSubmatch(text)
		if latMatch == nil || lonMatch == nil {
			continue
		}

		var lat, lon float64
		fmt.Sscanf(latMatch[1], "%f", &lat)
		fmt.Sscanf(lonMatch[1], "%f", &lon)
		if lat == 0 && lon == 0 {
			continue
		}

		pos := &ScrapedPosition{Latitude: lat, Longitude: lon, Timestamp: time.Now()}
		if m := speedRe.FindStringSubmatch(text); m != nil {
			fmt.Sscanf(m[1], "%f", &pos.Speed)
		}
		if m := courseRe.FindStringSubmatch(text); m != nil {
			fmt.Sscanf(m[1], "%f", &pos.Course)
		}
		if m := tsRe.FindStringSubmatch(text); m != nil {
			var ts int64
			fmt.Sscanf(m[1], "%d", &ts)
			pos.Timestamp = time.Unix(ts, 0)
		}
		log.Printf("[Scraper] DOM extracted: %.4f°N %.4f°E", lat, lon)
		return pos
	}

	return nil
}

func firstOf(m map[string]interface{}, keys ...string) interface{} {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v
		}
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func extractFloat(data map[string]interface{}, keys ...string) (float64, bool) {
	for _, key := range keys {
		if v, ok := data[key]; ok {
			if f, ok := toFloat(v); ok {
				return f, true
			}
		}
	}
	return 0, false
}

func toFloat(v interface{}) (float64, bool) {
	switch val := v.(type) {
	case float64:
		return val, true
	case int:
		return float64(val), true
	case string:
		var f float64
		if _, err := fmt.Sscanf(val, "%f", &f); err == nil {
			return f, true
		}
	}
	return 0, false
}
