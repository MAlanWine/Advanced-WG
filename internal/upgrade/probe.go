package upgrade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

// ProbeTimeout bounds `<new binary> version --json`.
const ProbeTimeout = 15 * time.Second

// Probe runs `<path> version --json` directly (never through a shell) and
// parses its output.
func Probe(path string) (*BinaryInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), ProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "version", "--json")
	// English output, and do not read the saved language from a data directory
	cmd.Env = append(os.Environ(), "ADVANCED_WG_LANG=en")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			msg = "timed out"
		}
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return nil, ctl.Errorf(ctl.CodeUsage, i18n.T(
			"the new file does not run as an advanced-wg binary on this system (`version --json` failed: %v %s)",
			"新文件无法在本机作为 advanced-wg 程序运行（`version --json` 失败：%v %s）"), err, msg)
	}
	var bi BinaryInfo
	if json.Unmarshal(bytes.TrimSpace(out), &bi) != nil || bi.Version == "" {
		return nil, ctl.New(ctl.CodeUsage, i18n.T(
			"the new file is not an advanced-wg binary (`version --json` printed no version)",
			"新文件不是 advanced-wg 程序（`version --json` 未输出版本号）"))
	}
	return &bi, nil
}
