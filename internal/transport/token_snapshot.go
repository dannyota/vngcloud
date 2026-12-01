package transport

func (c *Client) currentToken() Token {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.token == nil {
		return Token{}
	}
	return *c.token
}
