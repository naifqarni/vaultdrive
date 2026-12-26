package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"testing"
)

// The direct deploy scripts parse (bash -n), so a broken edit fails here and not on the dev server.
func TestDirectDeployScriptParses(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	for _, f := range []string{"direct/deploy.sh", "direct/remote-golive.sh", "direct/remote-rollback.sh", "direct/remote-db.sh"} {
		if out, err := exec.Command(bash, "-n", f).CombinedOutput(); err != nil {
			t.Errorf("deploy/%s: %v\n%s", f, err, out)
		}
	}
}

// The go-live and rollback scripts do what they say against a stub docker: success and rollback,
// an unhealthy new server, a failure after the server went live, and the database restore, on
// SQLite and, where Postgres's programs are installed, on a throwaway Postgres too.
func TestDirectDeployRemoteScripts(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the server scripts need Linux (flock, GNU sed)")
	}
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("no flock")
	}
	cmd := exec.Command("bash", "direct/test-remote.sh")
	cmd.Env = os.Environ()
	if os.Getenv("PG_BIN") == "" {
		// Debian and Ubuntu (the CI runners) keep initdb and pg_ctl out of PATH: take the newest.
		if bins, _ := filepath.Glob("/usr/lib/postgresql/*/bin/initdb"); len(bins) > 0 {
			sort.Strings(bins)
			cmd.Env = append(cmd.Env, "PG_BIN="+filepath.Dir(bins[len(bins)-1]))
		}
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("deploy/direct/test-remote.sh: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
