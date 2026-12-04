package watchdog

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Claim: the start script runs no apt-get when sshd and curl are already on the pod, and installs what is missing
// when they are not. The guard is run under sh with stubs for apt-get, sshd and curl on a PATH of their own.
func TestBootInstallsOnlyWhatTheImageLacks(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh is not installed here, so the guard was not run")
	}
	cases := []struct {
		name    string
		present []string
		ssh     bool
		apt     bool
	}{
		{"sshd and curl present", []string{"sshd", "curl"}, true, false},
		{"sshd missing", []string{"curl"}, true, true},
		{"curl missing", []string{"sshd"}, true, true},
		{"curl present, no sshd needed", []string{"curl"}, false, false},
		{"curl missing, no sshd needed", nil, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bin, marker := t.TempDir(), filepath.Join(t.TempDir(), "apt")
			stub := func(name, body string) {
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			stub("apt-get", `echo "$@" >> "$MARKER"`)
			for _, name := range tc.present {
				stub(name, "")
			}
			cmd := exec.Command(sh, "-c", installIfMissing(tc.ssh))
			cmd.Env = append(os.Environ(), "PATH="+filepath.ToSlash(bin), "MARKER="+filepath.ToSlash(marker))
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			got, _ := os.ReadFile(marker)
			if ran := len(got) > 0; ran != tc.apt {
				t.Fatalf("apt-get ran: %v, want %v (%q)", ran, tc.apt, got)
			}
			if tc.apt && tc.ssh != strings.Contains(string(got), "openssh-server") {
				t.Errorf("apt-get installed %q", got)
			}
		})
	}
}
