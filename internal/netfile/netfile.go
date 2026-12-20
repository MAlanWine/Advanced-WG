// Package netfile reads and writes the declarative network.yaml used by
// `apply` and `export`.
//
// The file has five top-level sections: settings, servers, clients, nodes
// (relay nodes) and inbounds (the server inbound library; see ctl.Network
// for every field and examples/network.yaml for a commented example). The
// semantics, implemented by core.Engine.Apply, are:
//
//   - Servers, clients, nodes and inbounds are matched with existing entries
//     by name (case-insensitive). An entry that does not exist yet is created.
//   - A field that is absent from the file is left unchanged (or takes its
//     default when the entry is created). Applying the same file twice
//     therefore changes nothing the second time.
//   - With --prune, instances, nodes and inbounds that are not in the file
//     are deleted (running instances are stopped first; servers keep their
//     copies of deleted inbounds).
//   - All changes are applied in one transaction: if any entry is invalid,
//     nothing is changed. The order is settings, nodes, inbounds, servers,
//     clients, so a client's chain can name nodes and a server can copy an
//     inbound defined in the same file.
//   - A server's xray.inbound names a library entry to copy ("auto" = the
//     automatic REALITY inbound); xray.inbound_copy holds the copied
//     parameters inline (export writes this form, so a copy survives
//     export/apply unchanged). At most one of the two may be given.
//   - A client's join URL (advwg://...) fills server, api_port, token and
//     fingerprint; fields given explicitly win over the join URL.
//   - A node is either a share link (link:, the entry name overrides the
//     link's name) or explicit fields; explicit fields next to a link
//     override the link's values.
//   - Secrets (tokens, private keys, the TLS certificate and key, the REALITY
//     private key and short ID, the Xray UUID, server peers, node UUID and
//     password, inbound UUID, password/key, REALITY private key and short ID)
//     are only written by `export --include-secrets`. When they are
//     present they are applied, and the public values (WireGuard public key,
//     certificate fingerprint, REALITY public key) are derived from them.
//   - A client's token can also be read from a file (token_file, relative to
//     the YAML file) or an environment variable (token_env). Parse resolves
//     both into token, so the network can be sent to the service.
//   - Relative file paths (settings paths, cert_file / key_file of server
//     inbounds) are relative to the YAML file too; Parse makes them absolute.
//
// Parse rejects unknown fields (with their line number), so typos do not go
// unnoticed.
package netfile

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

// Parse decodes YAML. token_file paths are relative to baseDir; token_env
// is looked up with getenv (nil = os.Getenv). Both are resolved into Token
// and cleared, so the result can be sent to the service. Join URLs are left
// as they are (Apply expands them).
func Parse(b []byte, baseDir string, getenv func(string) string) (*ctl.Network, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	n := &ctl.Network{}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(n); err != nil && !errors.Is(err, io.EOF) {
		return nil, ctl.New(ctl.CodeUsage, i18n.T("invalid network file: ", "网络文件无效：")+yamlMsg(err))
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err == nil {
		return nil, ctl.New(ctl.CodeUsage, i18n.T("invalid network file: only one YAML document is allowed",
			"网络文件无效：只允许一个 YAML 文档"))
	}
	for i := range n.Clients {
		if err := resolveToken(&n.Clients[i], baseDir, getenv); err != nil {
			return nil, err
		}
	}
	resolvePaths(n, baseDir)
	return n, nil
}

// resolvePaths makes the relative file paths of a network (settings paths,
// certificate and key files of server inbounds) relative to baseDir, like
// token_file. Left relative, they would be resolved against the working
// directory of whoever applies the file (for the service: its own).
func resolvePaths(n *ctl.Network, baseDir string) {
	abs := func(p *string) {
		if p == nil {
			return
		}
		v := strings.TrimSpace(*p)
		// "/x" counts as absolute on Windows too (rooted on the current drive)
		if v == "" || filepath.IsAbs(v) || strings.HasPrefix(v, "/") || strings.HasPrefix(v, `\`) {
			return
		}
		joined := filepath.Join(baseDir, v)
		if a, err := filepath.Abs(joined); err == nil {
			joined = a
		}
		*p = joined
	}
	if s := n.Settings; s != nil {
		abs(s.XrayPath)
		abs(s.WGQuickPath)
		abs(s.WGPath)
	}
	for i := range n.Inbounds {
		abs(n.Inbounds[i].CertFile)
		abs(n.Inbounds[i].KeyFile)
	}
	for i := range n.Servers {
		if x := n.Servers[i].Xray; x != nil && x.InboundCopy != nil {
			abs(x.InboundCopy.CertFile)
			abs(x.InboundCopy.KeyFile)
		}
	}
}

// yamlMsg flattens a yaml error ("yaml: line 3: ..." or a TypeError listing
// several problems) into one line.
func yamlMsg(err error) string {
	var te *yaml.TypeError
	if errors.As(err, &te) {
		return strings.Join(te.Errors, "; ")
	}
	return strings.TrimPrefix(err.Error(), "yaml: ")
}

func resolveToken(c *ctl.NetClient, baseDir string, getenv func(string) string) error {
	set := 0
	for _, p := range []*string{c.Token, c.TokenFile, c.TokenEnv} {
		if p != nil {
			set++
		}
	}
	if set > 1 {
		return ctl.Errorf(ctl.CodeUsage, i18n.T("client %q: set only one of token, token_file and token_env",
			"客户端「%s」：token、token_file、token_env 只能设置一个"), c.Name)
	}
	switch {
	case c.TokenFile != nil:
		p := strings.TrimSpace(*c.TokenFile)
		if p == "" {
			return ctl.Errorf(ctl.CodeUsage, i18n.T("client %q: token_file is empty", "客户端「%s」：token_file 为空"), c.Name)
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(baseDir, p)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			code := ctl.CodeGeneral
			if errors.Is(err, os.ErrNotExist) {
				code = ctl.CodeNotFound
			}
			return ctl.Errorf(code, i18n.T("client %q: cannot read token_file: %v", "客户端「%s」：无法读取 token_file：%v"), c.Name, err)
		}
		tok := strings.TrimSpace(string(b))
		if tok == "" {
			return ctl.Errorf(ctl.CodeUsage, i18n.T("client %q: token file %s is empty", "客户端「%s」：令牌文件 %s 为空"), c.Name, p)
		}
		c.Token = &tok
	case c.TokenEnv != nil:
		name := strings.TrimSpace(*c.TokenEnv)
		tok := strings.TrimSpace(getenv(name))
		if name == "" || tok == "" {
			return ctl.Errorf(ctl.CodeUsage, i18n.T("client %q: environment variable %q is not set",
				"客户端「%s」：环境变量 %s 未设置"), c.Name, name)
		}
		c.Token = &tok
	}
	c.TokenFile, c.TokenEnv = nil, nil
	return nil
}

// Load reads and parses a file; token_file paths are relative to the file's
// directory. ("-" = stdin is handled by the caller via Parse.)
func Load(path string) (*ctl.Network, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ctl.Errorf(ctl.CodeNotFound, i18n.T("file not found: %s", "文件不存在：%s"), path)
		}
		return nil, err
	}
	return Parse(b, filepath.Dir(path), os.Getenv)
}

const header = `# Advanced-WG network file (advanced-wg export).
# Apply it with: advanced-wg apply -f <file> [--dry-run] [--prune]
# Entries are matched by name; absent fields are left unchanged.
`

// Marshal encodes a network as YAML (deterministic, 2-space indent) with a
// short header comment.
func Marshal(n *ctl.Network) ([]byte, error) {
	if n == nil {
		n = &ctl.Network{}
	}
	var buf bytes.Buffer
	buf.WriteString(header)
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(n); err != nil {
		return nil, fmt.Errorf("yaml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
