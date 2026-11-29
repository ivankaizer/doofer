// Package link is the agent's connection to an MQTT broker: doofer's own
// protocol, with nothing in it that is specific to Home Assistant. It
// announces the computer under doofer/<id>/info, keeps doofer/<id>/status at
// "online" while it is connected (the broker writes "offline" as its last
// will when it is not), reconnects by itself, and carries the messages of
// the protocols built on top of it (see Handle and Publish).
//
// Like the rest of the agent it opens only outbound connections. The
// session is clean, so the broker keeps nothing for the agent while it is
// away and nothing can arrive late.
package link

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"
)

const (
	// Prefix is the first level of every topic.
	Prefix = "doofer"
	// Protocol is the version of the protocol, sent in Info.
	Protocol = 1

	// StatusOnline and StatusOffline are the payloads of doofer/<id>/status.
	StatusOnline  = "online"
	StatusOffline = "offline"

	// KeepAlive: the broker drops a client that is silent for 1.5 times
	// this and then publishes its last will, so a frozen PC shows offline
	// within about 8 s (the requirement is 10 s).
	KeepAlive = 5 * time.Second

	connectTimeout = 10 * time.Second
	publishTimeout = 5 * time.Second
)

var (
	// ErrBadCredentials means the broker refused the user or password.
	ErrBadCredentials = errors.New("the broker refused the user name or password")
	// ErrNotConnected means a publish was attempted while offline.
	ErrNotConnected = errors.New("not connected to the broker")
)

// Settings are what `link` saves: where the broker is and who the agent is
// there. ID is the computer id, made once by NewID.
type Settings struct {
	Broker   string // mqtt://host[:port] or mqtts://host[:port]
	User     string
	Password string
	CA       []byte // PEM; empty: the system's roots
	ID       string
}

// Info is the retained payload of doofer/<id>/info.
type Info struct {
	Protocol int    `json:"protocol"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Hostname string `json:"hostname"`
	Platform string `json:"platform"`
	Arch     string `json:"arch"`
	Version  string `json:"version"`
	// Features lists the protocols this agent speaks on top of the link
	// (e.g. "actions"), so a subscriber can tell an older agent apart.
	Features []string `json:"features"`
}

// NewID makes a computer id: 16 lowercase hex characters (64 random bits).
func NewID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	return hex.EncodeToString(b)
}

// ValidID reports whether id looks like one NewID makes, which also keeps it
// safe as a topic level.
func ValidID(id string) bool {
	if len(id) != 16 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Topic is the full topic of suffix for computer id: doofer/<id>/<suffix>.
func Topic(id, suffix string) string { return Prefix + "/" + id + "/" + suffix }

// ParseBroker checks a broker address and fills in the default port. mqtts
// is allowed anywhere; plain mqtt only to the home network (checked when
// connecting, see dial), because the password travels in clear.
func ParseBroker(raw string) (*url.URL, error) {
	bad := fmt.Errorf("broker address %q must look like mqtt://homeassistant.local:1883 or mqtts://ha.example.com:8883", raw)
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, bad
	}
	var port string
	switch u.Scheme {
	case "mqtt":
		port = "1883"
	case "mqtts":
		port = "8883"
	default:
		return nil, bad
	}
	if u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), port)
	}
	u.Path = ""
	return u, nil
}

// private reports whether ip belongs to the home network: loopback,
// RFC 1918, RFC 4193 (unique local) or link-local.
func private(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

// Resolver looks a host name up. Tests replace it.
type Resolver func(ctx context.Context, host string) ([]net.IP, error)

func defaultResolve(ctx context.Context, host string) ([]net.IP, error) {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, len(addrs))
	for i, a := range addrs {
		ips[i] = a.IP
	}
	return ips, nil
}

// dialer opens the connection to the broker. For plain mqtt it resolves the
// host itself and dials only addresses of the home network, every time, so
// a name that later points elsewhere is refused too. For mqtts it verifies
// the certificate against the system's roots or the given CA.
type dialer struct {
	broker  *url.URL
	ca      []byte
	resolve Resolver
}

func (d dialer) dial(ctx context.Context) (net.Conn, error) {
	host, port := d.broker.Hostname(), d.broker.Port()
	nd := &net.Dialer{Timeout: connectTimeout, KeepAlive: 30 * time.Second}
	if d.broker.Scheme == "mqtt" {
		ips := []net.IP{net.ParseIP(host)}
		if ips[0] == nil {
			var err error
			if ips, err = d.resolve(ctx, host); err != nil {
				return nil, fmt.Errorf("look up %s: %w", host, err)
			}
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("look up %s: no address", host)
		}
		for _, ip := range ips {
			if !private(ip) {
				return nil, fmt.Errorf("%s is %s, outside the home network: plain mqtt:// would send the password in clear; use mqtts://", host, ip)
			}
		}
		var errs []error
		for _, ip := range ips {
			c, err := nd.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), port))
			if err == nil {
				return c, nil
			}
			errs = append(errs, err)
		}
		return nil, errors.Join(errs...)
	}
	cfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if len(d.ca) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(d.ca) {
			return nil, errors.New("the CA file holds no PEM certificate")
		}
		cfg.RootCAs = pool
	}
	td := &tls.Dialer{NetDialer: nd, Config: cfg}
	return td.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
}

// options builds paho's options: our own dialer, clean session, no
// automatic reconnect (Link does that, with backoff and state reporting).
func options(s Settings, clientID string, resolve Resolver, will bool, lost func(error)) (*mqtt.ClientOptions, error) {
	u, err := ParseBroker(s.Broker)
	if err != nil {
		return nil, err
	}
	if !ValidID(s.ID) {
		return nil, fmt.Errorf("computer id %q is not valid", s.ID)
	}
	if resolve == nil {
		resolve = defaultResolve
	}
	d := dialer{broker: u, ca: s.CA, resolve: resolve}
	o := mqtt.NewClientOptions().
		AddBroker("tcp://" + u.Host). // only a label: dial below opens the connection
		SetClientID(clientID).
		SetUsername(s.User).
		SetPassword(s.Password).
		SetCleanSession(true).
		SetKeepAlive(KeepAlive).
		SetPingTimeout(KeepAlive).
		SetConnectTimeout(connectTimeout).
		SetWriteTimeout(publishTimeout).
		SetAutoReconnect(false).
		SetConnectRetry(false).
		SetOrderMatters(false).
		SetCustomOpenConnectionFn(func(*url.URL, mqtt.ClientOptions) (net.Conn, error) {
			ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
			defer cancel()
			return d.dial(ctx)
		})
	if will {
		o.SetWill(Topic(s.ID, "status"), StatusOffline, 1, true)
	}
	if lost != nil {
		o.SetConnectionLostHandler(func(_ mqtt.Client, err error) { lost(err) })
	}
	return o, nil
}

// connect opens a session and waits for the broker's answer.
func connect(o *mqtt.ClientOptions) (mqtt.Client, error) {
	c := mqtt.NewClient(o)
	t := c.Connect()
	if !t.WaitTimeout(connectTimeout + 5*time.Second) {
		c.Disconnect(0)
		return nil, errors.New("the broker did not answer in time")
	}
	if err := t.Error(); err != nil {
		if errors.Is(err, packets.ErrorRefusedBadUsernameOrPassword) || errors.Is(err, packets.ErrorRefusedNotAuthorised) {
			return nil, ErrBadCredentials
		}
		return nil, err
	}
	return c, nil
}

func publish(c mqtt.Client, topic string, retained bool, payload []byte) error {
	t := c.Publish(topic, 1, retained, payload)
	if !t.WaitTimeout(publishTimeout) {
		return fmt.Errorf("publish %s: no answer from the broker", topic)
	}
	if err := t.Error(); err != nil {
		return fmt.Errorf("publish %s: %w", topic, err)
	}
	return nil
}

// Check connects once with s and disconnects, without a last will or any
// message, under a client id of its own so a running agent is not pushed
// off. It is how `link` tells a wrong password or an unreachable broker
// before anything is saved.
func Check(s Settings, resolve Resolver) error {
	o, err := options(s, "doofer-"+s.ID+"-check", resolve, false, nil)
	if err != nil {
		return err
	}
	c, err := connect(o)
	if err != nil {
		return err
	}
	c.Disconnect(250)
	return nil
}

// Forget deletes the computer's retained topics from the broker (an empty
// retained payload removes a retained message), so it disappears for
// subscribers instead of staying offline for ever. It is what `unlink`
// does before it forgets the settings.
func Forget(s Settings, resolve Resolver) error {
	o, err := options(s, "doofer-"+s.ID+"-forget", resolve, false, nil)
	if err != nil {
		return err
	}
	c, err := connect(o)
	if err != nil {
		return err
	}
	defer c.Disconnect(250)
	for _, suffix := range []string{"info", "status"} {
		if err := publish(c, Topic(s.ID, suffix), true, nil); err != nil {
			return err
		}
	}
	return nil
}

// Collect reads the retained messages under doofer/<id>/<filter>: it
// subscribes under a client id of its own and gathers what arrives until
// quiet passes without a new message, or max in all. It returns payloads by
// suffix (the topic after doofer/<id>/); empty payloads are left out.
func Collect(s Settings, resolve Resolver, filter string, quiet, max time.Duration) (map[string][]byte, error) {
	o, err := options(s, "doofer-"+s.ID+"-read", resolve, false, nil)
	if err != nil {
		return nil, err
	}
	c, err := connect(o)
	if err != nil {
		return nil, err
	}
	defer c.Disconnect(250)
	prefix := Topic(s.ID, "")
	var mu sync.Mutex
	got := map[string][]byte{}
	arrived := make(chan struct{}, 1)
	t := c.Subscribe(prefix+filter, 1, func(_ mqtt.Client, m mqtt.Message) {
		if !m.Retained() {
			return
		}
		mu.Lock()
		if len(m.Payload()) == 0 {
			delete(got, strings.TrimPrefix(m.Topic(), prefix))
		} else {
			got[strings.TrimPrefix(m.Topic(), prefix)] = append([]byte(nil), m.Payload()...)
		}
		mu.Unlock()
		select {
		case arrived <- struct{}{}:
		default:
		}
	})
	if !t.WaitTimeout(publishTimeout) {
		return nil, errors.New("subscribe: no answer from the broker")
	}
	if err := t.Error(); err != nil {
		return nil, fmt.Errorf("subscribe: %w", err)
	}
	deadline := time.After(max)
	for {
		select {
		case <-arrived:
			continue
		case <-time.After(quiet):
		case <-deadline:
		}
		break
	}
	mu.Lock()
	defer mu.Unlock()
	out := make(map[string][]byte, len(got))
	for k, v := range got {
		out[k] = v
	}
	return out, nil
}

// Message is one message received on a topic of this computer.
type Message struct {
	Suffix  string // the topic after doofer/<id>/
	Payload []byte
}

// Link keeps the agent connected to the broker until its context ends.
type Link struct {
	Settings Settings
	Info     Info
	Log      *slog.Logger
	// OnState hears every connect (true, nil) and every lost connection or
	// failed attempt (false, the error). Optional; must not block.
	OnState func(connected bool, err error)
	// Resolve looks up the broker's name for plain mqtt (tests).
	Resolve Resolver

	MinBackoff time.Duration // default 1s
	MaxBackoff time.Duration // default 30s

	mu       sync.Mutex
	client   mqtt.Client // nil while offline
	handlers map[string]func(Message)
}

// Handle subscribes to doofer/<id>/<filter> on every connect and hands each
// message to h, which runs on paho's goroutine and must not block for long.
// filter may end in "/#" or contain "+". Call it before Run.
func (l *Link) Handle(filter string, h func(Message)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.handlers == nil {
		l.handlers = map[string]func(Message){}
	}
	l.handlers[filter] = h
}

// Publish sends payload to doofer/<id>/<suffix> with QoS 1 and waits for the
// broker to take it. It fails with ErrNotConnected while offline: there is
// no queue.
func (l *Link) Publish(suffix string, retained bool, payload []byte) error {
	l.mu.Lock()
	c := l.client
	l.mu.Unlock()
	if c == nil || !c.IsConnectionOpen() {
		return ErrNotConnected
	}
	return publish(c, Topic(l.Settings.ID, suffix), retained, payload)
}

// Connected reports whether the link is up right now.
func (l *Link) Connected() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.client != nil && l.client.IsConnectionOpen()
}

func (l *Link) state(connected bool, err error) {
	if l.OnState != nil {
		l.OnState(connected, err)
	}
}

// Run connects, and reconnects with backoff, until ctx ends. On the way out
// it publishes "offline" itself, so a clean exit does not wait for the
// broker to notice. It returns only when ctx ends.
func (l *Link) Run(ctx context.Context) error {
	if l.Log == nil {
		l.Log = slog.New(slog.DiscardHandler)
	}
	if l.MinBackoff <= 0 {
		l.MinBackoff = time.Second
	}
	if l.MaxBackoff <= 0 {
		l.MaxBackoff = 30 * time.Second
	}
	b := backoff{min: l.MinBackoff, max: l.MaxBackoff}
	for {
		started := time.Now()
		err := l.session(ctx)
		if ctx.Err() != nil {
			return nil
		}
		l.state(false, err)
		if time.Since(started) > time.Minute {
			b.reset()
		}
		wait := b.next()
		l.Log.Warn("broker: disconnected", "err", err, "retry_in", wait.Round(time.Millisecond).String())
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

// session is one connection: connect, subscribe, announce, then wait until
// it drops or ctx ends.
func (l *Link) session(ctx context.Context) error {
	lost := make(chan error, 1)
	o, err := options(l.Settings, "doofer-"+l.Settings.ID, l.Resolve, true, func(err error) {
		select {
		case lost <- err:
		default:
		}
	})
	if err != nil {
		return err
	}
	c, err := connect(o)
	if err != nil {
		return err
	}
	defer c.Disconnect(250)

	l.mu.Lock()
	handlers := make(map[string]func(Message), len(l.handlers))
	for f, h := range l.handlers {
		handlers[f] = h
	}
	l.mu.Unlock()
	prefix := Topic(l.Settings.ID, "")
	for filter, h := range handlers {
		h := h
		t := c.Subscribe(prefix+filter, 1, func(_ mqtt.Client, m mqtt.Message) {
			h(Message{Suffix: strings.TrimPrefix(m.Topic(), prefix), Payload: m.Payload()})
		})
		if !t.WaitTimeout(publishTimeout) {
			return fmt.Errorf("subscribe %s: no answer from the broker", filter)
		}
		if err := t.Error(); err != nil {
			return fmt.Errorf("subscribe %s: %w", filter, err)
		}
	}

	info := l.Info
	info.Protocol, info.ID = Protocol, l.Settings.ID
	if info.Features == nil {
		info.Features = []string{}
	}
	body, err := json.Marshal(info)
	if err != nil {
		return err
	}
	// info before online: a subscriber never sees an online PC it knows
	// nothing about.
	if err := publish(c, Topic(l.Settings.ID, "info"), true, body); err != nil {
		return err
	}
	if err := publish(c, Topic(l.Settings.ID, "status"), true, []byte(StatusOnline)); err != nil {
		return err
	}
	l.mu.Lock()
	l.client = c
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.client = nil
		l.mu.Unlock()
	}()
	l.Log.Info("broker: connected", "broker", l.Settings.Broker, "id", l.Settings.ID)
	l.state(true, nil)

	select {
	case err := <-lost:
		if err == nil {
			err = errors.New("connection lost")
		}
		return err
	case <-ctx.Done():
		if err := publish(c, Topic(l.Settings.ID, "status"), true, []byte(StatusOffline)); err != nil {
			l.Log.Warn("broker: could not say offline", "err", err)
		}
		return nil
	}
}
