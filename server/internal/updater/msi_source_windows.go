//go:build windows

package updater

import (
	"errors"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// installerSources lists the packages in dir that Windows Installer reads an installed product
// from. An error means it could not be asked, not that there are none.
func installerSources(dir string) ([]string, error) {
	return installerSourcesIn(registry.LOCAL_MACHINE, `SOFTWARE\Classes\Installer\Products`, dir)
}

func installerSourcesIn(root registry.Key, path, dir string) ([]string, error) {
	products, err := registry.OpenKey(root, path, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil, err
	}
	defer products.Close()
	ids, err := products.ReadSubKeyNames(-1)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, id := range ids {
		list, err := registry.OpenKey(products, id+`\SourceList`, registry.QUERY_VALUE)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		name, _, nameErr := list.GetStringValue("PackageName")
		last, _, _ := list.GetStringValue("LastUsedSource") // "n;1;C:\folder\"
		list.Close()
		folders := []string{last}
		if net, err := registry.OpenKey(products, id+`\SourceList\Net`, registry.QUERY_VALUE); err == nil {
			values, _ := net.ReadValueNames(-1)
			for _, v := range values {
				folder, _, _ := net.GetStringValue(v)
				folders = append(folders, folder)
			}
			net.Close()
		}
		for _, folder := range folders {
			folder = folder[strings.LastIndex(folder, ";")+1:]
			if nameErr == nil && folder != "" && strings.EqualFold(filepath.Clean(folder), filepath.Clean(dir)) {
				names = append(names, name)
				break
			}
		}
	}
	return names, nil
}
