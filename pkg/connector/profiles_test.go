package connector

import (
	"github.com/duo/matrix-pylon/pkg/onebot"
	"github.com/mitchellh/mapstructure"
	"testing"
	"time"
)

func TestQQRoomNames(t *testing.T) {
	for _, tc := range []struct{ card, nick, title, cached, want string }{
		{"群名片", "昵称", "头衔", "", "【头衔】群名片"},
		{"　", "测试昵称 喵~\u2067~喵\u2067\u202d", "剑仙", "", "【剑仙】测试昵称 喵~~喵"},
		{"\u200b\u200d\ufeff", "小白", "", "", "小白"},
		{"\u3164", "\u2800", "长老", "曾用名", "【长老】曾用名"},
		{"", "　", "长老", "", "【长老】QQ 123"},
		{"　", "", "", "", "QQ 123"},
		{"👨‍👩‍👧", "别名", "　", "", "👨‍👩‍👧"},
		{"另一群", "小白", "另一头衔", "", "【另一头衔】另一群"},
	} {
		var m onebot.MemberInfo
		if err := mapstructure.WeakDecode(map[string]any{"user_id": 123, "card": tc.card, "nickname": tc.nick, "title": tc.title}, &m); err != nil {
			t.Fatal(err)
		}
		if got := groupName(&m, tc.cached); got != tc.want {
			t.Errorf("got %q want %q", got, tc.want)
		}
	}
}
func TestQQAvatarKey(t *testing.T) {
	now := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)
	first := qqAvatar("123", now).ID
	if first != qqAvatar("123", now.Add(time.Hour)).ID || first == qqAvatar("234", now).ID || first == qqAvatar("123", now.Add(24*time.Hour)).ID {
		t.Fatal("wrong avatar key")
	}
}
