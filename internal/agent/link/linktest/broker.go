// Package linktest runs an MQTT broker inside a test and watches it like a
// subscriber would. It is for tests only: no agent code imports it, and a
// test in package agent checks that the agent binary does not contain it.
package linktest

import (
	"crypto/tls"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
)

// Users the broker knows: the agent's and a watcher's.
const (
	AgentUser     = "gaming-pc"
	AgentPassword = "pc-secret-7f3a"
	WatchUser     = "homeassistant"
	WatchPassword = "ha-secret-91bc"
)

// Broker is an in-process broker on a loopback port.
type Broker struct {
	Addr string // host:port
	srv  *mochi.Server
	ln   net.Listener
	once sync.Once
}

// Start runs a broker until the test ends. With tlsCfg it speaks TLS.
func Start(t testing.TB, tlsCfg *tls.Config) *Broker {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return StartOn(t, ln, tlsCfg)
}

// StartOn runs a broker on ln (to restart one on the same address).
func StartOn(t testing.TB, ln net.Listener, tlsCfg *tls.Config) *Broker {
	t.Helper()
	srv := mochi.New(&mochi.Options{Logger: slog.New(slog.DiscardHandler)})
	ledger := &auth.Ledger{Users: auth.Users{
		AgentUser: {Username: AgentUser, Password: AgentPassword},
		WatchUser: {Username: WatchUser, Password: WatchPassword},
	}}
	if err := srv.AddHook(new(auth.Hook), &auth.Options{Ledger: ledger}); err != nil {
		t.Fatal(err)
	}
	l := ln
	if tlsCfg != nil {
		l = tls.NewListener(ln, tlsCfg)
	}
	if err := srv.AddListener(listeners.NewNet("test", l)); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	b := &Broker{Addr: ln.Addr().String(), srv: srv, ln: ln}
	t.Cleanup(b.Stop)
	return b
}

// Stop shuts the broker down (and closes its port).
func (b *Broker) Stop() { b.once.Do(func() { b.srv.Close() }) }

// Watcher is a subscriber to doofer/#, like Home Assistant would be.
type Watcher struct {
	t      testing.TB
	c      mqtt.Client
	mu     sync.Mutex
	got    []Msg
	notify chan struct{}
}

// Msg is one message the watcher received.
type Msg struct {
	Topic    string
	Payload  string
	Retained bool
}

// Watch connects a watcher to addr and subscribes to filter.
func Watch(t testing.TB, addr, filter string) *Watcher {
	t.Helper()
	w := &Watcher{t: t, notify: make(chan struct{}, 1)}
	o := mqtt.NewClientOptions().AddBroker("tcp://" + addr).SetClientID("watcher-" + strings.ReplaceAll(t.Name(), "/", "-")).
		SetUsername(WatchUser).SetPassword(WatchPassword).SetCleanSession(true).SetAutoReconnect(false)
	w.c = mqtt.NewClient(o)
	if tk := w.c.Connect(); !tk.WaitTimeout(5*time.Second) || tk.Error() != nil {
		t.Fatalf("watcher connect: %v", tk.Error())
	}
	if tk := w.c.Subscribe(filter, 1, func(_ mqtt.Client, m mqtt.Message) {
		w.mu.Lock()
		w.got = append(w.got, Msg{Topic: m.Topic(), Payload: string(m.Payload()), Retained: m.Retained()})
		w.mu.Unlock()
		select {
		case w.notify <- struct{}{}:
		default:
		}
	}); !tk.WaitTimeout(5*time.Second) || tk.Error() != nil {
		t.Fatalf("watcher subscribe: %v", tk.Error())
	}
	t.Cleanup(func() { w.c.Disconnect(100) })
	return w
}

// Publish sends a message as the watcher (QoS 1).
func (w *Watcher) Publish(topic string, retained bool, payload string) {
	w.t.Helper()
	if tk := w.c.Publish(topic, 1, retained, payload); !tk.WaitTimeout(5*time.Second) || tk.Error() != nil {
		w.t.Fatalf("publish %s: %v", topic, tk.Error())
	}
}

// Messages returns what arrived so far.
func (w *Watcher) Messages() []Msg {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]Msg(nil), w.got...)
}

// WaitFor waits until a message on topic satisfies ok, and returns it.
func (w *Watcher) WaitFor(topic string, within time.Duration, ok func(payload string) bool) (Msg, bool) {
	deadline := time.After(within)
	seen := 0
	for {
		msgs := w.Messages()
		for ; seen < len(msgs); seen++ {
			if m := msgs[seen]; m.Topic == topic && ok(m.Payload) {
				return m, true
			}
		}
		select {
		case <-w.notify:
		case <-time.After(20 * time.Millisecond):
		case <-deadline:
			return Msg{}, false
		}
	}
}

// Is matches one exact payload.
func Is(want string) func(string) bool { return func(p string) bool { return p == want } }

// Proxy sits between a client and the broker and can freeze: it then stops
// passing bytes either way while keeping both connections open, like a PC
// that froze or a cable that was pulled without a reset.
type Proxy struct {
	Addr   string
	mu     sync.Mutex
	frozen bool
	cond   *sync.Cond
}

// NewProxy forwards a loopback port to target until the test ends.
func NewProxy(t testing.TB, target string) *Proxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &Proxy{Addr: ln.Addr().String()}
	p.cond = sync.NewCond(&p.mu)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", target)
			if err != nil {
				in.Close()
				continue
			}
			go p.pipe(in, out)
			go p.pipe(out, in)
		}
	}()
	return p
}

func (p *Proxy) pipe(dst, src net.Conn) {
	defer dst.Close()
	defer src.Close()
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		p.mu.Lock()
		for p.frozen {
			p.cond.Wait()
		}
		p.mu.Unlock()
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			if err != io.EOF {
				return
			}
			return
		}
	}
}

// Freeze stops all traffic; Thaw lets it flow again.
func (p *Proxy) Freeze() { p.mu.Lock(); p.frozen = true; p.mu.Unlock() }
func (p *Proxy) Thaw()   { p.mu.Lock(); p.frozen = false; p.cond.Broadcast(); p.mu.Unlock() }
