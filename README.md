# WhatsApp to Google Meet Auto Join (Go)

A Go automation tool that integrates [go-whatsapp-web-multidevice](https://github.com/aldinokemal/go-whatsapp-web-multidevice) with [chromedp](https://github.com/chromedp/chromedp) to detect Google Meet links from incoming WhatsApp messages and automatically join the meeting.  
It also takes periodic screenshots as proof of attendance.

## Features
- WhatsApp Web Multi-Device API integration.
- Detects Google Meet links in WhatsApp messages.
- Prevents duplicate joins using a cooldown system.
- Automatically fills your display name in Meet.
- Closes modals such as "Got it" or mic/cam prompts.
- Periodic screenshots saved to `screenshots/` folder.
- Configurable join timeout.

## Requirements
- Go 1.21+
- Google Chrome installed
- [`chromedp`](https://github.com/chromedp/chromedp)
- [`go-whatsapp-web-multidevice`](https://github.com/aldinokemal/go-whatsapp-web-multidevice)

## Installation
```bash
git clone https://github.com/<your-username>/<repo-name>.git
cd <repo-name>
go mod tidy
