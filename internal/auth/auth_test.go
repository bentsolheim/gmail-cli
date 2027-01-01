package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/option"
)

const (
	first  = "first@example.com"
	second = "second@example.com"
)

// fakeGoogle answers as Google's token endpoint and as Gmail's profile call. A refresh token is
// "refresh-<email>", an authorization code is "code-<email>" and an access token is
// "access-<email>-<number>".
type fakeGoogle struct {
	*httptest.Server

	mu sync.Mutex
	// rejected holds refresh tokens that answer with the given error code.
	rejected map[string]string
	// down makes the token endpoint answer 503.
	down bool
	// newRefreshToken is sent along when a token is renewed. Google normally leaves it out.
	newRefreshToken string
	// noRefreshToken leaves the refresh token out of the answer to a browser sign-in.
	noRefreshToken bool
	// onRenew runs while a renewal is under way.
	onRenew func()
	// revoked holds emails whose access tokens Gmail turns away.
	revoked  map[string]bool
	renewals int
	issued   int
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	g := &fakeGoogle{rejected: map[string]string{}, revoked: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", g.token)
	mux.HandleFunc("GET /gmail/v1/users/me/profile", g.profile)
	g.Server = httptest.NewServer(mux)
	t.Cleanup(g.Close)
	return g
}

func (g *fakeGoogle) token(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")

	if g.down {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	answer := map[string]any{"token_type": "Bearer", "expires_in": 3600}
	var email string
	switch r.FormValue("grant_type") {
	case "refresh_token":
		refreshToken := r.FormValue("refresh_token")
		g.renewals++
		if g.onRenew != nil {
			g.onRenew()
		}
		if code := g.rejected[refreshToken]; code != "" {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"error": %q}`, code)
			return
		}
		email = strings.TrimPrefix(refreshToken, "refresh-")
		if g.newRefreshToken != "" {
			answer["refresh_token"] = g.newRefreshToken
		}
	case "authorization_code":
		email = strings.TrimPrefix(r.FormValue("code"), "code-")
		if !g.noRefreshToken {
			answer["refresh_token"] = "refresh-" + email
		}
	}
	g.issued++
	answer["access_token"] = fmt.Sprintf("access-%s-%d", email, g.issued)
	json.NewEncoder(w).Encode(answer)
}

func (g *fakeGoogle) profile(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer access-")
	email := token[:strings.LastIndex(token, "-")]
	w.Header().Set("Content-Type", "application/json")
	if g.revoked[email] {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error": {"code": 401, "message": "Invalid Credentials"}}`)
		return
	}
	fmt.Fprintf(w, `{"emailAddress": %q}`, email)
}

// browserPicking stands in for a person who chooses the given account in the browser. It records
// the URL that was opened.
func browserPicking(email string, opened *url.URL) func(string) error {
	return func(authURL string) error {
		u, err := url.Parse(authURL)
		if err != nil {
			return err
		}
		*opened = *u
		go http.Get(u.Query().Get("redirect_uri") + "?code=" + url.QueryEscape("code-"+email))
		return nil
	}
}

func newTestManager(t *testing.T, google *fakeGoogle) (*Manager, *bytes.Buffer) {
	notices := &bytes.Buffer{}
	return &Manager{
		store: NewStore(t.TempDir()),
		oauthConfig: &oauth2.Config{
			ClientID:     "client",
			ClientSecret: "secret",
			Endpoint:     oauth2.Endpoint{AuthURL: google.URL + "/auth", TokenURL: google.URL + "/token"},
		},
		openBrowser: func(string) error {
			t.Error("the browser was opened")
			return errors.New("no browser in this test")
		},
		notices:    notices,
		apiOptions: []option.ClientOption{option.WithEndpoint(google.URL)},
	}, notices
}

func expired(email string) *oauth2.Token {
	return &oauth2.Token{AccessToken: "access-" + email + "-0", TokenType: "Bearer", RefreshToken: "refresh-" + email, Expiry: time.Now().Add(-time.Hour)}
}

func fresh(email string) *oauth2.Token {
	token := expired(email)
	token.Expiry = time.Now().Add(time.Hour)
	return token
}

func signedIn(t *testing.T, m *Manager, tokens map[string]*oauth2.Token, defaultAccount string) {
	t.Helper()
	for account, token := range tokens {
		must(t, m.store.Save(account, token))
	}
	must(t, m.store.SetDefault(defaultAccount))
}

func writeLegacy(t *testing.T, m *Manager, token *oauth2.Token) {
	t.Helper()
	must(t, writeJSON(m.store.legacyPath(), token))
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantAccounts(t *testing.T, m *Manager, want ...string) {
	t.Helper()
	got, err := m.store.Accounts()
	must(t, err)
	if len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
		t.Errorf("accounts = %v, want %v", got, want)
	}
}

func wantDefault(t *testing.T, m *Manager, want string) {
	t.Helper()
	got, err := m.store.Default()
	must(t, err)
	if got != want {
		t.Errorf("default = %q, want %q", got, want)
	}
}

func wantError(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("got no error")
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not mention %q", err, part)
		}
	}
}

func legacyExists(m *Manager) bool {
	_, err := os.Stat(m.store.legacyPath())
	return err == nil
}

// Renewal

func TestExpiredTokenIsRenewedAndSaved(t *testing.T) {
	google := newFakeGoogle(t)
	m, _ := newTestManager(t, google)
	signedIn(t, m, map[string]*oauth2.Token{first: expired(first)}, first)

	service, account, err := m.Service(t.Context(), "")
	must(t, err)
	if email, err := profileEmail(t.Context(), service); err != nil || email != first || account != first {
		t.Fatalf("service is for %q and %q (%v), want %q", email, account, err, first)
	}

	saved, err := m.store.Load(first)
	must(t, err)
	if !saved.Valid() || saved.AccessToken == expired(first).AccessToken {
		t.Error("the renewed token was not saved")
	}
	if saved.RefreshToken != "refresh-"+first {
		t.Errorf("refresh token = %q, want the old one kept", saved.RefreshToken)
	}

	_, _, err = m.Service(t.Context(), "")
	must(t, err)
	if google.renewals != 1 {
		t.Errorf("renewed %d times, want 1", google.renewals)
	}
}

func TestNewRefreshTokenFromGoogleIsSaved(t *testing.T) {
	google := newFakeGoogle(t)
	google.newRefreshToken = "refresh-new"
	m, _ := newTestManager(t, google)
	signedIn(t, m, map[string]*oauth2.Token{first: expired(first)}, first)

	_, _, err := m.Service(t.Context(), "")
	must(t, err)
	saved, err := m.store.Load(first)
	must(t, err)
	if saved.RefreshToken != "refresh-new" {
		t.Errorf("refresh token = %q, want the new one", saved.RefreshToken)
	}
}

func TestTokenThatExpiresDuringACommandIsRenewedAndSaved(t *testing.T) {
	google := newFakeGoogle(t)
	m, _ := newTestManager(t, google)
	signedIn(t, m, map[string]*oauth2.Token{first: fresh(first)}, first)
	source := &accountTokenSource{ctx: t.Context(), cfg: m.oauthConfig, store: m.store, account: first, notices: m.notices}
	service, err := m.newService(t.Context(), oauth2.ReuseTokenSource(expired(first), source))
	must(t, err)

	must(t, m.store.Save(first, expired(first)))
	_, err = profileEmail(t.Context(), service)
	must(t, err)
	saved, err := m.store.Load(first)
	must(t, err)
	if !saved.Valid() {
		t.Error("the renewed token was not saved")
	}
}

func TestSignInIsNeededWhenRenewalIsImpossible(t *testing.T) {
	withoutRefreshToken := expired(first)
	withoutRefreshToken.RefreshToken = ""

	for name, test := range map[string]struct {
		token    *oauth2.Token
		rejected string
	}{
		"no refresh token":       {token: withoutRefreshToken},
		"rejected by Google":     {token: expired(first), rejected: "invalid_grant"},
		"made by another client": {token: expired(first), rejected: "unauthorized_client"},
	} {
		t.Run(name, func(t *testing.T) {
			google := newFakeGoogle(t)
			google.rejected["refresh-"+first] = test.rejected
			m, _ := newTestManager(t, google)
			signedIn(t, m, map[string]*oauth2.Token{first: test.token}, first)

			_, _, err := m.Service(t.Context(), "")
			var signInNeeded *SignInNeededError
			if !errors.As(err, &signInNeeded) {
				t.Fatalf("error = %v, want SignInNeededError", err)
			}
			wantError(t, err, "gmail-cli auth --account "+first)
			wantAccounts(t, m, first)
		})
	}
}

func TestTemporaryFailureDoesNotAskForANewSignIn(t *testing.T) {
	google := newFakeGoogle(t)
	google.down = true
	m, _ := newTestManager(t, google)
	signedIn(t, m, map[string]*oauth2.Token{first: expired(first)}, first)

	_, _, err := m.Service(t.Context(), "")
	var signInNeeded *SignInNeededError
	if err == nil || errors.As(err, &signInNeeded) {
		t.Errorf("error = %v, want one that does not ask for a new sign-in", err)
	}
}

func TestRenewalDoesNotUndoWhatAnotherProcessDid(t *testing.T) {
	t.Run("removed the account", func(t *testing.T) {
		google := newFakeGoogle(t)
		m, _ := newTestManager(t, google)
		signedIn(t, m, map[string]*oauth2.Token{first: expired(first)}, first)
		google.onRenew = func() { m.store.Remove(first) }

		_, _, err := m.Service(t.Context(), "")
		must(t, err)
		wantAccounts(t, m)
	})
	t.Run("signed in again", func(t *testing.T) {
		google := newFakeGoogle(t)
		m, _ := newTestManager(t, google)
		signedIn(t, m, map[string]*oauth2.Token{first: expired(first)}, first)
		newer := fresh(first)
		newer.RefreshToken = "refresh-newer"
		google.onRenew = func() { m.store.Save(first, newer) }

		_, _, err := m.Service(t.Context(), "")
		must(t, err)
		saved, err := m.store.Load(first)
		must(t, err)
		if saved.RefreshToken != "refresh-newer" {
			t.Errorf("refresh token = %q, want the newer one", saved.RefreshToken)
		}
	})
}

// Choosing an account

func TestAccountSelection(t *testing.T) {
	google := newFakeGoogle(t)
	m, _ := newTestManager(t, google)
	signedIn(t, m, map[string]*oauth2.Token{first: fresh(first), second: fresh(second)}, first)

	for given, want := range map[string]string{
		"":                     first,
		first:                  first,
		second:                 second,
		" Second@Example.com ": second,
	} {
		service, account, err := m.Service(t.Context(), given)
		must(t, err)
		email, err := profileEmail(t.Context(), service)
		must(t, err)
		if account != want || email != want {
			t.Errorf("--account %q gave %q with the mailbox of %q, want %q", given, account, email, want)
		}
	}
}

func TestUnknownAccountListsTheSignedInOnes(t *testing.T) {
	google := newFakeGoogle(t)
	m, _ := newTestManager(t, google)
	signedIn(t, m, map[string]*oauth2.Token{first: fresh(first), second: fresh(second)}, first)

	for _, unknown := range []string{"other@example.com", "first", "../accounts/" + first} {
		_, _, err := m.Service(t.Context(), unknown)
		var unknownAccount *UnknownAccountError
		if !errors.As(err, &unknownAccount) {
			t.Fatalf("--account %q: error = %v, want UnknownAccountError", unknown, err)
		}
		wantError(t, err, unknown, first, second)
	}
}

func TestNoDefaultAccount(t *testing.T) {
	google := newFakeGoogle(t)
	m, _ := newTestManager(t, google)
	_, _, err := m.Service(t.Context(), "")
	wantError(t, err, "no accounts are signed in", "gmail-cli auth")

	signedIn(t, m, map[string]*oauth2.Token{first: fresh(first), second: fresh(second)}, first)
	account, wasDefault, err := m.Remove(t.Context(), first)
	must(t, err)
	if account != first || !wasDefault {
		t.Errorf("Remove = %q, %v", account, wasDefault)
	}
	wantAccounts(t, m, second)

	// The one that is left is not used by itself.
	_, _, err = m.Service(t.Context(), "")
	wantError(t, err, "no default account", second)

	_, err = m.SetDefault(t.Context(), second)
	must(t, err)
	_, account, err = m.Service(t.Context(), "")
	must(t, err)
	if account != second {
		t.Errorf("account = %q, want %q", account, second)
	}
}

func TestDefaultAndRemoveRefuseUnknownAccounts(t *testing.T) {
	google := newFakeGoogle(t)
	m, _ := newTestManager(t, google)
	signedIn(t, m, map[string]*oauth2.Token{first: fresh(first)}, first)

	_, err := m.SetDefault(t.Context(), second)
	wantError(t, err, "not signed in", first)
	_, _, err = m.Remove(t.Context(), second)
	wantError(t, err, "not signed in", first)
	wantAccounts(t, m, first)
	wantDefault(t, m, first)
}

// Taking over token.json

func TestLegacyTokenBecomesTheDefaultAccount(t *testing.T) {
	google := newFakeGoogle(t)
	m, notices := newTestManager(t, google)
	writeLegacy(t, m, expired(first))
	backup := filepath.Join(m.store.dir, "token.kodehuset.backup.json")
	must(t, os.WriteFile(backup, []byte("left alone"), 0600))

	_, account, err := m.Service(t.Context(), "")
	must(t, err)
	if account != first {
		t.Errorf("account = %q, want %q", account, first)
	}
	wantAccounts(t, m, first)
	wantDefault(t, m, first)
	if legacyExists(m) {
		t.Error("token.json is still there")
	}
	if content, _ := os.ReadFile(backup); string(content) != "left alone" {
		t.Error("the backup was changed")
	}
	if !strings.Contains(notices.String(), first) {
		t.Errorf("notices = %q, want the account named", notices)
	}
}

func TestLegacyTokenIsFoundByAccountName(t *testing.T) {
	google := newFakeGoogle(t)
	m, _ := newTestManager(t, google)
	writeLegacy(t, m, expired(first))
	_, account, err := m.Service(t.Context(), first)
	must(t, err)
	if account != first {
		t.Errorf("account = %q, want %q", account, first)
	}
}

func TestRejectedLegacyTokenIsKeptAndExplained(t *testing.T) {
	google := newFakeGoogle(t)
	google.rejected["refresh-"+first] = "invalid_grant"
	m, _ := newTestManager(t, google)
	writeLegacy(t, m, expired(first))

	_, _, err := m.Service(t.Context(), "")
	wantError(t, err, "token.json", "gmail-cli auth")
	if !legacyExists(m) {
		t.Error("token.json was removed before a new sign-in")
	}
	wantAccounts(t, m)
}

func TestLegacyTokenSurvivesATemporaryFailure(t *testing.T) {
	google := newFakeGoogle(t)
	google.down = true
	m, _ := newTestManager(t, google)
	writeLegacy(t, m, expired(first))

	if _, _, err := m.Service(t.Context(), ""); err == nil {
		t.Error("got no error")
	}
	if !legacyExists(m) {
		t.Error("token.json was removed")
	}
}

func TestLegacyTokenOfAnotherAccountStopsTheCommandOnce(t *testing.T) {
	google := newFakeGoogle(t)
	m, _ := newTestManager(t, google)
	signedIn(t, m, map[string]*oauth2.Token{first: fresh(first)}, first)
	writeLegacy(t, m, expired(second))

	_, _, err := m.Service(t.Context(), "")
	wantError(t, err, first, second, "--account")
	wantAccounts(t, m, first, second)
	wantDefault(t, m, first)

	_, account, err := m.Service(t.Context(), "")
	must(t, err)
	if account != first {
		t.Errorf("account = %q, want %q", account, first)
	}
}

// Signing in

func TestSignInAddsAccountsSideBySide(t *testing.T) {
	google := newFakeGoogle(t)
	m, _ := newTestManager(t, google)
	writeLegacy(t, m, expired(first))

	var opened url.URL
	m.openBrowser = browserPicking(second, &opened)
	account, isDefault, err := m.SignIn(t.Context(), "")
	must(t, err)
	if account != second || isDefault {
		t.Errorf("SignIn = %q, %v, want %q, false", account, isDefault, second)
	}
	wantAccounts(t, m, first, second)
	wantDefault(t, m, first)

	query := opened.Query()
	if query.Get("access_type") != "offline" || query.Get("prompt") != "select_account consent" {
		t.Errorf("sign-in URL has access_type %q and prompt %q", query.Get("access_type"), query.Get("prompt"))
	}
}

func TestSignInAsAnotherAccountSavesNothing(t *testing.T) {
	google := newFakeGoogle(t)
	m, _ := newTestManager(t, google)
	signedIn(t, m, map[string]*oauth2.Token{first: fresh(first)}, first)
	before, err := m.store.Load(first)
	must(t, err)

	var opened url.URL
	m.openBrowser = browserPicking(first, &opened)
	_, _, err = m.SignIn(t.Context(), second)
	var wrongAccount *WrongAccountError
	if !errors.As(err, &wrongAccount) || wrongAccount.Wanted != second || wrongAccount.Got != first {
		t.Fatalf("error = %v, want WrongAccountError", err)
	}
	wantError(t, err, first, second, "Nothing was saved")
	wantAccounts(t, m, first)
	after, err := m.store.Load(first)
	must(t, err)
	if after.AccessToken != before.AccessToken {
		t.Error("the other account's token was replaced")
	}
	if hint := opened.Query().Get("login_hint"); hint != second {
		t.Errorf("login_hint = %q, want %q", hint, second)
	}
}

func TestSignInRefusesANameThatIsNoEmailAddress(t *testing.T) {
	m, _ := newTestManager(t, newFakeGoogle(t))
	_, _, err := m.SignIn(t.Context(), "second")
	wantError(t, err, "not an email address")
}

func TestSignInRenewsAnAccount(t *testing.T) {
	google := newFakeGoogle(t)
	google.noRefreshToken = true
	m, _ := newTestManager(t, google)
	signedIn(t, m, map[string]*oauth2.Token{first: expired(first)}, first)

	m.openBrowser = browserPicking(first, &url.URL{})
	account, isDefault, err := m.SignIn(t.Context(), "First@Example.com")
	must(t, err)
	if account != first || !isDefault {
		t.Errorf("SignIn = %q, %v, want %q, true", account, isDefault, first)
	}
	saved, err := m.store.Load(first)
	must(t, err)
	if !saved.Valid() || saved.RefreshToken != "refresh-"+first {
		t.Error("want a new access token and the old refresh token kept")
	}
}

func TestSignInReplacesARejectedLegacyToken(t *testing.T) {
	google := newFakeGoogle(t)
	google.rejected["refresh-old"] = "invalid_grant"
	m, _ := newTestManager(t, google)
	legacy := expired(first)
	legacy.RefreshToken = "refresh-old"
	writeLegacy(t, m, legacy)

	m.openBrowser = browserPicking(first, &url.URL{})
	_, isDefault, err := m.SignIn(t.Context(), "")
	must(t, err)
	if !isDefault || legacyExists(m) {
		t.Errorf("default = %v, token.json exists = %v", isDefault, legacyExists(m))
	}
}

// Status

func TestStatuses(t *testing.T) {
	google := newFakeGoogle(t)
	const revoked, mixedUp = "revoked@example.com", "wrong@example.com"
	google.rejected["refresh-"+second] = "invalid_grant"
	google.revoked[revoked] = true
	m, _ := newTestManager(t, google)
	signedIn(t, m, map[string]*oauth2.Token{
		first:   expired(first),
		second:  expired(second),
		revoked: fresh(revoked),
		mixedUp: fresh(first),
	}, first)

	statuses, err := m.Statuses(t.Context(), "")
	must(t, err)
	if len(statuses) != 4 {
		t.Fatalf("got %d accounts, want 4", len(statuses))
	}
	for _, status := range statuses {
		if status.Default != (status.Account == first) {
			t.Errorf("%s: default = %v", status.Account, status.Default)
		}
		var signInNeeded *SignInNeededError
		if needed := errors.As(status.Err, &signInNeeded); needed != (status.Account != first) {
			t.Errorf("%s: err = %v", status.Account, status.Err)
		}
	}

	statuses, err = m.Statuses(t.Context(), second)
	must(t, err)
	if len(statuses) != 1 || statuses[0].Account != second {
		t.Errorf("statuses = %v, want only %s", statuses, second)
	}
}

func TestStatusWithoutNetworkStillListsTheAccounts(t *testing.T) {
	google := newFakeGoogle(t)
	google.down = true
	m, _ := newTestManager(t, google)
	signedIn(t, m, map[string]*oauth2.Token{first: expired(first)}, first)

	statuses, err := m.Statuses(t.Context(), "")
	must(t, err)
	var signInNeeded *SignInNeededError
	if len(statuses) != 1 || statuses[0].Err == nil || errors.As(statuses[0].Err, &signInNeeded) {
		t.Errorf("statuses = %+v, want one that could not be checked", statuses)
	}
}

// Files

func TestFilesAreOnlyReadableByTheUser(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "gmail-cli"))
	must(t, store.Save(first, fresh(first)))
	must(t, store.SetDefault(first))

	must(t, filepath.WalkDir(store.dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode().Perm()&0077 != 0 {
			t.Errorf("%s has mode %v", path, info.Mode())
		}
		if strings.HasPrefix(entry.Name(), ".tmp") {
			t.Errorf("%s was left behind", path)
		}
		return nil
	}))
}

func TestConcurrentWritesNeverShowAHalfWrittenFile(t *testing.T) {
	store := NewStore(t.TempDir())
	must(t, store.Save(first, fresh(first)))

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 25 {
				token := fresh(first)
				token.AccessToken = strings.Repeat("x", 1+i*500)
				if err := store.Save(first, token); err != nil {
					t.Error(err)
				}
				if _, err := store.Load(first); err != nil {
					t.Error(err)
				}
				if accounts, err := store.Accounts(); err != nil || len(accounts) != 1 {
					t.Errorf("accounts = %v, %v", accounts, err)
				}
			}
		}()
	}
	wg.Wait()
}

func TestParallelCommandsTakeOverTheLegacyToken(t *testing.T) {
	google := newFakeGoogle(t)
	shared, _ := newTestManager(t, google)
	writeLegacy(t, shared, expired(first))

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m := *shared
			m.notices = &bytes.Buffer{}
			if _, account, err := m.Service(context.Background(), ""); err != nil || account != first {
				t.Errorf("account = %q, %v", account, err)
			}
		}()
	}
	wg.Wait()
	wantAccounts(t, shared, first)
	wantDefault(t, shared, first)
}
