package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

type trustedOrigin struct {
	scheme, host string
	port         int
}

func trustedOriginKey(raw string) (trustedOrigin, bool) {
	u, e := url.Parse(raw)
	if e != nil || u.User != nil || u.Hostname() == "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || u.EscapedPath() != "" && u.EscapedPath() != "/" {
		return trustedOrigin{}, false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return trustedOrigin{}, false
	}
	port := 80
	if scheme == "https" {
		port = 443
	}
	if s := u.Port(); s != "" {
		port, e = strconv.Atoi(s)
		if e != nil || port < 1 || port > 65535 {
			return trustedOrigin{}, false
		}
	}
	host := strings.ToLower(u.Hostname())
	if strings.ContainsAny(host, "\\\x00\r\n\t ") {
		return trustedOrigin{}, false
	}
	return trustedOrigin{scheme, host, port}, true
}
func trustedPeerIP(raw string) (netip.Addr, bool) {
	address, e := netip.ParseAddr(raw)
	if e != nil || address.Zone() != "" {
		return netip.Addr{}, false
	}
	return address.Unmap(), true
}

type trustedAccessSettings struct {
	LocalOrigins     []string `json:"local_origins"`
	TailscaleOrigins []string `json:"tailscale_origins"`
	TailscaleUsers   []string `json:"tailscale_user_ids"`
	TailscaleNodes   []string `json:"tailscale_node_ids"`
	CLI              string   `json:"tailscale_cli"`
}

func loadTrustedAccess(path string) (*trustedAccess, error) {
	if path == "" {
		return nil, nil
	}
	file, e := os.Open(path)
	if e != nil {
		return nil, errors.New("trusted access configuration is unavailable")
	}
	defer file.Close()
	raw, e := io.ReadAll(io.LimitReader(file, 64*1024+1))
	if e != nil || len(raw) > 64*1024 {
		return nil, errors.New("trusted access configuration is too large")
	}
	raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	var fields map[string]any
	if !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil {
		return nil, errors.New("invalid trusted access configuration")
	}
	c := trustedAccessSettings{CLI: "tailscale"}
	for name, dst := range map[string]*[]string{"local_origins": &c.LocalOrigins, "tailscale_origins": &c.TailscaleOrigins, "tailscale_user_ids": &c.TailscaleUsers, "tailscale_node_ids": &c.TailscaleNodes} {
		v, exists := fields[name]
		if !exists {
			continue
		}
		rows, ok := v.([]any)
		if !ok || len(rows) > 256 {
			return nil, errors.New("invalid trusted access list")
		}
		for _, v := range rows {
			s, ok := v.(string)
			if !ok || s == "" || len(s) > 2048 {
				return nil, errors.New("invalid trusted access value")
			}
			*dst = append(*dst, s)
		}
	}
	if v, exists := fields["tailscale_cli"]; exists {
		s, ok := v.(string)
		if !ok || s == "" || strings.ContainsRune(s, 0) {
			return nil, errors.New("invalid Tailscale CLI")
		}
		c.CLI = s
	}
	return newTrustedAccess(c)
}

type trustedIdentity struct {
	until time.Time
	value map[string]any
}
type trustedAccess struct {
	local, serve map[trustedOrigin]bool
	users, nodes map[string]bool
	cli          string
	slots        chan struct{}
	mu           sync.Mutex
	cache        map[string]trustedIdentity
	order        []string
	run          func(context.Context, ...string) (map[string]any, error)
}

func newTrustedAccess(c trustedAccessSettings) (*trustedAccess, error) {
	a := &trustedAccess{local: map[trustedOrigin]bool{}, serve: map[trustedOrigin]bool{}, users: map[string]bool{}, nodes: map[string]bool{}, cli: c.CLI, slots: make(chan struct{}, 2), cache: map[string]trustedIdentity{}}
	if a.cli == "" {
		a.cli = "tailscale"
	}
	for _, v := range c.LocalOrigins {
		o, ok := trustedOriginKey(v)
		if !ok {
			return nil, errors.New("invalid local trusted origin")
		}
		a.local[o] = true
	}
	for _, v := range c.TailscaleOrigins {
		o, ok := trustedOriginKey(v)
		if !ok {
			return nil, errors.New("invalid Tailscale trusted origin")
		}
		a.serve[o] = true
	}
	for _, v := range c.TailscaleUsers {
		a.users[v] = true
	}
	for _, v := range c.TailscaleNodes {
		a.nodes[v] = true
	}
	a.run = a.command
	return a, nil
}
func (a *trustedAccess) command(parent context.Context, args ...string) (map[string]any, error) {
	// Only fixed read-only whois/status subcommands are used. No shell,
	// enrollment, Serve/Funnel change, identity-header or remote login occurs.
	if !(len(args) == 3 && args[0] == "whois" && args[1] == "--json" || len(args) == 2 && args[0] == "status" && args[1] == "--json") {
		return nil, errors.New("invalid Tailscale operation")
	}
	select {
	case a.slots <- struct{}{}:
		defer func() { <-a.slots }()
	default:
		return nil, errors.New("Tailscale lookup busy")
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, a.cli, args...)
	transcodeProcess(cmd, nil)
	cmd.WaitDelay = time.Second
	cmd.Stderr = io.Discard
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		return nil, e
	}
	if e = cmd.Start(); e != nil {
		return nil, errors.New("Tailscale lookup unavailable")
	}
	raw, e := io.ReadAll(io.LimitReader(stdout, 256*1024+1))
	if e != nil || len(raw) > 256*1024 {
		cancel()
		_ = stdout.Close()
		_ = cmd.Wait()
		return nil, errors.New("invalid Tailscale response size")
	}
	if e = cmd.Wait(); e != nil {
		return nil, errors.New("Tailscale lookup failed")
	}
	var value map[string]any
	if !documentJSONUnicode(raw) || tracksDecode(raw, &value) != nil || value == nil {
		return nil, errors.New("invalid Tailscale response")
	}
	return value, nil
}
func (a *trustedAccess) selfIdentity(ctx context.Context, address string) map[string]any {
	status, e := a.run(ctx, "status", "--json")
	if e != nil || status["BackendState"] != "Running" {
		return nil
	}
	node := artistMap(status["Self"])
	addresses := []any{}
	found := false
	for _, v := range artistArray(node["TailscaleIPs"]) {
		ip, ok := trustedPeerIP(artistString(v))
		if !ok {
			return nil
		}
		if ip.String() == address {
			found = true
		}
		addresses = append(addresses, netip.PrefixFrom(ip, ip.BitLen()).String())
	}
	if !found {
		return nil
	}
	id := node["NodeID"]
	if !tracksTruth(id) {
		id = node["ID"]
	}
	return map[string]any{"Node": map[string]any{"ID": id, "StableID": node["ID"], "User": node["UserID"], "Addresses": addresses, "Expired": node["Expired"], "KeyExpiry": node["KeyExpiry"], "Tags": node["Tags"]}, "UserProfile": map[string]any{"ID": node["UserID"]}}
}
func (a *trustedAccess) whois(ctx context.Context, address string) map[string]any {
	a.mu.Lock()
	cached, ok := a.cache[address]
	a.mu.Unlock()
	if ok && time.Now().Before(cached.until) {
		return cached.value
	}
	value, e := a.run(ctx, "whois", "--json", address)
	if e != nil {
		value = a.selfIdentity(ctx, address)
	}
	if value == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.cache[address]; !ok {
		a.order = append(a.order, address)
	}
	a.cache[address] = trustedIdentity{time.Now().Add(5 * time.Second), value}
	for len(a.order) > 256 {
		delete(a.cache, a.order[0])
		a.order = a.order[1:]
	}
	return value
}

var trustedTailIPv4 = netip.MustParsePrefix("100.64.0.0/10")
var trustedTailIPv6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")

func (a *trustedAccess) authorizedNode(ctx context.Context, address string) bool {
	ip, ok := trustedPeerIP(address)
	if !ok || !(trustedTailIPv4.Contains(ip) || trustedTailIPv6.Contains(ip)) {
		return false
	}
	identity := a.whois(ctx, ip.String())
	node, profile := artistMap(identity["Node"]), artistMap(identity["UserProfile"])
	if !tracksTruth(node["ID"]) || tracksTruth(node["Expired"]) {
		return false
	}
	addresses, ok := node["Addresses"].([]any)
	if !ok {
		return false
	}
	found := false
	for _, v := range addresses {
		prefix, e := netip.ParsePrefix(artistString(v))
		if e != nil {
			return false
		}
		if prefix.Addr().Unmap() == ip {
			found = true
		}
	}
	if !found {
		return false
	}
	if expires := node["KeyExpiry"]; tracksTruth(expires) {
		text, ok := expires.(string)
		if !ok {
			return false
		}
		if !strings.HasPrefix(text, "0001-") {
			at, e := time.Parse(time.RFC3339Nano, text)
			if e != nil || !at.After(time.Now()) {
				return false
			}
		}
	}
	if tracksTruth(node["Tags"]) {
		return a.nodes[artistString(node["StableID"])]
	}
	user := artistString(node["User"])
	return a.users[user] && artistString(profile["ID"]) == user
}
func trustedBrowser(r *http.Request, expected trustedOrigin) error {
	if origin := r.Header.Get("Origin"); origin != "" {
		value, ok := trustedOriginKey(origin)
		if !ok || value != expected {
			return &coreHTTPError{403, "다른 웹사이트에서 보낸 요청은 허용하지 않습니다."}
		}
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return &coreHTTPError{403, "같은 Core 화면에서 다시 시도하세요."}
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions && r.Header.Get("X-Music-Core-Request") != "controller" {
		return &coreHTTPError{403, "Core 요청 확인 헤더가 필요합니다."}
	}
	return nil
}
func (a *trustedAccess) mode(r *http.Request) (string, error) {
	host, _, e := net.SplitHostPort(r.RemoteAddr)
	if e != nil {
		return "", nil
	}
	peer, ok := trustedPeerIP(host)
	if !ok || !peer.IsLoopback() {
		return "", nil
	}
	forwarded := false
	for k, values := range r.Header {
		key := strings.ToLower(k)
		if key == "origin" && len(values) > 1 {
			return "", &coreHTTPError{403, "요청 출처가 올바르지 않습니다."}
		}
		if key == "forwarded" || strings.HasPrefix(key, "x-forwarded-") || strings.HasPrefix(key, "tailscale-") {
			forwarded = true
			if len(values) > 1 {
				return "", nil
			}
		}
	}
	if forwarded {
		if _, exists := r.Header["Tailscale-Funnel-Request"]; exists {
			return "", nil
		}
		proto := r.Header.Get("X-Forwarded-Proto")
		if proto == "" {
			proto = "http"
		}
		origin, ok := trustedOriginKey(proto + "://" + r.Header.Get("X-Forwarded-Host"))
		if !ok || !a.serve[origin] {
			return "", nil
		}
		if e = trustedBrowser(r, origin); e != nil {
			return "", e
		}
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		defer cancel()
		if a.authorizedNode(ctx, r.Header.Get("X-Forwarded-For")) {
			return "tailscale", nil
		}
		return "", nil
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	origin, ok := trustedOriginKey(scheme + "://" + r.Host)
	if !ok || !a.local[origin] {
		return "", nil
	}
	if e = trustedBrowser(r, origin); e != nil {
		return "", e
	}
	return "local", nil
}

type trustedModeKey struct{}

func (s *server) withTrustedAccess(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	if s.upstream != nil || s.trusted == nil || !strings.HasPrefix(r.URL.Path, "/api/") || r.Header.Get("Authorization") != "" || len(r.Header.Values("Authorization")) > 1 {
		return r, true
	}
	mode, e := s.trusted.mode(r)
	if e != nil {
		writeCoreFailure(w, r, e, "접근을 확인할 수 없습니다.")
		return r, false
	}
	if mode == "" {
		return r, true
	}
	next := r.Clone(context.WithValue(r.Context(), trustedModeKey{}, mode))
	next.Header.Set("Authorization", "Bearer "+string(s.mediaSecret))
	return next, true
}
