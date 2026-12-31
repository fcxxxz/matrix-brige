package msgconv

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/duo/matrix-pylon/pkg/onebot"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

type historyTransport func(*http.Request) (*http.Response, error)

func (f historyTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type historyIntent struct{ bridgev2.MatrixAPI }

func (historyIntent) UploadMedia(_ context.Context, _ id.RoomID, data []byte, name, mime string) (id.ContentURIString, *event.EncryptedFileInfo, error) {
	return id.ContentURIString("mxc://example.org/" + name), nil, nil
}

func TestForwardMedia(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	path := filepath.Join(t.TempDir(), "movie.mp4")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=320x480:rate=10", "-t", "0.5", "-c:v", "mpeg4", path).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	movie, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var photo bytes.Buffer
	if err := png.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 12, 8))); err != nil {
		t.Fatal(err)
	}
	old := historyHTTP.Transport
	defer func() { historyHTTP.Transport = old }()
	calls := 0
	historyHTTP.Transport = historyTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		data := movie
		switch r.URL.Path {
		case "/photo":
			data = photo.Bytes()
		case "/movie":
		case "/expired":
			data = []byte("expired")
		default:
			t.Fatalf("unexpected download %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data)), ContentLength: int64(len(data))}, nil
	})
	media := func(kind, address string) any {
		return map[string]any{"type": kind, "data": map[string]any{"url": address}}
	}
	nodes := []any{
		map[string]any{"name": "甲", "message": []any{media("image", "https://example.org/blocked"), media("image", "https://example.qpic.cn/photo"), media("video", "https://example.qq.com/expired")}},
		map[string]any{"type": "node", "data": map[string]any{"name": "乙", "content": []any{media("video", "https://example.qq.com/movie"), media("at", ""), media("forward", "")}}},
	}
	msg := &onebot.Message{Message: []onebot.ISegment{&onebot.ForwardSegment{Segment: onebot.Segment{Type: "forward", Data: map[string]any{"content": nodes}}}}}
	portal := &bridgev2.Portal{Portal: &database.Portal{MXID: "!test:example.org"}}
	result := NewMessageConverter(nil).OnebotToMatrix(context.Background(), nil, portal, historyIntent{}, msg)
	parts := result.Parts
	if calls != 3 || len(parts) != 3 || !strings.Contains(parts[0].Content.Body, "甲：[图片][图片 1][视频]\n乙：[视频 2][提及][嵌套聊天记录]") {
		t.Fatalf("calls %d parts %d text %s", calls, len(parts), parts[0].Content.Body)
	}
	if parts[1].ID == parts[2].ID || parts[1].Content.MsgType != event.MsgImage || parts[1].Content.Body != "甲：[图片 1]" || parts[1].Content.URL != "mxc://example.org/forward.png" {
		t.Fatalf("bad photo %+v", parts[1].Content)
	}
	video := parts[2].Content
	if video.MsgType != event.MsgVideo || video.Body != "乙：[视频 2]" || video.URL != "mxc://example.org/forward.mp4" || video.Info.ThumbnailURL != "mxc://example.org/preview.jpg" || video.Info.ThumbnailInfo.Height != 480 || video.Info.Size != len(movie) || video.Mentions.Room {
		t.Fatalf("bad video %+v %+v", video, video.Info)
	}
}
