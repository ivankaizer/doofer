package agent

import (
	"log/slog"
	"sort"
	"time"

	"github.com/ivankaizer/doofer/internal/action"
	"github.com/ivankaizer/doofer/internal/agent/link"
)

// How long approve waits for the retained definitions: until this long
// passes without a new one, at most collectMax in all.
var (
	collectQuiet = 1500 * time.Millisecond
	collectMax   = 5 * time.Second
)

// approveBroker reads the definitions proposed for this PC on the broker
// and asks the person at the PC about each valid one whose current version
// is not approved here. Approvals of keys that are no longer proposed are
// dropped. The running agent picks the file up and republishes the states.
func approveBroker(p Platform, log *slog.Logger, dataDir string, lcfg LinkConfig, s link.Settings, resolve link.Resolver) (approved, skipped, invalid int, err error) {
	got, err := link.Collect(s, resolve, "actions/+/definition", collectQuiet, collectMax)
	if err != nil {
		return 0, 0, 0, err
	}
	approvals, err := loadBrokerApprovals(dataDir)
	if err != nil {
		return 0, 0, 0, err
	}
	keys := make([]string, 0, len(got))
	live := map[string]bool{}
	for suffix := range got {
		if k := keyOf(suffix); action.ValidKey(k) {
			keys = append(keys, k)
			live[k] = true
		}
	}
	sort.Strings(keys)
	for k := range approvals {
		if !live[k] {
			delete(approvals, k)
		}
	}
	for _, key := range keys {
		def, err := parseDefinition(got["actions/"+key+"/definition"])
		if err == nil {
			err = def.Validate()
		}
		if err != nil {
			log.Warn("proposed action is invalid; not offered", "key", key, "err", err)
			invalid++
			continue
		}
		hash := action.KeyedHash(key, def)
		if approvals[key] == hash {
			continue
		}
		text := action.Describe(def) + "\nKey: " + key + "\nFingerprint: " + action.Fingerprint(hash) +
			"\n(Home Assistant shows the same fingerprint.)"
		if !p.Confirm("Approve this action for "+lcfg.Name+"?", text) {
			skipped++
			continue
		}
		approvals[key] = hash // replaces any older version's approval
		if err := saveBrokerApprovals(dataDir, approvals); err != nil {
			return approved, skipped, invalid, err
		}
		log.Info("broker action approved", "key", key, "fingerprint", action.Fingerprint(hash))
		approved++
	}
	return approved, skipped, invalid, saveBrokerApprovals(dataDir, approvals)
}
