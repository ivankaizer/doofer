package agent

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ivankaizer/doofer/internal/agent/link"
)

// maxPasswordBytes bounds what link reads from stdin.
const maxPasswordBytes = 4 << 10

// readPassword takes the first line of r: the broker password, piped in so
// that it is never on the command line (where other programs and the shell
// history could see it).
func readPassword(r io.Reader) (string, error) {
	if r == nil {
		return "", errors.New("no password: pipe it in, e.g.  $p | doofer-agent link …")
	}
	line, err := bufio.NewReader(io.LimitReader(r, maxPasswordBytes)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read the password from stdin: %w", err)
	}
	pw := strings.TrimRight(line, "\r\n")
	if pw == "" {
		return "", errors.New("no password on stdin: pipe it in, e.g.  $p | doofer-agent link …")
	}
	return pw, nil
}

const linkUsage = `doofer-agent link --broker URL --user NAME [--name NAME] [--ca FILE]

The password is read from stdin, so it never appears on the command line.
In Windows PowerShell:

  $p = Read-Host "Broker password" -AsSecureString
  [Net.NetworkCredential]::new("", $p).Password | .\doofer-agent.exe link --broker mqtt://homeassistant.local:1883 --user gaming-pc

--broker   mqtt://host[:port] inside the home network, or mqtts://host[:port] anywhere
--user     the broker user made for this PC
--name     what this PC is called (default: its computer name)
--ca       PEM file with the CA the broker's certificate must chain to (mqtts)`

// cmdLink sets up the broker link: it checks the address and the
// credentials by connecting once, and only then saves them (password
// protected), installs the agent and starts it.
func cmdLink(args []string, p Platform, opts Options) int {
	fs := flag.NewFlagSet("link", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	brokerFlag := fs.String("broker", "", "broker address")
	userFlag := fs.String("user", "", "broker user")
	nameFlag := fs.String("name", "", "computer name")
	caFlag := fs.String("ca", "", "CA file")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *brokerFlag == "" || *userFlag == "" {
		p.Notify(appTitle, linkUsage, true)
		return 2
	}
	if code, stop := refuseElevated(p); stop {
		return code
	}
	fail := func(msg string) int {
		p.Notify(appTitle, "Link failed: "+msg, true)
		return 1
	}
	u, err := link.ParseBroker(*brokerFlag)
	if err != nil {
		p.Notify(appTitle, "Link failed: "+err.Error(), true)
		return 2
	}
	broker := u.Scheme + "://" + u.Host
	var ca []byte
	if *caFlag != "" {
		if u.Scheme != "mqtts" {
			return fail("--ca only goes with an mqtts:// broker")
		}
		if ca, err = os.ReadFile(*caFlag); err != nil {
			return fail("read the CA file: " + err.Error())
		}
	}
	stdin := opts.Stdin
	if stdin == nil {
		stdin = os.Stdin
	}
	password, err := readPassword(stdin)
	if err != nil {
		return fail(err.Error())
	}
	dataDir, err := p.DataDir()
	if err != nil {
		return fail(err.Error())
	}
	log, closer, err := openLog(dataDir, opts.LogLevel)
	if err != nil {
		return fail("can't write the log: " + err.Error())
	}
	defer closer.Close()

	// Linking again keeps the computer id (and the name, unless a new one
	// is given), so the PC stays the same PC for subscribers.
	id, name := link.NewID(), p.Hostname()
	if old, _, err := loadLinkConfig(dataDir, p); err == nil {
		id, name = old.ID, old.Name
	}
	if *nameFlag != "" {
		name = strings.TrimSpace(*nameFlag)
	}
	s := link.Settings{Broker: broker, User: *userFlag, Password: password, CA: ca, ID: id}
	if err := link.Check(s, opts.Resolve); err != nil {
		log.Warn("link: check failed", "broker", broker, "user", *userFlag, "err", err)
		if errors.Is(err, link.ErrBadCredentials) {
			return fail("the broker refused the user name or password. Nothing was saved.")
		}
		return fail("can't connect to " + broker + ": " + err.Error() + ". Nothing was saved.")
	}

	blob, err := p.Protect([]byte(password))
	if err != nil {
		return fail("protecting the password: " + err.Error())
	}
	// A running agent must stop before its binary is replaced and so that
	// it starts again with the new settings.
	if err := p.StopRunning(15 * time.Second); err != nil {
		return fail("stopping the running agent: " + err.Error())
	}
	if err := saveLinkConfig(dataDir, LinkConfig{Broker: broker, User: *userFlag, Password: blob, CA: string(ca), ID: id, Name: name}); err != nil {
		return fail(err.Error())
	}
	exe, err := install(p)
	if err != nil {
		return fail("installing the agent: " + err.Error())
	}
	if err := p.EnableAutostart(exe, []string{"run"}); err != nil {
		return fail("enabling start at sign-in: " + err.Error())
	}
	if err := p.RegisterApp(exe, opts.Version); err != nil {
		log.Warn("register the app", "err", err)
	}
	if err := p.StartDetached(exe, []string{"run"}); err != nil {
		return fail("starting the agent: " + err.Error())
	}
	log.Info("linked", "broker", broker, "user", *userFlag, "id", id, "name", name)
	p.Notify(appTitle, fmt.Sprintf("This PC is linked to %s as “%s” (computer id %s). Doofer now runs in the background and starts when you sign in.",
		broker, name, id), false)
	return 0
}

// cmdUnlink stops the agent, deletes this PC's topics from the broker (best
// effort), forgets the broker and turns off start at sign-in.
func cmdUnlink(p Platform, opts Options) int {
	if code, stop := refuseElevated(p); stop {
		return code
	}
	dataDir, err := p.DataDir()
	if err != nil {
		p.Notify(appTitle, "Unlink failed: "+err.Error(), true)
		return 1
	}
	_, s, err := loadLinkConfig(dataDir, p)
	if errors.Is(err, ErrNotLinked) {
		p.Notify(appTitle, "This PC is not linked to a broker.", false)
		return 0
	}
	if err != nil {
		p.Notify(appTitle, "Unlink failed: "+err.Error(), true)
		return 1
	}
	if err := p.StopRunning(15 * time.Second); err != nil {
		p.Notify(appTitle, "Unlink failed: "+err.Error(), true)
		return 1
	}
	forgotten := link.Forget(s, opts.Resolve)
	if err := removeLinkConfig(dataDir); err != nil {
		p.Notify(appTitle, "Unlink failed: "+err.Error(), true)
		return 1
	}
	if err := p.DisableAutostart(); err != nil {
		p.Notify(appTitle, "Unlinked, but start at sign-in could not be turned off: "+err.Error(), true)
		return 1
	}
	if forgotten != nil {
		p.Notify(appTitle, "Unlinked. The broker could not be reached ("+forgotten.Error()+"), so this PC's topics are still on it.", true)
		return 0
	}
	p.Notify(appTitle, "Unlinked: this PC was removed from the broker.", false)
	return 0
}

// forgetOnBroker deletes this PC's topics from the broker if it is linked;
// for uninstall, so a removed PC doesn't linger offline.
func forgetOnBroker(p Platform, dataDir string, resolve link.Resolver) {
	if _, s, err := loadLinkConfig(dataDir, p); err == nil {
		link.Forget(s, resolve)
	}
}
