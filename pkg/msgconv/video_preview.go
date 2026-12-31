package msgconv

import (
	"bytes"
	"context"
	"encoding/json"
	"image/jpeg"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// MP4 metadata can be at the end of the file, so use seekable input.
func videoPreview(ctx context.Context, data []byte, info *event.FileInfo) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	f, err := os.CreateTemp("", "pylon-video-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}

	// Only read local video containers, never playlists or external URLs.
	const formats = "mov,matroska,webm,avi,flv,mpegts"
	probe, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "file",
		"-format_whitelist", formats, "-select_streams", "V:0", "-show_entries",
		"stream=width,height:stream_side_data=rotation:format=duration", "-of", "json", f.Name()).Output()
	if err == nil {
		var meta struct {
			Streams []struct {
				Width, Height int
				SideData      []struct{ Rotation int } `json:"side_data_list"`
			}
			Format struct{ Duration string }
		}
		if json.Unmarshal(probe, &meta) == nil && len(meta.Streams) > 0 {
			v := meta.Streams[0]
			info.Width, info.Height = v.Width, v.Height
			for _, side := range v.SideData {
				if side.Rotation%180 != 0 {
					info.Width, info.Height = v.Height, v.Width
				}
			}
			if secs, e := strconv.ParseFloat(meta.Format.Duration, 64); e == nil && secs > 0 {
				info.Duration = int(secs*1000 + 0.5)
			}
		}
	}
	// Scale before selecting a representative frame to bound filter memory.
	return exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-threads", "2",
		"-protocol_whitelist", "file", "-format_whitelist", formats, "-i", f.Name(),
		"-map", "0:V:0", "-vf", "scale='min(640,iw)':'min(640,ih)':force_original_aspect_ratio=decrease,thumbnail=15",
		"-frames:v", "1", "-threads", "1", "-c:v", "mjpeg", "-q:v", "3", "-f", "image2pipe", "pipe:1").Output()
}

func attachVideoPreview(ctx context.Context, intent bridgev2.MatrixAPI, room id.RoomID, info *event.FileInfo, preview []byte) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(preview))
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	url, file, err := intent.UploadMedia(ctx, room, preview, "preview.jpg", "image/jpeg")
	if err != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Video preview upload failed")
		return
	}
	info.ThumbnailURL, info.ThumbnailFile = url, file
	info.ThumbnailInfo = &event.FileInfo{MimeType: "image/jpeg", Width: cfg.Width, Height: cfg.Height, Size: len(preview)}
}
