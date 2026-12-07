package scripts

import (
	"os"
	"slices"
	"testing"

	"github.com/ahmedturbe/ervin-dev-tools/internal/plat"
	"github.com/ahmedturbe/ervin-dev-tools/internal/testutil"
)

func argv(t *testing.T, command any, folder string) []string {
	t.Helper()
	found, err := ArgvFor(command, folder)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestArgv(t *testing.T) {
	folder := t.TempDir()
	sh := testutil.Write(t, folder, "up.sh", "#!/bin/sh\necho hi\n")
	py := testutil.Write(t, folder, "seed.py", "print(1)")
	if python := Python(); python != "" {
		if got := argv(t, "seed.py", folder); !slices.Equal(got, []string{python, py}) {
			t.Error(got)
		}
	}
	if !plat.Windows {
		if got := argv(t, "up.sh", folder); !slices.Equal(got, []string{"bash", sh}) {
			t.Error(got)
		}
		os.Chmod(sh, 0o755)
		if got := argv(t, "up.sh", folder); !slices.Equal(got, []string{sh}) {
			t.Error(got)
		}
		if got := argv(t, "echo hi", folder); !slices.Equal(got, []string{"sh", "-c", "echo hi"}) {
			t.Error(got)
		}
	}
	if got := argv(t, []any{"a", 1.0}, folder); !slices.Equal(got, []string{"a", "1"}) {
		t.Error(got)
	}
}
