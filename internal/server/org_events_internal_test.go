package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every action the server writes to an organization's audit log has a name
// in orgEventNames, so the Activity monitor's Organization tab and its CSV
// list it: an action missing there is kept but shown to nobody but a JSON
// export. Found by reading the code: the routes of auditActions and each
// `action: "..."` an audit record is written with.
func TestOrganizationAuditLogListsEveryAction(t *testing.T) {
	// The organization is gone with it, so nobody reads its log.
	unlisted := map[string]bool{"operator.org_delete": true}
	actions := map[string]bool{}
	for _, a := range auditActions {
		actions[a] = true
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	literal := regexp.MustCompile(`action:\s*"([a-z0-9_]+\.[a-z0-9_.]+)"`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range literal.FindAllStringSubmatch(string(b), -1) {
			actions[m[1]] = true
		}
	}
	for a := range actions {
		if _, ok := orgEventNames[a]; !ok && !unlisted[a] {
			t.Errorf("%s is written to the audit log but has no name in orgEventNames", a)
		}
	}
}
