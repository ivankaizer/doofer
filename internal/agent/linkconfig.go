package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ivankaizer/doofer/internal/agent/link"
)

const linkConfigFileName = "link.json"

// LinkConfig is what `link` leaves on disk: the broker, the agent's user
// there, and the computer id. The password is stored only in protected
// form (DPAPI on Windows), like the server's device credential.
type LinkConfig struct {
	Broker   string `json:"broker"`
	User     string `json:"user"`
	Password []byte `json:"password"` // Platform.Protect(password)
	CA       string `json:"ca,omitempty"`
	ID       string `json:"id"`
	Name     string `json:"name"`
}

// ErrNotLinked means there is no broker set up on this PC.
var ErrNotLinked = errors.New("this PC is not linked to a broker")

func linkConfigPath(dataDir string) string { return filepath.Join(dataDir, linkConfigFileName) }

func saveLinkConfig(dataDir string, c LinkConfig) error {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("save broker settings: %w", err)
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("save broker settings: %w", err)
	}
	tmp := linkConfigPath(dataDir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("save broker settings: %w", err)
	}
	if err := os.Rename(tmp, linkConfigPath(dataDir)); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("save broker settings: %w", err)
	}
	return nil
}

// loadLinkConfig reads the broker settings and decrypts the password.
func loadLinkConfig(dataDir string, p Platform) (LinkConfig, link.Settings, error) {
	b, err := os.ReadFile(linkConfigPath(dataDir))
	if errors.Is(err, os.ErrNotExist) {
		return LinkConfig{}, link.Settings{}, ErrNotLinked
	}
	if err != nil {
		return LinkConfig{}, link.Settings{}, fmt.Errorf("load broker settings: %w", err)
	}
	var c LinkConfig
	if err := json.Unmarshal(b, &c); err != nil {
		return LinkConfig{}, link.Settings{}, fmt.Errorf("load broker settings: %w", err)
	}
	if c.Broker == "" || !link.ValidID(c.ID) {
		return LinkConfig{}, link.Settings{}, errors.New("load broker settings: incomplete settings")
	}
	var pw []byte
	if len(c.Password) > 0 {
		if pw, err = p.Unprotect(c.Password); err != nil {
			return LinkConfig{}, link.Settings{}, fmt.Errorf("load broker settings: decrypt the password: %w", err)
		}
	}
	return c, link.Settings{Broker: c.Broker, User: c.User, Password: string(pw), CA: []byte(c.CA), ID: c.ID}, nil
}

func removeLinkConfig(dataDir string) error {
	if err := os.Remove(linkConfigPath(dataDir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
