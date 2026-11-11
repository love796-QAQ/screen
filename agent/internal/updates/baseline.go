package updates

import (
	"fmt"
	"os"
)

func installedComponent(name string) (File, bool, error) {
	if !ManagedPath(name) {
		return File{}, false, fmt.Errorf("forbidden component: %s", name)
	}
	data, e := readComponent(targetRoot, name, 128<<20)
	if e != nil {
		return File{}, false, e
	}
	if !data.Exists {
		return File{}, false, nil
	}
	if !ConfigPath(name) && (data.UID != os.Geteuid() || data.Mode.Perm()&0022 != 0) {
		return File{}, false, fmt.Errorf("untrusted component: %s", name)
	}
	return dataRecord(name, data), true, nil
}

// A version interval alone does not prove that a delta applies. The signed
// baseline inventory must match, including components omitted from the payload.
func checkBaseline(m Manifest) error {
	if len(m.Target) == 0 {
		return nil
	}
	var base *Base
	for i := range m.Bases {
		if m.Bases[i].Version == installed() {
			base = &m.Bases[i]
			break
		}
	}
	if len(m.Bases) != 0 && base == nil {
		return fmt.Errorf("此差异包不支持当前已安装版本，请选择对应版本的升级包")
	}
	if base != nil {
		known := map[string]bool{}
		for _, f := range base.Files {
			got, exists, e := installedComponent(f.Path)
			if e != nil {
				return e
			}
			if !ConfigPath(f.Path) && (!exists || got != f) {
				return fmt.Errorf("差异包基础文件不匹配: %s；请使用匹配基础环境的包", f.Path)
			}
			known[f.Path] = true
		}
		paths := append([]string(nil), m.Remove...)
		for _, f := range m.Files {
			paths = append(paths, f.Path)
		}
		for _, p := range paths {
			if known[p] {
				continue
			}
			if _, exists, e := installedComponent(p); e != nil {
				return e
			} else if exists && !ConfigPath(p) {
				return fmt.Errorf("新增或删除的组件与现有文件冲突: %s", p)
			}
		}
	}
	payload := map[string]bool{}
	for _, f := range m.Files {
		payload[f.Path] = true
	}
	for _, f := range m.Target {
		if payload[f.Path] {
			continue
		}
		got, exists, e := installedComponent(f.Path)
		if e != nil {
			return e
		}
		if !ConfigPath(f.Path) && (!exists || got != f) {
			return fmt.Errorf("升级包未包含所需组件: %s", f.Path)
		}
	}
	return nil
}
