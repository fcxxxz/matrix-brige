package msgconv

import (
	"bytes"
	"fmt"
	"html"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"regexp"

	"github.com/duo/matrix-pylon/pkg/onebot"
	"maunium.net/go/mautrix/event"
)

const stickerMaxSide = 160

// QQ may deliver a square animated sticker with a generated JPEG filename.
// Limit this fallback to that narrow case, not arbitrary GIF attachments.
var qqGIFName = regexp.MustCompile(`(?i)^[a-f0-9]{32}\.jpg$`)

// NapCat sends custom QQ stickers as image segments, and market faces
// may arrive either as mface or as an image carrying emoji_id.
func stickerDimensions(seg onebot.ISegment, fileName string, data []byte) (int, int) {
	fallback := false
	switch s := seg.(type) {
	case *onebot.MarketFaceSegment:
	case *onebot.ImageSegment:
		summary, _ := s.Data["summary"].(string)
		if !s.IsSticker() && fmt.Sprint(s.Data["sub_type"]) != "1" && summary != "[动画表情]" && summary != "[表情]" {
			if !qqGIFName.MatchString(fileName) || !bytes.HasPrefix(data, []byte("GIF8")) {
				return 0, 0
			}
			fallback = true
		}
	default:
		return 0, 0
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 {
		return 0, 0
	}
	if fallback && (cfg.Width != cfg.Height || cfg.Width > 512) {
		return 0, 0
	}
	long := max(cfg.Width, cfg.Height)
	if long <= stickerMaxSide {
		return cfg.Width, cfg.Height
	}
	scale := float64(stickerMaxSide) / float64(long)
	return max(1, int(math.Round(float64(cfg.Width)*scale))), max(1, int(math.Round(float64(cfg.Height)*scale)))
}

// Mixed messages use HTML, so they need explicit dimensions in addition
// to the dimensions on standalone m.image events.
func inlineMedia(c *event.MessageEventContent) string {
	if c.URL == "" {
		return ""
	}
	dims := ""
	if c.MsgType == event.MsgImage && c.Info != nil && c.Info.Width > 0 && c.Info.Height > 0 {
		dims = fmt.Sprintf(` width="%d" height="%d"`, c.Info.Width, c.Info.Height)
	}
	return fmt.Sprintf(`<img src="%s" alt="%s"%s>`, html.EscapeString(string(c.URL)), html.EscapeString(c.FileName), dims)
}
