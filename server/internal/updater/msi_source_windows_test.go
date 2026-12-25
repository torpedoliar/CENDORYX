//go:build windows

package updater

import (
	"fmt"
	"os"
	"slices"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// The registry layout Windows Installer keeps, rebuilt under a scratch key of the current user.
func TestInstallerSourcesIn(t *testing.T) {
	base := fmt.Sprintf(`Software\cendoryx-test-%d`, os.Getpid())
	dir := `C:\ProgramData\Cendoryx\data\updater-cache`
	var made []string
	set := func(sub string, values map[string]string) {
		t.Helper()
		k, _, err := registry.CreateKey(registry.CURRENT_USER, base+sub, registry.ALL_ACCESS)
		if err != nil {
			t.Fatal(err)
		}
		defer k.Close()
		made = append(made, base+sub)
		for name, v := range values {
			if err := k.SetStringValue(name, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Cleanup(func() {
		slices.Reverse(made)
		for _, key := range made {
			_ = registry.DeleteKey(registry.CURRENT_USER, key)
		}
	})
	set("", nil)
	set(`\A`, nil)
	set(`\A\SourceList`, map[string]string{"PackageName": "last-used.msi", "LastUsedSource": `n;1;C:\PROGRAMDATA\Cendoryx\data\updater-cache\`})
	set(`\B`, nil)
	set(`\B\SourceList`, map[string]string{"PackageName": "listed.msi", "LastUsedSource": `n;1;D:\dvd\`})
	set(`\B\SourceList\Net`, map[string]string{"1": `D:\dvd\`, "2": dir + `\`})
	set(`\C`, nil)
	set(`\C\SourceList`, map[string]string{"PackageName": "elsewhere.msi", "LastUsedSource": `n;1;D:\dvd\`})

	got, err := installerSourcesIn(registry.CURRENT_USER, base, dir)
	slices.Sort(got)
	if err != nil || !slices.Equal(got, []string{"last-used.msi", "listed.msi"}) {
		t.Fatalf("sources = %q, %v", got, err)
	}
	// The real key is readable without elevation, and nothing is installed from a new folder.
	if got, err := installerSources(t.TempDir()); err != nil || len(got) != 0 {
		t.Fatalf("real installer registry: %q, %v", got, err)
	}
}
