package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/rsgain"
)

// policyVersion changes when the code that turns catalog state into
// desired master state changes in a way existing files must catch up with.
const policyVersion = 1

// PolicyHash hashes the master-affecting configuration: house rules, path
// rules and replacements, the tag allowlist, art and sidecar policy, and
// analysis settings. Root paths and profiles are left out.
func PolicyHash(cfg *config.Config) string {
	var allow [][]string
	for _, f := range meta.Fields() {
		allow = append(allow, append([]string{f.Name}, f.Tags...))
	}
	doc := struct {
		Version   int
		Policy    config.Policy
		Paths     config.Paths
		Art       config.Art
		Sidecars  config.Sidecars
		Analysis  config.Analysis
		Allowlist [][]string
		Gain      string
	}{policyVersion, cfg.Policy, cfg.Paths, cfg.Art, cfg.Sidecars, cfg.Analysis, allow, rsgain.SettingsKey}
	data, err := json.Marshal(doc)
	if err != nil {
		panic(err) // plain config structs always marshal
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
