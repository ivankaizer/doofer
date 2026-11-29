package agent

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
)

// maxAgentBytes bounds a downloaded agent build.
const maxAgentBytes = 64 << 20

// ErrUpToDate means the running build is the latest one.
var ErrUpToDate = errors.New("already up to date")

// Updater replaces the agent binary with the latest published build.
//
// BaseURL is the release download folder, e.g.
// https://github.com/OWNER/REPO/releases/download/agent-latest. It holds the
// builds and SHA256SUMS ("<hex>  <name>" lines). A build is newer when its
// checksum differs from the running binary's: the release only ever moves
// forward, so there is no version to compare.
type Updater struct {
	BaseURL string
	Asset   string // build name in the release; defaults to AssetName()
	Exe     string // binary to replace; defaults to os.Executable()
	Client  *http.Client
}

// AssetName is the release file for this CPU.
func AssetName() string {
	if runtime.GOARCH == "arm64" {
		return "doofer-agent-arm64.exe"
	}
	return "doofer-agent.exe"
}

func (u *Updater) exe() (string, error) {
	if u.Exe != "" {
		return u.Exe, nil
	}
	return os.Executable()
}

func (u *Updater) asset() string {
	if u.Asset != "" {
		return u.Asset
	}
	return AssetName()
}

func (u *Updater) get(ctx context.Context, name string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(u.BaseURL, "/")+"/"+name, nil)
	if err != nil {
		return nil, err
	}
	resp, err := u.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("download %s: %s", name, resp.Status)
	}
	return resp, nil
}

// Check returns the published checksum of this CPU's build, or ErrUpToDate
// when the running binary already is that build.
func (u *Updater) Check(ctx context.Context) (string, error) {
	resp, err := u.get(ctx, "SHA256SUMS")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	want := ""
	sc := bufio.NewScanner(io.LimitReader(resp.Body, 64<<10))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		// sha256sum marks binary mode with a * before the name.
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == u.asset() {
			want = strings.ToLower(f[0])
		}
	}
	if err := sc.Err(); err != nil {
		return "", fmt.Errorf("read SHA256SUMS: %w", err)
	}
	if b, err := hex.DecodeString(want); err != nil || len(b) != sha256.Size {
		return "", fmt.Errorf("SHA256SUMS has no checksum for %s", u.asset())
	}
	exe, err := u.exe()
	if err != nil {
		return "", err
	}
	have, err := fileSHA256(exe)
	if err != nil {
		return "", err
	}
	if have == want {
		return "", ErrUpToDate
	}
	return want, nil
}

// Install downloads the build, checks it against sum (from Check) and swaps
// it in place of the binary. A running binary on Windows can be renamed but
// not overwritten, so the old one moves aside to <exe>.old, removed on the
// next start (CleanupOld). The caller restarts the agent.
func (u *Updater) Install(ctx context.Context, sum string) error {
	exe, err := u.exe()
	if err != nil {
		return err
	}
	resp, err := u.get(ctx, u.asset())
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	tmp := exe + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(resp.Body, maxAgentBytes+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
	case n > maxAgentBytes:
		err = errors.New("download is too large")
	case hex.EncodeToString(h.Sum(nil)) != sum:
		err = errors.New("download does not match its published checksum")
	}
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("download update: %w", err)
	}

	old := exe + ".old"
	os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("move the old agent aside: %w", err)
	}
	if err := os.Rename(tmp, exe); err != nil {
		os.Rename(old, exe)
		os.Remove(tmp)
		return fmt.Errorf("put the new agent in place: %w", err)
	}
	return nil
}

// CleanupOld removes the binary an earlier update moved aside.
func CleanupOld(exe string) {
	os.Remove(exe + ".old")
	os.Remove(exe + ".new")
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
