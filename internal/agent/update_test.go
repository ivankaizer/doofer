package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// releaseServer serves a release folder with one build and SHA256SUMS.
func releaseServer(t *testing.T, build []byte, sums string) *httptest.Server {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rel/SHA256SUMS":
			w.Write([]byte(sums))
		case "/rel/doofer-agent.exe":
			w.Write(build)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

func installed(t *testing.T, content string) string {
	exe := filepath.Join(t.TempDir(), "doofer-agent.exe")
	if err := os.WriteFile(exe, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestUpdateInstallsANewBuild(t *testing.T) {
	build := []byte("new build")
	ts := releaseServer(t, build, sum([]byte("arm build"))+"  doofer-agent-arm64.exe\n"+sum(build)+" *doofer-agent.exe\n")
	exe := installed(t, "old build")
	up := &Updater{BaseURL: ts.URL + "/rel/", Asset: "doofer-agent.exe", Exe: exe, Client: ts.Client()}

	want, err := up.Check(context.Background())
	if err != nil || want != sum(build) {
		t.Fatalf("Check = %q, %v; want the new build's sum", want, err)
	}
	if err := up.Install(context.Background(), want); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(exe); string(got) != "new build" {
		t.Fatalf("binary = %q after update", got)
	}
	if got, _ := os.ReadFile(exe + ".old"); string(got) != "old build" {
		t.Fatalf("old binary not kept aside: %q", got)
	}
	if _, err := up.Check(context.Background()); !errors.Is(err, ErrUpToDate) {
		t.Fatalf("second check: %v, want up to date", err)
	}
	CleanupOld(exe)
	if _, err := os.Stat(exe + ".old"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("CleanupOld left the old binary")
	}
}

func TestUpdateRefusesATamperedDownload(t *testing.T) {
	ts := releaseServer(t, []byte("evil build"), sum([]byte("real build"))+"  doofer-agent.exe\n")
	exe := installed(t, "old build")
	up := &Updater{BaseURL: ts.URL + "/rel", Asset: "doofer-agent.exe", Exe: exe, Client: ts.Client()}
	want, err := up.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := up.Install(context.Background(), want); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("Install = %v, want a checksum error", err)
	}
	if got, _ := os.ReadFile(exe); string(got) != "old build" {
		t.Fatalf("binary changed to %q", got)
	}
	if _, err := os.Stat(exe + ".new"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rejected download left on disk")
	}
}

func TestUpdateNeedsAChecksumForThisBuild(t *testing.T) {
	ts := releaseServer(t, nil, sum([]byte("x"))+"  something-else.exe\n")
	up := &Updater{BaseURL: ts.URL + "/rel", Asset: "doofer-agent.exe", Exe: installed(t, "old"), Client: ts.Client()}
	if _, err := up.Check(context.Background()); err == nil || errors.Is(err, ErrUpToDate) {
		t.Fatalf("Check = %v, want an error", err)
	}
}
