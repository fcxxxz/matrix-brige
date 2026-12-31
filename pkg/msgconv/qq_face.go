package msgconv

import (
	"context"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/rs/zerolog"
	"golang.org/x/sync/singleflight"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/event"
)

// Only native face segments are rendered. A slash command or a quoted
// face name in ordinary message text must remain literal.
type inlineFace struct {
	start, end int
	url        string
}

func renderFaces(body string, faces []inlineFace) string {
	var out strings.Builder
	pos := 0
	for _, face := range faces {
		out.WriteString(event.TextToHTML(body[pos:face.start]))
		alt := html.EscapeString(body[face.start:face.end])
		fmt.Fprintf(&out, `<img data-mx-emoticon src="%s" alt="%s" title="%s" width="32" height="32">`, html.EscapeString(face.url), alt, alt)
		pos = face.end
	}
	out.WriteString(event.TextToHTML(body[pos:]))
	return out.String()
}

type faceStore struct {
	dir     string
	uploads singleflight.Group
}

func (mc *MessageConverter) faceURL(ctx context.Context, faceID string) string {
	n, err := strconv.ParseUint(faceID, 10, 16)
	if err != nil || strconv.FormatUint(n, 10) != faceID || mc.Bridge == nil {
		return ""
	}
	result, err, _ := mc.faces.uploads.Do(faceID, func() (any, error) {
		key := database.Key("qq.face.v1." + faceID)
		if cached := mc.Bridge.DB.KV.Get(ctx, key); strings.HasPrefix(cached, "mxc://") {
			return cached, nil
		}
		name := "s" + faceID + ".png"
		data, err := os.ReadFile(filepath.Join(mc.faces.dir, name))
		if err != nil {
			return "", err
		}
		// Built-in QQ assets are public and shared across rooms. Never upload
		// message text, attachments or room-specific data in this path.
		url, _, err := mc.Bridge.Bot.UploadMedia(ctx, "", data, name, "image/png")
		if err != nil {
			return "", err
		}
		if !strings.HasPrefix(string(url), "mxc://") {
			return "", fmt.Errorf("invalid face URI")
		}
		mc.Bridge.DB.KV.Set(ctx, key, string(url))
		return string(url), nil
	})
	if err != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Str("face_id", faceID).Msg("Using text fallback for QQ face")
		return ""
	}
	return result.(string)
}
