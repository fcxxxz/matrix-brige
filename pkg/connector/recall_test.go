package connector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/duo/matrix-pylon/pkg/onebot"
	"github.com/gorilla/websocket"
	_ "github.com/mattn/go-sqlite3"
	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

func recallClient(t *testing.T) *PylonClient {
	t.Helper()
	db, err := dbutil.NewWithDialect(":memory:", "sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.RawDB.Close() })
	_, err = db.RawDB.Exec(`
      CREATE TABLE portal(bridge_id TEXT,id TEXT,receiver TEXT,room_type TEXT);
      CREATE TABLE message(bridge_id TEXT,id TEXT,room_receiver TEXT,room_id TEXT,sender_id TEXT);
      INSERT INTO portal VALUES ('','77','11','dm'),('','88','11','dm'),('','99','22','dm');
      INSERT INTO message VALUES ('','77:42','11','77','11'),('','99:42','22','99','22'),
        ('','77:43','11','77','11'),('','88:43','11','88','11'),('','77:44','11','77','77');`)
	if err != nil {
		t.Fatal(err)
	}
	return &PylonClient{main: &PylonConnector{Bridge: &bridgev2.Bridge{DB: database.New("", database.MetaTypes{}, db)}},
		userLogin: &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "11"}}}
}

func TestRecallRouting(t *testing.T) {
	pc := recallClient(t)
	for _, tc := range []struct {
		kind                           string
		author, msg                    int
		room, receiver, target, sender string
	}{
		{"group_recall", 77, 42, "group\x0155", "", "55:42", "77"},
		{"group_recall", 11, 42, "group\x0155", "", "55:42", ""},
		{"friend_recall", 77, 44, "77", "11", "77:44", "77"},
		{"friend_recall", 11, 42, "77", "11", "77:42", ""},
		{"friend_recall", 11, 43, "", "", "", ""},
		{"friend_recall", 11, 44, "", "", "", ""},
	} {
		payload, err := onebot.UnmarshalPayload(map[string]any{"post_type": "notice", "notice_type": tc.kind, "user_id": tc.author, "self_id": 11, "operator_id": 33, "group_id": 55, "message_id": tc.msg})
		if err != nil {
			t.Fatal(err)
		}
		evt := pc.recallEvent(payload.(onebot.IEvent))
		if tc.target == "" {
			if evt != nil {
				t.Fatalf("ambiguous or missing target: %+v", tc)
			}
			continue
		}
		if evt == nil || evt.GetType() != bridgev2.RemoteEventMessageRemove || evt.ShouldCreatePortal() || string(evt.GetPortalKey().ID) != tc.room || string(evt.GetPortalKey().Receiver) != tc.receiver || string(evt.GetTargetMessage()) != tc.target || string(evt.GetSender().Sender) != tc.sender {
			t.Fatalf("%+v: %+v", tc, evt)
		}
	}
}

func TestMatrixRecallAndEcho(t *testing.T) {
	pc := recallClient(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{}
		sock, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer sock.Close()
		sock.WriteJSON(map[string]any{"post_type": "meta_event", "meta_event_type": "lifecycle", "sub_type": "connect"})
		for _, status := range []string{"failed", "ok"} {
			var req onebot.Request
			if err = sock.ReadJSON(&req); err != nil {
				return
			}
			if req.Action != "delete_msg" || req.Params["message_id"] != "42" {
				t.Error("unexpected OneBot action")
			}
			sock.WriteJSON(map[string]any{"echo": req.Echo, "status": status, "retcode": 0})
		}
	}))
	defer server.Close()
	sock, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	pc.client = onebot.NewClient(zerolog.Nop(), "11", "", onebot.NewService(zerolog.Nop(), "", time.Second))
	go pc.client.StartLoop(sock)
	deadline := time.Now().Add(2 * time.Second)
	for !pc.client.IsLoggedIn() {
		if time.Now().After(deadline) {
			t.Fatal("mock not ready")
		}
		time.Sleep(time.Millisecond)
	}
	room := networkid.PortalKey{ID: "77", Receiver: "11"}
	msg := &bridgev2.MatrixMessageRemove{TargetMessage: &database.Message{ID: "77:42", Room: room, RowID: 1}}
	msg.Portal = &bridgev2.Portal{Portal: &database.Portal{PortalKey: room}}
	if err = pc.HandleMatrixMessageRemove(context.Background(), msg); err == nil || pc.selfRecallPeer("42") != "77" {
		t.Fatal("failed QQ recall lost mapping")
	}
	if err = pc.HandleMatrixMessageRemove(context.Background(), msg); err != nil || pc.selfRecallPeer("42") != "" {
		t.Fatalf("successful recall should ignore echo: %v", err)
	}
}
