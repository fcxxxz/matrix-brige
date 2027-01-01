package msgconv

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/duo/matrix-pylon/pkg/onebot"
	"golang.org/x/net/html"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// Sable sends one event per selected message. Only unwrap the fallback if it
// still describes the original payload. Preserve any relay attribution.
func (mc *MessageConverter) forwardedText(ctx context.Context, evt *event.Event, c *event.MessageEventContent) []onebot.ISegment {
	if evt == nil {
		return nil
	}
	raw := evt.Content.Raw
	forward, _ := raw["org.matrix.msc4553.forwarded"].(map[string]any)
	original, _ := forward["content"].(map[string]any)
	outer, _ := raw["body"].(string)
	header, quoted, ok := strings.Cut(outer, "\n")
	if !ok || !(header == "Forwarded message" || strings.HasPrefix(header, "Forwarded from ")) || !strings.HasSuffix(c.Body, outer) {
		return nil
	}
	body, _ := original["body"].(string)
	if body == "" || quoted != body || (original["msgtype"] != "m.text" && original["msgtype"] != "m.notice") {
		return nil
	}
	prefix := strings.TrimSuffix(c.Body, outer)
	formatted, _ := original["formatted_body"].(string)
	// The plain fallback is authoritative. Never activate a quoted mention.
	text := func() []onebot.ISegment { return []onebot.ISegment{onebot.NewText(prefix + body)} }
	if !strings.Contains(formatted, "<img") || mc.Bridge == nil || mc.Bridge.DB == nil {
		return text()
	}
	history := IsForwardedHistory(evt, c)
	imageCount := 0
	var parts []onebot.ISegment
	pending := prefix
	rest := body
	z := html.NewTokenizer(strings.NewReader(formatted))
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		tok := z.Token()
		if tt == html.TextToken || tok.Data == "br" {
			s := tok.Data
			if tt != html.TextToken {
				s = "\n"
			}
			if !strings.HasPrefix(rest, s) {
				return text()
			}
			pending += s
			rest = rest[len(s):]
			continue
		}
		if tok.Data != "img" || (tt != html.StartTagToken && tt != html.SelfClosingTagToken) {
			continue
		}
		var alt, src string
		var emoji bool
		for _, a := range tok.Attr {
			switch a.Key {
			case "alt":
				alt = a.Val
			case "src":
				src = a.Val
			case "data-mx-emoticon":
				emoji = true
			}
		}
		if alt == "" || !strings.HasPrefix(rest, alt) {
			return text()
		}
		rest = rest[len(alt):]
		face := ""
		if emoji && strings.HasPrefix(src, "mxc://") {
			for id, name := range qqEmoji {
				if qqFaceText(id, name) == alt && mc.Bridge.DB.KV.Get(ctx, database.Key("qq.face.v1."+id)) == src {
					face = id
					break
				}
			}
		}
		if history && !emoji && imageCount < 12 && strings.HasPrefix(alt, "[图片 ") && strings.HasPrefix(src, "mxc://") && mc.Bridge.Bot != nil {
			// Never fetch a URL supplied by arbitrary forwarded HTML.
			if mc.Bridge.DB.KV.Get(ctx, historyImageKey(src)) == "1" {
				b, err := mc.Bridge.Bot.DownloadMedia(ctx, id.ContentURIString(src), nil)
				if err == nil && len(b) > 0 && len(b) <= 4<<20 && strings.HasPrefix(http.DetectContentType(b), "image/") {
					if pending != "" {
						parts = append(parts, onebot.NewText(pending))
						pending = ""
					}
					parts = append(parts, onebot.NewImage("base64://"+base64.StdEncoding.EncodeToString(b), "image"))
					imageCount++
					continue
				}
			}
		}
		if face == "" {
			pending += alt
			continue
		}
		if pending != "" {
			parts = append(parts, onebot.NewText(pending))
			pending = ""
		}
		// NapCat packetMsgToRaw drops face-only forward nodes. Its picture
		// and text decoders work in both directions, including forwarded cards.
		if history || face == "536" || face == "544" {
			if imageCount < 12 {
				if img := mc.HistoryFaceImage(face); img != nil {
					imageCount++
					parts = append(parts, img)
					continue
				}
			}
			pending += alt
		} else {
			parts = append(parts, onebot.NewFace(face))
		}
	}
	if rest != "" || len(parts) == 0 {
		return text()
	}
	if pending != "" {
		parts = append(parts, onebot.NewText(pending))
	}
	return parts
}

func IsForwardedHistory(evt *event.Event, content *event.MessageEventContent) bool {
	if evt == nil || content.MsgType != event.MsgText {
		return false
	}
	// Sable preserves the original content on an explicit forward. Never
	// reinterpret a normal typed transcript or a reply as a QQ card.
	original, _ := evt.Content.Raw["org.matrix.msc4553.forwarded"].(map[string]any)
	source, _ := original["content"].(map[string]any)
	body, _ := source["body"].(string)
	return source["msgtype"] == "m.text" && strings.HasPrefix(body, "合并转发的聊天记录\n") && strings.HasSuffix(content.Body, "\n"+body)
}

// Only bridge-owned QQ assets may become inline card images.
func (mc *MessageConverter) HistoryFaceImage(face string) *onebot.ImageSegment {
	if face == "" || strings.Trim(face, "0123456789") != "" || len(face) > 5 {
		return nil
	}
	name := "s" + face + ".png"
	data, err := mc.faces.read(name)
	if err != nil || len(data) > 1024*1024 || !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
		return nil
	}
	return onebot.NewImage("base64://"+base64.StdEncoding.EncodeToString(data), name)
}
