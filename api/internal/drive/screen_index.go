package drive

import (
	"context"
	"fmt"
)

// SaveScreenIndex stores the screen-index manifest/bundle for a Google Drive video directly inside the user's Google Drive
// appDataFolder alongside the note (spec 008, FR-020, clarification Q2: zero App 10 GB quota used).
func (c *Client) SaveScreenIndex(ctx context.Context, userID, refreshToken, itemID string, payload []byte) (string, error) {
	name := fmt.Sprintf("screen-index-%s.json", itemID)
	return c.UploadBytes(ctx, userID, refreshToken, "", name, "application/json", payload)
}
