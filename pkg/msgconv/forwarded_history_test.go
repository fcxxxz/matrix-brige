package msgconv

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/duo/matrix-pylon/pkg/onebot"
	"go.mau.fi/util/dbutil"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/event"
)

func TestForwardedHistory(t *testing.T) {
	body := "合并转发的聊天记录\n甲：测试"
	c := &event.MessageEventContent{MsgType: event.MsgText, Body: "Forwarded message\n" + body}
	evt := &event.Event{}
	if IsForwardedHistory(evt, c) {
		t.Fatal("literal text became a forward")
	}
	evt.Content.Raw = map[string]any{"org.matrix.msc4553.forwarded": map[string]any{"content": map[string]any{"msgtype": "m.text", "body": body}}}
	if !IsForwardedHistory(evt, c) {
		t.Fatal("missing history")
	}
	c.Body = "changed"
	if IsForwardedHistory(evt, c) {
		t.Fatal("changed message became a forward")
	}
}

func TestForwardedHistoryReplay(t *testing.T) {
	dir := os.Getenv("QQ_CARD_FIXTURES")
	if dir == "" {
		t.Skip("optional local replay")
	}
	input, err := os.Open(dir + "/replay5.json")
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	dec := json.NewDecoder(input)
	var rows []event.Content
	var urls map[string]string
	if dec.Decode(&rows) != nil || dec.Decode(&urls) != nil || len(rows) != 5 {
		t.Fatal("unexpected fixture")
	}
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
	mc.faces.dir = filepath.Join(dir, "qq-faces")
	for key, url := range urls {
		mc.Bridge.DB.KV.Set(ctx, database.Key("qq.face.v1."+key), url)
	}
	out, err := os.Create(dir + "/replay5.requests")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	for i, row := range rows {
		evt := &event.Event{Type: event.EventMessage, Content: row}
		var c event.MessageEventContent
		if err = json.Unmarshal(row.VeryRaw, &c); err != nil {
			t.Fatal(err)
		}
		segments, err := mc.ToOnebot(ctx, nil, evt, &c, nil)
		if err != nil {
			t.Fatal(err)
		}
		req := onebot.NewPrivateMsgRequest("1234", segments)
		if IsForwardedHistory(evt, &c) {
			req = onebot.MatrixHistoryRequest("1234", false, segments)
		}
		if (req.Params["pylon_history"] == true) != (i < 2) {
			t.Fatalf("wrong classification %d", i)
		}
		if err = json.NewEncoder(out).Encode(req); err != nil {
			t.Fatal(err)
		}
	}
}

func TestForwardedHistoryFaceImage(t *testing.T) {
	mc := NewMessageConverter(nil)
	mc.faces.dir = t.TempDir()
	if mc.HistoryFaceImage("267") == nil || mc.HistoryFaceImage("9999") != nil {
		t.Fatal("embedded asset fallback failed")
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mc.faces.dir, "s267.png"), buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if img := mc.HistoryFaceImage("267"); img == nil || img.Data["name"] != "s267.png" {
		t.Fatal("wrong asset")
	}
}
