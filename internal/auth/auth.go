// Package auth signs in to Gmail accounts, keeps them signed in and finds the one to use.
package auth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"

	"github.com/bentsolheim/gmail-cli/internal/config"
	"github.com/pkg/browser"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

// Manager handles the signed-in accounts.
type Manager struct {
	store       *Store
	oauthConfig *oauth2.Config
	openBrowser func(url string) error
	// notices gets messages to the person running the command, apart from the command's output.
	notices io.Writer
	// apiOptions lets tests reach a fake Gmail server.
	apiOptions []option.ClientOption
}

// NewManager returns a manager for the accounts in the user's config directory.
func NewManager() (*Manager, error) {
	oauthConfig, err := loadOAuthConfig()
	if err != nil {
		return nil, err
	}
	return &Manager{
		store:       NewStore(config.ConfigDir()),
		oauthConfig: oauthConfig,
		openBrowser: browser.OpenURL,
		notices:     os.Stderr,
	}, nil
}

func loadOAuthConfig() (*oauth2.Config, error) {
	credPath := config.CredentialsPath()
	b, err := os.ReadFile(credPath)
	if err != nil {
		return nil, fmt.Errorf("unable to read credentials file at %s: %w\n\nTo set up authentication:\n1. Go to https://console.cloud.google.com/\n2. Create a project and enable the Gmail API\n3. Create OAuth 2.0 credentials (Desktop app)\n4. Download the credentials and save as %s", credPath, err, credPath)
	}

	cfg, err := google.ConfigFromJSON(b, gmail.GmailReadonlyScope, gmail.GmailComposeScope)
	if err != nil {
		return nil, fmt.Errorf("unable to parse credentials: %w", err)
	}

	return cfg, nil
}

// Service returns a Gmail service for the account, or for the default account when account is
// empty, and the email address of the account it is for. It never opens a browser.
func (m *Manager) Service(ctx context.Context, account string) (*gmail.Service, string, error) {
	account, err := m.resolve(ctx, account)
	if err != nil {
		return nil, "", err
	}
	service, err := m.accountService(ctx, account)
	return service, account, err
}

func (m *Manager) accountService(ctx context.Context, account string) (*gmail.Service, error) {
	source := &accountTokenSource{ctx: ctx, cfg: m.oauthConfig, store: m.store, account: account, notices: m.notices}
	// Get the token here, so that a sign-in problem is not reported as a failed API call.
	token, err := source.Token()
	if err != nil {
		return nil, err
	}
	return m.newService(ctx, oauth2.ReuseTokenSource(token, source))
}

func (m *Manager) newService(ctx context.Context, source oauth2.TokenSource) (*gmail.Service, error) {
	options := append([]option.ClientOption{option.WithHTTPClient(oauth2.NewClient(ctx, source))}, m.apiOptions...)
	return gmail.NewService(ctx, options...)
}

// resolve finds the account a command applies to. It fails rather than pick an account the
// caller may not have meant.
func (m *Manager) resolve(ctx context.Context, account string) (string, error) {
	if account != "" {
		return m.find(ctx, account)
	}

	takenOver, err := m.takeOverLegacy(ctx)
	if err != nil {
		return "", err
	}
	defaultAccount, err := m.store.Default()
	if err != nil {
		return "", err
	}
	if defaultAccount == "" {
		accounts, err := m.store.Accounts()
		if err != nil {
			return "", err
		}
		if len(accounts) == 0 {
			return "", errors.New("no accounts are signed in. Run: gmail-cli auth")
		}
		return "", fmt.Errorf("no default account is chosen. %s Use --account <email>, or choose a default with: gmail-cli auth default <email>", describeAccounts(accounts))
	}
	if takenOver != "" && takenOver != defaultAccount {
		// Somebody put this token.json here to switch accounts, as one had to do before. Using the
		// default account now would read another mailbox than they expect.
		return "", fmt.Errorf("token.json held a sign-in for %s, but the default account is %s. The command was not run. Run it again with --account and the one you want", takenOver, defaultAccount)
	}
	return m.find(ctx, defaultAccount)
}

// find checks that a named account is signed in.
func (m *Manager) find(ctx context.Context, account string) (string, error) {
	account = normalizeAccount(account)
	found, err := m.store.Has(account)
	if err != nil || found {
		return account, err
	}

	// It may be the one in token.json.
	_, takeOverErr := m.takeOverLegacy(ctx)
	accounts, err := m.store.Accounts()
	if err != nil {
		return "", err
	}
	for _, a := range accounts {
		if a == account {
			return account, nil
		}
	}
	return "", errors.Join(&UnknownAccountError{Account: account, Accounts: accounts}, takeOverErr)
}

// takeOverLegacy moves the sign-in in token.json, from before gmail-cli supported several
// accounts, to an account of its own. It returns that account, or an empty string when there is no
// token.json. Other files beside it, such as backups made by hand, are left alone.
func (m *Manager) takeOverLegacy(ctx context.Context) (string, error) {
	legacy, err := m.store.LoadLegacy()
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", &legacyRejectedError{path: m.store.legacyPath(), reason: err}
	}

	token := legacy
	if legacy.RefreshToken != "" || !legacy.Valid() {
		token, err = renew(ctx, m.oauthConfig, legacy)
		var rejected rejectedError
		if errors.As(err, &rejected) {
			return "", &legacyRejectedError{path: m.store.legacyPath(), reason: rejected}
		}
		if err != nil {
			return "", fmt.Errorf("failed to renew the sign-in in token.json: %w", err)
		}
	}

	account, err := m.accountOf(ctx, token)
	if err != nil {
		return "", fmt.Errorf("failed to find which account token.json belongs to: %w", err)
	}
	if err := m.add(account, token); err != nil {
		return "", err
	}
	if err := m.store.RemoveLegacy(); err != nil {
		return "", err
	}
	fmt.Fprintf(m.notices, "Moved the sign-in in token.json to the account %s.\n", account)
	return account, nil
}

// legacyRejectedError says that token.json holds a sign-in that cannot be used.
type legacyRejectedError struct {
	path   string
	reason error
}

func (e *legacyRejectedError) Error() string {
	return fmt.Sprintf("the sign-in in %s does not work (%v). Run gmail-cli auth to sign in again, which also removes that file", e.path, e.reason)
}

func (e *legacyRejectedError) Unwrap() error { return e.reason }

// accountOf asks Gmail which account a token belongs to.
func (m *Manager) accountOf(ctx context.Context, token *oauth2.Token) (string, error) {
	service, err := m.newService(ctx, oauth2.StaticTokenSource(token))
	if err != nil {
		return "", err
	}
	return profileEmail(ctx, service)
}

func profileEmail(ctx context.Context, service *gmail.Service) (string, error) {
	profile, err := service.Users.GetProfile("me").Context(ctx).Do()
	if err != nil {
		return "", fmt.Errorf("failed to get profile: %w", err)
	}
	return normalizeAccount(profile.EmailAddress), nil
}

// add saves an account. It becomes the default when it is the only one and none is chosen.
func (m *Manager) add(account string, token *oauth2.Token) error {
	if err := m.store.Save(account, token); err != nil {
		return err
	}
	// Look after saving, so that two processes taking over the same token.json both see to it.
	accounts, err := m.store.Accounts()
	if err != nil {
		return err
	}
	defaultAccount, err := m.store.Default()
	if err != nil {
		return err
	}
	if defaultAccount == "" && len(accounts) == 1 {
		return m.store.SetDefault(account)
	}
	return nil
}

// Status is the state of one signed-in account.
type Status struct {
	Account string
	Default bool
	// Err is nil when the account works. A *SignInNeededError means that it needs a new sign-in.
	// Any other error means that the state could not be checked.
	Err error
}

// Statuses checks the account, or every signed-in account when account is empty. It never opens a
// browser.
func (m *Manager) Statuses(ctx context.Context, account string) ([]Status, error) {
	var accounts []string
	if account != "" {
		found, err := m.find(ctx, account)
		if err != nil {
			return nil, err
		}
		accounts = []string{found}
	} else {
		if _, err := m.takeOverLegacy(ctx); err != nil {
			fmt.Fprintf(m.notices, "Warning: %v.\n", err)
		}
		var err error
		if accounts, err = m.store.Accounts(); err != nil {
			return nil, err
		}
	}

	defaultAccount, err := m.store.Default()
	if err != nil {
		return nil, err
	}
	var statuses []Status
	for _, a := range accounts {
		statuses = append(statuses, Status{Account: a, Default: a == defaultAccount, Err: m.check(ctx, a)})
	}
	return statuses, nil
}

func (m *Manager) check(ctx context.Context, account string) error {
	service, err := m.accountService(ctx, account)
	if err != nil {
		return err
	}
	email, err := profileEmail(ctx, service)
	var answer *googleapi.Error
	if errors.As(err, &answer) && answer.Code == http.StatusUnauthorized {
		return &SignInNeededError{Account: account, Reason: "Google no longer accepts the saved one"}
	}
	if err != nil {
		return err
	}
	if email != account {
		return &SignInNeededError{Account: account, Reason: "its token file belongs to " + email}
	}
	return nil
}

// SetDefault chooses the account that commands use without --account, and returns its name.
func (m *Manager) SetDefault(ctx context.Context, account string) (string, error) {
	account, err := m.find(ctx, account)
	if err != nil {
		return "", err
	}
	return account, m.store.SetDefault(account)
}

// Remove deletes the saved sign-in of an account, and returns its name and whether it was the
// default. No other account becomes the default by itself.
func (m *Manager) Remove(ctx context.Context, account string) (removed string, wasDefault bool, err error) {
	account, err = m.find(ctx, account)
	if err != nil {
		return "", false, err
	}
	defaultAccount, err := m.store.Default()
	if err != nil {
		return "", false, err
	}
	return account, account == defaultAccount, m.store.Remove(account)
}
