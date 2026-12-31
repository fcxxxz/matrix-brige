package onebot

import (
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
