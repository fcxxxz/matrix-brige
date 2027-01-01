package connector

import (
	"context"
	"fmt"
	"github.com/duo/matrix-pylon/pkg/msgconv"
	"time"

	"github.com/duo/matrix-pylon/pkg/ids"
	"github.com/duo/matrix-pylon/pkg/onebot"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

func (pc *PylonClient) HandleMatrixMessage(ctx context.Context, msg *bridgev2.MatrixMessage) (*bridgev2.MatrixMessageResponse, error) {
	if !pc.IsLoggedIn() {
		return nil, bridgev2.ErrNotLoggedIn
	}

	segments, err := pc.main.MsgConv.ToOnebot(ctx, pc.client, msg.Event, msg.Content, msg.Portal)
	if err != nil {
		return nil, fmt.Errorf("failed to convert message: %w", err)
	}

	if item, ok := selectedForward(msg, segments); ok {
		return pc.enqueueSelection(msg, item), nil
	}
	pc.flushSelection(msg.Portal.PortalKey)
	if msg.ReplyTo != nil {
		if _, msgID, err := ids.ParseMessageID(msg.ReplyTo.ID); err != nil {
			return nil, err
		} else {
			segments = append([]onebot.ISegment{onebot.NewReply(msgID)}, segments...)
		}
	}

	peerType, peerID := ids.ParsePortalID(msg.Portal.ID)

	history := msg.ReplyTo == nil && msgconv.IsForwardedHistory(msg.Event, msg.Content)
	var resp *onebot.SendMessageResponse

	switch {
	case history && (peerType == ids.PeerTypeUser || peerType == ids.PeerTypeGroup):
		resp, err = pc.client.SendMatrixHistory(peerID, peerType == ids.PeerTypeGroup, segments)
	case peerType == ids.PeerTypeUser:
		resp, err = pc.client.SendPrivateMessage(peerID, segments)
	case peerType == ids.PeerTypeGroup:
		resp, err = pc.client.SendGroupMessage(peerID, segments)
	default:
		return nil, fmt.Errorf("unsupported chat type %s", peerType)
	}

	if err != nil {
		return nil, bridgev2.WrapErrorInStatus(err).WithSendNotice(true)
	} else {
		_, peerID := ids.ParsePortalID(msg.Portal.ID)
		return &bridgev2.MatrixMessageResponse{
			DB: &database.Message{
				ID:        ids.MakeMessageID(peerID, resp.MessageID),
				SenderID:  networkid.UserID(pc.userLogin.ID),
				Timestamp: time.Now(),
			},
			StreamOrder: time.Now().Unix(),
		}, nil
	}
}

func (pc *PylonClient) HandleMatrixMessageRemove(ctx context.Context, msg *bridgev2.MatrixMessageRemove) error {

	_, messageID, err := ids.ParseMessageID(msg.TargetMessage.ID)
	if err != nil {
		return err
	}

	if msg.TargetMessage.Room != msg.Portal.PortalKey {
		return fmt.Errorf("redaction target belongs to another chat")
	}
	if err := pc.client.DeleteMessage(messageID); err != nil {
		return bridgev2.WrapErrorInStatus(fmt.Errorf("QQ 撤回失败：%w", err)).WithSendNotice(true)
	}
	// The original Matrix event has already been redacted. Discard this
	// mapping so the matching QQ notice won't trigger another redaction.
	if err := pc.main.Bridge.DB.Message.Delete(ctx, msg.TargetMessage.RowID); err != nil {
		pc.userLogin.Log.Warn().Err(err).Msg("Failed to remove redacted message mapping")
	}
	return nil
}
