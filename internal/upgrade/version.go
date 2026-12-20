// Package upgrade implements `advanced-wg upgrade`: replacing the installed
// binary and restarting the service with a handoff, so that WireGuard
// interfaces stay up and only xray is restarted.
//
// Flow (service running):
//
//  1. The CLI sends POST /v1/upgrade {path} to the service.
//  2. The service copies the new file next to the installed binary, runs
//     `<copy> version --json` (version, os/arch, handoff support), replaces
//     the binary keeping <exe>.old, writes the handoff marker
//     <data>/run/upgrade.json and starts the detached helper
//     (`advanced-wg upgrade-helper`, run from the new binary).
//  3. The helper restarts the service through the service manager. The old
//     service sees the marker naming its PID and only stops the control
//     plane (WireGuard interfaces stay up); the new service sees the marker
//     and takes the interfaces over instead of cleaning them up.
//  4. The helper checks the new service (control endpoint, version, every
//     instance running before the upgrade is running and in sync). On
//     failure it restores <exe>.old and restarts once more; the outcome is
//     written to <data>/run/upgrade-result.json.
package upgrade

import (
	"fmt"
	"strconv"
	"strings"

	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

// HandoffProtocol is the handoff protocol this binary implements. It is
// reported by `version --json` ("handoff"); the service only hands over to
// a binary that supports it.
const HandoffProtocol = 1

// Version is a parsed MAJOR.MINOR.PATCH[-PRE] version (an optional leading
// "v" and "+BUILD" metadata are accepted and ignored).
type Version struct {
	Major, Minor, Patch int
	Pre                 string
}

// ParseVersion parses a version string.
func ParseVersion(s string) (Version, error) {
	var v Version
	in := s
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	if i := strings.IndexByte(s, '-'); i >= 0 {
		v.Pre = s[i+1:]
		s = s[:i]
		if v.Pre == "" {
			return Version{}, fmt.Errorf("invalid version %q", in)
		}
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Version{}, fmt.Errorf("invalid version %q (want MAJOR.MINOR.PATCH)", in)
	}
	nums := make([]int, 3)
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || p == "" || (len(p) > 1 && p[0] == '0') {
			return Version{}, fmt.Errorf("invalid version %q", in)
		}
		nums[i] = n
	}
	v.Major, v.Minor, v.Patch = nums[0], nums[1], nums[2]
	return v, nil
}

func (v Version) String() string {
	s := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Pre != "" {
		s += "-" + v.Pre
	}
	return s
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Compare returns -1, 0 or 1. A pre-release sorts before the release
// (1.0.0-rc1 < 1.0.0); pre-release identifiers are compared like SemVer
// (numeric identifiers numerically, others lexically).
func Compare(a, b Version) int {
	if c := cmpInt(a.Major, b.Major); c != 0 {
		return c
	}
	if c := cmpInt(a.Minor, b.Minor); c != 0 {
		return c
	}
	if c := cmpInt(a.Patch, b.Patch); c != 0 {
		return c
	}
	switch {
	case a.Pre == b.Pre:
		return 0
	case a.Pre == "":
		return 1
	case b.Pre == "":
		return -1
	}
	ap, bp := strings.Split(a.Pre, "."), strings.Split(b.Pre, ".")
	for i := 0; i < len(ap) && i < len(bp); i++ {
		an, aerr := strconv.Atoi(ap[i])
		bn, berr := strconv.Atoi(bp[i])
		switch {
		case aerr == nil && berr == nil:
			if c := cmpInt(an, bn); c != 0 {
				return c
			}
		case aerr == nil:
			return -1 // numeric identifiers sort first
		case berr == nil:
			return 1
		default:
			if c := strings.Compare(ap[i], bp[i]); c != 0 {
				return c
			}
		}
	}
	return cmpInt(len(ap), len(bp))
}

// BinaryInfo is the output of `advanced-wg version --json`.
type BinaryInfo struct {
	Version string `json:"version"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	// Handoff is the handoff protocol the binary implements (0 = none:
	// versions before 0.5 cannot be handed over to by the service).
	Handoff int `json:"handoff,omitempty"`
}

// Current describes the running binary.
type Current struct {
	Version string
	OS      string
	Arch    string
}

func usage(en, zh string, a ...any) error {
	return ctl.Errorf(ctl.CodeUsage, i18n.T(en, zh), a...)
}

// CheckCandidate validates the new binary against the running one: its
// version must parse, its platform must match, and it must be newer unless
// force is set. needHandoff requires support of the handoff protocol (the
// service hands its interfaces over to the new binary).
func CheckCandidate(cur Current, nb *BinaryInfo, force, needHandoff bool) error {
	if nb == nil {
		return usage("the new binary did not report its version", "新程序未报告版本号")
	}
	nv, err := ParseVersion(nb.Version)
	if err != nil {
		return usage("the new binary reports an invalid version %q", "新程序报告的版本号无效：%q", nb.Version)
	}
	if nb.OS != cur.OS || nb.Arch != cur.Arch {
		return usage("the new binary is for %s/%s, but this system is %s/%s",
			"新程序适用于 %s/%s，而本机为 %s/%s", nb.OS, nb.Arch, cur.OS, cur.Arch)
	}
	if needHandoff && nb.Handoff < HandoffProtocol {
		return usage("the new binary (version %s) does not support the seamless upgrade handoff: stop the service (advanced-wg service stop), run advanced-wg upgrade again (it then only replaces the file) and start the service",
			"新程序（版本 %s）不支持无缝升级交接：请先停止服务（advanced-wg service stop），再次运行 advanced-wg upgrade（此时只替换文件），然后启动服务", nb.Version)
	}
	cv, err := ParseVersion(cur.Version)
	if err != nil {
		return nil // a development build: any version is acceptable
	}
	switch c := Compare(nv, cv); {
	case c == 0 && !force:
		return usage("the new binary has the same version (%s); add --force to replace it anyway",
			"新程序版本相同（%s）；如仍要替换，请加 --force", nb.Version)
	case c < 0 && !force:
		return usage("the new binary (%s) is older than the running version (%s); add --force to downgrade",
			"新程序版本（%s）低于当前版本（%s）；如需降级，请加 --force", nb.Version, cur.Version)
	}
	return nil
}
