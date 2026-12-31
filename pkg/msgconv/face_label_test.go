package msgconv

import (
	"github.com/duo/matrix-pylon/pkg/onebot"
	"testing"
)

func TestFaceLabelFallback(t *testing.T) {
	for _, tc := range []struct {
		id   string
		raw  any
		want string
	}{
		{"544", nil, "🍀[好运加持]"},
		{"9898", map[string]any{"faceText": "/新表情"}, "[新表情]"},
		{"9898", map[string]any{"faceText": " "}, "[表情9898]"},
		{"9898", false, "[表情9898]"},
		{"277", map[string]any{"faceText": "/其它"}, "🐶[汪汪]"},
	} {
		got := convertOnebotFace(&onebot.Client{}, tc.id, map[string]any{"raw": tc.raw})
		if got != tc.want {
			t.Fatalf("%s: got %q", tc.id, got)
		}
	}
}
