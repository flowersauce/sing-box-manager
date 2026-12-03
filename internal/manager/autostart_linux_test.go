package manager

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestAutostartLeavesRunningServiceAlone(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	state := filepath.Join(dir, "state")
	t.Setenv("UNIT_STATE", state)
	if err := os.WriteFile(state, []byte("disabled\n"), 0600); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
case "$4" in
 show) read -r enabled < "$UNIT_STATE"
       printf 'LoadState=loaded\nActiveState=active\nSubState=running\nUnitFileState=%s\n' "$enabled";;
 enable|disable) [ "$5" = -- ] && [ "$6" = custom.service ] && [ "$#" = 6 ] || exit 1
       echo "${4}d" > "$UNIT_STATE";;
 *) exit 1;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	b, err := Service("custom.service", "system")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ mode, want string }{{"", "disabled"}, {"on", "enabled"}, {"off", "disabled"}} {
		s, err := Autostart(context.Background(), b, tc.mode, false)
		if err != nil || s.Autostart != tc.want || s.State != "running" {
			t.Fatal(s, err)
		}
	}
}
