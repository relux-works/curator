package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// Compose without a lock only writes local declarations. It must reject
// credential-bearing HTTP, preserve SSH's routing label on disk, and keep it
// off all three display paths, including a failed remove.
func TestComposeGitAccountsAreNeverDisplayed(t *testing.T) {
	source := writeMachineConfig(t, `{"schema_version":2,"skills_root":"x","projects":{}}`)
	const label = "fixture-account"
	const ssh = "ssh://" + label + "@example.invalid/group/repo"
	const plain = "https://example.invalid/group/another"
	read := func() []byte {
		t.Helper()
		b, e := os.ReadFile(source.Path())
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	run := func(ok bool, expected string, args ...string) {
		t.Helper()
		cmd := append([]string{"profile", "compose", "sample"}, args...)
		source = reloadSource(t, source)
		code, out, err := runProfile(t, source, cmd...)
		report := out + err
		if (code == 0) != ok || strings.Contains(report, label) || !strings.Contains(report, expected) {
			t.Errorf("%s: wrong exit or unsafe diagnostic", args[0])
		}
	}
	run(true, "another", "add", plain, "--tag", "v1")
	run(true, "example.invalid/group/repo", "add", ssh, "--tag", "v1")
	expected := read()
	if !bytes.Contains(expected, []byte(ssh)) || !bytes.Contains(expected, []byte(plain)) {
		t.Fatal("configuration lost a transport declaration")
	}
	run(true, "ssh://example.invalid/group/repo", "list")
	run(false, "userinfo", "add", "https://"+label+"@example.invalid/group/rejected", "--tag", "v1")
	run(false, "no overlay", "remove", "//"+label+"@example.invalid/group/missing")
	if !bytes.Equal(read(), expected) {
		t.Fatal("read-only or refused command changed configuration")
	}
	run(true, "example.invalid/group/repo", "remove", ssh)
	b := read()
	if bytes.Contains(b, []byte(ssh)) || !bytes.Contains(b, []byte(plain)) {
		t.Fatal("remove changed the wrong declaration")
	}
}
