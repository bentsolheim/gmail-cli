package gmail

import (
	"context"

	"github.com/bentsolheim/gmail-cli/internal/auth"
	"google.golang.org/api/gmail/v1"
)

// Client wraps the Gmail API service.
type Client struct {
	service *gmail.Service
	userID  string
	account string
}

// NewClient creates a Gmail client for the account, or for the default account when account is
// empty.
func NewClient(ctx context.Context, account string) (*Client, error) {
	manager, err := auth.NewManager()
	if err != nil {
		return nil, err
	}
	service, account, err := manager.Service(ctx, account)
	if err != nil {
		return nil, err
	}

	return &Client{
		service: service,
		userID:  "me",
		account: account,
	}, nil
}

// Account returns the email address of the account the client reads from and writes to.
func (c *Client) Account() string {
	return c.account
}

// Service returns the underlying Gmail service for direct API access if needed.
func (c *Client) Service() *gmail.Service {
	return c.service
}
