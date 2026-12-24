package deploy

import (
	"os/exec"
	"testing"
)

// The direct deploy script parses (bash -n), so a broken edit fails here and not on the dev server.
func TestDirectDeployScriptParses(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	if out, err := exec.Command(bash, "-n", "direct/deploy.sh").CombinedOutput(); err != nil {
		t.Fatalf("deploy/direct/deploy.sh: %v\n%s", err, out)
	}
}
