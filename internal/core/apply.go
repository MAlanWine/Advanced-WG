package core

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"

	"advancedwg/internal/api"
	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/wg"
	"advancedwg/internal/xray"
)

// Change actions and kinds reported by Apply.
const (
	actCreate = "create"
	actUpdate = "update"
	actDelete = "delete"
	actFetch  = "fetch"

	kindSettings = "settings"
	kindNode     = "node"
	kindInbound  = "inbound"
)

// applyPlan is the outcome of running a network file against config data.
type applyPlan struct {
	changes  []ctl.Change
	fetch    []fetchItem        // clients to fetch a config for after the transaction
	removed  []*config.Instance // instances deleted by --prune
	warnings []string
}

type fetchItem struct{ id, name string }

// Apply implements ctl.Controller. See package netfile for the semantics.
//
// Everything is applied in one transaction (all or nothing). The plan is
// computed by running the same code on a copy of the data, so a dry run
// reports exactly what a real run would do.
func (e *Engine) Apply(ctx context.Context, n *ctl.Network, o ctl.ApplyOptions) (*ctl.ApplyResult, error) {
	if n == nil {
		n = &ctl.Network{}
	}
	for _, c := range n.Clients {
		if c.TokenFile != nil || c.TokenEnv != nil {
			return nil, usage(T("client %q: token_file / token_env must be resolved before apply",
				"客户端「%s」：token_file / token_env 必须在 apply 之前解析"), c.Name)
		}
	}
	res := &ctl.ApplyResult{DryRun: o.DryRun, Changes: []ctl.Change{}}

	e.opMu.Lock()
	var plan *applyPlan
	if o.DryRun {
		p, err := applyNetwork(e.Store.Snapshot(), n, o)
		e.opMu.Unlock()
		if err != nil {
			return nil, err
		}
		res.Changes = append(res.Changes, p.changes...)
		res.Warnings = append(res.Warnings, p.warnings...)
		for _, f := range p.fetch {
			res.Changes = append(res.Changes, ctl.Change{Action: actFetch, Kind: string(config.KindClient), Name: f.name})
		}
		return res, nil
	}
	if _, err := e.mutate(func(d *config.Data) error {
		p, err := applyNetwork(d, n, o)
		plan = p
		return err
	}); err != nil {
		e.opMu.Unlock()
		return nil, err
	}
	res.Changes = append(res.Changes, plan.changes...)
	res.Warnings = append(res.Warnings, plan.warnings...)
	if n.Settings != nil && n.Settings.Language != nil && !e.offline() {
		i18n.SetLang(e.Store.Settings().Language) // like UpdateSettings
	}
	// Pruned instances: stop them (same path as DeleteInstance) and remove
	// their generated files. They are no longer in the desired state, so the
	// apply queue leaves them alone.
	for _, in := range plan.removed {
		if !e.offline() {
			if err := e.stopID(in.ID); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf(T("instance %q was deleted but could not be stopped: %v",
					"实例「%s」已删除，但停止失败：%v"), in.Name, err))
			}
		}
		_ = os.Remove(e.wgConfPath(in.Interface))
		_ = os.Remove(e.xrayConfPath(in.ID, ""))
		e.mu.Lock()
		delete(e.logs, in.ID)
		e.mu.Unlock()
	}
	e.opMu.Unlock()

	for _, f := range plan.fetch {
		if _, err := e.FetchClientConfig(ctx, f.id); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf(T("client %q: fetching the config failed: %v",
				"客户端「%s」：获取配置失败：%v"), f.name, err))
			continue
		}
		res.Changes = append(res.Changes, ctl.Change{Action: actFetch, Kind: string(config.KindClient), Name: f.name})
	}
	return res, nil
}

// entryErr prefixes err with the entry it belongs to, keeping its code.
func entryErr(kind, name string, err error) error {
	if err == nil {
		return nil
	}
	return &ctl.Error{Code: ctl.CodeOf(err), Msg: fmt.Sprintf(T("%s %q: %v", "%s「%s」：%v"), kind, name, err), Err: err}
}

func kindLabel(k string) string {
	switch k {
	case string(config.KindServer):
		return T("server", "服务端")
	case string(config.KindClient):
		return T("client", "客户端")
	case kindNode:
		return T("node", "节点")
	case kindInbound:
		return T("server inbound", "服务端入站")
	}
	return k
}

// applyNetwork applies n to d (in place) and returns the resulting plan.
func applyNetwork(d *config.Data, n *ctl.Network, o ctl.ApplyOptions) (*applyPlan, error) {
	before := config.Clone(d)
	if err := checkNetworkNames(n); err != nil {
		return nil, err
	}
	if n.Settings != nil {
		if err := applyNetSettings(d, n.Settings); err != nil {
			return nil, err
		}
	}
	if o.Prune {
		pruneNetwork(d, n)
	}
	plan := &applyPlan{}
	for i := range n.Nodes {
		w, err := applyNetNode(d, &n.Nodes[i])
		if err != nil {
			return nil, entryErr(kindLabel(kindNode), n.Nodes[i].Name, err)
		}
		if w != "" {
			plan.warnings = append(plan.warnings, w)
		}
	}
	for i := range n.Inbounds {
		p, err := applyNetInbound(d, &n.Inbounds[i])
		if err != nil {
			return nil, entryErr(kindLabel(kindInbound), n.Inbounds[i].Name, err)
		}
		for _, w := range InboundWarnings(&p.InboundSpec) {
			plan.warnings = append(plan.warnings, fmt.Sprintf(T("%s %q: %s", "%s「%s」：%s"), kindLabel(kindInbound), p.Name, w))
		}
	}
	for i := range n.Servers {
		if err := applyNetServer(d, &n.Servers[i]); err != nil {
			return nil, entryErr(kindLabel(string(config.KindServer)), n.Servers[i].Name, err)
		}
	}
	for i := range n.Clients {
		c := &n.Clients[i]
		in, err := applyNetClient(d, c)
		if err != nil {
			return nil, entryErr(kindLabel(string(config.KindClient)), c.Name, err)
		}
		if c.Fetch != nil && *c.Fetch && in.Client.Received == nil {
			plan.fetch = append(plan.fetch, fetchItem{id: in.ID, name: in.Name})
		}
	}
	changes, err := diffData(before, d)
	if err != nil {
		return nil, err
	}
	plan.changes = changes
	for _, in := range before.Instances {
		if d.Instance(in.ID) == nil {
			plan.removed = append(plan.removed, in)
		}
	}
	return plan, nil
}

// checkNetworkNames rejects empty and duplicate names in the file.
// Instance names are unique across servers and clients.
func checkNetworkNames(n *ctl.Network) error {
	seen := map[string]bool{}
	check := func(kind, name string) error {
		name = strings.TrimSpace(name)
		if name == "" {
			return usage(T("every %s needs a name", "每个%s都需要名称"), kindLabel(kind))
		}
		k := strings.ToLower(name)
		if seen[k] {
			return usage(T("the name %q is used more than once in the file", "文件中名称「%s」出现了多次"), name)
		}
		seen[k] = true
		return nil
	}
	for _, s := range n.Servers {
		if err := check(string(config.KindServer), s.Name); err != nil {
			return err
		}
	}
	for _, c := range n.Clients {
		if err := check(string(config.KindClient), c.Name); err != nil {
			return err
		}
	}
	seen = map[string]bool{}
	for _, nd := range n.Nodes {
		if err := check(kindNode, nd.Name); err != nil {
			return err
		}
	}
	seen = map[string]bool{}
	for _, p := range n.Inbounds {
		if err := check(kindInbound, p.Name); err != nil {
			return err
		}
	}
	return nil
}

// matchInbound finds the server inbound named name (case-insensitive); nil if none.
func matchInbound(d *config.Data, name string) (*config.InboundProfile, error) {
	var m []*config.InboundProfile
	for _, p := range d.Inbounds {
		if strings.EqualFold(p.Name, strings.TrimSpace(name)) {
			m = append(m, p)
		}
	}
	switch len(m) {
	case 0:
		return nil, nil
	case 1:
		return m[0], nil
	}
	return nil, conflict(T("%d server inbounds are named %q; rename them so that names are unique",
		"有 %d 个服务端入站名为「%s」，请先改名使名称唯一"), len(m), name)
}

// matchInstance finds the instance named name (case-insensitive); nil if none.
func matchInstance(d *config.Data, name string) (*config.Instance, error) {
	var m []*config.Instance
	for _, in := range d.Instances {
		if strings.EqualFold(in.Name, strings.TrimSpace(name)) {
			m = append(m, in)
		}
	}
	switch len(m) {
	case 0:
		return nil, nil
	case 1:
		return m[0], nil
	}
	return nil, conflict(T("%d instances are named %q; rename them so that names are unique",
		"有 %d 个实例名为「%s」，请先改名使名称唯一"), len(m), name)
}

// matchNode finds the node named name (case-insensitive); nil if none.
func matchNode(d *config.Data, name string) (*config.Node, error) {
	var m []*config.Node
	for _, nd := range d.Nodes {
		if strings.EqualFold(nd.Name, strings.TrimSpace(name)) {
			m = append(m, nd)
		}
	}
	switch len(m) {
	case 0:
		return nil, nil
	case 1:
		return m[0], nil
	}
	return nil, conflict(T("%d nodes are named %q; rename them so that names are unique",
		"有 %d 个节点名为「%s」，请先改名使名称唯一"), len(m), name)
}

// pruneNetwork deletes the instances, nodes and server inbounds that are not
// in the file (servers keep their copies of deleted inbounds).
func pruneNetwork(d *config.Data, n *ctl.Network) {
	keepInbound := map[string]bool{}
	for _, p := range n.Inbounds {
		keepInbound[strings.ToLower(strings.TrimSpace(p.Name))] = true
	}
	var dropInbound []string
	for _, p := range d.Inbounds {
		if !keepInbound[strings.ToLower(p.Name)] {
			dropInbound = append(dropInbound, p.ID)
		}
	}
	for _, id := range dropInbound {
		d.RemoveInbound(id)
	}
	keepInst := map[string]bool{}
	for _, s := range n.Servers {
		keepInst[strings.ToLower(strings.TrimSpace(s.Name))] = true
	}
	for _, c := range n.Clients {
		keepInst[strings.ToLower(strings.TrimSpace(c.Name))] = true
	}
	keepNode := map[string]bool{}
	for _, nd := range n.Nodes {
		keepNode[strings.ToLower(strings.TrimSpace(nd.Name))] = true
	}
	var dropInst, dropNode []string
	for _, in := range d.Instances {
		if !keepInst[strings.ToLower(in.Name)] {
			dropInst = append(dropInst, in.ID)
		}
	}
	for _, nd := range d.Nodes {
		if !keepNode[strings.ToLower(nd.Name)] {
			dropNode = append(dropNode, nd.ID)
		}
	}
	for _, id := range dropInst {
		d.RemoveInstance(id)
	}
	for _, id := range dropNode {
		d.RemoveNode(id)
	}
}

// ---------------------------------------------------------------- settings

func applyNetSettings(d *config.Data, s *ctl.NetSettings) error {
	path := func(p *string, cur *string, label string) error {
		if p == nil {
			return nil
		}
		v := cleanPath(strings.TrimSpace(*p))
		if v == *cur {
			return nil
		}
		if v != "" {
			if _, err := os.Stat(v); err != nil {
				return ctl.Errorf(ctl.CodeNotFound, T("%s: file does not exist: %s", "%s：文件不存在: %s"), label, v)
			}
		}
		*cur = v
		return nil
	}
	if err := path(s.XrayPath, &d.Settings.XrayPath, T("xray path", "xray 路径")); err != nil {
		return err
	}
	if err := path(s.WGQuickPath, &d.Settings.WGQuickPath, T("wg-quick path", "wg-quick 路径")); err != nil {
		return err
	}
	if err := path(s.WGPath, &d.Settings.WGPath, T("wg path", "wg 路径")); err != nil {
		return err
	}
	if s.XrayLogLevel != nil {
		lv := strings.ToLower(strings.TrimSpace(*s.XrayLogLevel))
		ok := false
		for _, l := range LogLevels {
			ok = ok || l == lv
		}
		if !ok {
			return usage(T("log level must be one of: %s", "日志级别只能是：%s"), strings.Join(LogLevels, ", "))
		}
		d.Settings.XrayLogLevel = lv
	}
	if s.Language != nil {
		l := strings.ToLower(strings.TrimSpace(*s.Language))
		if l != i18n.EN && l != i18n.ZH {
			return usageMsg(T("language must be en or zh", "语言只能是 en 或 zh"))
		}
		d.Settings.Language = l
	}
	return nil
}

// ---------------------------------------------------------------- nodes

// applyNetNode creates or updates a node; it returns a warning when a share
// link asked for allowInsecure (dropped: Xray removed it).
func applyNetNode(d *config.Data, f *ctl.NetNode) (string, error) {
	cur, err := matchNode(d, f.Name)
	if err != nil {
		return "", err
	}
	var nd *config.Node
	warning := ""
	switch {
	case f.Link != nil:
		nd, err = xray.ParseLink(strings.TrimSpace(*f.Link))
		if err != nil {
			return "", ctl.Wrap(ctl.CodeUsage, err)
		}
		if cur != nil {
			nd.ID = cur.ID
		}
		nd.Name = strings.TrimSpace(f.Name)
		warning = xray.DropInsecure(nd) // imported with verification on, never silently
	case cur != nil:
		nd = config.Clone(cur)
	default:
		nd = &config.Node{ID: config.NewID()}
	}
	setStr := func(dst *string, p *string) {
		if p != nil {
			*dst = strings.TrimSpace(*p)
		}
	}
	setStr(&nd.Protocol, f.Protocol)
	nd.Protocol = strings.ToLower(nd.Protocol)
	setStr(&nd.Address, f.Address)
	if f.Port != nil {
		nd.Port = *f.Port
	}
	setStr(&nd.UUID, f.UUID)
	if f.Password != nil {
		nd.Password = *f.Password // passwords are taken verbatim
	}
	setStr(&nd.Username, f.Username)
	setStr(&nd.Method, f.Method)
	if f.AlterID != nil {
		nd.AlterID = *f.AlterID
	}
	setStr(&nd.Flow, f.Flow)
	setStr(&nd.Network, f.Network)
	setStr(&nd.HeaderType, f.HeaderType)
	nd.HeaderType = strings.ToLower(nd.HeaderType)
	setStr(&nd.Security, f.Security)
	setStr(&nd.SNI, f.SNI)
	setStr(&nd.ALPN, f.ALPN)
	setStr(&nd.Fingerprint, f.Fingerprint)
	setStr(&nd.PinCertSHA256, f.PinCertSHA256)
	setStr(&nd.PublicKey, f.PublicKey)
	setStr(&nd.ShortID, f.ShortID)
	setStr(&nd.SpiderX, f.SpiderX)
	setStr(&nd.Path, f.Path)
	setStr(&nd.Host, f.Host)
	if f.AllowInsecure != nil {
		nd.AllowInsecure = *f.AllowInsecure
	}
	nd.Name = strings.TrimSpace(f.Name)
	if err := normalizeNode(nd); err != nil {
		return "", err
	}
	if err := ValidateNode(nd); err != nil {
		return "", err
	}
	if cur != nil {
		*cur = *nd
	} else {
		d.Nodes = append(d.Nodes, nd)
	}
	return warning, nil
}

// ---------------------------------------------------------------- server inbounds

// applyNetInboundSpec copies the fields given in f into s.
func applyNetInboundSpec(s *config.InboundSpec, f *ctl.NetInboundSpec) {
	setStr := func(dst *string, p *string) {
		if p != nil {
			*dst = strings.TrimSpace(*p)
		}
	}
	setInt := func(dst *int, p *int) {
		if p != nil {
			*dst = *p
		}
	}
	setStr(&s.Protocol, f.Protocol)
	setInt(&s.Port, f.Port)
	setStr(&s.UUID, f.UUID)
	if f.Password != nil {
		s.Password = *f.Password // passwords are taken verbatim
	}
	setStr(&s.Method, f.Method)
	setStr(&s.Network, f.Network)
	setStr(&s.Path, f.Path)
	setStr(&s.Host, f.Host)
	setStr(&s.Security, f.Security)
	setStr(&s.CertFile, f.CertFile)
	setStr(&s.KeyFile, f.KeyFile)
	setStr(&s.ALPN, f.ALPN)
	if f.PinCert != nil {
		s.PinCert = *f.PinCert
	}
	setStr(&s.RealityPrivateKey, f.RealityPrivateKey)
	setStr(&s.RealityDest, f.RealityDest)
	setStr(&s.RealityServerNames, f.RealityServerNames)
	setStr(&s.RealityShortID, f.RealityShortID)
	setStr(&s.ConnectAddress, f.ConnectAddress)
	setInt(&s.ConnectPort, f.ConnectPort)
	setStr(&s.SNI, f.SNI)
	setStr(&s.Fingerprint, f.Fingerprint)
}

// applyNetInbound creates or updates a server inbound library entry.
func applyNetInbound(d *config.Data, f *ctl.NetInbound) (*config.InboundProfile, error) {
	cur, err := matchInbound(d, f.Name)
	if err != nil {
		return nil, err
	}
	p := &config.InboundProfile{ID: config.NewID()}
	if cur != nil {
		p = config.Clone(cur)
	}
	applyNetInboundSpec(&p.InboundSpec, &f.NetInboundSpec)
	p.Name = strings.TrimSpace(f.Name)
	if err := xray.NormalizeInbound(&p.InboundSpec); err != nil {
		return nil, ctl.Wrap(ctl.CodeUsage, err)
	}
	if err := checkInboundName(d, p); err != nil {
		return nil, err
	}
	if cur != nil {
		*cur = *p
		return cur, nil
	}
	d.Inbounds = append(d.Inbounds, p)
	return p, nil
}

// applyInboundCopy sets a server's copied inbound from inline parameters
// (fields not given keep their current values; missing secrets of a new
// copy are generated).
func applyInboundCopy(sc *config.ServerConfig, c *ctl.NetInboundCopy) error {
	if c.Port != nil {
		return usageMsg(T("xray.inbound_copy has no port: the server's Xray port is xray.port",
			"xray.inbound_copy 没有 port：服务端的 Xray 端口是 xray.port"))
	}
	var spec config.InboundSpec
	if sc.XrayInbound != nil {
		spec = *sc.XrayInbound
	}
	applyNetInboundSpec(&spec, &c.NetInboundSpec)
	if err := xray.NormalizeInbound(&spec); err != nil {
		return usage(T("xray.inbound_copy: %v", "xray.inbound_copy：%v"), err)
	}
	sc.XrayInbound = &spec
	if c.From != nil {
		sc.XrayInboundFrom = strings.TrimSpace(*c.From)
	}
	return nil
}

// ---------------------------------------------------------------- servers

func applyNetServer(d *config.Data, f *ctl.NetServer) error {
	in, err := matchInstance(d, f.Name)
	if err != nil {
		return err
	}
	isNew := in == nil
	if isNew {
		if in, err = NewServerInstance(); err != nil {
			return err
		}
	} else if in.Kind != config.KindServer {
		return conflict(T("an instance named %q exists but it is not a server", "已存在名为「%s」的实例，但它不是服务端"), in.Name)
	}
	sc := in.Server
	o := ctl.ServerOptions{
		Name: ctl.Ptr(strings.TrimSpace(f.Name)), Interface: f.Interface, APIPort: f.APIPort, WGPort: f.WGPort,
		Subnet: f.Subnet, MTU: f.MTU, AutoStart: f.AutoStart,
	}
	var inline func(sc *config.ServerConfig) error
	if x := f.Xray; x != nil {
		o.XrayEnabled, o.XrayPort, o.XraySecurity, o.RealityDest, o.RealitySNI = x.Enabled, x.Port, x.Security, x.RealityDest, x.RealitySNI
		if x.Inbound != nil && x.InboundCopy != nil {
			return usageMsg(T("give either xray.inbound (a library entry to copy) or xray.inbound_copy (inline parameters), not both",
				"xray.inbound（复制入站库条目）与 xray.inbound_copy（内联参数）只能给出一个"))
		}
		o.Inbound = x.Inbound
		if c := x.InboundCopy; c != nil {
			inline = func(sc *config.ServerConfig) error { return applyInboundCopy(sc, c) }
		}
	}
	// Peers given in the file replace the current list; they are checked
	// against the (possibly new) subnet below, so take them out first.
	var oldPeers []config.Peer
	if f.Peers != nil {
		oldPeers, sc.Peers = sc.Peers, nil
	}
	if err := applyServerOptionsWith(d, in, o, inline); err != nil {
		return err
	}
	if err := applyServerSecrets(sc, f); err != nil {
		return err
	}
	if f.Peers != nil {
		peers, err := checkPeers(sc.Subnet, *f.Peers, oldPeers)
		if err != nil {
			return err
		}
		sc.Peers = peers
	}
	if isNew {
		allocAPIPort(d, in)
		d.Instances = append(d.Instances, in)
	}
	return nil
}

// applyServerSecrets applies and validates the secret fields of a server and
// derives the public values from them.
func applyServerSecrets(sc *config.ServerConfig, f *ctl.NetServer) error {
	if f.Token != nil {
		tok := strings.TrimSpace(*f.Token)
		if tok == "" {
			return usageMsg(T("token must not be empty", "令牌不能为空"))
		}
		sc.Token = tok
	}
	if f.PrivateKey != nil {
		priv := strings.TrimSpace(*f.PrivateKey)
		pub, err := wg.PublicKey(priv)
		if err != nil {
			return usageMsg(T("invalid WireGuard private key", "无效的 WireGuard 私钥"))
		}
		sc.PrivateKey, sc.PublicKey = priv, pub
	}
	if f.TLSCert != nil || f.TLSKey != nil {
		cert, key := sc.TLSCert, sc.TLSKey
		if f.TLSCert != nil {
			cert = *f.TLSCert
		}
		if f.TLSKey != nil {
			key = *f.TLSKey
		}
		if _, err := tls.X509KeyPair([]byte(cert), []byte(key)); err != nil {
			return usage(T("invalid TLS certificate or key (they must be PEM and belong together): %v",
				"TLS 证书或私钥无效（需为 PEM 且相互匹配）：%v"), err)
		}
		fp, err := api.FingerprintFromPEM(cert)
		if err != nil {
			return usage(T("invalid TLS certificate: %v", "TLS 证书无效：%v"), err)
		}
		sc.TLSCert, sc.TLSKey, sc.Fingerprint = cert, key, fp
	}
	if f.XrayUUID != nil {
		id := strings.TrimSpace(*f.XrayUUID)
		if !validXrayID(id) {
			return usageMsg(T("invalid Xray UUID", "无效的 Xray UUID"))
		}
		sc.XrayUUID = id
	}
	if f.RealityPrivateKey != nil {
		priv := strings.TrimSpace(*f.RealityPrivateKey)
		pub, err := xray.RealityPublicKey(priv)
		if err != nil {
			return ctl.Wrap(ctl.CodeUsage, err)
		}
		sc.RealityPrivateKey, sc.RealityPublicKey = priv, pub
	}
	if f.RealityShortID != nil {
		sid := strings.ToLower(strings.TrimSpace(*f.RealityShortID))
		if _, err := hex.DecodeString(sid); err != nil || len(sid) > 16 {
			return usageMsg(T("REALITY short ID must be hex with an even length of at most 16 characters",
				"REALITY short ID 需为偶数长度、最多 16 位的十六进制"))
		}
		sc.RealityShortID = sid
	}
	return nil
}

// validXrayID accepts a UUID, or (like xray) a short string of 1-30 bytes
// that xray maps to a UUID.
func validXrayID(s string) bool { return xray.ValidID(s) }

// checkPeers validates the peers given in a file. Runtime details the file
// does not carry (last seen, remote address, creation time) are kept from the
// current peer with the same public key.
func checkPeers(subnet string, peers, old []config.Peer) ([]config.Peer, error) {
	pfx, err := ValidateSubnet(subnet)
	if err != nil {
		return nil, ctl.Wrap(ctl.CodeUsage, err)
	}
	byKey := map[string]config.Peer{}
	for _, p := range old {
		byKey[p.PublicKey] = p
	}
	out := make([]config.Peer, 0, len(peers))
	keys, ips := map[string]bool{}, map[string]bool{}
	for _, p := range peers {
		p.Name = strings.TrimSpace(p.Name)
		p.PublicKey = strings.TrimSpace(p.PublicKey)
		p.PresharedKey = strings.TrimSpace(p.PresharedKey)
		p.IP = strings.TrimSpace(p.IP)
		label := p.Name
		if label == "" {
			label = p.IP
		}
		if !wg.ValidKey(p.PublicKey) {
			return nil, usage(T("peer %q: invalid public key", "客户端「%s」：公钥无效"), label)
		}
		if p.PresharedKey != "" && !wg.ValidKey(p.PresharedKey) {
			return nil, usage(T("peer %q: invalid preshared key", "客户端「%s」：预共享密钥无效"), label)
		}
		ip, err := netip.ParseAddr(p.IP)
		if err != nil || !pfx.Contains(ip) || ip == serverAddr(pfx) || ip == pfx.Addr() || !pfx.Contains(ip.Next()) {
			return nil, usage(T("peer %q: IP %q is not a client address in %s", "客户端「%s」：IP「%s」不是 %s 中的客户端地址"), label, p.IP, pfx)
		}
		p.IP = ip.String()
		if keys[p.PublicKey] {
			return nil, conflict(T("peer %q: duplicate public key", "客户端「%s」：公钥重复"), label)
		}
		if ips[p.IP] {
			return nil, conflict(T("peer %q: duplicate IP %s", "客户端「%s」：IP %s 重复"), label, p.IP)
		}
		keys[p.PublicKey], ips[p.IP] = true, true
		if o, ok := byKey[p.PublicKey]; ok {
			if p.CreatedAt.IsZero() {
				p.CreatedAt = o.CreatedAt
			}
			if p.LastSeen.IsZero() {
				p.LastSeen = o.LastSeen
			}
			if p.RemoteAddr == "" {
				p.RemoteAddr = o.RemoteAddr
			}
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		out = nil
	}
	return out, nil
}

// ---------------------------------------------------------------- clients

func applyNetClient(d *config.Data, f *ctl.NetClient) (*config.Instance, error) {
	in, err := matchInstance(d, f.Name)
	if err != nil {
		return nil, err
	}
	isNew := in == nil
	if isNew {
		if in, err = NewClientInstance(); err != nil {
			return nil, err
		}
	} else if in.Kind != config.KindClient {
		return nil, conflict(T("an instance named %q exists but it is not a client", "已存在名为「%s」的实例，但它不是客户端"), in.Name)
	}
	o := ctl.ClientOptions{
		Name: ctl.Ptr(strings.TrimSpace(f.Name)), Interface: f.Interface, ServerHost: f.Server, APIPort: f.APIPort,
		Token: f.Token, Fingerprint: f.Fingerprint, Mode: f.Mode, LocalPort: f.LocalPort, Chain: f.Chain, AutoStart: f.AutoStart,
	}
	if f.Join != nil {
		j, err := ctl.ParseJoin(*f.Join)
		if err != nil {
			return nil, err
		}
		if o.ServerHost == nil {
			o.ServerHost = &j.Host
		}
		if o.APIPort == nil {
			o.APIPort = &j.Port
		}
		if o.Token == nil {
			o.Token = &j.Token
		}
		if o.Fingerprint == nil && j.Fingerprint != "" {
			o.Fingerprint = &j.Fingerprint
		}
	}
	if err := applyClientOptions(d, in, o, isNew); err != nil {
		return nil, err
	}
	if f.PrivateKey != nil {
		priv := strings.TrimSpace(*f.PrivateKey)
		pub, err := wg.PublicKey(priv)
		if err != nil {
			return nil, usageMsg(T("invalid WireGuard private key", "无效的 WireGuard 私钥"))
		}
		if priv != in.Client.PrivateKey {
			in.Client.PrivateKey, in.Client.PublicKey = priv, pub
			in.Client.Received = nil // the server knows the old key: fetch again
		}
	}
	if isNew {
		allocAPIPort(d, in)
		d.Instances = append(d.Instances, in)
	}
	return in, nil
}

// ---------------------------------------------------------------- views

func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func optInt(v int) *int {
	if v == 0 {
		return nil
	}
	return &v
}

// netSettingsView renders the settings. Empty paths (= auto-detect) are left
// out on purpose: an export is also used to move a server to another machine,
// and applying it there must not reset that machine's own custom paths.
func netSettingsView(s config.Settings) *ctl.NetSettings {
	return &ctl.NetSettings{
		XrayPath: optStr(s.XrayPath), WGQuickPath: optStr(s.WGQuickPath), WGPath: optStr(s.WGPath),
		XrayLogLevel: optStr(s.XrayLogLevel), Language: optStr(s.Language),
	}
}

func netServerView(in *config.Instance, secrets bool) ctl.NetServer {
	sc := in.Server
	v := ctl.NetServer{
		Name: in.Name, Interface: ctl.Ptr(in.Interface), APIPort: ctl.Ptr(sc.APIPort), WGPort: ctl.Ptr(sc.WGPort),
		Subnet: ctl.Ptr(sc.Subnet), MTU: ctl.Ptr(sc.MTU), AutoStart: ctl.Ptr(in.AutoStart),
		Xray: &ctl.NetServerXray{
			Enabled: ctl.Ptr(sc.XrayEnabled), Port: ctl.Ptr(sc.XrayPort), Security: optStr(sc.XraySecurity),
			RealityDest: optStr(sc.RealityDest), RealitySNI: optStr(sc.RealitySNI),
		},
	}
	if secrets {
		v.Token, v.PrivateKey = optStr(sc.Token), optStr(sc.PrivateKey)
		v.TLSCert, v.TLSKey = optStr(sc.TLSCert), optStr(sc.TLSKey)
		v.XrayUUID = optStr(sc.XrayUUID)
		v.RealityPrivateKey, v.RealityShortID = optStr(sc.RealityPrivateKey), optStr(sc.RealityShortID)
		peers := append([]config.Peer{}, sc.Peers...)
		v.Peers = &peers
	}
	if sc.XrayInbound != nil {
		v.Xray.InboundCopy = &ctl.NetInboundCopy{From: optStr(sc.XrayInboundFrom), NetInboundSpec: netInboundSpecView(sc.XrayInbound, secrets)}
		v.Xray.InboundCopy.Port = nil // a copy has no port of its own (that is xray.port)
	}
	return v
}

// optField is the value of a field for export: always written when it
// applies to the entry's variant (protocol / transport / security layer),
// also when empty, so that applying an export restores the entry completely;
// otherwise only when set.
func optField(v string, applies bool) *string {
	if applies {
		return ctl.Ptr(v)
	}
	return optStr(v)
}

func oneOf(v string, set ...string) bool { return slices.Contains(set, v) }

// netInboundSpecView renders a server inbound spec; the secrets (UUID,
// password, REALITY private key and short ID) only with secrets. Every field
// that applies to its protocol, transport and security layer is written,
// also when empty or zero (port and connect_port 0 = the server's port,
// pin_cert false = no pin), so that applying an export restores it instead
// of leaving a value that was changed since in place. NormalizeInbound
// clears the fields that do not apply.
func netInboundSpecView(s *config.InboundSpec, secrets bool) ctl.NetInboundSpec {
	tls, reality := s.Security == "tls", s.Security == "reality"
	pathy, hosty := oneOf(s.Network, "ws", "httpupgrade", "xhttp", "grpc"), oneOf(s.Network, "ws", "httpupgrade", "xhttp")
	v := ctl.NetInboundSpec{
		Protocol: optField(s.Protocol, true), Port: ctl.Ptr(s.Port), Method: optField(s.Method, s.Protocol == "shadowsocks"),
		Network: optField(s.Network, true), Path: optField(s.Path, pathy), Host: optField(s.Host, hosty),
		Security: optField(s.Security, true), CertFile: optField(s.CertFile, tls), KeyFile: optField(s.KeyFile, tls),
		ALPN: optField(s.ALPN, tls), RealityDest: optField(s.RealityDest, reality),
		RealityServerNames: optField(s.RealityServerNames, reality), ConnectAddress: optField(s.ConnectAddress, true),
		ConnectPort: ctl.Ptr(s.ConnectPort), SNI: optField(s.SNI, tls || reality), Fingerprint: optField(s.Fingerprint, tls || reality),
	}
	if s.PinCert || tls {
		v.PinCert = ctl.Ptr(s.PinCert)
	}
	if secrets {
		v.UUID = optField(s.UUID, oneOf(s.Protocol, "vless", "vmess"))
		v.Password = optField(s.Password, oneOf(s.Protocol, "trojan", "shadowsocks"))
		v.RealityPrivateKey, v.RealityShortID = optField(s.RealityPrivateKey, reality), optField(s.RealityShortID, reality)
	}
	return v
}

func netInboundView(p *config.InboundProfile, secrets bool) ctl.NetInbound {
	return ctl.NetInbound{Name: p.Name, NetInboundSpec: netInboundSpecView(&p.InboundSpec, secrets)}
}

// netClientView renders a client. chain maps a node ID to how it is written
// (its name for export, the ID itself for diffs); ok=false skips the node.
// An empty fingerprint (= trust and pin on the next fetch) is left out on
// purpose: writing it would make applying an older export drop the pin the
// client has made since, i.e. weaken its server authentication.
func netClientView(in *config.Instance, secrets bool, chain func(id string) (string, bool)) ctl.NetClient {
	cc := in.Client
	v := ctl.NetClient{
		Name: in.Name, Interface: ctl.Ptr(in.Interface), Server: optStr(cc.ServerHost), APIPort: ctl.Ptr(cc.APIPort),
		Fingerprint: optStr(cc.Fingerprint), Mode: optStr(string(cc.Mode)), LocalPort: ctl.Ptr(cc.LocalPort),
		AutoStart: ctl.Ptr(in.AutoStart),
	}
	// The chain is always written ([] = no relay chain), so that applying an
	// export also clears a chain that was set since.
	names := []string{}
	for _, id := range cc.Chain {
		if s, ok := chain(id); ok {
			names = append(names, s)
		}
	}
	v.Chain = &names
	if secrets {
		v.Token, v.PrivateKey = optStr(cc.Token), optStr(cc.PrivateKey)
	}
	return v
}

// netNodeView renders a node. Every field that applies to its protocol,
// transport and security layer is written, also when empty or zero (an
// alterId of 0, no SNI ...), so that applying an export restores the node
// completely; a field that does not apply is written only when set (a share
// link or network.yaml may have set it, and it is kept). allow_insecure is
// never written: Xray removed it (see pin_cert_sha256).
func netNodeView(n *config.Node, secrets bool) ctl.NetNode {
	network, security := n.Network, n.Security
	if network == "" || network == "raw" {
		network = "tcp"
	}
	tls, reality := security == "tls", security == "reality"
	httpHeader := network == "tcp" && n.HeaderType == "http"
	v := ctl.NetNode{
		Name: n.Name, Protocol: optField(n.Protocol, true), Address: optField(n.Address, true), Port: ctl.Ptr(n.Port),
		Username: optField(n.Username, oneOf(n.Protocol, "socks", "http")), Method: optField(n.Method, oneOf(n.Protocol, "vmess", "shadowsocks")),
		AlterID: optInt(n.AlterID), Flow: optField(n.Flow, n.Protocol == "vless"),
		Network: optField(n.Network, true), HeaderType: optField(n.HeaderType, network == "tcp"), Security: optField(n.Security, true),
		SNI: optField(n.SNI, tls || reality), ALPN: optField(n.ALPN, tls), Fingerprint: optField(n.Fingerprint, tls || reality),
		PinCertSHA256: optField(n.PinCertSHA256, tls),
		PublicKey:     optField(n.PublicKey, reality), ShortID: optField(n.ShortID, reality), SpiderX: optField(n.SpiderX, reality),
		Path: optField(n.Path, oneOf(network, "ws", "httpupgrade", "xhttp", "grpc") || httpHeader),
		Host: optField(n.Host, oneOf(network, "ws", "httpupgrade", "xhttp") || httpHeader),
	}
	if n.Protocol == "vmess" {
		v.AlterID = ctl.Ptr(n.AlterID)
	}
	if secrets {
		v.UUID = optField(n.UUID, oneOf(n.Protocol, "vless", "vmess"))
		v.Password = optField(n.Password, oneOf(n.Protocol, "trojan", "shadowsocks", "socks", "http"))
	}
	return v
}

// ---------------------------------------------------------------- diff

// diffFields returns the yaml names of the fields that differ between two
// values of the same struct type (nested struct pointers as "a.b").
func diffFields(prefix string, a, b reflect.Value) []string {
	var out []string
	t := a.Type()
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		name, opts, _ := strings.Cut(sf.Tag.Get("yaml"), ",")
		fa, fb := a.Field(i), b.Field(i)
		if sf.Anonymous && sf.Type.Kind() == reflect.Struct && strings.Contains(opts, "inline") {
			out = append(out, diffFields(prefix, fa, fb)...)
			continue
		}
		if name == "" || name == "-" {
			continue
		}
		if sf.Type.Kind() == reflect.Pointer && sf.Type.Elem().Kind() == reflect.Struct {
			za, zb := reflect.New(sf.Type.Elem()).Elem(), reflect.New(sf.Type.Elem()).Elem()
			if !fa.IsNil() {
				za = fa.Elem()
			}
			if !fb.IsNil() {
				zb = fb.Elem()
			}
			out = append(out, diffFields(prefix+name+".", za, zb)...)
			continue
		}
		ja, _ := json.Marshal(fa.Interface())
		jb, _ := json.Marshal(fb.Interface())
		if string(ja) != string(jb) {
			out = append(out, prefix+name)
		}
	}
	return out
}

func diff[T any](a, b T) []string {
	return diffFields("", reflect.ValueOf(a), reflect.ValueOf(b))
}

// diffData lists the changes between two versions of the data, in apply
// order: settings, deletions, nodes, server inbounds, servers, clients.
func diffData(before, after *config.Data) ([]ctl.Change, error) {
	changes := []ctl.Change{}
	if f := diff(*netSettingsView(before.Settings), *netSettingsView(after.Settings)); len(f) > 0 {
		changes = append(changes, ctl.Change{Action: actUpdate, Kind: kindSettings, Name: kindSettings, Fields: f})
	}
	for _, n := range before.Nodes {
		if after.Node(n.ID) == nil {
			changes = append(changes, ctl.Change{Action: actDelete, Kind: kindNode, Name: n.Name})
		}
	}
	for _, p := range before.Inbounds {
		if after.Inbound(p.ID) == nil {
			changes = append(changes, ctl.Change{Action: actDelete, Kind: kindInbound, Name: p.Name})
		}
	}
	for _, in := range before.Instances {
		if after.Instance(in.ID) == nil {
			changes = append(changes, ctl.Change{Action: actDelete, Kind: string(in.Kind), Name: in.Name})
		}
	}
	for _, n := range after.Nodes {
		old := before.Node(n.ID)
		if old == nil {
			changes = append(changes, ctl.Change{Action: actCreate, Kind: kindNode, Name: n.Name})
		} else {
			f := diff(netNodeView(old, true), netNodeView(n, true))
			if old.AllowInsecure != n.AllowInsecure { // not in the view (never exported)
				f = append(f, "allow_insecure")
			}
			if len(f) > 0 {
				changes = append(changes, ctl.Change{Action: actUpdate, Kind: kindNode, Name: n.Name, Fields: f})
			}
		}
	}
	for _, p := range after.Inbounds {
		old := before.Inbound(p.ID)
		if old == nil {
			changes = append(changes, ctl.Change{Action: actCreate, Kind: kindInbound, Name: p.Name})
		} else if f := diff(netInboundView(old, true), netInboundView(p, true)); len(f) > 0 {
			changes = append(changes, ctl.Change{Action: actUpdate, Kind: kindInbound, Name: p.Name, Fields: f})
		}
	}
	ids := func(id string) (string, bool) { return id, true }
	for _, kind := range []config.Kind{config.KindServer, config.KindClient} {
		for _, in := range after.Instances {
			if in.Kind != kind {
				continue
			}
			old := before.Instance(in.ID)
			if old == nil {
				changes = append(changes, ctl.Change{Action: actCreate, Kind: string(kind), Name: in.Name})
				continue
			}
			var f []string
			if kind == config.KindServer {
				f = diff(netServerView(old, true), netServerView(in, true))
			} else {
				f = diff(netClientView(old, true, ids), netClientView(in, true, ids))
			}
			if len(f) > 0 {
				changes = append(changes, ctl.Change{Action: actUpdate, Kind: string(kind), Name: in.Name, Fields: f})
			}
		}
	}
	return changes, nil
}

// ---------------------------------------------------------------- export

// Export implements ctl.Controller. The result round-trips: applying it to
// the same state changes nothing (with or without secrets), and with secrets
// it recreates the same identities (keys, certificate, token, peers) on an
// empty data directory.
func (e *Engine) Export(ctx context.Context, includeSecrets bool) (*ctl.Network, error) {
	d := e.Store.Snapshot()
	if dup := duplicates(len(d.Nodes), func(i int) string { return d.Nodes[i].Name }); len(dup) > 0 {
		return nil, conflict(T("node names are not unique (%s); rename the nodes before exporting, since entries are matched by name",
			"节点名称不唯一（%s）；条目按名称匹配，请先给节点改名再导出"), strings.Join(dup, ", "))
	}
	if dup := duplicates(len(d.Instances), func(i int) string { return d.Instances[i].Name }); len(dup) > 0 {
		return nil, conflict(T("instance names are not unique (%s); rename the instances before exporting, since entries are matched by name",
			"实例名称不唯一（%s）；条目按名称匹配，请先给实例改名再导出"), strings.Join(dup, ", "))
	}
	if dup := duplicates(len(d.Inbounds), func(i int) string { return d.Inbounds[i].Name }); len(dup) > 0 {
		return nil, conflict(T("server inbound names are not unique (%s); rename them before exporting, since entries are matched by name",
			"服务端入站名称不唯一（%s）；条目按名称匹配，请先改名再导出"), strings.Join(dup, ", "))
	}
	n := &ctl.Network{Settings: netSettingsView(d.Settings)}
	for _, nd := range d.Nodes {
		n.Nodes = append(n.Nodes, netNodeView(nd, includeSecrets))
	}
	for _, p := range d.Inbounds {
		n.Inbounds = append(n.Inbounds, netInboundView(p, includeSecrets))
	}
	names := func(id string) (string, bool) {
		if nd := d.Node(id); nd != nil {
			return nd.Name, true
		}
		return "", false
	}
	for _, in := range d.Instances {
		switch {
		case in.Kind == config.KindServer && in.Server != nil:
			n.Servers = append(n.Servers, netServerView(in, includeSecrets))
		case in.Kind == config.KindClient && in.Client != nil:
			n.Clients = append(n.Clients, netClientView(in, includeSecrets, names))
		}
	}
	return n, nil
}

// duplicates returns the names (case-insensitive) used more than once.
func duplicates(n int, name func(i int) string) []string {
	count := map[string]int{}
	first := map[string]string{}
	for i := 0; i < n; i++ {
		k := strings.ToLower(name(i))
		count[k]++
		if _, ok := first[k]; !ok {
			first[k] = name(i)
		}
	}
	var out []string
	for k, c := range count {
		if c > 1 {
			out = append(out, fmt.Sprintf("%q", first[k]))
		}
	}
	sort.Strings(out)
	return out
}
