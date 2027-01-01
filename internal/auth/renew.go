package auth

import (
	"context"
	"errors"
	"fmt"
	"io"

	"golang.org/x/oauth2"
)

// rejectedError says why a saved sign-in cannot be renewed, so that a new one is needed. Other
// failures, such as no network, are passed on as they are.
type rejectedError string

func (e rejectedError) Error() string { return string(e) }

// renew trades the refresh token for a new access token. The result keeps the old refresh token
// when Google's answer has none.
func renew(ctx context.Context, cfg *oauth2.Config, saved *oauth2.Token) (*oauth2.Token, error) {
	if saved.RefreshToken == "" {
		return nil, rejectedError("the saved one has expired and has no refresh token")
	}

	renewed, err := cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: saved.RefreshToken}).Token()
	var answer *oauth2.RetrieveError
	if errors.As(err, &answer) {
		switch answer.ErrorCode {
		case "invalid_grant", "unauthorized_client":
			return nil, rejectedError("Google no longer accepts the saved one")
		}
	}
	return renewed, err
}

// accountTokenSource gives the access token of one account. It renews the token when it has
// expired and saves the new one.
type accountTokenSource struct {
	ctx     context.Context
	cfg     *oauth2.Config
	store   *Store
	account string
	notices io.Writer
}

// Token implements oauth2.TokenSource.
func (s *accountTokenSource) Token() (*oauth2.Token, error) {
	// Read from disk every time, since another process may have renewed the token.
	saved, err := s.store.Load(s.account)
	if err != nil {
		return nil, err
	}
	if saved.Valid() {
		return saved, nil
	}

	renewed, err := renew(s.ctx, s.cfg, saved)
	var rejected rejectedError
	if errors.As(err, &rejected) {
		return nil, &SignInNeededError{Account: s.account, Reason: rejected.Error()}
	}
	if err != nil {
		return nil, fmt.Errorf("failed to renew the sign-in of %s: %w", s.account, err)
	}

	if err := s.store.SaveRenewed(s.account, saved, renewed); err != nil {
		// The new token works, so the command can go on. The next one renews again.
		fmt.Fprintf(s.notices, "Warning: the renewed sign-in was not saved: %v\n", err)
	}
	return renewed, nil
}
