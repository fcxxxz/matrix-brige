package msgconv

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/duo/matrix-pylon/pkg/onebot"
	"github.com/gabriel-vasile/mimetype"
	"maunium.net/go/mautrix/bridgev2"
)

// Only use QQ media URLs. Text, local paths and arbitrary links in a
// forwarded record must never turn into downloads.
func qqHistoryURL(u *url.URL) bool {
	if u == nil || u.User != nil || u.Port() != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "multimedia.nt.qq.com.cn" || strings.HasSuffix(h, ".qq.com") || strings.HasSuffix(h, ".qpic.cn") || strings.HasSuffix(h, ".gtimg.cn") || strings.HasSuffix(h, ".qlogo.cn")
}

var historyHTTP = &http.Client{
	Timeout: 15 * time.Second,
	CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 || !qqHistoryURL(r.URL) {
			return http.ErrUseLastResponse
		}
		return nil
	},
}

func (mc *MessageConverter) historyMedia(ctx context.Context, client *onebot.Client, kind string, data map[string]any, budget *int64) *bridgev2.ConvertedMessagePart {
	segment := onebot.Segment{Type: kind, Data: data}
	var seg onebot.ISegment = &onebot.ImageSegment{Segment: segment}
	prefix := "image/"
	if kind == "video" {
		seg = &onebot.VideoSegment{Segment: segment}
		prefix = "video/"
	}
	if kind == "mface" {
		seg = &onebot.MarketFaceSegment{Segment: segment}
	}
	var buf []byte
	var err error
	raw, _ := data["url"].(string)
	if raw != "" {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if e != nil || !qqHistoryURL(req.URL) {
			return nil
		}
		resp, e := historyHTTP.Do(req)
		if e != nil {
			return nil
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.ContentLength > *budget {
			return nil
		}
		buf, err = io.ReadAll(io.LimitReader(resp.Body, *budget+1))
	} else if client != nil {
		key, _ := data["file_id"].(string)
		if key == "" {
			key, _ = data["file"].(string)
		}
		if key == "" || len(key) > 512 || strings.ContainsAny(key, "/\\:\x00") {
			return nil
		}
		buf, err = client.ForwardMedia(key, kind == "video", *budget)
	}
	*budget -= int64(len(buf))
	if err != nil || len(buf) == 0 || *budget < 0 || !strings.HasPrefix(mimetype.Detect(buf).String(), prefix) {
		return nil
	}
	part, err := mc.uploadAttachment(ctx, seg, "forward", buf)
	if err != nil {
		return nil
	}
	return part
}
