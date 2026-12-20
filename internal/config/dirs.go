package config

import (
	"os"
	"os/user"
	"path/filepath"
	"runtime"
)

// SystemDirFor is the system-wide data directory used by the service on goos.
func SystemDirFor(goos string) string {
	switch goos {
	case "windows":
		base := os.Getenv("ProgramData")
		if base == "" || runtime.GOOS != "windows" {
			base = `C:\ProgramData`
		}
		return base + `\` + AppName
	case "darwin":
		return "/Library/Application Support/" + AppName
	default:
		return "/var/lib/" + AppName
	}
}

// SystemDir is the system-wide data directory for this OS.
func SystemDir() string { return SystemDirFor(runtime.GOOS) }

// DefaultDir is the default data directory: ADVANCED_WG_HOME if set,
// otherwise the system-wide directory shared with the service.
func DefaultDir() string {
	if d := os.Getenv("ADVANCED_WG_HOME"); d != "" {
		return d
	}
	return SystemDir()
}

// LegacyDir is the per-user directory used by versions before 0.3. When run
// through sudo it points at the invoking user's directory.
func LegacyDir() string {
	if runtime.GOOS != "windows" {
		if su := os.Getenv("SUDO_USER"); su != "" {
			if u, err := user.Lookup(su); err == nil {
				if runtime.GOOS == "darwin" {
					return filepath.Join(u.HomeDir, "Library", "Application Support", AppName)
				}
				return filepath.Join(u.HomeDir, ".config", AppName)
			}
		}
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, AppName)
}

// HasState reports whether dir contains a state.json.
func HasState(dir string) bool {
	if dir == "" {
		return false
	}
	st, err := os.Stat(filepath.Join(dir, "state.json"))
	return err == nil && !st.IsDir()
}
