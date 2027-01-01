package msgconv

import (
	"context"
	"fmt"
	"github.com/duo/matrix-pylon/pkg/onebot"
	"html"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"strings"
	"time"
	"unicode/utf8"
)

// Expand only the top-level record. Quoted mentions never notify users.
func (mc *MessageConverter) historyParts(ctx context.Context, client *onebot.Client, f *onebot.ForwardSegment) []*bridgev2.ConvertedMessagePart {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	parts := []*bridgev2.ConvertedMessagePart{{Type: event.EventMessage, Content: &event.MessageEventContent{MsgType: event.MsgText, Mentions: &event.Mentions{}}}}
	images := make(map[string]string)
	mediaIndex := 0
	budget := mc.MaxFileSize
	attempts := 0
	media := func(name, kind string, data map[string]any) string {
		if ctx.Err() != nil || attempts >= 12 || budget <= 0 || ctx.Value(contextKeyIntent) == nil || getPortal(ctx) == nil {
			return ""
		}
		attempts++
		part := mc.historyMedia(ctx, client, kind, data, &budget)
		if part == nil {
			return ""
		}
		label := "图片"
		if kind == "video" {
			label = "视频"
		}
		mediaIndex++
		marker := fmt.Sprintf("[%s %d]", label, mediaIndex)
		// Keep unencrypted photos in the same Matrix event as the sender
		// and text. Encrypted files need a native attachment for decryption.
		if kind != "video" && part.Content.File == nil && part.Content.URL != "" {
			src := string(part.Content.URL)
			images[marker] = src
			if mc.Bridge != nil && mc.Bridge.DB != nil {
				mc.Bridge.DB.KV.Set(ctx, historyImageKey(src), "1")
			}
			return marker
		}
		part.ID = networkid.PartID(fmt.Sprintf("history-%03d", len(parts)))
		part.Content.Body = name + "：" + marker
		part.Content.Mentions = &event.Mentions{}
		parts = append(parts, part)
		return marker
	}
	// parse_mult_msg may have already expanded the record, including nested forwards.
	var faces []inlineFace
	face := func(id string, start, end int) {
		if src := images[id]; src != "" {
			faces = append(faces, inlineFace{start, end, src})
			return
		}
		if !strings.HasPrefix(id, "[") && len(faces) < 80 {
			if u := mc.faceURL(ctx, id); u != "" {
				faces = append(faces, inlineFace{start, end, u})
			}
		}
	}
	nodes, _ := f.Data["content"].([]any)
	body := renderHistory(nodes, media, face)
	if body == "" {
		id, ok := f.Data["id"].(string)
		if !ok || client == nil {
			return nil
		}
		fetched, err := client.ForwardHistory(id)
		if err != nil {
			return nil
		}
		body = renderHistory(fetched, media, face)
		if body == "" {
			return nil
		}
	}
	const title = "合并转发的聊天记录\n"
	parts[0].Content.Body = title + body
	if len(faces) > 0 {
		parts[0].Content.Format = event.FormatHTML
		parts[0].Content.FormattedBody = event.TextToHTML(title) + renderHistoryHTML(body, faces)
	}
	return parts
}

// Use a conservative budget for the encrypted Matrix event, allowing for
// JSON escaping, reply metadata and base64 expansion.
const maxHistoryBytes = 7200

func historyText(nodes []any) string { return renderHistory(nodes, nil, nil) }

func renderHistory(nodes []any, media func(string, string, map[string]any) string, face func(string, int, int)) string {
	var out strings.Builder
	for i, entry := range nodes {
		if i >= 100 || out.Len() >= maxHistoryBytes {
			out.WriteString("\n…（记录过长，已截断）")
			break
		}
		msg, _ := entry.(map[string]any)
		if msg["type"] == "node" {
			msg, _ = msg["data"].(map[string]any)
		}
		sender, _ := msg["sender"].(map[string]any)
		name := "群成员"
		for _, candidate := range []any{sender["card"], sender["nickname"], msg["name"], msg["nickname"]} {
			if s, ok := candidate.(string); ok && strings.TrimSpace(s) != "" {
				name = strings.Join(strings.Fields(head(s, 128)), " ")
				break
			}
		}
		var render func(string, map[string]any) string
		if media != nil {
			render = func(kind string, data map[string]any) string { return media(name, kind, data) }
		}
		var spans []inlineFace
		body := renderNode(msg["message"], render, maxHistoryBytes-out.Len()-len(name)-4, &spans)
		if body == "" {
			body = renderNode(msg["content"], render, maxHistoryBytes-out.Len()-len(name)-4, &spans)
		}
		if body == "" {
			continue
		}
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		line := name + "：" + body
		if face != nil {
			offset := out.Len() + len(name+"：")
			for _, span := range spans {
				if offset+span.end <= maxHistoryBytes {
					face(span.url, offset+span.start, offset+span.end)
				}
			}
		}
		if len(line) > maxHistoryBytes-out.Len() {
			out.WriteString(head(line, maxHistoryBytes-out.Len()))
			out.WriteString("…（记录过长，已截断）")
			break
		}
		out.WriteString(line)
	}
	return out.String()
}

func head(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func nodeText(value any) string { return renderNode(value, nil, maxHistoryBytes, nil) }
func renderNode(value any, media func(string, map[string]any) string, remaining int, spans *[]inlineFace) string {
	if s, ok := value.(string); ok {
		if strings.Contains(s, "[CQ:") {
			return "[含媒体的消息]"
		}
		return strings.TrimSpace(head(s, maxHistoryBytes+1))
	}
	parts, _ := value.([]any)
	var b strings.Builder
	for i, part := range parts {
		if i >= 256 || b.Len() > maxHistoryBytes {
			b.WriteString("…")
			break
		}
		seg, _ := part.(map[string]any)
		data, _ := seg["data"].(map[string]any)
		kind, _ := seg["type"].(string)
		if media != nil && (kind == "video" || kind == "image" || kind == "mface") && b.Len()+12 <= remaining {
			if marker := media(kind, data); marker != "" {
				if spans != nil && kind != "video" {
					*spans = append(*spans, inlineFace{b.Len(), b.Len() + len(marker), marker})
				}
				b.WriteString(marker)
				continue
			}
		}
		switch kind {
		case "text":
			s, _ := data["text"].(string)
			b.WriteString(head(s, maxHistoryBytes+1-b.Len()))
		case "image", "mface":
			b.WriteString("[图片]")
		case "face":
			id := fmt.Sprint(data["id"])
			if name := onebotFaceName(id, data); name != "" {
				start := b.Len()
				b.WriteString(qqFaceText(id, name))
				if spans != nil {
					*spans = append(*spans, inlineFace{start, b.Len(), id})
				}
			} else {
				b.WriteString("[表情]")
			}
		case "at":
			b.WriteString("[提及]")
		case "record":
			b.WriteString("[语音]")
		case "video":
			b.WriteString("[视频]")
		case "file":
			b.WriteString("[文件]")
		case "forward", "node":
			b.WriteString("[嵌套聊天记录]")
		case "":
			continue
		default:
			b.WriteString("[其他消息]")
		}
	}
	raw := b.String()
	trimmed := strings.TrimSpace(raw)
	if spans != nil && len(*spans) > 0 {
		shift := strings.Index(raw, trimmed)
		for i := range *spans {
			(*spans)[i].start -= shift
			(*spans)[i].end -= shift
		}
	}
	return trimmed
}

func historyImageKey(src string) database.Key { return database.Key("qq.history.image." + src) }

func renderHistoryHTML(body string, spans []inlineFace) string {
	var b strings.Builder
	pos := 0
	for _, s := range spans {
		b.WriteString(event.TextToHTML(body[pos:s.start]))
		label := body[s.start:s.end]
		if strings.HasPrefix(label, "[图片 ") {
			fmt.Fprintf(&b, `<a href="%s"><img src="%s" alt="%s" width="280"></a>`, html.EscapeString(s.url), html.EscapeString(s.url), html.EscapeString(label))
		} else {
			b.WriteString(renderFaces(label, []inlineFace{{0, len(label), s.url}}))
		}
		pos = s.end
	}
	b.WriteString(event.TextToHTML(body[pos:]))
	return b.String()
}
