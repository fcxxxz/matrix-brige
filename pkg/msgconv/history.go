package msgconv

import (
	"fmt"
	"github.com/duo/matrix-pylon/pkg/onebot"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"
	"strings"
	"unicode/utf8"
)

// Restrict this conversion to a single native forward. Do not follow URLs,
// recursively expand forwards, or treat quoted mentions as new notifications.
func historyPart(client *onebot.Client, f *onebot.ForwardSegment) *bridgev2.ConvertedMessagePart {
	// parse_mult_msg may have already expanded the record, including nested forwards.
	nodes, _ := f.Data["content"].([]any)
	body := historyText(nodes)
	if body == "" {
		id, ok := f.Data["id"].(string)
		if !ok || client == nil {
			return nil
		}
		fetched, err := client.ForwardHistory(id)
		if err != nil {
			return nil
		}
		body = historyText(fetched)
		if body == "" {
			return nil
		}
	}
	return &bridgev2.ConvertedMessagePart{
		Type:    event.EventMessage,
		Content: &event.MessageEventContent{MsgType: event.MsgText, Body: "合并转发的聊天记录\n" + body, Mentions: &event.Mentions{}},
	}
}

// Use a conservative budget for the encrypted Matrix event, allowing for
// JSON escaping, reply metadata and base64 expansion.
const maxHistoryBytes = 7200

func historyText(nodes []any) string {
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
		body := nodeText(msg["message"])
		if body == "" {
			body = nodeText(msg["content"])
		}
		if body == "" {
			continue
		}
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		line := name + "：" + body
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

func nodeText(value any) string {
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
		switch kind {
		case "text":
			s, _ := data["text"].(string)
			b.WriteString(head(s, maxHistoryBytes+1-b.Len()))
		case "image", "mface":
			b.WriteString("[图片]")
		case "face":
			id := fmt.Sprint(data["id"])
			if name := onebotFaceName(id, data); name != "" {
				b.WriteString(qqFaceText(id, name))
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
	return strings.TrimSpace(b.String())
}
