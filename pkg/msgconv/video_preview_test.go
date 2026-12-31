package msgconv

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

type previewIntent struct {
	bridgev2.MatrixAPI
	fail bool
}

func (m previewIntent) UploadMedia(ctx context.Context, room id.RoomID, data []byte, name, mime string) (id.ContentURIString, *event.EncryptedFileInfo, error) {
	if m.fail || room != "!test:example.org" || mime != "image/jpeg" || name != "preview.jpg" {
		return "", nil, errors.New("upload failed")
	}
	return "mxc://example.org/preview", nil, nil
}

func TestVideoPreview(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	ctx := context.Background()
	for _, tc := range []struct {
		size         string
		w, h, tw, th int
	}{{"960x540", 960, 540, 640, 360}, {"360x640", 360, 640, 360, 640}} {
		t.Run(tc.size, func(t *testing.T) {
			video := filepath.Join(t.TempDir(), "sample.mp4")
			output, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s="+tc.size+":rate=10", "-t", "0.5", "-c:v", "mpeg4", video).CombinedOutput()
			if err != nil {
				t.Fatalf("%s: %v", output, err)
			}
			data, err := os.ReadFile(video)
			if err != nil {
				t.Fatal(err)
			}
			info := &event.FileInfo{}
			preview, err := videoPreview(ctx, data, info)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = jpeg.Decode(bytes.NewReader(preview)); err != nil {
				t.Fatal(err)
			}
			if info.Width != tc.w || info.Height != tc.h || info.Duration != 500 {
				t.Fatalf("video %+v", info)
			}
			attachVideoPreview(ctx, previewIntent{fail: true}, "!test:example.org", info, preview)
			if info.ThumbnailInfo != nil || info.ThumbnailURL != "" {
				t.Fatal("partial thumbnail on failure")
			}
			attachVideoPreview(ctx, previewIntent{}, "!test:example.org", info, preview)
			thumb := info.ThumbnailInfo
			if thumb == nil || thumb.Width != tc.tw || thumb.Height != tc.th || thumb.Size != len(preview) || thumb.MimeType != "image/jpeg" || info.ThumbnailURL != "mxc://example.org/preview" {
				t.Fatalf("thumbnail %+v", thumb)
			}
		})
	}
	if data, err := videoPreview(ctx, []byte("invalid"), &event.FileInfo{}); err == nil || len(data) != 0 {
		t.Fatal("accepted invalid video")
	}
}
