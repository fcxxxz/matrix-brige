package util

import (
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/gabriel-vasile/mimetype"
)

const (
	defaultAvatar = "bad9cbb852b22fe58e62f3f23c7d63d2"
)

var (
	avatarSizes     = []int{0, 640, 140, 100, 41, 40}
	tlsCipherSuites = []uint16{
		// AEADs w/ ECDHE
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384, tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305, tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305,

		// CBC w/ ECDHE
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA, tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA,
		tls.TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA, tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,

		// AEADs w/o ECDHE
		tls.TLS_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_RSA_WITH_AES_256_GCM_SHA384,

		// CBC w/o ECDHE
		tls.TLS_RSA_WITH_AES_128_CBC_SHA,
		tls.TLS_RSA_WITH_AES_256_CBC_SHA,

		// 3DES
		tls.TLS_ECDHE_RSA_WITH_3DES_EDE_CBC_SHA,
		tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA,
	}

	httpClient = &http.Client{
		Transport: &http.Transport{
			ForceAttemptHTTP2:   true,
			MaxConnsPerHost:     0,
			MaxIdleConns:        0,
			MaxIdleConnsPerHost: 256,
			TLSClientConfig: &tls.Config{
				CipherSuites:       tlsCipherSuites,
				MinVersion:         tls.VersionTLS10,
				InsecureSkipVerify: true,
			},
		},
	}

	UserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/87.0.4280.88 Safari/537.36 Edg/87.0.664.66"
)

func Download(path string) (string, []byte, error) {
	var fileName string
	data, err := GetBytes(path)
	if err != nil {
		return fileName, nil, err
	}

	if u, err := url.Parse(path); err == nil {
		if p, err := url.QueryUnescape(u.EscapedPath()); err == nil {
			fileName = filepath.Base(p)
		}
	}

	mimeExt := mimetype.Detect(data).Extension()
	if filepath.Ext(fileName) != mimeExt {
		fileName = fileName + mimeExt
	}

	return fileName, data, nil
}

func GetBytes(url string) ([]byte, error) {
	reader, err := HTTPGetReadCloser(url)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = reader.Close()
	}()

	return io.ReadAll(reader)
}

type gzipCloser struct {
	f io.Closer
	r *gzip.Reader
}

func NewGzipReadCloser(reader io.ReadCloser) (io.ReadCloser, error) {
	gzipReader, err := gzip.NewReader(reader)
	if err != nil {
		return nil, err
	}

	return &gzipCloser{
		f: reader,
		r: gzipReader,
	}, nil
}

func (g *gzipCloser) Read(p []byte) (n int, err error) {
	return g.r.Read(p)
}

func (g *gzipCloser) Close() error {
	_ = g.f.Close()

	return g.r.Close()
}

func HTTPGetReadCloser(url string) (io.ReadCloser, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header["User-Agent"] = []string{UserAgent}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if strings.Contains(resp.Header.Get("Content-Encoding"), "gzip") {
		return NewGzipReadCloser(resp.Body)
	}

	return resp.Body, err
}

func FetchQQAvatar(ctx context.Context, uin string) ([]byte, error) {
	var fallback []byte
	for _, size := range avatarSizes {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://q.qlogo.cn/headimg_dl?dst_uin=%s&spec=%d", url.QueryEscape(uin), size), nil)
		if err != nil {
			return nil, err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK || len(data) >= 8<<20 || !strings.HasPrefix(http.DetectContentType(data), "image/") {
			continue
		}
		if fmt.Sprintf("%x", md5.Sum(data)) != defaultAvatar {
			return data, nil
		}
		fallback = data
	}
	if fallback != nil {
		return fallback, nil
	}
	return nil, fmt.Errorf("no valid QQ avatar image")
}

func GetGroupAvatarURL(groupId string) string {
	return fmt.Sprintf("https://p.qlogo.cn/gh/%s/%s/0", groupId, groupId)
}
