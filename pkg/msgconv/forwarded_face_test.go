package msgconv

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/duo/matrix-pylon/pkg/onebot"
	"go.mau.fi/util/dbutil"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/event"
)

func TestForwardedFace(t *testing.T) {
	ctx := context.Background()
	db, err := dbutil.NewWithDialect(":memory:", "sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	defer db.RawDB.Close()
	if _, err = db.RawDB.Exec("CREATE TABLE kv_store(bridge_id TEXT,key TEXT,value TEXT,PRIMARY KEY(bridge_id,key))"); err != nil {
		t.Fatal(err)
	}
	mc := NewMessageConverter(&bridgev2.Bridge{DB: database.New("", database.MetaTypes{}, db)})
	ids := []string{"267", "78", "264"}
	urls := map[string]string{}
	var events []event.Content
	if path := os.Getenv("QQ_REPLAY_FIXTURE"); path != "" {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		dec := json.NewDecoder(f)
		if dec.Decode(&events) != nil || dec.Decode(&urls) != nil || len(events) != 3 {
			t.Fatal("bad replay fixture")
		}
	} else {
		for _, id := range ids {
			url := "mxc://example.org/s" + id
			urls[id] = url
			body := qqFaceText(id, qqEmoji[id])
			source := map[string]any{"body": body, "msgtype": "m.text", "formatted_body": fmt.Sprintf(`<img alt="%s" data-mx-emoticon="" height="32" src="%s" width="32">`, body, url)}
			events = append(events, event.Content{Raw: map[string]any{"msgtype": "m.text", "body": "Forwarded message\n" + body, "org.matrix.msc4553.forwarded": map[string]any{"content": source}}})
		}
	}
	for id, url := range urls {
		mc.Bridge.DB.KV.Set(ctx, database.Key("qq.face.v1."+id), url)
	}
	for i, raw := range events {
		evt := &event.Event{Content: raw, Type: event.EventMessage}
		fallback := &event.MessageEventContent{MsgType: event.MsgText, Body: raw.Raw["body"].(string)}
		got, err := mc.ToOnebot(ctx, nil, evt, fallback, nil)
		if err != nil || len(got) != 1 || got[0].SegmentType() != onebot.Face || got[0].(*onebot.FaceSegment).ID() != ids[i] {
			t.Fatalf("forward %d: expected native QQ face %s, got %T (%v)", i, ids[i], got[0], err)
		}
		relayed := &event.MessageEventContent{MsgType: event.MsgText, Body: "【MX Alice|@alice:example.org】" + fallback.Body}
		got, err = mc.ToOnebot(ctx, nil, evt, relayed, nil)
		if err != nil || len(got) != 2 || got[0].(*onebot.TextSegment).Content() != "【MX Alice|@alice:example.org】" || got[1].SegmentType() != onebot.Face {
			t.Fatal("lost relay attribution")
		}
	}
	plain := &event.MessageEventContent{MsgType: event.MsgText, Body: "[握手]"}
	got, _ := mc.ToOnebot(ctx, nil, &event.Event{}, plain, nil)
	if got[0].SegmentType() != onebot.Text {
		t.Fatal("changed literal text")
	}
	node := map[string]any{"name": "甲", "message": []any{map[string]any{"type": "text", "data": map[string]any{"text": " <b>[握手] "}}, map[string]any{"type": "face", "data": map[string]any{"id": 78}}, map[string]any{"type": "face", "data": map[string]any{"id": "264"}}}}
	f := &onebot.ForwardSegment{Segment: onebot.Segment{Type: "forward", Data: map[string]any{"content": []any{node}}}}
	out := mc.OnebotToMatrix(ctx, nil, nil, nil, &onebot.Message{Message: []onebot.ISegment{f}}).Parts[0].Content
	if strings.Count(out.FormattedBody, "<img ") != 2 || !strings.Contains(out.FormattedBody, "&lt;b&gt;[握手] ") || !strings.Contains(out.FormattedBody, urls["264"]) || out.Mentions.Room {
		t.Fatal("merged QQ faces lost")
	}
}
