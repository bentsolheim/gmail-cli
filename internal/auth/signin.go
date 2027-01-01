package auth

import (
	"context"
	"errors"
	"fmt"

	"golang.org/x/oauth2"
)

// SignIn adds or renews an account through the browser. The account is named after the email
// address of the mailbox that was signed in to. When wanted is given and the person picks another
// account in the browser, nothing is saved.
func (m *Manager) SignIn(ctx context.Context, wanted string) (account string, isDefault bool, err error) {
	wanted = normalizeAccount(wanted)
	if wanted != "" {
		if _, err := m.store.tokenPath(wanted); err != nil {
			return "", false, err
		}
	}

	// Keep the account in token.json too, so that adding a second account does not lose the first.
	_, err = m.takeOverLegacy(ctx)
	var rejected *legacyRejectedError
	legacyIsUseless := errors.As(err, &rejected)
	if err != nil && !legacyIsUseless {
		return "", false, err
	}

	token, err := m.browserSignIn(ctx, wanted)
	if err != nil {
		return "", false, err
	}
	account, err = m.accountOf(ctx, token)
	if err != nil {
		return "", false, err
	}
	if wanted != "" && account != wanted {
		return "", false, &WrongAccountError{Wanted: wanted, Got: account}
	}

	if token.RefreshToken == "" {
		if saved, err := m.store.Load(account); err == nil {
			token.RefreshToken = saved.RefreshToken
		}
	}
	if token.RefreshToken == "" {
		fmt.Fprintln(m.notices, "Warning: Google sent no refresh token, so this sign-in lasts about an hour.")
	}

	if err := m.add(account, token); err != nil {
		return "", false, err
	}
	if legacyIsUseless {
		if err := m.store.RemoveLegacy(); err != nil {
			return "", false, err
		}
	}
	defaultAccount, err := m.store.Default()
	return account, account == defaultAccount, err
}

func (m *Manager) browserSignIn(ctx context.Context, wanted string) (*oauth2.Token, error) {
	server, err := NewCallbackServer()
	if err != nil {
		return nil, err
	}
	defer server.Close()

	cfg := *m.oauthConfig
	cfg.RedirectURL = server.RedirectURL()

	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	server.Start(cancelCtx)

	authURL := cfg.AuthCodeURL("state-token", authURLOptions(wanted)...)

	fmt.Fprintln(m.notices, "Opening browser for authentication...")
	fmt.Fprintf(m.notices, "If the browser doesn't open, visit this URL:\n%s\n\n", authURL)
	if err := m.openBrowser(authURL); err != nil {
		fmt.Fprintln(m.notices, "Could not open browser automatically. Please copy the URL above.")
	}

	fmt.Fprintln(m.notices, "Waiting for authorization...")
	code, err := server.WaitForCode(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get authorization code: %w", err)
	}

	token, err := cfg.Exchange(ctx, code)
	if err != nil {
		return nil, fmt.Errorf("failed to exchange authorization code: %w", err)
	}
	return token, nil
}

// authURLOptions asks for a refresh token, and makes sure that the person gets to see which
// account they sign in to.
//
// Google sends a refresh token only the first time an account approves the app, unless the consent
// page is shown again. With no account given, the account chooser is shown as well. Without it, a
// browser with one signed-in account finishes the sign-in on that account with no question asked.
func authURLOptions(wanted string) []oauth2.AuthCodeOption {
	if wanted == "" {
		return []oauth2.AuthCodeOption{oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "select_account consent")}
	}
	return []oauth2.AuthCodeOption{
		oauth2.AccessTypeOffline,
		oauth2.SetAuthURLParam("prompt", "consent"),
		oauth2.SetAuthURLParam("login_hint", wanted),
	}
}
