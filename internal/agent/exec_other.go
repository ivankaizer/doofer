//go:build !windows && !linux

package agent

import (
	"fmt"
	"os/exec"

	"github.com/ivankaizer/doofer/internal/action"
)

func (e *Executor) platformPlan(def action.Definition, values map[string]string) (plan, error) {
	return plan{}, fmt.Errorf("actions are not supported on this operating system")
}

func detach(cmd *exec.Cmd)   {}
func killTree(cmd *exec.Cmd) {}
