package msgconv

import (
	"context"
	"github.com/duo/matrix-pylon/pkg/onebot"
	"github.com/gorilla/websocket"
	"github.com/rs/zerolog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBridgeForwardedHistory(t *testing.T) {
	for _, tc := range []struct {
		name string
		data any
		want string
	}{
		{"standard", map[string]any{"messages": []any{
			map[string]any{"sender": map[string]any{"nickname": "Alice"}, "content": []any{map[string]any{"type": "text", "data": map[string]any{"text": "你好 <b>群聊</b>"}}}},
			map[string]any{"sender": map[string]any{"card": "Bob"}, "message": []any{map[string]any{"type": "image", "data": map[string]any{"url": "file:///example"}}}},
		}}, "Alice：你好 <b>群聊</b>\nBob：[图片]"},
		{"ark", map[string]any{"messages": []any{map[string]any{"name": "测试", "message": "卡片内容"}}}, "测试：卡片内容"},
		{"node", map[string]any{"messages": []any{map[string]any{"type": "node", "data": map[string]any{"name": "C", "content": "一条文本"}}}}, "C：一条文本"},
		{"bad data", map[string]any{"messages": []any{nil, "x"}}, "[Chat History]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := websocket.Upgrader{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sock, err := ws.Upgrade(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer sock.Close()
				if err = sock.WriteJSON(map[string]any{"post_type": "meta_event", "meta_event_type": "lifecycle", "sub_type": "connect"}); err != nil {
					t.Error(err)
					return
				}
				var req onebot.Request
				if sock.ReadJSON(&req) != nil {
					return
				}
				if req.Action != "get_forward_msg" || (req.Params["id"] != "fixture" && req.Params["message_id"] != "fixture") {
					t.Error("unexpected request")
					return
				}
				if err = sock.WriteJSON(map[string]any{"echo": req.Echo, "status": "ok", "retcode": 0, "data": tc.data}); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			sock, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer sock.Close()
			client := onebot.NewClient(zerolog.Nop(), "qa", "", onebot.NewService(zerolog.Nop(), "", 2*time.Second))
			go client.StartLoop(sock)
			deadline := time.Now().Add(2 * time.Second)
			for !client.IsLoggedIn() {
				if time.Now().After(deadline) {
					t.Fatal("loop not ready")
				}
				time.Sleep(time.Millisecond)
			}
			msg := &onebot.Message{Message: []onebot.ISegment{&onebot.ForwardSegment{Segment: onebot.Segment{Type: "forward", Data: map[string]any{"id": "fixture"}}}}}
			if tc.name == "ark" {
				msg.Message = []onebot.ISegment{&onebot.JSONSegment{Segment: onebot.Segment{Type: "json", Data: map[string]any{"data": `{"app":"com.tencent.multimsg","meta":{"detail":{"resid":"fixture"}}}`}}}}
			}
			result := NewMessageConverter(nil).OnebotToMatrix(context.Background(), client, nil, nil, msg)
			content := result.Parts[0].Content
			if !strings.Contains(content.Body, tc.want) || strings.Contains(content.Body, "file:///") || strings.Contains(content.FormattedBody, "<b>") || content.Mentions.Room {
				t.Fatalf("unexpected conversion %#v", content)
			}
		})
	}
}

func TestHistoryLimits(t *testing.T) {
	text := historyText([]any{map[string]any{"message": strings.Repeat("消息", 50000)}})
	if len(text) > maxHistoryBytes+80 || !strings.Contains(text, "截断") || strings.Contains(text, "�") {
		t.Fatal("bad length or encoding")
	}
	if historyText([]any{nil, 42, map[string]any{}}) != "" {
		t.Fatal("malformed history was accepted")
	}
	if nodeText("[CQ:image,file=secret]") != "[含媒体的消息]" {
		t.Fatal("CQ data exposed")
	}
}

func TestEmbeddedNapCatForward(t *testing.T) {
	payload, err := onebot.UnmarshalPayload(map[string]any{"post_type": "message", "message_type": "group", "message": []any{
		map[string]any{"type": "forward", "data": map[string]any{"id": "already-expanded", "content": []any{
			map[string]any{"sender": map[string]any{"nickname": "测试用户"}, "message": []any{map[string]any{"type": "text", "data": map[string]any{"text": "内嵌记录"}}}},
		}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	result := NewMessageConverter(nil).OnebotToMatrix(context.Background(), nil, nil, nil, payload.(*onebot.Message))
	if got := result.Parts[0].Content.Body; got != "合并转发的聊天记录\n测试用户：内嵌记录" {
		t.Fatalf("expected embedded history, got %q", got)
	}
}
