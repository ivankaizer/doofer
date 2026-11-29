package link

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"log/slog"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ivankaizer/doofer/internal/agent/link/linktest"
)

func settings(addr string) Settings {
	return Settings{Broker: "mqtt://" + addr, User: linktest.AgentUser, Password: linktest.AgentPassword, ID: "3f9c0a7d1e2b4c58"}
}

// startLink runs a Link until the test ends and returns it with a stop func.
func startLink(t *testing.T, s Settings) (*Link, func()) {
	t.Helper()
	l := &Link{Settings: s, Info: Info{Name: "Gaming PC", Hostname: "GAMING-PC", Platform: "windows", Arch: "amd64", Version: "1.4.0"},
		MinBackoff: 50 * time.Millisecond, MaxBackoff: 200 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { l.Run(ctx); close(done) }()
	stop := sync.OnceFunc(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("Run did not return after cancel")
		}
	})
	t.Cleanup(stop)
	return l, stop
}

func TestParseBroker(t *testing.T) {
	good := map[string]string{
		"mqtt://homeassistant.local":     "homeassistant.local:1883",
		"mqtt://192.168.1.10:1884":       "192.168.1.10:1884",
		"mqtts://ha.example.com":         "ha.example.com:8883",
		" mqtts://ha.example.com:8884/ ": "ha.example.com:8884",
		"mqtt://[fd6c::1]":               "[fd6c::1]:1883",
	}
	for raw, host := range good {
		u, err := ParseBroker(raw)
		if err != nil || u.Host != host {
			t.Errorf("ParseBroker(%q) = %v, %v; want host %s", raw, u, err, host)
		}
	}
	for _, raw := range []string{"", "homeassistant.local:1883", "tcp://ha:1883", "http://ha", "mqtt://user:pw@ha", "mqtt://ha/x", "mqtt://ha?x=1", "mqtts://"} {
		if _, err := ParseBroker(raw); err == nil {
			t.Errorf("ParseBroker(%q) accepted", raw)
		}
	}
}

func TestPlainMQTTOnlyToTheHomeNetwork(t *testing.T) {
	resolveTo := func(ips ...string) Resolver {
		return func(context.Context, string) ([]net.IP, error) {
			var out []net.IP
			for _, s := range ips {
				out = append(out, net.ParseIP(s))
			}
			return out, nil
		}
	}
	cases := []struct {
		broker  string
		resolve Resolver
		refused bool
	}{
		{"mqtt://8.8.8.8", nil, true},
		{"mqtt://ha.example.com", resolveTo("93.184.216.34"), true},
		{"mqtt://ha.example.com", resolveTo("192.168.1.5", "93.184.216.34"), true}, // one public answer is enough to refuse
		{"mqtt://homeassistant.local", resolveTo("192.168.1.10"), false},
		{"mqtt://10.0.0.9", nil, false},
		{"mqtt://[fd6c:b965::1]", nil, false},
		{"mqtt://169.254.3.4", nil, false},
	}
	for _, c := range cases {
		u, err := ParseBroker(c.broker)
		if err != nil {
			t.Fatal(err)
		}
		d := dialer{broker: u, resolve: c.resolve}
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		_, err = d.dial(ctx)
		cancel()
		refused := err != nil && strings.Contains(err.Error(), "outside the home network")
		if refused != c.refused {
			t.Errorf("%s: refused=%v (err %v), want %v", c.broker, refused, err, c.refused)
		}
	}
}

func TestIDs(t *testing.T) {
	id := NewID()
	if !ValidID(id) || id == NewID() {
		t.Fatalf("NewID %q", id)
	}
	for _, bad := range []string{"", "3F9C0A7D1E2B4C58", "3f9c0a7d1e2b4c5", "3f9c0a7d1e2b4c5+", "../../x/y/z/abcd"} {
		if ValidID(bad) {
			t.Errorf("ValidID(%q)", bad)
		}
	}
}

func TestConnectAnnouncesInfoThenOnline(t *testing.T) {
	b := linktest.Start(t, nil)
	w := linktest.Watch(t, b.Addr, "doofer/#")
	s := settings(b.Addr)
	startLink(t, s)

	if _, ok := w.WaitFor(Topic(s.ID, "status"), 5*time.Second, linktest.Is(StatusOnline)); !ok {
		t.Fatalf("no online; got %v", w.Messages())
	}
	var info, status = -1, -1
	for i, m := range w.Messages() {
		switch m.Topic {
		case Topic(s.ID, "info"):
			if info < 0 {
				info = i
			}
			var got Info
			if err := json.Unmarshal([]byte(m.Payload), &got); err != nil {
				t.Fatalf("info payload %q: %v", m.Payload, err)
			}
			want := Info{Protocol: 1, ID: s.ID, Name: "Gaming PC", Hostname: "GAMING-PC", Platform: "windows", Arch: "amd64", Version: "1.4.0", Features: []string{}}
			if g, _ := json.Marshal(got); !bytes.Equal(g, mustJSON(want)) {
				t.Errorf("info = %s, want %s", g, mustJSON(want))
			}
		case Topic(s.ID, "status"):
			if status < 0 {
				status = i
			}
		}
	}
	if info < 0 || info > status {
		t.Errorf("info (at %d) must come before online (at %d)", info, status)
	}

	// Both are retained: a subscriber that comes later sees them at once.
	late := linktest.Watch(t, b.Addr, "doofer/#")
	if m, ok := late.WaitFor(Topic(s.ID, "status"), 2*time.Second, linktest.Is(StatusOnline)); !ok || !m.Retained {
		t.Errorf("late subscriber: status %v retained=%v", ok, m.Retained)
	}
	if _, ok := late.WaitFor(Topic(s.ID, "info"), 2*time.Second, func(string) bool { return true }); !ok {
		t.Error("late subscriber got no info")
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func TestCleanStopSaysOffline(t *testing.T) {
	b := linktest.Start(t, nil)
	w := linktest.Watch(t, b.Addr, "doofer/#")
	s := settings(b.Addr)
	_, stop := startLink(t, s)
	if _, ok := w.WaitFor(Topic(s.ID, "status"), 5*time.Second, linktest.Is(StatusOnline)); !ok {
		t.Fatal("no online")
	}
	start := time.Now()
	stop()
	if _, ok := w.WaitFor(Topic(s.ID, "status"), time.Second, linktest.Is(StatusOffline)); !ok {
		t.Fatalf("no offline within 1 s of a clean stop; got %v", w.Messages())
	}
	t.Logf("offline after %v", time.Since(start))
}

// A frozen PC (connection open, nothing moving) shows offline within 10 s:
// the broker notices the missing keep-alive and publishes the last will.
func TestFrozenAgentGoesOfflineWithin10s(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the keep-alive")
	}
	b := linktest.Start(t, nil)
	w := linktest.Watch(t, b.Addr, "doofer/#")
	p := linktest.NewProxy(t, b.Addr)
	s := settings(p.Addr)
	startLink(t, s)
	if _, ok := w.WaitFor(Topic(s.ID, "status"), 5*time.Second, linktest.Is(StatusOnline)); !ok {
		t.Fatal("no online")
	}
	start := time.Now()
	p.Freeze()
	defer p.Thaw()
	if _, ok := w.WaitFor(Topic(s.ID, "status"), 10*time.Second, linktest.Is(StatusOffline)); !ok {
		t.Fatalf("still not offline 10 s after freezing; got %v", w.Messages())
	}
	t.Logf("offline %v after the freeze", time.Since(start).Round(100*time.Millisecond))
}

func TestReconnectsAfterBrokerRestart(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	b := linktest.StartOn(t, ln, nil)
	s := settings(addr)
	var mu sync.Mutex
	var states []bool
	l, _ := startLink(t, s)
	l.OnState = func(c bool, _ error) { mu.Lock(); states = append(states, c); mu.Unlock() }
	waitConnected(t, l, true, 5*time.Second)

	b.Stop()
	waitConnected(t, l, false, 10*time.Second)
	ln2, err := net.Listen("tcp", addr)
	if err != nil {
		t.Skipf("port %s not free again: %v", addr, err)
	}
	b2 := linktest.StartOn(t, ln2, nil)
	w := linktest.Watch(t, b2.Addr, "doofer/#")
	if _, ok := w.WaitFor(Topic(s.ID, "status"), 10*time.Second, linktest.Is(StatusOnline)); !ok {
		t.Fatal("did not come back online after the broker restarted")
	}
	// "online" is published just before OnState hears the connect: wait for it.
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		got := append([]bool(nil), states...)
		mu.Unlock()
		if len(got) >= 2 && got[len(got)-1] && contains(got, false) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("OnState heard %v, want a drop and then a connect", got)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func contains(s []bool, v bool) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func waitConnected(t *testing.T, l *Link, want bool, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for l.Connected() != want {
		if time.Now().After(deadline) {
			t.Fatalf("Connected() still %v after %v", !want, within)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCheckTellsAWrongPassword(t *testing.T) {
	b := linktest.Start(t, nil)
	s := settings(b.Addr)
	if err := Check(s, nil); err != nil {
		t.Fatalf("Check with the right password: %v", err)
	}
	s.Password = "wrong"
	if err := Check(s, nil); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("Check with a wrong password = %v, want ErrBadCredentials", err)
	}
	s = settings("127.0.0.1:1") // nothing listens there
	if err := Check(s, nil); err == nil || errors.Is(err, ErrBadCredentials) {
		t.Fatalf("Check of an unreachable broker = %v", err)
	}
}

// Check uses a client id of its own: it does not push a running agent off.
func TestCheckDoesNotDisturbARunningLink(t *testing.T) {
	b := linktest.Start(t, nil)
	w := linktest.Watch(t, b.Addr, "doofer/#")
	s := settings(b.Addr)
	l, _ := startLink(t, s)
	waitConnected(t, l, true, 5*time.Second)
	if err := Check(s, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if !l.Connected() {
		t.Error("the running link dropped")
	}
	for _, m := range w.Messages() {
		if m.Payload == StatusOffline {
			t.Errorf("Check made the PC look offline: %v", m)
		}
	}
}

func TestForgetDeletesTheRetainedTopics(t *testing.T) {
	b := linktest.Start(t, nil)
	s := settings(b.Addr)
	l, stop := startLink(t, s)
	waitConnected(t, l, true, 5*time.Second)
	stop()
	if err := Forget(s, nil); err != nil {
		t.Fatal(err)
	}
	w := linktest.Watch(t, b.Addr, "doofer/#")
	time.Sleep(500 * time.Millisecond)
	for _, m := range w.Messages() {
		if m.Payload != "" {
			t.Errorf("still retained after Forget: %v", m)
		}
	}
}

func TestPublishAndHandle(t *testing.T) {
	b := linktest.Start(t, nil)
	w := linktest.Watch(t, b.Addr, "doofer/#")
	s := settings(b.Addr)
	got := make(chan Message, 4)
	l := &Link{Settings: s, MinBackoff: 50 * time.Millisecond}
	l.Handle("cmd/#", func(m Message) { got <- m })
	if err := l.Publish("x", false, []byte("y")); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Publish while offline = %v, want ErrNotConnected", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go l.Run(ctx)
	waitConnected(t, l, true, 5*time.Second)

	w.Publish(Topic(s.ID, "cmd/run"), false, "hello")
	select {
	case m := <-got:
		if m.Suffix != "cmd/run" || string(m.Payload) != "hello" {
			t.Errorf("got %+v", m)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("handler not called")
	}
	if err := l.Publish("result/1", false, []byte("ok")); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.WaitFor(Topic(s.ID, "result/1"), 3*time.Second, linktest.Is("ok")); !ok {
		t.Error("published message not seen")
	}
}

func TestTLSWithItsOwnCA(t *testing.T) {
	caPEM, serverCert := testCA(t, "127.0.0.1")
	b := linktest.Start(t, &tls.Config{Certificates: []tls.Certificate{serverCert}})
	s := settings(b.Addr)
	s.Broker = "mqtts://" + b.Addr
	s.CA = caPEM
	if err := Check(s, nil); err != nil {
		t.Fatalf("Check with the broker's CA: %v", err)
	}
	other, _ := testCA(t, "127.0.0.1")
	s.CA = other
	if err := Check(s, nil); err == nil {
		t.Fatal("a certificate from another CA was trusted")
	}
	s.CA = nil // the system's roots don't know a test CA either
	if err := Check(s, nil); err == nil {
		t.Fatal("a self-signed broker was trusted without --ca")
	}
}

// testCA makes a CA and a server certificate for host signed by it.
func testCA(t *testing.T, host string) ([]byte, tls.Certificate) {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP(host)}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, caCert, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: key}
}

func TestPasswordNeverLogged(t *testing.T) {
	b := linktest.Start(t, nil)
	var buf bytes.Buffer
	var mu sync.Mutex
	log := slog.New(slog.NewTextHandler(lockedWriter{&buf, &mu}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := settings(b.Addr)
	l := &Link{Settings: s, Log: log, MinBackoff: 50 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	go l.Run(ctx)
	waitConnected(t, l, true, 5*time.Second)
	b.Stop() // a failure path too
	time.Sleep(300 * time.Millisecond)
	cancel()
	time.Sleep(100 * time.Millisecond)
	s.Password = "wrong-but-secret"
	_ = Check(s, nil)
	mu.Lock()
	defer mu.Unlock()
	if out := buf.String(); strings.Contains(out, linktest.AgentPassword) || strings.Contains(out, "wrong-but-secret") {
		t.Fatalf("password in the log:\n%s", out)
	}
}

type lockedWriter struct {
	b  *bytes.Buffer
	mu *sync.Mutex
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}
