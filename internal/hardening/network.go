package hardening

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// BlockReasonHeader is returned on HTTP 403 responses when an egress domain is blocked.
	BlockReasonHeader = "X-AgentBox-Block-Reason"
	// BlockReasonValue is the standard reason value surfaced to coding agents.
	BlockReasonValue = "Egress domain untrusted"
	// BlockReasonPolicyValue is surfaced when a domain matches the egress denylist.
	BlockReasonPolicyValue = "Egress domain blocked by policy"
	// GatewayPlaceholderHost is substituted by /init with the discovered vmnet gateway IP.
	GatewayPlaceholderHost = "host.agentbox.internal"
)

// DefaultAllowedDomains lists the LLM API and package registry domains allowed under --network=agent-only.
var DefaultAllowedDomains = []string{
	// Claude Code / Anthropic endpoints (matches *.anthropic.com, *.claude.com, *.claude.ai)
	"anthropic.com",
	"claude.com",
	"claude.ai",
	// OpenCode / OpenAI / Google Gemini / OpenRouter / model discovery endpoints
	"openai.com",
	"chatgpt.com",
	"opencode.ai",
	"models.dev",
	"googleapis.com",
	"openrouter.ai",
	"githubcopilot.com",
	// Package registries & developer platforms
	"registry.npmjs.org",
	"npmjs.org",
	"pypi.org",
	"files.pythonhosted.org",
	"proxy.golang.org",
	"sum.golang.org",
	"github.com",
	"api.github.com",
	"objects.githubusercontent.com",
	"raw.githubusercontent.com",
	"dl-cdn.alpinelinux.org",
}

// DefaultBlockedDomains lists domains refused under --network=agent-only even when
// they match DefaultAllowedDomains. The denylist is checked before the allowlist.
var DefaultBlockedDomains = []string{
	// claude.ai connector proxy (Atlassian, Slack, ... on the user's claude.ai account).
	// Connector traffic routes through it, per code.claude.com/docs/en/network-config.md,
	// so without this entry the "anthropic.com" allowlist suffix would let a sandboxed
	// agent reach third-party SaaS. Pairs with the disableClaudeAiConnectors override.
	"mcp-proxy.anthropic.com",
}

// egressRules is the normalized allow/deny configuration of a running proxy.
type egressRules struct {
	allow []string
	deny  []string
}

// check returns "" when host may be reached, or the block reason value otherwise.
func (r egressRules) check(host string) string {
	if IsDomainBlocked(host, r.deny) {
		return BlockReasonPolicyValue
	}
	if !IsDomainAllowed(host, r.allow) {
		return BlockReasonValue
	}
	return ""
}

func normalizeDomains(domains []string) []string {
	out := make([]string, 0, len(domains))
	for _, d := range domains {
		trimmed := strings.ToLower(strings.TrimSpace(d))
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// StartEgressProxy starts the host-side SNI/HTTP CONNECT egress proxy when policy == NetworkAgentOnly.
// Empty allowedDomains/blockedDomains fall back to DefaultAllowedDomains/DefaultBlockedDomains.
func (e *Engine) StartEgressProxy(policy NetworkPolicy, allowedDomains, blockedDomains []string) (string, func(), error) {
	if policy != NetworkAgentOnly {
		return "", func() {}, nil
	}
	if len(allowedDomains) == 0 {
		allowedDomains = DefaultAllowedDomains
	}
	if len(blockedDomains) == 0 {
		blockedDomains = DefaultBlockedDomains
	}
	rules := egressRules{allow: normalizeDomains(allowedDomains), deny: normalizeDomains(blockedDomains)}

	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		return "", nil, fmt.Errorf("listen egress proxy: %w", err)
	}

	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return "", nil, fmt.Errorf("unexpected proxy listener address type %T", ln.Addr())
	}

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !isPrivateOrLoopbackClient(r.RemoteAddr) {
				http.Error(w, "Forbidden client address", http.StatusForbidden)
				return
			}
			if r.Method == http.MethodConnect {
				handleConnectTunnel(w, r, rules)
				return
			}
			handlePlainHTTPProxy(w, r, rules)
		}),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		_ = srv.Serve(ln)
	}()

	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			_ = srv.Close()
			_ = ln.Close()
		})
	}

	proxyURL := fmt.Sprintf("http://%s:%d", GatewayPlaceholderHost, tcpAddr.Port)
	return proxyURL, cleanup, nil
}

func handleConnectTunnel(w http.ResponseWriter, r *http.Request, rules egressRules) {
	host := extractHostname(r.Host)
	if reason := rules.check(host); reason != "" {
		writeBlockedResponse(w, host, reason)
		return
	}

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "Hijacking not supported", http.StatusInternalServerError)
		return
	}

	clientConn, clientBuf, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer clientConn.Close()

	// Acknowledge CONNECT tunnel so client sends TLS ClientHello
	if _, err := clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		return
	}

	// Peek at initial bytes from client to verify TLS SNI if a TLS ClientHello is sent
	_ = clientConn.SetReadDeadline(time.Now().Add(10 * time.Second))
	peeked, _ := peekInitialBytes(clientBuf.Reader, 1024)
	_ = clientConn.SetReadDeadline(time.Time{})

	if sniHost := extractTLSSNI(peeked); sniHost != "" {
		if rules.check(sniHost) != "" {
			return
		}
	}

	targetAddr := r.Host
	if !strings.Contains(targetAddr, ":") {
		targetAddr += ":443"
	}

	upConn, err := net.DialTimeout("tcp", targetAddr, 10*time.Second)
	if err != nil {
		return
	}
	defer upConn.Close()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(upConn, clientBuf)
		if tc, ok := upConn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(clientConn, upConn)
		if tc, ok := clientConn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	wg.Wait()
}

func handlePlainHTTPProxy(w http.ResponseWriter, r *http.Request, rules egressRules) {
	host := extractHostname(r.URL.Host)
	if host == "" {
		host = extractHostname(r.Host)
	}
	if reason := rules.check(host); reason != "" {
		writeBlockedResponse(w, host, reason)
		return
	}

	outReq := r.Clone(r.Context())
	outReq.RequestURI = ""
	resp, err := http.DefaultTransport.RoundTrip(outReq)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	for k, vv := range resp.Header {
		for _, v := range vv {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func writeBlockedResponse(w http.ResponseWriter, host, reason string) {
	w.Header().Set(BlockReasonHeader, reason)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	_, _ = fmt.Fprintf(w, "[AgentBox] Egress to domain %q is blocked by security policy (%s: %s)\n", host, BlockReasonHeader, reason)
}

// IsDomainBlocked checks if host matches an entry in blocklist, using the same
// exact / "*." wildcard / subdomain-suffix semantics as IsDomainAllowed.
func IsDomainBlocked(host string, blocklist []string) bool {
	return IsDomainAllowed(host, blocklist)
}

// IsDomainAllowed checks if host matches an exact entry or wildcard/subdomain entry in allowlist.
func IsDomainAllowed(host string, allowlist []string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" {
		return false
	}
	for _, allowed := range allowlist {
		allowed = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(allowed), "."))
		if allowed == "" {
			continue
		}
		if allowed == "*" || host == allowed {
			return true
		}
		if strings.HasPrefix(allowed, "*.") {
			suffix := allowed[1:] // ".example.com"
			if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
				return true
			}
		} else if strings.HasSuffix(host, "."+allowed) {
			return true
		}
	}
	return false
}

func extractHostname(hostPort string) string {
	hostPort = strings.TrimSpace(hostPort)
	if h, _, err := net.SplitHostPort(hostPort); err == nil {
		return strings.ToLower(h)
	}
	return strings.ToLower(hostPort)
}

func isPrivateOrLoopbackClient(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

func peekInitialBytes(r *bufio.Reader, maxBytes int) ([]byte, error) {
	// Wait for at least 5 bytes (TLS record header)
	if _, err := r.Peek(5); err != nil {
		return nil, err
	}
	buffered := r.Buffered()
	if buffered > maxBytes {
		buffered = maxBytes
	}
	return r.Peek(buffered)
}

// extractTLSSNI parses a TLS ClientHello record to extract the Server Name Indication (SNI) hostname.
func extractTLSSNI(buf []byte) string {
	// TLS record header: [0]=0x16 (Handshake), [1..2]=version, [3..4]=length
	if len(buf) < 43 || buf[0] != 0x16 {
		return ""
	}
	recordLen := int(binary.BigEndian.Uint16(buf[3:5]))
	if len(buf) < 5+recordLen {
		recordLen = len(buf) - 5
	}
	hs := buf[5 : 5+recordLen]
	// Handshake header: [0]=0x01 (ClientHello), [1..3]=length, [4..5]=client_version, [6..37]=random
	if len(hs) < 38 || hs[0] != 0x01 {
		return ""
	}
	pos := 38
	// Session ID
	if pos >= len(hs) {
		return ""
	}
	sessIDLen := int(hs[pos])
	pos += 1 + sessIDLen
	// Cipher Suites
	if pos+2 > len(hs) {
		return ""
	}
	cipherLen := int(binary.BigEndian.Uint16(hs[pos : pos+2]))
	pos += 2 + cipherLen
	// Compression Methods
	if pos >= len(hs) {
		return ""
	}
	compLen := int(hs[pos])
	pos += 1 + compLen
	// Extensions length
	if pos+2 > len(hs) {
		return ""
	}
	extTotalLen := int(binary.BigEndian.Uint16(hs[pos : pos+2]))
	pos += 2
	end := pos + extTotalLen
	if end > len(hs) {
		end = len(hs)
	}
	for pos+4 <= end {
		extType := binary.BigEndian.Uint16(hs[pos : pos+2])
		extLen := int(binary.BigEndian.Uint16(hs[pos+2 : pos+4]))
		pos += 4
		if pos+extLen > end {
			break
		}
		if extType == 0x0000 && extLen >= 5 { // server_name extension
			sniListLen := int(binary.BigEndian.Uint16(hs[pos : pos+2]))
			sniPos := pos + 2
			sniEnd := sniPos + sniListLen
			if sniEnd > pos+extLen {
				sniEnd = pos + extLen
			}
			for sniPos+3 <= sniEnd {
				nameType := hs[sniPos]
				nameLen := int(binary.BigEndian.Uint16(hs[sniPos+1 : sniPos+3]))
				sniPos += 3
				if sniPos+nameLen > sniEnd {
					break
				}
				if nameType == 0x00 { // host_name
					return strings.ToLower(string(hs[sniPos : sniPos+nameLen]))
				}
				sniPos += nameLen
			}
		}
		pos += extLen
	}
	return ""
}
