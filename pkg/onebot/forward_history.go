package onebot

import (
	"encoding/base64"
	"fmt"
	"strings"
)

// ForwardHistory retrieves the one record referenced by an incoming forward.
// Some OneBot implementations use id, others use message_id.
func (c *Client) ForwardHistory(id string) ([]any, error) {
	if strings.TrimSpace(id) == "" || len(id) > 1024 {
		return nil, fmt.Errorf("invalid forward ID")
	}
	req := NewGetForwardMsgRequest(id)
	req.Params["id"] = id
	data, err := c.request(req)
	if err != nil {
		return nil, err
	}
	if object, ok := data.(map[string]any); ok {
		data = object["messages"]
	}
	nodes, ok := data.([]any)
	if !ok || len(nodes) == 0 {
		return nil, fmt.Errorf("empty forward")
	}
	return nodes, nil
}

// ForwardMedia asks the connected adapter for an attachment without a CDN URL.
func (c *Client) ForwardMedia(key string, video bool, limit int64) ([]byte, error) {
	req := NewGetImageRequest(key)
	if video {
		req = NewGetFileRequest(key)
	}
	data, err := c.request(req)
	if err != nil {
		return nil, err
	}
	item, _ := data.(map[string]any)
	encoded, _ := item["base64"].(string)
	if encoded == "" || int64(len(encoded)) > ((limit+2)/3)*4 {
		return nil, fmt.Errorf("missing or oversized forwarded media")
	}
	return base64.StdEncoding.DecodeString(encoded)
}
