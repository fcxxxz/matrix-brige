package msgconv

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/duo/matrix-pylon/pkg/onebot"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

func testGIF(t *testing.T, w, h int) []byte {
	t.Helper()
	frame := image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{color.Black, color.White})
	var out bytes.Buffer
	if err := gif.EncodeAll(&out, &gif.GIF{Image: []*image.Paletted{frame, frame}, Delay: []int{5, 5}}); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestStickerDimensions(t *testing.T) {
	for _, tc := range []struct {
		key        string
		value      any
		w, h, x, y int
	}{
		{"sub_type", float64(1), 512, 512, 160, 160},
		{"sub_type", "1", 480, 480, 160, 160},
		{"emoji_id", "abc", 600, 300, 160, 80},
		{"summary", "[动画表情]", 300, 600, 80, 160},
		{"sub_type", 1, 48, 48, 48, 48},
		{"sub_type", 0, 512, 512, 0, 0},
		{"summary", "[图片]", 480, 480, 0, 0},
	} {
		seg := onebot.NewImage("file", "test")
		seg.Data[tc.key] = tc.value
		x, y := stickerDimensions(seg, "normal.gif", testGIF(t, tc.w, tc.h))
		if x != tc.x || y != tc.y {
			t.Errorf("%+v: got %d x %d", tc, x, y)
		}
	}
	if w, h := stickerDimensions(&onebot.MarketFaceSegment{}, "test.gif", testGIF(t, 480, 240)); w != 160 || h != 80 {
		t.Fatal(w, h)
	}
	if w, h := stickerDimensions(&onebot.MarketFaceSegment{}, "test.gif", []byte("bad")); w != 0 || h != 0 {
		t.Fatal(w, h)
	}
}

type stickerUpload struct {
	bridgev2.MatrixAPI
	data []byte
}

func (u *stickerUpload) UploadMedia(_ context.Context, _ id.RoomID, b []byte, _, _ string) (id.ContentURIString, *event.EncryptedFileInfo, error) {
	u.data = bytes.Clone(b)
	return "mxc://example.org/sticker", nil, nil
}
func TestStickerToMatrix(t *testing.T) {
	data := testGIF(t, 512, 512)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(data) }))
	defer server.Close()
	seg := onebot.NewImage("test.gif", "test.gif")
	seg.Data["emoji_id"] = "test"
	seg.Data["url"] = server.URL + "/test.gif"
	mc := NewMessageConverter(nil)
	u := &stickerUpload{}
	portal := &bridgev2.Portal{Portal: &database.Portal{MXID: "!test:example.org"}}
	convert := func(segments ...onebot.ISegment) *event.MessageEventContent {
		return mc.OnebotToMatrix(context.Background(), &onebot.Client{}, portal, u, &onebot.Message{Message: segments}).Parts[0].Content
	}
	c := convert(seg)
	encoded, err := json.Marshal(c)
	if err != nil || c.MsgType != event.MsgImage || !bytes.Contains(encoded, []byte(`"w":160`)) || !bytes.Contains(encoded, []byte(`"h":160`)) || !bytes.Equal(data, u.data) {
		t.Fatal(string(encoded), err)
	}
	mixed := convert(seg, onebot.NewText("hello"))
	if !strings.Contains(mixed.FormattedBody, `width="160" height="160"`) || !strings.Contains(mixed.FormattedBody, "hello") {
		t.Fatal(mixed.FormattedBody)
	}
}

func TestStickerFalsePositives(t *testing.T) {
	name := strings.Repeat("ab", 16) + ".jpg"
	seg := onebot.NewImage(name, name)
	if w, h := stickerDimensions(seg, name, testGIF(t, 480, 480)); w != 0 || h != 0 {
		t.Fatal("filename-only guess", w, h)
	}
	for _, sub := range []int{1, 13} {
		seg.Data["sub_type"] = sub
		seg.Data["summary"] = "[动画表情]"
		for _, size := range []int{200, 300} {
			im := image.NewRGBA(image.Rect(0, 0, size, size))
			var jpg, pngData bytes.Buffer
			if err := jpeg.Encode(&jpg, im, nil); err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(&pngData, im); err != nil {
				t.Fatal(err)
			}
			for _, b := range [][]byte{jpg.Bytes(), pngData.Bytes()} {
				if w, h := stickerDimensions(seg, name, b); w != 0 || h != 0 {
					t.Fatal("static image resized", sub, w, h)
				}
			}
		}
		if w, h := stickerDimensions(seg, name, testGIF(t, 480, 480)); w != 160 || h != 160 {
			t.Fatal(w, h)
		}
	}
}

func TestNativePhotoCaption(t *testing.T) {
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 410, 598)), nil); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(jpg.Bytes()) }))
	defer server.Close()
	seg := onebot.NewImage("photo.jpg", "photo.jpg")
	seg.Data["emoji_id"] = ""
	seg.Data["url"] = server.URL + "/photo.jpg"
	mc := NewMessageConverter(nil)
	u := &stickerUpload{}
	portal := &bridgev2.Portal{Portal: &database.Portal{MXID: "!test:example.org"}}
	msg := &onebot.Message{Message: []onebot.ISegment{onebot.NewReply("42"), onebot.NewText("[Image] caption"), seg}}
	got := mc.OnebotToMatrix(context.Background(), &onebot.Client{}, portal, u, msg)
	c := got.Parts[0].Content
	if got.ReplyTo == nil || c.MsgType != event.MsgImage || c.Body != "[Image] caption" || c.FileName != "photo.jpg" || c.Info.Width != 0 || !bytes.Equal(jpg.Bytes(), u.data) {
		t.Fatalf("unexpected photo: %+v", c)
	}
}
