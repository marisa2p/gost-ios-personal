package gostcore

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	mdutil "github.com/go-gost/core/metadata/util"
	"github.com/go-gost/x/config"
	"github.com/go-gost/x/limiter/conn"
	"github.com/go-gost/x/limiter/traffic"
	mdx "github.com/go-gost/x/metadata"
	"github.com/go-gost/x/registry"
)

var (
	// ErrInvalidCmd indicates a malformed -L or -F specification string.
	ErrInvalidCmd = errors.New("gostcore: invalid cmd specification")
)

// splitSpecs splits newline- or semicolon-delimited -L / -F entries while
// ignoring blank lines, leading -L/-F flags, and # comments.
func splitSpecs(raw string) []string {
	var out []string
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		for _, part := range strings.Split(line, ";") {
			p := strings.TrimSpace(part)
			if p == "" {
				continue
			}
			// Allow users to paste "-L socks5://:1080" or "-F relay+tls://host:443" directly.
			if strings.HasPrefix(p, "-L ") || strings.HasPrefix(p, "-F ") {
				p = strings.TrimSpace(p[3:])
			}
			if strings.HasPrefix(p, "-L=") || strings.HasPrefix(p, "-F=") {
				p = strings.TrimSpace(p[3:])
			}
			if p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// buildConfigFromCmd ports cmd/gost/cmd.go from go-gost/gost v3.0.0-rc7
// without relying on os.Getenv("_GOST_ID") or os.Exit.
func buildConfigFromCmd(services, nodes []string) (*config.Config, error) {
	cfg := &config.Config{}

	var chain *config.ChainConfig
	if len(nodes) > 0 {
		chain = &config.ChainConfig{
			Name: "chain-0",
		}
		cfg.Chains = append(cfg.Chains, chain)
	}

	for i, node := range nodes {
		u, err := normCmd(node)
		if err != nil {
			return nil, fmt.Errorf("parse node %q: %w", node, err)
		}

		nodeConfig, err := buildNodeConfig(u)
		if err != nil {
			return nil, fmt.Errorf("build node %q: %w", node, err)
		}

		var expanded []*config.NodeConfig
		for _, host := range strings.Split(nodeConfig.Addr, ",") {
			host = strings.TrimSpace(host)
			if host == "" {
				continue
			}
			nodeCfg := *nodeConfig
			nodeCfg.Name = fmt.Sprintf("node-%d", len(expanded))
			nodeCfg.Addr = host
			expanded = append(expanded, &nodeCfg)
		}

		mc := nodeConfig.Connector.Metadata
		md := mdx.NewMetadata(mc)

		hopConfig := &config.HopConfig{
			Name:     fmt.Sprintf("hop-%d", i),
			Selector: parseSelector(mc),
			Nodes:    expanded,
		}

		if v := mdutil.GetString(md, "bypass"); v != "" {
			bypassCfg := &config.BypassConfig{
				Name: fmt.Sprintf("bypass-%d", len(cfg.Bypasses)),
			}
			if v[0] == '~' {
				bypassCfg.Whitelist = true
				v = v[1:]
			}
			for _, s := range strings.Split(v, ",") {
				if s != "" {
					bypassCfg.Matchers = append(bypassCfg.Matchers, s)
				}
			}
			hopConfig.Bypass = bypassCfg.Name
			cfg.Bypasses = append(cfg.Bypasses, bypassCfg)
			delete(mc, "bypass")
		}
		if v := mdutil.GetString(md, "resolver"); v != "" {
			resolverCfg := &config.ResolverConfig{
				Name: fmt.Sprintf("resolver-%d", len(cfg.Resolvers)),
			}
			for _, rs := range strings.Split(v, ",") {
				if rs != "" {
					resolverCfg.Nameservers = append(resolverCfg.Nameservers, &config.NameserverConfig{
						Addr: rs,
					})
				}
			}
			hopConfig.Resolver = resolverCfg.Name
			cfg.Resolvers = append(cfg.Resolvers, resolverCfg)
			delete(mc, "resolver")
		}
		if v := mdutil.GetString(md, "hosts"); v != "" {
			hostsCfg := &config.HostsConfig{
				Name: fmt.Sprintf("hosts-%d", len(cfg.Hosts)),
			}
			for _, s := range strings.Split(v, ",") {
				ss := strings.SplitN(s, ":", 2)
				if len(ss) != 2 {
					continue
				}
				hostsCfg.Mappings = append(hostsCfg.Mappings, &config.HostMappingConfig{
					Hostname: ss[0],
					IP:       ss[1],
				})
			}
			hopConfig.Hosts = hostsCfg.Name
			cfg.Hosts = append(cfg.Hosts, hostsCfg)
			delete(mc, "hosts")
		}
		if v := mdutil.GetString(md, "interface"); v != "" {
			hopConfig.Interface = v
			delete(mc, "interface")
		}
		if v := mdutil.GetInt(md, "so_mark"); v > 0 {
			hopConfig.SockOpts = &config.SockOptsConfig{Mark: v}
			delete(mc, "so_mark")
		}

		chain.Hops = append(chain.Hops, hopConfig)
	}

	for i, svcSpec := range services {
		u, err := normCmd(svcSpec)
		if err != nil {
			return nil, fmt.Errorf("parse service %q: %w", svcSpec, err)
		}

		svc, err := buildServiceConfig(u)
		if err != nil {
			return nil, fmt.Errorf("build service %q: %w", svcSpec, err)
		}
		svc.Name = fmt.Sprintf("service-%d", i)
		if chain != nil {
			if svc.Listener.Type == "rtcp" || svc.Listener.Type == "rudp" {
				svc.Listener.Chain = chain.Name
			} else {
				svc.Handler.Chain = chain.Name
			}
		}
		cfg.Services = append(cfg.Services, svc)

		mh := svc.Handler.Metadata
		md := mdx.NewMetadata(mh)
		if v := mdutil.GetInt(md, "retries"); v > 0 {
			svc.Handler.Retries = v
			delete(mh, "retries")
		}
		if v := mdutil.GetString(md, "admission"); v != "" {
			admCfg := &config.AdmissionConfig{
				Name: fmt.Sprintf("admission-%d", len(cfg.Admissions)),
			}
			if v[0] == '~' {
				admCfg.Whitelist = true
				v = v[1:]
			}
			for _, s := range strings.Split(v, ",") {
				if s != "" {
					admCfg.Matchers = append(admCfg.Matchers, s)
				}
			}
			svc.Admission = admCfg.Name
			cfg.Admissions = append(cfg.Admissions, admCfg)
			delete(mh, "admission")
		}
		if v := mdutil.GetString(md, "bypass"); v != "" {
			bypassCfg := &config.BypassConfig{
				Name: fmt.Sprintf("bypass-%d", len(cfg.Bypasses)),
			}
			if v[0] == '~' {
				bypassCfg.Whitelist = true
				v = v[1:]
			}
			for _, s := range strings.Split(v, ",") {
				if s != "" {
					bypassCfg.Matchers = append(bypassCfg.Matchers, s)
				}
			}
			svc.Bypass = bypassCfg.Name
			cfg.Bypasses = append(cfg.Bypasses, bypassCfg)
			delete(mh, "bypass")
		}
		if v := mdutil.GetString(md, "resolver"); v != "" {
			resolverCfg := &config.ResolverConfig{
				Name: fmt.Sprintf("resolver-%d", len(cfg.Resolvers)),
			}
			for _, rs := range strings.Split(v, ",") {
				if rs != "" {
					resolverCfg.Nameservers = append(resolverCfg.Nameservers, &config.NameserverConfig{
						Addr:   rs,
						Prefer: mdutil.GetString(md, "prefer"),
					})
				}
			}
			svc.Resolver = resolverCfg.Name
			cfg.Resolvers = append(cfg.Resolvers, resolverCfg)
			delete(mh, "resolver")
		}
		if v := mdutil.GetString(md, "hosts"); v != "" {
			hostsCfg := &config.HostsConfig{
				Name: fmt.Sprintf("hosts-%d", len(cfg.Hosts)),
			}
			for _, s := range strings.Split(v, ",") {
				ss := strings.SplitN(s, ":", 2)
				if len(ss) != 2 {
					continue
				}
				hostsCfg.Mappings = append(hostsCfg.Mappings, &config.HostMappingConfig{
					Hostname: ss[0],
					IP:       ss[1],
				})
			}
			svc.Hosts = hostsCfg.Name
			cfg.Hosts = append(cfg.Hosts, hostsCfg)
			delete(mh, "hosts")
		}

		in := mdutil.GetString(md, "limiter.in")
		out := mdutil.GetString(md, "limiter.out")
		cin := mdutil.GetString(md, "limiter.conn.in")
		cout := mdutil.GetString(md, "limiter.conn.out")
		if in != "" || cin != "" || out != "" || cout != "" {
			limiter := &config.LimiterConfig{
				Name: fmt.Sprintf("limiter-%d", len(cfg.Limiters)),
			}
			if in != "" || out != "" {
				limiter.Limits = append(limiter.Limits,
					fmt.Sprintf("%s %s %s", traffic.GlobalLimitKey, in, out))
			}
			if cin != "" || cout != "" {
				limiter.Limits = append(limiter.Limits,
					fmt.Sprintf("%s %s %s", traffic.ConnLimitKey, cin, cout))
			}
			svc.Limiter = limiter.Name
			cfg.Limiters = append(cfg.Limiters, limiter)
			delete(mh, "limiter.in")
			delete(mh, "limiter.out")
			delete(mh, "limiter.conn.in")
			delete(mh, "limiter.conn.out")
		}

		if climit := mdutil.GetInt(md, "climiter"); climit > 0 {
			limiter := &config.LimiterConfig{
				Name:   fmt.Sprintf("climiter-%d", len(cfg.CLimiters)),
				Limits: []string{fmt.Sprintf("%s %d", conn.GlobalLimitKey, climit)},
			}
			svc.CLimiter = limiter.Name
			cfg.CLimiters = append(cfg.CLimiters, limiter)
			delete(mh, "climiter")
		}

		if rlimit := mdutil.GetFloat(md, "rlimiter"); rlimit > 0 {
			limiter := &config.LimiterConfig{
				Name:   fmt.Sprintf("rlimiter-%d", len(cfg.RLimiters)),
				Limits: []string{fmt.Sprintf("%s %s", conn.GlobalLimitKey, strconv.FormatFloat(rlimit, 'f', -1, 64))},
			}
			svc.RLimiter = limiter.Name
			cfg.RLimiters = append(cfg.RLimiters, limiter)
			delete(mh, "rlimiter")
		}
	}

	return cfg, nil
}

func buildServiceConfig(u *url.URL) (*config.ServiceConfig, error) {
	var handler, listener string
	schemes := strings.Split(u.Scheme, "+")
	if len(schemes) == 1 {
		handler = schemes[0]
		listener = schemes[0]
	} else if len(schemes) == 2 {
		handler = schemes[0]
		listener = schemes[1]
	}

	svc := &config.ServiceConfig{
		Addr: u.Host,
	}

	if h := registry.HandlerRegistry().Get(handler); h == nil {
		handler = "auto"
	}
	if ln := registry.ListenerRegistry().Get(listener); ln == nil {
		listener = "tcp"
		if handler == "ssu" {
			listener = "udp"
		}
	}

	// Forward mode
	if remotes := strings.Trim(u.EscapedPath(), "/"); remotes != "" {
		svc.Forwarder = &config.ForwarderConfig{}
		for i, addr := range strings.Split(remotes, ",") {
			svc.Forwarder.Nodes = append(svc.Forwarder.Nodes, &config.ForwardNodeConfig{
				Name: fmt.Sprintf("target-%d", i),
				Addr: addr,
			})
		}
		if handler != "relay" {
			switch listener {
			case "tcp", "udp", "rtcp", "rudp", "tun", "tap", "dns":
				handler = listener
			default:
				handler = "forward"
			}
		}
	}

	var auth *config.AuthConfig
	if u.User != nil {
		auth = &config.AuthConfig{
			Username: u.User.Username(),
		}
		auth.Password, _ = u.User.Password()
	}

	m := map[string]any{}
	for k, v := range u.Query() {
		if len(v) > 0 {
			m[k] = v[0]
		}
	}
	md := mdx.NewMetadata(m)

	if sa := mdutil.GetString(md, "auth"); sa != "" {
		au, err := parseAuthFromCmd(sa)
		if err != nil {
			return nil, err
		}
		auth = au
	}
	delete(m, "auth")

	tlsConfig := &config.TLSConfig{
		CertFile: mdutil.GetString(md, "certFile", "cert"),
		KeyFile:  mdutil.GetString(md, "keyFile", "key"),
		CAFile:   mdutil.GetString(md, "caFile", "ca"),
	}
	delete(m, "certFile")
	delete(m, "cert")
	delete(m, "keyFile")
	delete(m, "key")
	delete(m, "caFile")
	delete(m, "ca")
	if tlsConfig.CertFile == "" {
		tlsConfig = nil
	}

	if v := mdutil.GetString(md, "dns"); v != "" {
		md.Set("dns", strings.Split(v, ","))
	}

	if svc.Forwarder != nil {
		svc.Forwarder.Selector = parseSelector(m)
	}

	svc.Handler = &config.HandlerConfig{
		Type:     handler,
		Auth:     auth,
		Metadata: cloneMap(m),
	}
	svc.Listener = &config.ListenerConfig{
		Type:     listener,
		TLS:      tlsConfig,
		Metadata: cloneMap(m),
	}
	svc.Metadata = cloneMap(m)

	if svc.Listener.Type == "ssh" || svc.Listener.Type == "sshd" {
		svc.Handler.Auth = nil
		svc.Listener.Auth = auth
	}

	return svc, nil
}

func buildNodeConfig(u *url.URL) (*config.NodeConfig, error) {
	var connector, dialer string
	schemes := strings.Split(u.Scheme, "+")
	if len(schemes) == 1 {
		connector = schemes[0]
		dialer = schemes[0]
	} else if len(schemes) == 2 {
		connector = schemes[0]
		dialer = schemes[1]
	}

	node := &config.NodeConfig{
		Addr: u.Host,
	}

	if c := registry.ConnectorRegistry().Get(connector); c == nil {
		connector = "http"
	}
	if d := registry.DialerRegistry().Get(dialer); d == nil {
		dialer = "tcp"
		if connector == "ssu" {
			dialer = "udp"
		}
	}

	var auth *config.AuthConfig
	if u.User != nil {
		auth = &config.AuthConfig{
			Username: u.User.Username(),
		}
		auth.Password, _ = u.User.Password()
	}

	m := map[string]any{}
	for k, v := range u.Query() {
		if len(v) > 0 {
			m[k] = v[0]
		}
	}
	md := mdx.NewMetadata(m)

	if sauth := mdutil.GetString(md, "auth"); sauth != "" && auth == nil {
		au, err := parseAuthFromCmd(sauth)
		if err != nil {
			return nil, err
		}
		auth = au
	}
	delete(m, "auth")

	tlsConfig := &config.TLSConfig{
		CertFile:   mdutil.GetString(md, "certFile", "cert"),
		KeyFile:    mdutil.GetString(md, "keyFile", "key"),
		CAFile:     mdutil.GetString(md, "caFile", "ca"),
		Secure:     mdutil.GetBool(md, "secure"),
		ServerName: mdutil.GetString(md, "serverName"),
	}
	if tlsConfig.ServerName == "" {
		tlsConfig.ServerName = u.Hostname()
	}
	delete(m, "certFile")
	delete(m, "cert")
	delete(m, "keyFile")
	delete(m, "key")
	delete(m, "caFile")
	delete(m, "ca")
	delete(m, "secure")
	delete(m, "serverName")
	if !tlsConfig.Secure && tlsConfig.CertFile == "" && tlsConfig.CAFile == "" {
		tlsConfig = nil
	}

	node.Connector = &config.ConnectorConfig{
		Type:     connector,
		Auth:     auth,
		Metadata: cloneMap(m),
	}
	node.Dialer = &config.DialerConfig{
		Type:     dialer,
		TLS:      tlsConfig,
		Metadata: cloneMap(m),
	}

	if node.Dialer.Type == "ssh" || node.Dialer.Type == "sshd" {
		node.Connector.Auth = nil
		node.Dialer.Auth = auth
	}

	return node, nil
}

func normCmd(s string) (*url.URL, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, ErrInvalidCmd
	}
	if s[0] == ':' || !strings.Contains(s, "://") {
		s = "auto://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "https" {
		u.Scheme = "http+tls"
	}
	return u, nil
}

func parseAuthFromCmd(sa string) (*config.AuthConfig, error) {
	v, err := base64.StdEncoding.DecodeString(sa)
	if err != nil {
		return nil, err
	}
	cs := string(v)
	n := strings.IndexByte(cs, ':')
	if n < 0 {
		return &config.AuthConfig{Username: cs}, nil
	}
	return &config.AuthConfig{
		Username: cs[:n],
		Password: cs[n+1:],
	}, nil
}

func parseSelector(m map[string]any) *config.SelectorConfig {
	md := mdx.NewMetadata(m)
	strategy := mdutil.GetString(md, "strategy")
	maxFails := mdutil.GetInt(md, "maxFails", "max_fails")
	failTimeout := mdutil.GetDuration(md, "failTimeout", "fail_timeout")
	if strategy == "" && maxFails <= 0 && failTimeout <= 0 {
		return nil
	}
	if strategy == "" {
		strategy = "round"
	}
	if maxFails <= 0 {
		maxFails = 1
	}
	if failTimeout <= 0 {
		failTimeout = 30 * time.Second
	}
	delete(m, "strategy")
	delete(m, "maxFails")
	delete(m, "max_fails")
	delete(m, "failTimeout")
	delete(m, "fail_timeout")
	return &config.SelectorConfig{
		Strategy:    strategy,
		MaxFails:    maxFails,
		FailTimeout: failTimeout,
	}
}

func cloneMap(src map[string]any) map[string]any {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
