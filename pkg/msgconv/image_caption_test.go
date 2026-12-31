package msgconv

import (
	"context"
	"testing"

	"github.com/duo/matrix-pylon/pkg/onebot"
	"maunium.net/go/mautrix/event"
)

func TestImageCaption(t *testing.T) {
	mc := NewMessageConverter(nil)
	for _, tc := range []struct {
		name, body, filename, html, want string
	}{
		{"plain", "配图第一行\n第二行", "image.png", "", "配图第一行\n第二行"},
		{"formatted", "A & B", "image.png", "A &amp; B", "A & B"},
		{"filename only", "image.png", "", "", ""},
		{"same filename", "image.png", "image.png", "", ""},
		{"empty caption", "", "image.png", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := &event.MessageEventContent{
				MsgType: event.MsgImage, Body: tc.body, FileName: tc.filename,
			}
			if tc.html != "" {
				content.Format = event.FormatHTML
				content.FormattedBody = tc.html
			}
			segments := mc.constructMediaMessage(context.Background(), content, []byte("png"))
			if tc.want != "" {
				if len(segments) != 2 || segments[0].SegmentType() != onebot.Text {
					t.Fatalf("expected text and image, got %v", segments)
				}
				if got := segments[0].(*onebot.TextSegment).Data["text"]; got != tc.want {
					t.Fatalf("caption = %q, want %q", got, tc.want)
				}
				segments = segments[1:]
			}
			if len(segments) != 1 || segments[0].SegmentType() != onebot.Image {
				t.Fatalf("expected one image, got %v", segments)
			}
			img := segments[0].(*onebot.ImageSegment).Data
			if img["name"] != "image.png" || img["file"] != "base64://cG5n" {
				t.Fatalf("unexpected image data: %v", img)
			}
		})
	}
}
