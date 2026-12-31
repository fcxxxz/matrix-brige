package connector

import (
	"cmp"
	"context"
	"strings"
	"time"
	"unicode"

	"github.com/duo/matrix-pylon/pkg/ids"
	"github.com/duo/matrix-pylon/pkg/onebot"
	"github.com/duo/matrix-pylon/pkg/util"
	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
)

func visibleName(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\u2800' || r == '\u3164' || r == '\uffa0' || unicode.IsSpace(r):
			return ' '
		case r == '\u200d':
			return r
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)
	if strings.IndexFunc(s, func(r rune) bool { return unicode.IsGraphic(r) && !unicode.IsSpace(r) && !unicode.IsMark(r) }) < 0 {
		return ""
	}
	return strings.Join(strings.Fields(s), " ")
}

func groupName(m *onebot.MemberInfo, cached string) string {
	name := cmp.Or(visibleName(m.Card), visibleName(m.Nickname), visibleName(cached))
	if name == "" || name == m.UserID {
		name = "QQ " + m.UserID
	}
	if title := visibleName(m.Title); title != "" {
		return "【" + title + "】" + name
	}
	return name
}

// Only the QQ ghost may change its own per-room member event. Never rewrite
// the real Matrix user's profile, even when double puppeting is enabled.
func (pc *PylonClient) applyMember(ctx context.Context, portal *bridgev2.Portal, m *onebot.MemberInfo, force bool) bool {
	pc.memberMu.Lock()
	defer pc.memberMu.Unlock()
	ghost, err := pc.main.Bridge.GetExistingGhostByID(ctx, ids.MakeUserID(m.UserID))
	if err != nil || ghost == nil {
		return false
	}
	mxid := ghost.Intent.GetMXID()
	old, err := pc.main.Bridge.Matrix.GetMemberInfo(ctx, portal.MXID, mxid)
	if err != nil || old == nil || old.Membership != event.MembershipJoin {
		return false
	}
	updated := *old
	updated.Displayname = groupName(m, ghost.Name)
	if ghost.AvatarMXC != "" {
		updated.AvatarURL = ghost.AvatarMXC
	}
	if !force && updated.Displayname == old.Displayname && updated.AvatarURL == old.AvatarURL {
		return false
	}
	_, err = ghost.Intent.SendState(ctx, portal.MXID, event.StateMember, mxid.String(), &event.Content{Parsed: &updated}, time.Time{})
	if err != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to sync QQ room profile")
		return false
	}
	return true
}

func (pc *PylonClient) updateMemberProfiles(ctx context.Context, portal *bridgev2.Portal) bool {
	kind, group := ids.ParsePortalID(portal.ID)
	if kind != ids.PeerTypeGroup || portal.MXID == "" {
		return false
	}
	members, err := pc.client.GetGroupMemberList(group)
	if err != nil {
		pc.userLogin.Log.Warn().Err(err).Msg("Failed to fetch QQ room profiles")
		return false
	}
	current := make(map[string]*onebot.MemberInfo, len(members))
	titled := 0
	for _, m := range members {
		if m == nil || m.UserID == "" || m.GroupID != "" && m.GroupID != group {
			continue
		}
		current[m.UserID] = m
		if visibleName(m.Title) != "" {
			titled++
		}
	}
	pc.profileMu.Lock()
	if pc.profiles != nil {
		pc.profiles[group] = current
	}
	pc.profileMu.Unlock()
	changed := 0
	for _, m := range current {
		if ctx.Err() != nil {
			return false
		}
		if pc.applyMember(ctx, portal, m, false) {
			changed++
		}
	}
	pc.userLogin.Log.Info().Int("members", len(current)).Int("titled", titled).Int("updated", changed).Msg("Synced QQ room profiles")
	return false
}

func (pc *PylonClient) observeSender(ctx context.Context, portal *bridgev2.Portal, msg *onebot.Message) {
	uid := msg.Sender.UserID
	if uid == "" || pc.client.GetAgentType() == onebot.AgentWeChat {
		return
	}
	pc.profileMu.Lock()
	entry := pc.profiles[msg.GroupID][uid]
	select {
	case pc.avatarChecks <- uid:
	default:
	}
	pc.profileMu.Unlock()
	if msg.EventType() != onebot.MessageGroup {
		return
	}
	m := onebot.MemberInfo{UserID: uid, Nickname: msg.Sender.Nickname, Card: msg.Sender.Card, Title: msg.Sender.Title}
	if entry != nil {
		if m.Card == "" {
			m.Card = entry.Card
		}
		m.Title = cmp.Or(m.Title, entry.Title)
		m.Nickname = cmp.Or(visibleName(m.Nickname), entry.Nickname)
	} else if m.Title == "" {
		// A message may arrive before the first roster or from a new member.
		// Avoid clearing a previously synced title with an incomplete event.
		return
	}
	pc.applyMember(ctx, portal, &m, false)
}

// Existing accounts with an invisible global display name also need a
// useful fallback for private chats. Never use a group card globally.
func (pc *PylonClient) repairBlankNames(ctx context.Context) {
	db := pc.main.Bridge.DB
	rows, err := db.Query(ctx, `SELECT id,name FROM ghost WHERE bridge_id=$1 AND id<>'' AND name_set`, db.BridgeID)
	if err != nil {
		pc.userLogin.Log.Warn().Err(err).Msg("Failed to read QQ profile names")
		return
	}
	var missing []string
	for rows.Next() {
		var uid, name string
		if rows.Scan(&uid, &name) == nil && visibleName(name) == "" {
			missing = append(missing, uid)
		}
	}
	rows.Close()
	for _, uid := range missing {
		if ctx.Err() != nil {
			return
		}
		g, err := pc.main.Bridge.GetExistingGhostByID(ctx, ids.MakeUserID(uid))
		if err != nil || g == nil {
			continue
		}
		name := "QQ " + uid
		if contact, err := pc.client.GetUserInfo(uid); err == nil && contact != nil && contact.ID == uid {
			name = cmp.Or(visibleName(contact.Nickname), name)
		}
		pc.memberMu.Lock()
		if visibleName(g.Name) == "" {
			g.UpdateInfo(ctx, &bridgev2.UserInfo{Name: &name})
		}
		pc.memberMu.Unlock()
	}
}

func (pc *PylonClient) profileLoop(ctx context.Context) {
	for !pc.IsLoggedIn() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
	if pc.client.GetAgentType() == onebot.AgentWeChat {
		return
	}
	for {
		if pc.IsLoggedIn() {
			pc.repairBlankNames(ctx)
			portals, err := pc.main.Bridge.GetAllPortalsWithMXID(ctx)
			if err != nil {
				pc.userLogin.Log.Warn().Err(err).Msg("Failed to list QQ rooms")
			}
			for _, portal := range portals {
				if ctx.Err() != nil {
					return
				}
				if portal.Receiver != "" && portal.Receiver != pc.userLogin.ID {
					continue
				}
				pc.updateMemberProfiles(ctx, portal)
			}
			pc.userLogin.Log.Info().Msg("Finished QQ room profile sync")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Minute):
		}
	}
}

// QQ serves different images at the same URL. A daily key lets mautrix
// compare image content before deciding whether to upload a new MXC.
func qqAvatar(uid string, now time.Time) *bridgev2.Avatar {
	return &bridgev2.Avatar{
		ID: networkid.AvatarID("qq:" + uid + ":" + now.UTC().Format("2006-01-02")),
		Get: func(ctx context.Context) ([]byte, error) {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			return util.FetchQQAvatar(ctx, uid)
		},
	}
}

// An account-wide avatar change can reset room-specific display names
// in Synapse. Reapply the group's own profile after the avatar is published.
func (pc *PylonClient) restoreGroupNames(ctx context.Context, uid string) {
	// Force the write even when the local state cache still shows the old
	// per-room name. The global update may already have reset it on Matrix.
	pc.profileMu.Lock()
	targets := make(map[string]*onebot.MemberInfo)
	for group, roster := range pc.profiles {
		if m := roster[uid]; m != nil {
			targets[group] = m
		}
	}
	pc.profileMu.Unlock()
	for group, m := range targets {
		portal, err := pc.main.Bridge.GetExistingPortalByKey(ctx, pc.makePortalKey(ids.PeerTypeGroup, group))
		if err == nil && portal != nil && portal.MXID != "" {
			pc.applyMember(ctx, portal, m, true)
		}
	}
}

func (pc *PylonClient) avatarLoop(ctx context.Context, checks <-chan string) {
	for !pc.IsLoggedIn() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
	if pc.client.GetAgentType() == onebot.AgentWeChat {
		return
	}
	checked := make(map[string]time.Time)
	db := pc.main.Bridge.DB
	nextSweep := time.NewTimer(0)
	defer nextSweep.Stop()
	var queue []string
	for {
		if len(queue) == 0 {
			select {
			case <-ctx.Done():
				return
			case uid := <-checks:
				queue = append(queue, uid)
			case <-nextSweep.C:
				nextSweep.Reset(24 * time.Hour)
				// Include only existing QQ profiles, most recent senders first.
				rows, err := db.Query(ctx, `SELECT g.id FROM ghost g LEFT JOIN
                  (SELECT sender_id, MAX(timestamp) AS last_active FROM message
                   WHERE bridge_id=$1 AND (room_receiver=$2 OR room_receiver='') AND timestamp>$3 GROUP BY sender_id) r
                  ON g.id=r.sender_id WHERE g.bridge_id=$1 AND g.id<>'' AND g.avatar_set
                  ORDER BY COALESCE(r.last_active,0) DESC`, db.BridgeID, pc.userLogin.ID, time.Now().Add(-24*time.Hour).UnixNano())
				if err != nil {
					pc.userLogin.Log.Warn().Err(err).Msg("Failed to list QQ avatars")
					continue
				}
				for rows.Next() {
					var uid string
					if rows.Scan(&uid) == nil {
						queue = append(queue, uid)
					}
				}
				rows.Close()
				continue
			}
		}
		var uid string
		select {
		case <-ctx.Done():
			return
		case uid = <-checks:
		default:
			uid, queue = queue[0], queue[1:]
		}
		if uid == "" || time.Now().Before(checked[uid]) {
			continue
		}
		checked[uid] = time.Now().Add(15 * time.Minute)
		ghost, err := pc.main.Bridge.GetExistingGhostByID(ctx, ids.MakeUserID(uid))
		if err != nil || ghost == nil {
			continue
		}
		avatar := qqAvatar(uid, time.Now())
		if ghost.AvatarSet && ghost.AvatarID == avatar.ID {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
		data, err := avatar.Get(ctx)
		if err != nil {
			pc.userLogin.Log.Warn().Err(err).Msg("Failed to fetch QQ avatar")
			continue
		}
		avatar.Get = func(context.Context) ([]byte, error) { return data, nil }
		pc.memberMu.Lock()
		old := ghost.AvatarMXC
		ghost.UpdateInfo(ctx, &bridgev2.UserInfo{Avatar: avatar})
		changed := old != ghost.AvatarMXC
		if ghost.AvatarSet {
			checked[uid] = time.Now().Add(12 * time.Hour)
		}
		pc.memberMu.Unlock()
		if changed {
			// Synapse queues the global profile membership events separately.
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
			pc.restoreGroupNames(ctx, uid)
		}
	}
}
