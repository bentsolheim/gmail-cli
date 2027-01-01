package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/oauth2"
)

const (
	accountsDir     = "accounts"
	settingsFile    = "settings.json"
	legacyTokenFile = "token.json"
)

// Store keeps the signed-in accounts on disk: one token file per account in accounts/, named
// after the account's email address, and the name of the default account in settings.json.
//
// Several gmail-cli processes may use the same files at the same time. Every write replaces the
// whole file in one step, so a reader sees either the old content or the new.
type Store struct {
	dir string
}

type settings struct {
	DefaultAccount string `json:"default_account,omitempty"`
}

// NewStore returns the store in the given config directory.
func NewStore(dir string) *Store {
	return &Store{dir: dir}
}

// normalizeAccount gives the form an email address is stored and looked up under.
func normalizeAccount(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// Accounts lists the signed-in accounts in alphabetical order.
func (s *Store) Accounts() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.dir, accountsDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to list accounts: %w", err)
	}

	var accounts []string
	for _, entry := range entries {
		name, isJSON := strings.CutSuffix(entry.Name(), ".json")
		if isJSON && !entry.IsDir() && !strings.HasPrefix(name, ".") {
			accounts = append(accounts, name)
		}
	}
	sort.Strings(accounts)
	return accounts, nil
}

// Has reports whether the account is signed in.
func (s *Store) Has(account string) (bool, error) {
	accounts, err := s.Accounts()
	if err != nil {
		return false, err
	}
	for _, a := range accounts {
		if a == account {
			return true, nil
		}
	}
	return false, nil
}

// Load reads the token of an account.
func (s *Store) Load(account string) (*oauth2.Token, error) {
	path, err := s.tokenPath(account)
	if err != nil {
		return nil, err
	}
	return readToken(path)
}

// Save writes the token of an account.
func (s *Store) Save(account string, token *oauth2.Token) error {
	path, err := s.tokenPath(account)
	if err != nil {
		return err
	}
	return writeJSON(path, token)
}

// SaveRenewed writes a renewed token, unless the account was removed or signed in again while the
// renewal was under way. What is on disk is then newer than the token the renewal started from.
func (s *Store) SaveRenewed(account string, from, renewed *oauth2.Token) error {
	current, err := s.Load(account)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if current.RefreshToken != from.RefreshToken {
		return nil
	}
	return s.Save(account, renewed)
}

// Remove deletes the token of an account, and clears the default if it was that account.
func (s *Store) Remove(account string) error {
	path, err := s.tokenPath(account)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("failed to remove account: %w", err)
	}

	defaultAccount, err := s.Default()
	if err != nil {
		return err
	}
	if defaultAccount == account {
		return s.SetDefault("")
	}
	return nil
}

// Default returns the default account, or an empty string when none is chosen.
func (s *Store) Default() (string, error) {
	data, err := os.ReadFile(s.settingsPath())
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("failed to read settings: %w", err)
	}

	var saved settings
	if err := json.Unmarshal(data, &saved); err != nil {
		return "", fmt.Errorf("failed to read %s: %w", s.settingsPath(), err)
	}
	return normalizeAccount(saved.DefaultAccount), nil
}

// SetDefault chooses the default account. An empty string clears the choice.
func (s *Store) SetDefault(account string) error {
	return writeJSON(s.settingsPath(), settings{DefaultAccount: account})
}

// LoadLegacy reads token.json, where gmail-cli kept its only sign-in before it supported several
// accounts. The error is fs.ErrNotExist when there is no such file.
func (s *Store) LoadLegacy() (*oauth2.Token, error) {
	return readToken(s.legacyPath())
}

// RemoveLegacy deletes token.json.
func (s *Store) RemoveLegacy() error {
	if err := os.Remove(s.legacyPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("failed to remove the old token file: %w", err)
	}
	return nil
}

func (s *Store) settingsPath() string {
	return filepath.Join(s.dir, settingsFile)
}

func (s *Store) legacyPath() string {
	return filepath.Join(s.dir, legacyTokenFile)
}

func (s *Store) tokenPath(account string) (string, error) {
	if !strings.Contains(account, "@") || strings.HasPrefix(account, ".") || strings.ContainsAny(account, `/\`) {
		return "", fmt.Errorf("%q is not an email address", account)
	}
	return filepath.Join(s.dir, accountsDir, account+".json"), nil
}

func readToken(path string) (*oauth2.Token, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	token := &oauth2.Token{}
	if err := json.Unmarshal(data, token); err != nil {
		return nil, fmt.Errorf("failed to read %s: %w", path, err)
	}
	return token, nil
}

// writeJSON replaces the file in one step. Only the user can read it.
func writeJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}

	// CreateTemp makes the file with mode 0600.
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("failed to write %s: %w", path, err)
	}
	defer os.Remove(tmp.Name())

	_, err = tmp.Write(append(data, '\n'))
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return fmt.Errorf("failed to write %s: %w", path, err)
	}
	return nil
}
