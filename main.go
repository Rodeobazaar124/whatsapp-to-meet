package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/chromedp"
)

// =========================
// Configuration & Constants
// =========================
var activeMeetings = make(map[string]context.CancelFunc)
var activeMu sync.Mutex
var recentLinks = make(map[string]time.Time)
var timestamp = time.Now().Format("20060102_15.04.05") // YYYYMMDD_HHMMSS
var screenshotFile = fmt.Sprintf("meet-screenshot_%s.png", timestamp)

const linkCD = 5 * time.Minute
const (
	listenAddr     = ":8001"
	nameToUse      = "YOUR NAME HERE"
	joinTimeout    = 6 * time.Hour
	modalCloseWait = 5 * time.Second
)

var meetRegex = regexp.MustCompile(`meet\.google\.com/[a-z]{3}-[a-z]{4}-[a-z]{3}`)

var selectors = struct {
	NameInput string
	JoinBtn   string
	LeaveBtn  string
	MicBtn    string
	CamBtn    string
}{
	NameInput: `input[aria-label="Your name"]`,
	JoinBtn:   `//button[.//span[contains(text(), "Join now")] or .//span[contains(text(), "Ask to join")]]`,
	LeaveBtn:  `button[aria-label*="Leave call"]`,
	MicBtn:    `div[aria-label*="Turn off microphone"]`,
	CamBtn:    `div[aria-label*="Turn off camera"]`,
}

// =========================
// Logging
// =========================

func logInfo(msg string)  { log.Printf("[INFO] %s", msg) }
func logError(msg string) { log.Printf("[ERROR] %s", msg) }

// =========================
// Entry Point
// =========================

func main() {
	logInfo("Listening on " + listenAddr)
	http.HandleFunc("/hook", webhookHandler)
	log.Fatal(http.ListenAndServe(listenAddr, nil))
}

// =========================
// Handlers
// =========================

type MessagePayload struct {
	SenderID  string `json:"sender_id"`
	ChatID    string `json:"chat_id"`
	From      string `json:"from"`
	Timestamp string `json:"timestamp"`
	Pushname  string `json:"pushname"`
	Message   struct {
		Text string `json:"text"`
	} `json:"message"`
}

func webhookHandler(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		logError("Failed to read body: " + err.Error())
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}

	var payload MessagePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		logError("Failed to unmarshal: " + err.Error())
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	text := payload.Message.Text
	logInfo("Message from " + payload.From + ": " + text)

	if meetLink := meetRegex.FindString(text); meetLink != "" {
		if !strings.HasPrefix(meetLink, "http") {
			meetLink = "https://" + meetLink
		}
		logInfo("Google Meet link detected: " + meetLink)

		activeMu.Lock()
		_, active := activeMeetings[meetLink]
		activeMu.Unlock()
		if active {
			logInfo("⚠️ This Google Meet is already active.")
			return
		}

		activeMu.Lock()
		if t, found := recentLinks[meetLink]; found && time.Since(t) < linkCD {
			activeMu.Unlock()
			logInfo("⚠️ This Google Meet link was processed recently.")
			return
		}
		recentLinks[meetLink] = time.Now()
		activeMu.Unlock()

		logInfo("Starting new meeting session: " + meetLink)
		go func(link string) {
			ctx, cancel := context.WithCancel(context.Background())
			activeMu.Lock()
			activeMeetings[link] = cancel
			activeMu.Unlock()

			defer func() {
				cancel()
				activeMu.Lock()
				delete(activeMeetings, link)
				activeMu.Unlock()
				logInfo("🏁 Meeting session ended: " + link)
			}()

			if err := joinMeetWithCtx(ctx, link); err != nil {
				logError("Join meeting failed: " + err.Error())
			}
		}(meetLink)
	}
}

// =========================
// Meet Joiner Logic
// =========================

func joinMeetWithCtx(ctx context.Context, meetURL string) error {
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", false),
		chromedp.Flag("app", "https://meet.google.com"),
		chromedp.Flag("disable-extension", true),
		chromedp.Flag("disable-gpu", false),
		chromedp.Flag("no-default-browser-check", true),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("disable-infobars", true),
		chromedp.Flag("use-mock-keychain", true),
		chromedp.Flag("disable-features", "Translate,BackForwardCache"),
		chromedp.Flag("restore-last-session", false),
		chromedp.Flag("hide-crash-restore-bubble", true),
		chromedp.Flag("kiosk", true),
		chromedp.Flag("use-fake-ui-for-media-stream", false),
		chromedp.Flag("enable-automation", false),
	)

	allocCtx, _ := chromedp.NewExecAllocator(ctx, opts...)

	// Context Chrome utama
	chromeCtx, cancelChrome := chromedp.NewContext(allocCtx)
	defer cancelChrome()

	// Timeout join meeting
	chromeCtx, cancelTimeout := context.WithTimeout(chromeCtx, joinTimeout)
	defer cancelTimeout()

	var nodes []*cdp.Node
	var screenshotBuf []byte
	screenshotStarted := false

	tasks := chromedp.Tasks{
		chromedp.Navigate(meetURL),
		chromedp.Sleep(3 * time.Second),
		chromedp.MouseClickXY(100, 100),
		chromedp.ActionFunc(func(ctx context.Context) error {
			logInfo("Closing modals if any...")
			return waitAndCloseModals(ctx, modalCloseWait)
		}),
		chromedp.ActionFunc(func(ctx context.Context) error {
			return bruteForceNameInput(ctx, selectors.NameInput, nameToUse)
		}),
		chromedp.ActionFunc(func(ctx context.Context) error {
			logInfo("Checking if Join button exists...")
			var nodes []*cdp.Node
			err := chromedp.Nodes(selectors.JoinBtn, &nodes, chromedp.BySearch).Do(ctx)
			if err != nil {
				logError("Gagal mencari JoinBtn")
				return err
			}
			if len(nodes) > 0 {
				logInfo("✅ JoinBtn ditemukan, klik...")
				time.Sleep(1 * time.Second)
				err = chromedp.Click(selectors.JoinBtn, chromedp.BySearch).Do(ctx)

				// Mulai screenshot loop segera setelah klik join
				if !screenshotStarted {
					// screenshotCtx, _ := chromedp.NewContext(chromeCtx)
					screenshotCtx, _ := chromedp.NewContext(ctx)
					logInfo("Starting periodic screenshot")
					go startScreenshotLoop(screenshotCtx, 1*time.Minute, "meet-proof")
					screenshotStarted = true
				}
				return err
			}
			logInfo("❌ Tidak ada tombol join ditemukan")
			return nil
		}),
		chromedp.Sleep(30 * time.Second),
		chromedp.ActionFunc(func(ctx context.Context) error {
			selector := `//button[.//span[text()="Got it"]]`
			logInfo("🔍 Cek apakah modal 'Got it' muncul...")
			var nodes []*cdp.Node
			err := chromedp.Nodes(selector, &nodes, chromedp.BySearch).Do(ctx)
			if err != nil {
				logError("❌ Gagal mencari tombol Got it")
				return nil
			}
			if len(nodes) > 0 {
				logInfo("✅ Tombol 'Got it' ditemukan, klik...")
				time.Sleep(1 * time.Second)
				_ = chromedp.Click(selector, chromedp.BySearch).Do(ctx)
				return chromedp.Click(selector, chromedp.BySearch).Do(ctx)
			}
			logInfo("⏭️ Tidak ada tombol 'Got it'")
			return nil
		}),
		chromedp.Nodes(selectors.LeaveBtn, &nodes, chromedp.AtLeast(0), chromedp.ByQuery),
		chromedp.ActionFunc(func(ctx context.Context) error {
			if len(nodes) > 0 {
				logInfo("Leave button found, taking screenshot...")
				return chromedp.FullScreenshot(&screenshotBuf, 90).Do(ctx)
			}
			logInfo("Leave button not found. Skipping screenshot.")
			return nil
		}),
		chromedp.ActionFunc(func(ctx context.Context) error {
			if len(screenshotBuf) > 0 {
				if err := os.WriteFile(screenshotFile, screenshotBuf, 0644); err != nil {
					return err
				}
				logInfo("Screenshot saved: " + screenshotFile)
			}
			return nil
		}),
	}

	if err := chromedp.Run(chromeCtx, tasks); err != nil {
		return err
	}

	logInfo("Successfully joined Google Meet")
	<-chromeCtx.Done()
	return nil
}

func startScreenshotLoop(ctx context.Context, interval time.Duration, prefix string) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// Buat folder sekali saja di awal
	if err := os.MkdirAll("screenshots", os.ModePerm); err != nil {
		logError("❌ Failed to create screenshots directory: " + err.Error())
		return
	}

	for {
		select {
		case <-ctx.Done():
			logInfo("⏹️ Screenshot loop stopped (context done).")
			return

		case t := <-ticker.C:
			var buf []byte

			// Ambil screenshot (masih dalam sesi chromedp yang aktif)
			if err := chromedp.FullScreenshot(&buf, 90).Do(ctx); err != nil {
				logError("❌ Failed to capture periodic screenshot: " + err.Error())
				continue
			}

			// Format nama file sampai milidetik biar unik
			filename := fmt.Sprintf(
				"screenshots/%s_%s.png",
				prefix,
				t.Format("20060102_150405.000"),
			)

			// Simpan ke file
			if err := os.WriteFile(filename, buf, 0644); err != nil {
				logError("❌ Failed to save periodic screenshot: " + err.Error())
			} else {
				logInfo("📸 Periodic screenshot saved: " + filename)
			}

			// Bebaskan buffer untuk mencegah RAM bengkak
			buf = nil
		}
	}
}

func waitAndCloseModals(ctx context.Context, timeout time.Duration) error {
	start := time.Now()
	modalSelectors := []string{
		`//button[.//span[contains(text(), "Continue without microphone and camera")]]`,
		`//button[.//span[contains(text(), "Got it")]]`,
	}
	for {
		if time.Since(start) > timeout {
			break
		}
		anyClicked := false
		for _, selector := range modalSelectors {
			var nodes []*cdp.Node
			if err := chromedp.Nodes(selector, &nodes, chromedp.BySearch).Do(ctx); err != nil {
				continue
			}
			if len(nodes) > 0 {
				_ = chromedp.Click(selector, chromedp.BySearch).Do(ctx)
				anyClicked = true
				time.Sleep(500 * time.Millisecond)
			}
		}
		if !anyClicked || time.Since(start) > timeout || anyClicked {
			break
		}
	}
	logInfo("All modals closed.")
	return nil
}

func bruteForceNameInput(ctx context.Context, selector, name string) error {
	logInfo("Bruteforcing name input...")
	const maxTries = 10
	for i := 1; i <= maxTries; i++ {
		_ = chromedp.Focus(selector, chromedp.ByQuery).Do(ctx)
		_ = chromedp.SendKeys(selector, name, chromedp.ByQuery).Do(ctx)
		time.Sleep(300 * time.Millisecond)

		var value string
		err := chromedp.EvaluateAsDevTools(`document.querySelector('`+selector+`').value`, &value).Do(ctx)
		if err != nil {
			continue
		}
		if value == name {
			logInfo("Name input successful.")
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return errors.New("failed to input name after several tries")
}
