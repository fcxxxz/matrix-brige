package connector

import (
	"context"
	"time"

	"github.com/duo/matrix-pylon/pkg/ids"
	"github.com/duo/matrix-pylon/pkg/onebot"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
)

func (pc *PylonClient) handleOnebotEvent(evt onebot.IEvent) {
	pc.userLogin.Log.Trace().Msgf("Receive onebot event: %+v", evt)

	switch evt.EventType() {
	case onebot.MessagePrivate, onebot.MessageGroup:
		msg := evt.(*onebot.Message)
		if len(msg.Message.([]onebot.ISegment)) == 0 {
			return
		}

		pc.main.Bridge.QueueRemoteEvent(pc.userLogin, &OnebotMessageEvent{
			message: msg,
			pc:      pc,
		})
	case onebot.NoticeFriendRecall, onebot.NoticeGroupRecall:
		if removal := pc.recallEvent(evt); removal != nil {
			pc.main.Bridge.QueueRemoteEvent(pc.userLogin, removal)
		}
	}
}

func (pc *PylonClient) recallEvent(evt onebot.IEvent) *simplevent.MessageRemove {
	var peer, author, msgID string
	var ts int64
	var kind ids.PeerType
	switch r := evt.(type) {
	case *onebot.GroupRecall:
		kind, peer, author, msgID, ts = ids.PeerTypeGroup, r.GroupID, r.UserID, r.MessageID, r.Time
	case *onebot.FriendRecall:
		kind, peer, author, msgID, ts = ids.PeerTypeUser, r.UserID, r.UserID, r.MessageID, r.Time
		if author == string(pc.userLogin.ID) {
			peer = pc.selfRecallPeer(msgID)
		}
	default:
		return nil
	}
	if peer == "" || msgID == "" || author == "" {
		return nil
	}
	// Let mautrix use the original Matrix sender or the privileged bridge bot
	// when the QQ account relayed a real Matrix user's message.
	var sender bridgev2.EventSender
	if author != string(pc.userLogin.ID) {
		sender = pc.makeEventSender(author)
	}
	return &simplevent.MessageRemove{
		EventMeta: simplevent.EventMeta{
			Type:      bridgev2.RemoteEventMessageRemove,
			PortalKey: pc.makePortalKey(kind, peer),
			Sender:    sender,
			Timestamp: time.Unix(ts, 0),
		},
		TargetMessage: ids.MakeMessageID(peer, msgID),
	}
}

// NapCat omits the peer on outgoing DM recalls. Match the full stored
// message key for each DM, and never guess when the short ID is ambiguous.
func (pc *PylonClient) selfRecallPeer(msgID string) string {
	db := pc.main.Bridge.DB
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var peer string
	err := db.QueryRow(ctx, selfRecallSQL, db.BridgeID, pc.userLogin.ID, msgID).Scan(&peer)
	if err != nil {
		pc.userLogin.Log.Warn().Err(err).Msg("Failed to look up outgoing DM recall")
	}
	return peer
}

const selfRecallSQL = `SELECT CASE WHEN COUNT(DISTINCT m.room_id)=1 THEN MIN(m.room_id) ELSE '' END
    FROM portal p JOIN message m ON m.bridge_id=p.bridge_id AND m.room_receiver=p.receiver
      AND m.room_id=p.id AND m.id=p.id || ':' || $3
    WHERE p.bridge_id=$1 AND p.receiver=$2 AND p.room_type='dm' AND m.sender_id=$2`

type OnebotMessageEvent struct {
	message *onebot.Message

	pc         *PylonClient
	postHandle func()
}

var (
	_ bridgev2.RemoteEventThatMayCreatePortal = (*OnebotMessageEvent)(nil)
	_ bridgev2.RemoteChatResyncWithInfo       = (*OnebotMessageEvent)(nil)
	_ bridgev2.RemoteMessage                  = (*OnebotMessageEvent)(nil)
	_ bridgev2.RemoteEventWithTimestamp       = (*OnebotMessageEvent)(nil)
	_ bridgev2.RemotePostHandler              = (*OnebotMessageEvent)(nil)
)

func (evt *OnebotMessageEvent) ShouldCreatePortal() bool {
	return true
}

func (evt *OnebotMessageEvent) AddLogContext(c zerolog.Context) zerolog.Context {
	return c.Str("message_id", evt.message.MessageID).Str("sender_id", evt.message.Sender.UserID)
}

func (evt *OnebotMessageEvent) GetPortalKey() networkid.PortalKey {
	if evt.message.EventType() == onebot.MessagePrivate {
		return evt.pc.makePortalKey(ids.PeerTypeUser, ids.GetPeerID(evt.message))
	} else {
		return evt.pc.makePortalKey(ids.PeerTypeGroup, ids.GetPeerID(evt.message))
	}
}

func (evt *OnebotMessageEvent) GetSender() bridgev2.EventSender {
	return evt.pc.makeEventSender(evt.message.Sender.UserID)
}

func (evt *OnebotMessageEvent) GetID() networkid.MessageID {
	peerID := ids.GetPeerID(evt.message)
	return ids.MakeMessageID(peerID, evt.message.MessageID)
}

func (evt *OnebotMessageEvent) GetTimestamp() time.Time {
	return time.UnixMilli(evt.message.Time * 1000)
}

func (evt *OnebotMessageEvent) GetType() bridgev2.RemoteEventType {
	return bridgev2.RemoteEventMessage
}

func (evt *OnebotMessageEvent) GetChatInfo(ctx context.Context, portal *bridgev2.Portal) (*bridgev2.ChatInfo, error) {
	if evt.message.EventType() == onebot.MessagePrivate {
		return evt.pc.getDirectChatInfo(string(portal.ID))
	} else {
		if portal.MXID == "" {
			evt.postHandle = func() {
				evt.pc.updateMemberProfiles(ctx, portal)
			}
		}
		return evt.pc.getGroupChatInfo(ctx, portal)
	}
}

func (evt *OnebotMessageEvent) PostHandle(ctx context.Context, portal *bridgev2.Portal) {
	if ph := evt.postHandle; ph != nil {
		evt.postHandle = nil
		ph()
	}
}

func (evt *OnebotMessageEvent) ConvertMessage(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI) (*bridgev2.ConvertedMessage, error) {
	evt.pc.EnqueuePortalResync(portal)
	evt.pc.observeSender(ctx, portal, evt.message)

	return evt.pc.main.MsgConv.OnebotToMatrix(ctx, evt.pc.client, portal, intent, evt.message), nil
}
