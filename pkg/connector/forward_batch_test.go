package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/duo/matrix-pylon/pkg/onebot"
	"github.com/gorilla/websocket"
	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

type batchAPI struct{ bridgev2.MatrixAPI }

func (b *batchAPI) EnsureInvited(context.Context, id.RoomID, id.UserID) error { return nil }
func (b *batchAPI) GetMXID() id.UserID                                        { return "@bot:example.org" }

type batchMatrix struct {
	bridgev2.MatrixConnector
	bot      *batchAPI
	statuses chan event.MessageStatus
}

func (m *batchMatrix) Init(*bridgev2.Bridge)                           {}
func (m *batchMatrix) BotIntent() bridgev2.MatrixAPI                   { return m.bot }
func (m *batchMatrix) GhostIntent(networkid.UserID) bridgev2.MatrixAPI { return m.bot }
func (m *batchMatrix) NewUserIntent(context.Context, id.UserID, string) (bridgev2.MatrixAPI, string, error) {
	return nil, "", nil
}
func (m *batchMatrix) SendMessageStatus(_ context.Context, s *bridgev2.MessageStatus, _ *bridgev2.MessageStatusEventInfo) {
	m.statuses <- s.Status
}

func forwardFixture(n int, ts int64, portal *bridgev2.Portal) *bridgev2.MatrixMessage {
	text := fmt.Sprintf("示例 %d", n)
	body := "Forwarded message\n" + text
	msg := &bridgev2.MatrixMessage{}
	msg.Event = &event.Event{Sender: "@tester:example.org", RoomID: "!test:example.org", Timestamp: ts, ID: id.EventID(fmt.Sprintf("$test%d", n)), Type: event.EventMessage}
	msg.Event.Content.Raw = map[string]any{"body": body, "msgtype": "m.text", "moe.sable.message.forward": map[string]any{"v": 1, "is_forwarded": true, "original_event_private": true}, "org.matrix.msc4553.forwarded": map[string]any{"content": map[string]any{"msgtype": "m.text", "body": text}}}
	msg.Content = &event.MessageEventContent{MsgType: event.MsgText, Body: body}
	msg.Portal = portal
	return msg
}
func TestSelectionBoundary(t *testing.T) {
	msg := forwardFixture(0, 1000, nil)
	parts := []onebot.ISegment{onebot.NewText("one")}
	x, ok := selectedForward(msg, parts)
	if !ok {
		t.Fatal("missed forward")
	}
	s := selection{items: []forwardItem{x}}
	m := forwardFixture(1, 1220, nil)
	y, _ := selectedForward(m, parts)
	if !s.accepts(y) {
		t.Fatal("missed adjacent forward")
	}
	m.Event.Timestamp = 2000
	if s.accepts(y) {
		t.Fatal("combined distant events")
	}
	m.Event.Timestamp = 1220
	m.Event.Sender = "@another:example.org"
	if s.accepts(y) {
		t.Fatal("combined different people")
	}
	m.ReplyTo = &database.Message{}
	if _, ok = selectedForward(m, parts); ok {
		t.Fatal("combined reply")
	}
	m.ReplyTo = nil
	delete(m.Event.Content.Raw, "moe.sable.message.forward")
	if _, ok = selectedForward(m, parts); ok {
		t.Fatal("combined unmarked message")
	}
}

func TestSableBurst(t *testing.T) {
	ctx := context.Background()
	db, err := dbutil.NewWithDialect(":memory:", "sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	db.RawDB.SetMaxOpenConns(1)
	defer db.RawDB.Close()
	mx := &batchMatrix{bot: &batchAPI{}, statuses: make(chan event.MessageStatus, 16)}
	net := &PylonConnector{}
	br := bridgev2.NewBridge("", db, zerolog.Nop(), nil, mx, net, func(*bridgev2.Bridge) bridgev2.CommandProcessor { return nil })
	if err = br.DB.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = br.GetUserByMXID(ctx, "@tester:example.org"); err != nil {
		t.Fatal(err)
	}
	if err = br.DB.UserLogin.Insert(ctx, &database.UserLogin{UserMXID: "@tester:example.org", ID: "11"}); err != nil {
		t.Fatal(err)
	}
	login, err := br.GetExistingUserLoginByID(ctx, "11")
	if err != nil || login == nil {
		t.Fatal(err)
	}
	pc := login.Client.(*PylonClient)
	room := networkid.PortalKey{ID: "group\x0142"}
	p, err := br.GetPortalByKey(ctx, room)
	if err != nil {
		t.Fatal(err)
	}
	p.MXID = "!test:example.org"
	if err = br.DB.Portal.Update(ctx, p.Portal); err != nil {
		t.Fatal(err)
	}
	requests := make(chan onebot.Request, 8)
	ws := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{}
		conn, e := up.Upgrade(w, r, nil)
		if e != nil {
			return
		}
		defer conn.Close()
		conn.WriteJSON(map[string]any{"post_type": "meta_event", "meta_event_type": "lifecycle", "sub_type": "connect"})
		for i := 0; ; i++ {
			var req onebot.Request
			if conn.ReadJSON(&req) != nil {
				return
			}
			requests <- req
			status := "ok"
			if i == 1 {
				status = "failed"
			}
			conn.WriteJSON(map[string]any{"status": status, "retcode": 0, "echo": req.Echo, "data": map[string]any{"message_id": 456 + i}})
		}
	}))
	defer ws.Close()
	sock, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ws.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	pc.client = onebot.NewClient(zerolog.Nop(), "11", "", onebot.NewService(zerolog.Nop(), "", 2*time.Second))
	go pc.client.StartLoop(sock)
	deadline := time.Now().Add(time.Second)
	for !pc.client.IsLoggedIn() {
		if time.Now().After(deadline) {
			t.Fatal("mock not ready")
		}
		time.Sleep(time.Millisecond)
	}
	for n, ts := range []int64{3567, 3782, 3988, 4247} {
		r, e := pc.HandleMatrixMessage(ctx, forwardFixture(n, ts, p))
		if e != nil || !r.Pending {
			t.Fatal(e)
		}
	}
	select {
	case req := <-requests:
		rows, ok := req.Params["pylon_selection"].([]any)
		if !ok || len(rows) != 4 || req.Params["group_id"] != "42" {
			t.Fatal("not one selection")
		}
		if target := os.Getenv("MATRIX_BRIGE_TEST_REQUEST"); target != "" {
			b, _ := json.Marshal(req)
			if err = os.WriteFile(target, b, 0600); err != nil {
				t.Fatal(err)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no card")
	}
	for i := 0; i < 4; i++ {
		select {
		case status := <-mx.statuses:
			if status != event.MessageStatusSuccess {
				t.Fatal(status)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missing receipt")
		}
	}
	saved, err := br.DB.Message.GetAllPartsByID(ctx, "", "42:456")
	if err != nil || len(saved) != 4 {
		t.Fatalf("expected four mapped events: %d %v", len(saved), err)
	}
	single := forwardFixture(5, 6200, p)
	if _, err = pc.HandleMatrixMessage(ctx, single); err != nil {
		t.Fatal(err)
	}
	pc.flushSelection(room)
	select {
	case s := <-mx.statuses:
		if s != event.MessageStatusFail {
			t.Fatal(s)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("missing failure")
	}
	if req := <-requests; req.Params["pylon_selection"] != nil {
		t.Fatal("single forward became card")
	}
}
