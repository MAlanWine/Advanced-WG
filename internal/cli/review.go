package cli

import (
	"bufio"
	"fmt"
	"strings"

	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

// interactive reports whether the command can ask the user (replaceable in tests).
var interactive = func(a *app) bool { return isTerminal(a.env.Stdin) }

// fetchReviewed fetches a client's config. If the server sent significant
// changes, they are applied only after the user agreed: with --yes, or at the
// prompt on a terminal. Otherwise the pending result is returned together
// with an error (exit code 8), and the current config stays in use.
func (a *app) fetchReviewed(c ctl.Controller, id, name string, yes, js bool) (*ctl.FetchResult, error) {
	fr, err := c.FetchClientConfig(a.ctx, id, ctl.FetchOptions{})
	if err != nil || !fr.Pending {
		return fr, err
	}
	diff := strings.Join(ctl.DiffLines(fr.Changes), "\n")
	if !yes {
		ask := !js && interactive(a)
		if !js {
			a.warnf(i18n.T("the server sent a config for %s with significant changes: %s", "服务端为 %s 下发的配置有重大变动：%s"),
				name, strings.Join(ctl.SignificantFields(fr.Changes), ", "))
			a.notef("%s", i18n.T("if you did not expect this, check the server first: it may have been replaced or compromised",
				"如果这不是你预期的变动，请先检查服务端：它可能已被替换或入侵"))
			if !ask {
				fmt.Fprintf(a.env.Stderr, "\n%s\n\n", diff)
			}
		}
		if !ask || !a.askApply(diff) {
			return fr, ctl.Errorf(ctl.CodeConflict, i18n.T(
				"the new config was not applied, the current one stays in use; after reviewing the changes, apply them with: advanced-wg client fetch %s --yes",
				"新配置未应用，继续使用当前配置；查看变动后，可用以下命令应用：advanced-wg client fetch %s --yes"), name)
		}
	} else if !js {
		a.println(diff)
	}
	again, err := c.FetchClientConfig(a.ctx, id, ctl.FetchOptions{Accept: fr.Digest})
	if err != nil {
		return nil, err
	}
	if again.Pending {
		return again, ctl.New(ctl.CodeConflict, i18n.T("the server's config changed again while you were reviewing it; nothing was applied, fetch again",
			"查看期间服务端的配置又发生了变化；未应用任何更改，请重新获取"))
	}
	return again, nil
}

// askApply asks whether to apply the changes; v shows them first.
func (a *app) askApply(diff string) bool {
	in := bufio.NewReader(a.env.Stdin)
	for {
		a.printf("%s", i18n.T("Apply the new config and reconnect? [y = yes / v = view the changes / N = no] ",
			"是否应用新配置并重新连接？[y = 应用 / v = 查看变动 / N = 不应用] "))
		line, err := in.ReadString('\n')
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "y", "yes", "是":
			return true
		case "v", "view", "d", "diff":
			a.printf("\n%s\n\n", diff)
		default:
			return false
		}
		if err != nil {
			return false
		}
	}
}
