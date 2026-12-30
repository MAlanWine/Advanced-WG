package ctl

import (
	"strings"

	"advancedwg/internal/i18n"
)

// FetchOptions control FetchClientConfig.
type FetchOptions struct {
	// Accept is the Digest of a pending FetchResult whose changes the user
	// has reviewed. The config is fetched again and applied only if it still
	// has this digest, so what is applied is exactly what was reviewed.
	Accept string `json:"accept,omitempty"`
}

// FetchResult is the outcome of fetching a client's config.
type FetchResult struct {
	Message     string `json:"message"`
	Address     string `json:"address"`
	Pinned      bool   `json:"pinned"`
	Fingerprint string `json:"fingerprint"`
	// Pending: the config differs significantly from the saved one, so
	// nothing was saved or applied. Fetch again with Accept = Digest to
	// apply it.
	Pending bool   `json:"pending,omitempty"`
	Digest  string `json:"digest,omitempty"`
	// Changes lists what differs from the config saved before (empty on the
	// first fetch).
	Changes []ConfigChange `json:"changes,omitempty"`
}

// ConfigChange is one difference between the saved and a newly received
// config. An empty Old or New means the value is not set.
type ConfigChange struct {
	Field string `json:"field"` // e.g. "server_public_key", "xray.port"
	Old   string `json:"old,omitempty"`
	New   string `json:"new,omitempty"`
	// Secret: the value is a credential; Old and New are left out.
	Secret bool `json:"secret,omitempty"`
	// Significant changes need the user's confirmation.
	Significant bool `json:"significant"`
}

// Label describes the changed field in the active language.
func (c ConfigChange) Label() string {
	switch c.Field {
	case "address":
		return i18n.T("VPN address of this client", "本机 VPN 地址")
	case "server_ip":
		return i18n.T("VPN address of the server", "服务端 VPN 地址")
	case "subnet":
		return i18n.T("subnet routed into the tunnel", "经隧道路由的网段")
	case "server_public_key":
		return i18n.T("server's WireGuard public key", "服务端 WireGuard 公钥")
	case "preshared_key":
		return i18n.T("preshared key", "预共享密钥")
	case "wg_port":
		return i18n.T("server's WireGuard port", "服务端 WireGuard 端口")
	case "xray":
		return i18n.T("Xray transport", "Xray 传输")
	}
	if f, ok := strings.CutPrefix(c.Field, "xray."); ok {
		return i18n.T("Xray parameter ", "Xray 参数 ") + f
	}
	return c.Field
}

// DiffLines renders changes as a diff: a heading per field, then "- old" and
// "+ new" lines.
func DiffLines(changes []ConfigChange) []string {
	value := func(c ConfigChange, v string) string {
		if c.Secret {
			return i18n.T("(hidden)", "（不显示）")
		}
		if v == "" {
			return i18n.T("(not set)", "（未设置）")
		}
		return v
	}
	var out []string
	for i, c := range changes {
		if i > 0 {
			out = append(out, "")
		}
		head := c.Field
		if l := c.Label(); l != c.Field {
			head += "  (" + l + ")"
		}
		out = append(out, "@@ "+head, "- "+value(c, c.Old), "+ "+value(c, c.New))
	}
	return out
}

// SignificantFields lists the labels of the changes that need confirmation.
func SignificantFields(changes []ConfigChange) []string {
	var out []string
	for _, c := range changes {
		if c.Significant {
			out = append(out, c.Label())
		}
	}
	return out
}
