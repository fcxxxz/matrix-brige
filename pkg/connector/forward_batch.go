package connector

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/duo/matrix-pylon/pkg/ids"
	"github.com/duo/matrix-pylon/pkg/msgconv"
	"github.com/duo/matrix-pylon/pkg/onebot"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
)

// Sable sends separate events with no shared selection ID. Only combine
// adjacent explicit forwards by one sender, never ordinary messages.
const selectionGap = 900 * time.Millisecond

type forwardItem struct {
	msg    *bridgev2.MatrixMessage
	event  *event.Event
	parts  []onebot.ISegment
	prefix string
	label  string
	size   int
}
type selection struct {
	items []forwardItem
	timer *time.Timer
	bytes int
}
type forwardQueue struct {
	mu      sync.Mutex
	batches map[networkid.PortalKey]*selection
}

func selectedForward(msg *bridgev2.MatrixMessage, parts []onebot.ISegment) (forwardItem, bool) {
	var item forwardItem
	if msg.ReplyTo != nil || msg.ThreadRoot != nil || len(parts) == 0 || msg.Event == nil || msg.Event.ID == "" || msg.Event.Sender == "" {
		return item, false
	}
	raw := msg.Event.Content.Raw
	sable, _ := raw["moe.sable.message.forward"].(map[string]any)
	fwd, _ := raw["org.matrix.msc4553.forwarded"].(map[string]any)
	original, _ := fwd["content"].(map[string]any)
	if sable["is_forwarded"] != true || original == nil || msgconv.IsForwardedHistory(msg.Event, msg.Content) {
		return item, false
	}
	switch msg.Content.MsgType {
	case event.MsgText, event.MsgNotice:
		outer, _ := raw["body"].(string)
		header, body, ok := strings.Cut(outer, "\n")
		if !ok || body == "" || original["body"] != body || !strings.HasSuffix(msg.Content.Body, outer) || (header != "Forwarded message" && !strings.HasPrefix(header, "Forwarded from ")) {
			return item, false
		}
		if strings.HasPrefix(header, "Forwarded from ") && sable["original_event_private"] != true {
			item.label = strings.TrimSpace(strings.TrimPrefix(header, "Forwarded from "))
		}
	case event.MsgImage:
		if original["msgtype"] != "m.image" {
			return item, false
		}
	default:
		return item, false
	}
	if msg.OrigSender != nil {
		item.prefix = "【MX " + msg.OrigSender.DisambiguatedName + "|" + string(msg.Event.Sender) + "】"
	}
	for _, seg := range parts {
		switch s := seg.(type) {
		case *onebot.TextSegment:
			item.size += len(s.Content())
		case *onebot.ImageSegment:
			item.size += len(s.File())
		case *onebot.FaceSegment:
			item.size += 256 * 1024
		default:
			return item, false
		}
	}
	item.msg = msg
	item.event = msg.Event
	item.parts = parts
	return item, true
}

func (s *selection) accepts(item forwardItem) bool {
	last := s.items[len(s.items)-1]
	delta := item.event.Timestamp - last.event.Timestamp
	return last.event.Sender == item.event.Sender && last.prefix == item.prefix && delta >= 0 && delta <= selectionGap.Milliseconds() && len(s.items) < 100 && s.bytes+item.size <= 40<<20
}

// HandleMatrixMessage runs serially per portal. Register each event before
// returning, then let mautrix attach the QQ result to each Matrix event.
func (pc *PylonClient) enqueueSelection(msg *bridgev2.MatrixMessage, item forwardItem) *bridgev2.MatrixMessageResponse {
	room := msg.Portal.PortalKey
	q := &pc.forwards
	q.mu.Lock()
	prev := q.batches[room]
	if prev != nil && !prev.accepts(item) {
		delete(q.batches, room)
		prev.timer.Stop()
		q.mu.Unlock()
		pc.sendSelection(room, prev.items)
		q.mu.Lock()
	}
	defer q.mu.Unlock()
	if q.batches == nil {
		q.batches = make(map[networkid.PortalKey]*selection)
	}
	batch := q.batches[room]
	if batch == nil {
		batch = &selection{}
		q.batches[room] = batch
	}
	for _, it := range batch.items {
		if it.event.ID == item.event.ID {
			return &bridgev2.MatrixMessageResponse{Pending: true}
		}
	}
	index := len(batch.items)
	db := &database.Message{SenderID: networkid.UserID(pc.userLogin.ID)}
	if index > 0 {
		db.PartID = networkid.PartID(fmt.Sprintf("selection-%03d", index))
	}
	msg.AddPendingToSave(db, networkid.TransactionID(item.event.ID), nil)
	batch.items = append(batch.items, item)
	batch.bytes += item.size
	if batch.timer != nil {
		batch.timer.Stop()
	}
	count := len(batch.items)
	batch.timer = time.AfterFunc(selectionGap, func() {
		q.mu.Lock()
		if q.batches[room] != batch || len(batch.items) != count {
			q.mu.Unlock()
			return
		}
		delete(q.batches, room)
		q.mu.Unlock()
		pc.sendSelection(room, batch.items)
	})
	return &bridgev2.MatrixMessageResponse{DB: db, Pending: true}
}

func (pc *PylonClient) flushSelection(room networkid.PortalKey) {
	q := &pc.forwards
	q.mu.Lock()
	batch := q.batches[room]
	if batch != nil {
		delete(q.batches, room)
		batch.timer.Stop()
	}
	q.mu.Unlock()
	if batch != nil {
		pc.sendSelection(room, batch.items)
	}
}

func (pc *PylonClient) sendSelection(room networkid.PortalKey, items []forwardItem) {
	kind, peer := ids.ParsePortalID(room.ID)
	var resp *onebot.SendMessageResponse
	var err error
	if len(items) == 1 {
		if kind == ids.PeerTypeGroup {
			resp, err = pc.client.SendGroupMessage(peer, items[0].parts)
		} else {
			resp, err = pc.client.SendPrivateMessage(peer, items[0].parts)
		}
	} else {
		rows := make([]onebot.ForwardRow, 0, len(items))
		for _, it := range items {
			var content []onebot.ISegment
			for index, part := range it.parts {
				switch p := part.(type) {
				case *onebot.TextSegment:
					value := p.Content()
					if index == 0 && it.prefix != "" {
						value = strings.TrimPrefix(value, it.prefix)
					}
					if value != "" {
						content = append(content, onebot.NewText(value))
					}
				case *onebot.FaceSegment:
					if img := pc.main.MsgConv.HistoryFaceImage(p.ID()); img != nil {
						content = append(content, img)
					} else {
						content = append(content, onebot.NewText("[表情"+p.ID()+"]"))
					}
				default:
					content = append(content, part)
				}
			}
			rows = append(rows, onebot.ForwardRow{Name: it.label, Content: content})
		}
		resp, err = pc.client.SendSelection(peer, kind == ids.PeerTypeGroup, items[0].prefix, rows)
	}
	if err == nil && (resp == nil || resp.MessageID == "" || resp.MessageID == "0") {
		err = fmt.Errorf("missing forward message ID")
	}
	for _, it := range items {
		txn := networkid.TransactionID(it.event.ID)
		if err != nil {
			it.msg.RemovePending(txn)
			status := bridgev2.WrapErrorInStatus(err).WithSendNotice(true)
			status.Status = event.MessageStatusFail
			pc.main.Bridge.Matrix.SendMessageStatus(context.Background(), &status, bridgev2.StatusEventInfoFromEvent(it.event))
			continue
		}
		pc.userLogin.QueueRemoteEvent(&simplevent.Message[struct{}]{
			EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventMessage, PortalKey: room, Sender: pc.selfEventSender()},
			ID:        ids.MakeMessageID(peer, resp.MessageID), TransactionID: txn,
			ConvertMessageFunc: func(context.Context, *bridgev2.Portal, bridgev2.MatrixAPI, struct{}) (*bridgev2.ConvertedMessage, error) {
				return nil, bridgev2.ErrIgnoringRemoteEvent
			},
		})
	}
}
