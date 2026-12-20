package agent

import (
	"errors"

	"github.com/ivankaizer/doofer/internal/action"
)

// approvalsFile is the format of the approvals kept on the PC (see
// brokerApprovalsFile): action key -> approved definition hash. One entry
// per action: a newer approval replaces the old one.
type approvalsFile struct {
	Approvals map[string]string `json:"approvals"`
}

// checkValues validates the values of a run against the approved schema and
// returns them in canonical form.
func checkValues(def action.Definition, given map[string]string) (map[string]string, error) {
	if def.Kind == action.KindWindows {
		return action.ValidateWindowValues(given)
	}
	values, err := action.ValidateValues(def.Params, given)
	if err != nil {
		return nil, err
	}
	// A link must arrive exactly as the PC itself would write it. A
	// controller is expected to send the normalized form; anything else is
	// refused rather than repaired.
	for _, prm := range def.Params {
		if prm.Type == action.ParamURL && given[prm.Name] != values[prm.Name] {
			return nil, errors.New(prm.Name + ": the link is not in its normalized form")
		}
	}
	return values, nil
}
